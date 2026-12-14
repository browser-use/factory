package frontdesk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/issues"
)

func issueCLIFixture(t *testing.T) (string, *issues.Store) {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(tasksDB(home)), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := openTasksWriter(tasksDB(home))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := issues.EnsureSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), `INSERT INTO review (id, source, repo, pr, sha, lanes, failed_lanes, pr_state)
VALUES ('r1', 'live', 'your-org/cloud', 12, 'sha', '["security"]', '[]', 'merged');
INSERT INTO review_lane (id, review_id, lane, partial) VALUES (1, 'r1', 'security', false);
INSERT INTO review_finding (id, lane_run_id, position, severity, category, file, title, kept)
VALUES (9, 1, 0, 'high', 'bug', 'src/app/a.go', 'finding', true)`)
	if err != nil {
		t.Fatal(err)
	}
	return home, issues.New(db, db)
}

func runIssueTest(t *testing.T, home string, args ...string) string {
	t.Helper()
	var out strings.Builder
	if err := runIssueCLI(t.Context(), home, args, &out); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return out.String()
}

func issueTestJSON[Value any](t *testing.T, raw string) Value {
	t.Helper()
	var value Value
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	return value
}

func TestIssueCLIValidation(t *testing.T) {
	home, _ := issueCLIFixture(t)
	t.Setenv("FRONTDESK_ISSUES_ENABLED", "1")
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"issues", "list", "--limit=0"}, "422 limit must be an integer from 1 to 1000"},
		{[]string{"issues", "list", "-status=bad"}, "422 status must be open, closed, all"},
		{[]string{"issues", "list", "--severity=ALL"}, "422 severity must be one of"},
		{[]string{"issues", "list", "--type=bad"}, "422 type must be none or one of"},
		{[]string{"issues", "list", "one"}, "expected 0 argument(s), got 1"},
		{[]string{"issues", "get"}, "expected 1 argument(s), got 0"},
		{[]string{"issues", "get", "m:999"}, "issue m:999 not found"},
		{[]string{"issues", "create", "--severity", "low"}, "422 title is required"},
		{[]string{"issues", "create", "-title", "t"}, "422 severity must be one of"},
		{[]string{"issues", "create", "--title=t", "-severity=low", "--repo=invalid"}, "422 repo must be owner/name or null"},
		{[]string{"issues", "create", "--title=t", "-severity=low", "--status=done"}, "422 status must be todo"},
		{[]string{"issues", "create", "--status", "backlog"}, "422 backlog is gone: a filed issue starts its worker; close it if it shouldn't be worked"},
		{[]string{"issues", "create", "--pr=none"}, "--pr must be an integer"},
		{[]string{"issues", "create", "-title=t", "-severity=low", "--notes=" + strings.Repeat("<", 11000)}, "413 Body must be at most 64 KB"},
		{[]string{"issues", "update", "f:9"}, `manual issue id must be m:<n> or <n>, got "f:9"`},
		{[]string{"issues", "update", "--type", "unknown", "m:1", "-title", "not saved"}, "--type must be none or one of"},
		{[]string{"issues", "update", "-json", "1", "--type=feature"}, "PUT /admin/issues/m:1/type: 404 Issue not found"},
		{[]string{"issues", "type", "f:9", "unknown"}, "PUT /admin/issues/f:9/type: 422 type must be null or one of"},
		{[]string{"issues", "severity", "f:9", "HIGH"}, "PUT /admin/issues/f:9/severity: 422 severity must be one of"},
		{[]string{"issues", "label", "f:9", "fixed"}, "PUT /admin/reviews/r1/findings/9/outcome: 422 ref"},
		{[]string{"issues", "label", "m:99", "will-fix"}, "PUT /admin/issues/99/outcome: 404 Issue not found"},
		{[]string{"issues", "unlabel", "f:99"}, "issue f:99 not found"},
		{[]string{"issues", "unlabel", "r1"}, "manual issue id must be m:<n> or <n>"},
		{[]string{"findings", "unlabel", "r1", "0"}, "finding id must be a positive integer"},
		{[]string{"findings", "unlabel", "r1", "90"}, "DELETE /admin/reviews/r1/findings/90/outcome: 404 Finding not found in this review"},
		{[]string{"findings", "unlabel", "r1", "9", "--note=bad"}, "flag provided but not defined"},
		{[]string{"issues", "status", "m:1", "duplicate"}, "422 ref (the original issue"},
		{[]string{"issues", "status", "1", "duplicate", "--ref=m:1"}, "422 an issue cannot duplicate itself"},
		{[]string{"issues", "status", "f:9", "done", "--ref=http://example.com"}, "422 ref must be an https URL"},
		{[]string{"issues", "status", "f:9", "bad"}, "422 status must be one of"},
		{[]string{"issues", "status", "f:9", "backlog"}, "422 backlog is gone"},
		{[]string{"issues", "status", "f:999", "done"}, "404 Issue not found"},
		{[]string{"issues", "status", "f:9", "done", "-note=" + strings.Repeat("<", 2800)}, "413 Body must be at most 16 KB"},
		{[]string{"findings", "label", "r1", "0", "fixed"}, "finding id must be a positive integer"},
		{[]string{"findings", "label", "r1", "9", "fixed"}, "422 ref (the PR or issue URL) is required for fixed"},
		{[]string{"findings", "label", "-note", strings.Repeat("a", 1025), "r1", "9", "will-fix"}, "422 note must be at most 1024 bytes"},
		{[]string{"findings", "label", "r1", "9", "unknown"}, "422 label must be one of"},
		{[]string{"findings", "label", "r1", "90", "will-fix"}, "404 Finding not found in this review"},
	} {
		err := runIssueCLI(t.Context(), home, test.args, io.Discard)
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%v: got %v, want %q", test.args[:2], err, test.want)
		}
	}
}

