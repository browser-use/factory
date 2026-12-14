package frontdesk

import (
	"errors"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/issues"
)

func TestIssuesImportDispatch(t *testing.T) {
	if len(os.Args) > 2 && os.Args[2] == "--" {
		os.Args = append(os.Args[:1], os.Args[3:]...)
		log.SetFlags(0)
		MainComposition(OpenComposition())
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	run := func(command, subcommand string) string {
		t.Helper()
		output, err := exec.CommandContext(t.Context(), executable, "-test.run=^TestIssuesImportDispatch$", "--", command, subcommand).CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			t.Fatalf("%s %s: want exit 1, got %v: %s", command, subcommand, err, output)
		}
		return string(output)
	}
	unknown := run("ledger", "unknown-subcommand")
	if !strings.HasPrefix(unknown, "usage: frontdesk-service ledger add ") {
		t.Fatalf("unknown approvals-ledger subcommand: got %q, want approvals-ledger usage", unknown)
	}
	if got := run("ledger", "import"); got != unknown {
		t.Errorf("ledger import: got %q, want %q", got, unknown)
	}
	if got, want := run("issues", "import"), "issues import requires --from and accepts no positional arguments\n"; got != want {
		t.Errorf("issues import: got %q, want %q", got, want)
	}
}

func TestIssuesAreDarkAndKeepExistingAuth(t *testing.T) {
	t.Setenv("FRONTDESK_ISSUES_ENABLED", "")
	if err := os.Unsetenv("FRONTDESK_ISSUES_ENABLED"); err != nil {
		t.Fatal(err)
	}
	if issuesEnabled(t.TempDir()) {
		t.Fatal("unset flag enabled the issues store")
	}
	dark, cfg := fixture(t)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/admin/issues"}, {"GET", "/admin/factory/shipped?since=2026-11-01"},
	} {
		if got := do(dark, tc.method, tc.path, bearer, ""); got.Code != http.StatusNotFound {
			t.Fatalf("dark %s: %d %s", tc.path, got.Code, got.Body)
		}
	}
	service := newServer(cfg)
	staff := gateUser{Email: "staff@staff.example.com"}
	for _, path := range []string{"/issues", "/overview", "/shipped?since=2026-11-01"} {
		if got := factoryTestCall(service.factoryRoutes(service.routes()), "GET", path, "", factoryAdminUser); got.Code != http.StatusNotFound {
			t.Fatalf("dark %s: %d %s", path, got.Code, got.Body)
		}
	}
	cfg.issueStore = issues.New(cfg.store.db, cfg.store.writer)
	active := newHandler(cfg)
	for _, tc := range []struct {
		method, path, key, body string
		want                    int
	}{
		{"GET", "/admin/issues", "", "", 401},
		{"POST", "/admin/issues", bearer, `{"title":"bearer issue","severity":"high"}`, 201},
		{"GET", "/admin/issues", bearer, "", 200},
		{"GET", "/factory/issues", bearer, "", 401},
		{"GET", "/factory/overview", bearer, "", 401},
		{"GET", "/factory/shipped?since=2026-11-01", bearer, "", 401},
		{"GET", "/admin/factory/shipped?since=2026-11-01", "", "", 401},
	} {
		if got := do(active, tc.method, tc.path, tc.key, tc.body); got.Code != tc.want {
			t.Fatalf("%s %s: want %d got %d %s", tc.method, tc.path, tc.want, got.Code, got.Body)
		}
	}
	service = newServer(cfg)
	factory := service.factoryRoutes(service.routes())
	for _, tc := range []struct {
		path string
		user gateUser
		want int
	}{
		{"/issues", staff, 200},
		{"/issues", gateUser{Email: "outside@example.com"}, 403},
		{"/issues", gateUser{Email: "admin@staff.example.com", Test: true}, 403},
		{"/now", staff, 403},
		{"/issue-flow", gateUser{Email: "admin@staff.example.com"}, 200},
		{"/overview", staff, 403},
		{"/overview", gateUser{Email: factoryCheck}, 403},
		{"/overview", gateUser{Email: "admin@staff.example.com", Test: true}, 403},
		{"/overview?segment=bogus", factoryAdminUser, 422},
		{"/overview?segment=factory", factoryAdminUser, 200},
		{"/admin/factory/shipped?since=2026-11-01", staff, 404},
	} {
		if got := factoryTestCall(factory, "GET", tc.path, "", tc.user); got.Code != tc.want {
			t.Fatalf("%s %s: want %d got %d %s", tc.user.Email, tc.path, tc.want, got.Code, got.Body)
		}
	}
}