func TestIssueCLICreateLinksTask(t *testing.T) {
	home := t.TempDir()
	st, err := openHomeStore(DefaultPlugins(), t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.close() })
	if _, err := st.writer.ExecContext(t.Context(), "INSERT INTO tasks (id, title, updated) VALUES ('filer', 'Filer', ''), ('issue-m-77', 'Fix m:77', '')"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FRONTDESK_ISSUES_ENABLED", "1")
	runIssueTest(t, home, "issues", "create", "--title=found", "--severity=low", "--task=filer")
	for _, test := range []struct{ task, want string }{
		{"nobody", `--task: no task "nobody"`},
		{"filer", "--task: filer already works on m:1, and a task links one issue"},
		{"issue-m-77", "--task: issue-m-77 already works on m:77, and a task links one issue"},
	} {
		if err := runIssueCLI(t.Context(), home, []string{"issues", "create", "--title=t", "--severity=low", "--task=" + test.task}, io.Discard); err == nil || err.Error() != test.want {
			t.Errorf("--task=%s: got %v, want %q", test.task, err, test.want)
		}
	}
	links, err := st.issueLinks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, l := range links {
		got[l.task] = l.issue
	}
	if want := map[string]string{"filer": "m:1", "issue-m-77": "m:77"}; !maps.Equal(got, want) {
		t.Errorf("issue links = %v, want %v", got, want)
	}
	if out := runIssueTest(t, home, "issues", "list", "--json"); strings.Contains(out, `"m:2"`) {
		t.Errorf("a refused --task created an issue: %s", out)
	}
}

func TestIssueCLIDoneWaitsForDeploy(t *testing.T) {
	home := t.TempDir()
	st, err := openHomeStore(DefaultPlugins(), t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.close() })
	_, err = st.writer.ExecContext(t.Context(), `INSERT INTO tasks (id, title, updated) VALUES ('issue-m-1', 'Fix m:1', '');
INSERT INTO prs (repo, number, task_id, state, step) VALUES ('your-org/cloud', 1, 'issue-m-1', 'merged', 'testing'),
	('your-org/cloud', 2, 'issue-m-1', 'merged', 'deployed'), ('your-org/infra', 3, 'issue-m-1', 'merged', 'building')`)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FRONTDESK_ISSUES_ENABLED", "1")
	runIssueTest(t, home, "issues", "create", "--title=found", "--severity=low")
	for _, test := range []struct{ ref, want string }{
		{"https://github.com/your-org/cloud/pull/1", "not in production yet: your-org/cloud#1 is merged and not deployed; the issue sync sets done once it is live"},
		{"https://GitHub.com/your-org/Cloud/pull/1", "not in production yet: your-org/Cloud#1 is merged and not deployed; the issue sync sets done once it is live"},
		{"https://github.com/your-org/cloud/pull/2", ""},
		{"https://github.com/your-org/infra/pull/3", ""},
		{"https://github.com/your-org/cloud/pull/4", ""},
	} {
		err := runIssueCLI(t.Context(), home, []string{"issues", "status", "m:1", "done", "--ref=" + test.ref}, io.Discard)
		if got := fmt.Sprint(err); test.want != "" && got != test.want || test.want == "" && err != nil {
			t.Errorf("done --ref=%s: got %v, want %q", test.ref, err, test.want)
		}
	}
}