func TestFactoryCheckCannotWriteIssues(t *testing.T) {
	_, cfg := fixture(t)
	cfg.issueStore = issues.New(cfg.store.db, cfg.store.writer)
	service := newServer(cfg)
	factory := service.factoryRoutes(service.routes())
	staff := gateUser{Email: "staff@staff.example.com"}
	check := gateUser{Email: factoryCheck}
	if got := factoryTestCall(factory, "POST", "/issues", `{"title":"original","severity":"low"}`, staff); got.Code != http.StatusCreated {
		t.Fatalf("seed issue: %d %s", got.Code, got.Body)
	}
	if got := factoryTestCall(factory, "PUT", "/issues/1/outcome", `{"label":"fixed","ref":"https://github.com/o/r/pull/7"}`, staff); got.Code != http.StatusOK {
		t.Fatalf("seed outcome: %d %s", got.Code, got.Body)
	}
	before := factoryTestCall(factory, "GET", "/issues?status=all", "", check)
	if before.Code != http.StatusOK {
		t.Fatalf("check GET: %d %s", before.Code, before.Body)
	}
	if got := factoryTestCall(factory, "HEAD", "/issues?status=all", "", check); got.Code != http.StatusOK {
		t.Fatalf("check HEAD: %d %s", got.Code, got.Body)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/issues", `{"title":"unauthorized","severity":"high"}`},
		{"PUT", "/issues/1", `{"title":"changed","severity":"low"}`},
		{"PUT", "/issues/m:1/severity", `{"severity":"high"}`},
		{"PUT", "/issues/m:1/status", `{"status":"in_progress"}`},
		{"PUT", "/issues/m:1/type", `{"type":"bug"}`},
		{"PUT", "/issues/1/outcome", `{"label":"fixed","ref":"https://github.com/o/r/pull/8"}`},
		{"DELETE", "/issues/1/outcome", ""},
		{"PUT", "/reviews/r1/outcome", `{"label":"incident","ref":"https://github.com/o/r/pull/8"}`},
		{"DELETE", "/reviews/r1/outcome", ""},
		{"PUT", "/reviews/r1/findings/9/outcome", `{"label":"fixed","ref":"https://github.com/o/r/pull/8"}`},
		{"DELETE", "/reviews/r1/findings/9/outcome", ""},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			got := factoryTestCall(factory, tc.method, tc.path, tc.body, check)
			if got.Code != http.StatusForbidden || !strings.Contains(got.Body.String(), "Read-only account") {
				t.Errorf("want 403 Read-only account, got %d %s", got.Code, got.Body)
			}
		})
	}
	after := factoryTestCall(factory, "GET", "/issues?status=all", "", check)
	if after.Code != http.StatusOK || after.Body.String() != before.Body.String() {
		t.Error("check GET no longer matches the original issue list")
	}
	var total, current int
	if err := cfg.store.db.QueryRowContext(t.Context(), `SELECT count(*), count(*) FILTER (WHERE superseded_at IS NULL) FROM review_outcome`).Scan(&total, &current); err != nil || total != 1 || current != 1 {
		t.Errorf("outcome history: want 1 total and 1 current, got %d total and %d current: %v", total, current, err)
	}
}

func TestIssueClientConfiguration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FRONTDESK_ISSUES_ENABLED", "")
	client := configuredIssues(home, nil)
	if client.local != nil || client.base != dashboardAPI || client.tokenPath != filepath.Join(home, ".config", "factory", "token") {
		t.Fatalf("dark client: %+v", client)
	}
}