func issueHTTPRead(t *testing.T, ledger *issues.Store, id string) issues.Issue {
	t.Helper()
	mux := http.NewServeMux()
	ledger.MountAdmin(mux)
	resp := httptest.NewRecorder()
	mux.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/admin/issues?status=all", nil))
	if resp.Code != http.StatusOK {
		t.Fatalf("GET /admin/issues: %d %s", resp.Code, resp.Body)
	}
	for _, item := range issueTestJSON[issues.IssueList](t, resp.Body.String()).Issues {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("GET /admin/issues did not return %s: %s", id, resp.Body)
	return issues.Issue{}
}

func TestIssueCLIPortedCommands(t *testing.T) {
	home, ledger := issueCLIFixture(t)
	t.Setenv("FRONTDESK_ISSUES_ENABLED", "1")
	runIssueTest(t, home, "issues", "create", "--title=manual", "--severity=low")
	for _, test := range []struct {
		name, id, kind, severity, reported, label, output string
		args                                              []string
	}{
		{name: "type manual", id: "m:1", kind: "bug", severity: "low", args: []string{"issues", "type", "-json", "1", "Bug"}},
		{name: "type finding", id: "f:9", kind: "feature", severity: "high", args: []string{"issues", "type", "f:9", "feature", "--json"}},
		{name: "type clear", id: "f:9", severity: "high", args: []string{"issues", "type", "f:9", "NONE", "--json"}},
		{name: "severity manual", id: "m:1", kind: "bug", severity: "medium", args: []string{"issues", "severity", "m:1", "medium", "--json"}},
		{name: "severity override", id: "f:9", severity: "low", reported: "high", args: []string{"issues", "severity", "f:9", "low", "--json"}},
		{name: "severity reset", id: "f:9", severity: "high", args: []string{"issues", "severity", "-json", "f:9", "high"}},
		{name: "label manual", id: "m:1", kind: "bug", severity: "medium", label: "will-fix", output: "labelled will-fix by " + factoryIssueActor + "\n", args: []string{"issues", "label", "1", "will-fix"}},
		{name: "unlabel manual", id: "m:1", kind: "bug", severity: "medium", output: "label cleared\n", args: []string{"issues", "unlabel", "m:1"}},
		{name: "label via issue ID", id: "f:9", severity: "high", label: "fixed", args: []string{"issues", "label", "f:9", "--ref=https://example.com/pr/1", "fixed", "--json", "--note=verified"}},
		{name: "unlabel via issue ID", id: "f:9", severity: "high", output: "{\"cleared\": true}\n", args: []string{"issues", "unlabel", "--json", "f:9"}},
		{name: "label via review ID", id: "f:9", severity: "high", label: "wrong", output: "labelled wrong by " + factoryIssueActor + "\n", args: []string{"findings", "label", "r1", "9", "wrong"}},
		{name: "unlabel via review ID", id: "f:9", severity: "high", output: "{\"cleared\": true}\n", args: []string{"findings", "unlabel", "r1", "09", "--json"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := runIssueTest(t, home, test.args...)
			item := issueHTTPRead(t, ledger, test.id)
			var label string
			if item.Outcome != nil {
				label = item.Outcome.Label
			}
			if issueValue(item.Type) != test.kind || item.Severity != test.severity || issueValue(item.Reported) != test.reported || label != test.label || item.State != "todo" {
				t.Errorf("GET /admin/issues: type=%q severity=%q reported=%q label=%q state=%q", issueValue(item.Type), item.Severity, issueValue(item.Reported), label, item.State)
			}
			switch {
			case test.output != "":
				if got != test.output {
					t.Errorf("output = %q, want %q", got, test.output)
				}
			case test.label != "":
				outcome := issueTestJSON[issues.Outcome](t, got)
				if outcome.Label != test.label || issueValue(outcome.Note) != "verified" || issueValue(outcome.Ref) != "https://example.com/pr/1" || issueOutcome(item.Outcome) != issueOutcome(&outcome) {
					t.Errorf("label JSON = %s; stored outcome = %+v", got, item.Outcome)
				}
			default:
				want, err := json.MarshalIndent(item, "", "  ")
				if err != nil || got != string(want)+"\n" {
					t.Errorf("CLI JSON = %s; GET issue = %s (%v)", got, want, err)
				}
			}
		})
	}
}

func TestIssueCLIConcurrentUpdate(t *testing.T) {
	home, ledger := issueCLIFixture(t)
	t.Setenv("FRONTDESK_ISSUES_ENABLED", "1")
	for range 10 {
		item := issueTestJSON[issues.Issue](t, runIssueTest(t, home, "issues", "create", "--title=old", "--severity=medium", "--json"))
		start := make(chan struct{})
		results := make(chan error, 2)
		for _, field := range []string{"--title=new", "--summary=survives"} {
			go func() {
				<-start
				results <- runIssueCLI(t.Context(), home, []string{"issues", "update", item.ID, field}, io.Discard)
			}()
		}
		close(start)
		for range cap(results) {
			if err := <-results; err != nil {
				t.Errorf("update %s: %v", item.ID, err)
			}
		}
		updated := issueHTTPRead(t, ledger, item.ID)
		if updated.Title != "new" || issueValue(updated.Summary) != "survives" {
			t.Fatalf("concurrent update to %s lost a field: title=%q summary=%q", item.ID, updated.Title, issueValue(updated.Summary))
		}
	}
}

func TestIssueCLICloudParity(t *testing.T) {
	home, ledger := issueCLIFixture(t)
	t.Setenv("FRONTDESK_ISSUES_ENABLED", "1")
	if got := runIssueTest(t, home, "issues", "list", "-q=missing"); got != "ID  STATUS  SEVERITY  TYPE  LANE  REPO  PR  LABEL  TITLE\n0 of 0 (0 open, 0 backlog, 0 closed)\n" {
		t.Errorf("empty text list: %q", got)
	}
	for index, test := range []struct{ kind, want string }{{"Bug", "bug"}, {"none", ""}} {
		got := issueTestJSON[issues.Issue](t, runIssueTest(t, home, "issues", "create", "--title", "t", "-severity=low", "--type", test.kind,
			"--summary=keep me", "-notes=clear me", "--pr=12", "--file=backend/go/api.go", "--status=todo", "--json"))
		if issueValue(got.Type) != test.want || issueValue(got.Area) != "backend/go" || got.State != "todo" || issueValue(got.StateBy) != factoryIssueActor || issueValue(got.CreatedBy) != factoryIssueActor {
			t.Errorf("create %d: %+v", index, got)
		}
	}
	for _, test := range []struct {
		flags []string
		ids   []string
	}{
		{[]string{"--type=none"}, []string{"f:9", "m:2"}},
		{[]string{"-type=none", "--status=all"}, []string{"f:9", "m:2"}},
		{[]string{"-type=ALL", "--status=all", "-limit=1", "--page=2"}, []string{"m:2"}},
		{[]string{"--status=all", "-limit=1", "--page=2", "--offset=0"}, []string{"f:9"}},
		{[]string{"--severity=HIGH,medium", "-repo=your-org/cloud", "--lane=security", "-q=FINDING"}, []string{"f:9"}},
	} {
		list := issueTestJSON[issues.IssueList](t, runIssueTest(t, home, append([]string{"issues", "list", "-json"}, test.flags...)...))
		var ids []string
		for _, item := range list.Issues {
			ids = append(ids, item.ID)
		}
		if !slices.Equal(ids, test.ids) {
			t.Errorf("list %v: %v, want %v", test.flags, ids, test.ids)
		}
	}
	updated := issueTestJSON[issues.Issue](t, runIssueTest(t, home, "issues", "update", "-title", "new", "m:1", "--notes", "", "--line=3", "--json"))
	if updated.Title != "new" || updated.Notes != nil || issueNumber(updated.Line) != "3" || updated.Severity != "low" || issueValue(updated.Summary) != "keep me" ||
		issueValue(updated.Area) != "backend/go" || issueNumber(updated.PR) != "12" || updated.Category != nil || updated.Repo != nil || updated.Abuse != nil {
		t.Errorf("update did not preserve or clear the right fields: %+v", updated)
	}
	for _, test := range []struct {
		args        []string
		title, kind string
	}{
		{[]string{"m:1", "--type", "feature"}, "new", "feature"},
		{[]string{"1", "--type", "none"}, "new", ""},
		{[]string{"1", "--title", "newer", "--type", "Investigation"}, "newer", "investigation"},
	} {
		got := issueTestJSON[issues.Issue](t, runIssueTest(t, home, append([]string{"issues", "update", "--json"}, test.args...)...))
		if got.Title != test.title || issueValue(got.Type) != test.kind {
			t.Errorf("update %v: %q / %q", test.args, got.Title, issueValue(got.Type))
		}
	}
	if err := runIssueCLI(t.Context(), home, []string{"issues", "update", "1", "--title=not saved", "--type=unknown"}, io.Discard); err == nil {
		t.Fatal("mixed update with invalid type succeeded")
	}
	for _, id := range []string{"1", "m:1", "f:9"} {
		if got := runIssueTest(t, home, "issues", "get", "-url=https://unused.invalid", id); !strings.HasPrefix(got, "FIELD        VALUE\n") {
			t.Errorf("get %s text: %q", id, got)
		}
	}
	status := issueTestJSON[issues.Issue](t, runIssueTest(t, home, "issues", "status", "-json", "1", "--note=keys rotated", "done", "-ref=https://example.com/pr/1"))
	if status.State != "done" || issueValue(status.StateRef) != "https://example.com/pr/1" || issueValue(status.StateNote) != "keys rotated" || issueValue(status.StateBy) != factoryIssueActor {
		t.Errorf("status: %+v", status)
	}
	if got := runIssueTest(t, home, "issues", "status", "m:1", "done"); !strings.Contains(got, "status note  keys rotated\n") {
		t.Errorf("status did not preserve omitted note: %q", got)
	}
	if got := runIssueTest(t, home, "findings", "label", "r1", "9", "will-fix"); got != "labelled will-fix by "+factoryIssueActor+"\n" {
		t.Errorf("label text: %q", got)
	}
	outcome := issueTestJSON[issues.Outcome](t, runIssueTest(t, home, "findings", "label", "r1", "-ref=https://example.com/pr/1", "9", "fixed", "--note=verified", "-json"))
	if outcome.Label != "fixed" || issueValue(outcome.Ref) != "https://example.com/pr/1" || issueValue(outcome.Note) != "verified" || issueValue(outcome.By) != factoryIssueActor {
		t.Errorf("label JSON: %+v", outcome)
	}

	mux := http.NewServeMux()
	ledger.MountAdmin(mux)
	resp := httptest.NewRecorder()
	mux.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/admin/issues?status=all&limit=50", nil))
	var pretty bytes.Buffer
	if resp.Code != http.StatusOK || json.Indent(&pretty, bytes.TrimSpace(resp.Body.Bytes()), "", "  ") != nil {
		t.Fatalf("GET /admin/issues: %d %s", resp.Code, resp.Body)
	}
	if got := runIssueTest(t, home, "issues", "list", "--status=all", "--json"); got != pretty.String()+"\n" {
		t.Errorf("CLI list JSON differs from HTTP: %s\nHTTP: %s", got, pretty.String())
	}
	page := issueTestJSON[issues.IssueList](t, pretty.String())
	for _, item := range page.Issues {
		switch item.ID {
		case "m:1":
			if item.Title != "newer" || item.State != "done" || issueValue(item.Type) != "investigation" || issueValue(item.CreatedBy) != factoryIssueActor {
				t.Errorf("GET manual issue: %+v", item)
			}
		case "f:9":
			if item.Outcome == nil || item.Outcome.Label != "fixed" || item.State != "todo" {
				t.Errorf("GET finding: %+v", item)
			}
		}
	}
}

func TestIssueCLISwitch(t *testing.T) {
	home, ledger := issueCLIFixture(t)
	t.Setenv("FRONTDESK_ISSUES_ENABLED", "0")
	for _, args := range [][]string{{"issues", "list"}, {"issues", "get"}, {"issues", "create"}, {"issues", "update"}, {"issues", "status"}, {"findings", "label"}} {
		if err := runIssueCLI(t.Context(), home, args, io.Discard); err == nil || !strings.Contains(err.Error(), "~/.config/frontdesk-service/issues-enabled") {
			t.Errorf("disabled %v: %v", args, err)
		}
	}
	switchFile := filepath.Join(home, ".config", "frontdesk-service", "issues-enabled")
	if err := os.MkdirAll(filepath.Dir(switchFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(switchFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	runIssueTest(t, home, "issues", "list")
	client := configuredIssues(home, ledger)
	if err := client.setState(t.Context(), "f:9", issueWant{Status: "in_progress", Note: "work"}); err != nil {
		t.Fatal(err)
	}
	if err := client.setState(t.Context(), "f:9", issueWant{Status: "in_progress"}); err != nil {
		t.Fatal(err)
	}
	if err := client.setState(t.Context(), "m:999", issueWant{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	states, err := client.states(t.Context())
	if err != nil || states["f:9"].State != "in_progress" {
		t.Fatalf("local sync states: %v %v", states, err)
	}
	acks, err := client.list(t.Context())
	if err != nil || len(acks) != 1 || acks[0].ID != "f:9" || acks[0].State != "in_progress" {
		t.Fatalf("local acks: %v %v", acks, err)
	}
	open, err := client.open(t.Context())
	if err != nil || len(open) != 1 || open[0].PR != 12 || open[0].StateNote != "" || open[0].OpenedAt.IsZero() {
		t.Fatalf("local starter: %v %v", open, err)
	}
	if page, err := newContextSource(DefaultPlugins(), home).openIssues(t.Context()); err != nil || len(page) != 1 || page[0].ID != "f:9" {
		t.Fatalf("local context: %v %v", page, err)
	}
	if err := os.Remove(switchFile); err != nil || issuesEnabled(home) {
		t.Fatalf("removing switch did not disable issues: %v", err)
	}
	disabled := configuredIssues(home, nil)
	_, statesErr := disabled.states(t.Context())
	_, openErr := disabled.open(t.Context())
	_, listErr := disabled.list(t.Context())
	_, contextErr := newContextSource(DefaultPlugins(), home).openIssues(t.Context())
	for name, err := range map[string]error{
		"states": statesErr, "open": openErr, "ack list": listErr, "context": contextErr,
		"setState": disabled.setState(t.Context(), "f:9", issueWant{Status: "done"}),
	} {
		if !errors.Is(err, errLocalIssuesDisabled) {
			t.Errorf("disabled %s: %v", name, err)
		}
	}
	t.Setenv("FRONTDESK_ISSUES_ENABLED", "1")
	runIssueTest(t, home, "issues", "list")
}

func TestIssueCLIExit(t *testing.T) {
	if len(os.Args) > 2 && os.Args[2] == "--" {
		os.Args = append(os.Args[:1], os.Args[3:]...)
		MainComposition(OpenComposition())
		os.Exit(0)
	}
	t.Setenv("HOME", t.TempDir())
	for _, test := range []struct {
		enabled, flag, want string
		code                int
	}{
		{"", "--help", "local Factory issues are disabled", 1},
		{"1", "--bad", "flag provided but not defined", 1},
		{"1", "--help", "Usage: factory issues list", 0},
	} {
		t.Setenv("FRONTDESK_ISSUES_ENABLED", test.enabled)
		out, err := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestIssueCLIExit$", "--", "issues", "list", test.flag).CombinedOutput()
		code := 0
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatal(err)
			}
			code = exit.ExitCode()
		}
		if code != test.code || !strings.Contains(string(out), test.want) {
			t.Errorf("%q/%s: exit %d, output %s", test.enabled, test.flag, code, out)
		}
	}
}

func TestFactoryShim(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	// the reviews log needs tr and date, found before PATH narrows to bin
	tools := map[string]string{}
	for _, tool := range []string{"tr", "date"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			t.Fatal(err)
		}
		tools[tool] = path
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	local := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(local, 0o700); err != nil {
		t.Fatal(err)
	}
	// frontdesk-service is found at ~/.local/bin, which is not on PATH (as in the sessions' environment)
	for dir, target := range map[string]string{local: "frontdesk-service", bin: "factory.cloud"} {
		script := "#!/bin/sh\nprintf '%s\\n' \"${0##*/}\" \"$@\"\nexit 23\n"
		if err := os.WriteFile(filepath.Join(dir, target), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FRONTDESK_ISSUES_ENABLED", "")
	for _, args := range [][]string{{"issues", "list"}, {"findings", "label", "r1", "9", "fixed"}} {
		out, err := exec.CommandContext(t.Context(), "./factory-shim", args...).CombinedOutput()
		var exit *exec.ExitError
		if want := strings.Join(append([]string{"factory.cloud"}, args...), "\n") + "\n"; !errors.As(err, &exit) || exit.ExitCode() != 23 || string(out) != want {
			t.Errorf("switch off, %v: got %q (%v), want %q", args, out, err, want)
		}
	}
	// reviews never reach the cloud CLI, switch on or off; each call leaves one line naming its process chain
	for tool, path := range tools {
		if err := os.Symlink(path, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FACTORY_SHIM_TEST_SECRET", "value\nSECRET_PART=never-logged")
	callerLog := filepath.Join(home, "factory-notes", "factory-cloud-cutover", "reviews-callers.log")
	if err := os.MkdirAll(filepath.Dir(callerLog), 0o700); err != nil {
		t.Fatal(err)
	}
	reviews := func(want int) {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "./factory-shim", "reviews", "list", "--json", "two\nlines").CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 || string(out) != "factory: reviews moved; the reviews pane is retired\n" {
			t.Errorf("reviews through the shim: got %q (%v), want the retired refusal with exit 2", out, err)
		}
		raw, err := os.ReadFile(callerLog)
		lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
		if err != nil || len(lines) != want || !strings.Contains(lines[want-1], "argv=[reviews list --json two lines] chain=[") ||
			!strings.Contains(lines[want-1], ":factory-shim") || strings.Contains(string(raw), "SECRET") {
			t.Errorf("reviews caller log: %q (%v), want %d lines, the last with the argv on one line and the chain", raw, err, want)
		}
	}
	reviews(1)
	if err := os.MkdirAll(filepath.Join(home, ".config", "frontdesk-service"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".config", "frontdesk-service", "issues-enabled"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	reviews(2)
	if out, err := exec.CommandContext(t.Context(), "./factory-shim", "issues", "import", "--replace").CombinedOutput(); err == nil || !strings.Contains(string(out), "not the CLI's") {
		t.Errorf("issues import through the shim: got %q (%v), want a refusal", out, err)
	}
	for _, test := range []struct {
		args   []string
		target string
	}{
		{[]string{"issues", "list", "--q", "two words", ""}, "frontdesk-service"},
		{[]string{"issues", "type", "m:1", "bug"}, "frontdesk-service"},
		{[]string{"issues", "severity", "m:1", "high"}, "frontdesk-service"},
		{[]string{"issues", "label", "m:1", "will-fix"}, "frontdesk-service"},
		{[]string{"issues", "unlabel", "m:1"}, "frontdesk-service"},
		{[]string{"findings", "label", "r1", "9", "fixed"}, "frontdesk-service"},
		{[]string{"findings", "unlabel", "r1", "9"}, "frontdesk-service"},
		{[]string{"issues", "future-subcommand"}, "frontdesk-service"},
		{[]string{"findings", "future-subcommand"}, "frontdesk-service"},
		{[]string{"findings"}, "frontdesk-service"},
		{[]string{"login", "--no-browser"}, "factory.cloud"},
		{[]string{"auth", "status", "--json"}, "factory.cloud"},
		{[]string{"ingest", "post", "-"}, "factory.cloud"},
		{nil, "factory.cloud"},
	} {
		out, err := exec.CommandContext(t.Context(), "./factory-shim", test.args...).CombinedOutput()
		var exit *exec.ExitError
		want := strings.Join(append([]string{test.target}, test.args...), "\n") + "\n"
		if !errors.As(err, &exit) || exit.ExitCode() != 23 || string(out) != want {
			t.Errorf("%v: got %q (%v), want %q (exit 23)", test.args, out, err, want)
		}
	}
}
