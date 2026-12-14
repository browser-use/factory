package frontdesk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Every login that turns soon or expired tells Front desk once per change, not only AWS; ok clears it, so the next time tells
// again. A connector nobody used lately and a check with its own alert show in Settings but are never told.
func TestDoctorTellsFrontDesk(t *testing.T) {
	status := map[string]string{"aws": loginSoon, "claude": loginSoon, "codex": loginExpired, "slack": loginUnknown, "r2": loginExpired, "vercel": loginOK}
	var told []string
	var tellErr error
	d := &loginDoctor{
		statePath: filepath.Join(t.TempDir(), "state.json"),
		tell: func(name, status, detail, breaks, how string, _ float64) error {
			if detail != "detail" || breaks != "b" || how != "h" {
				t.Errorf("%s told %q, %q, %q", name, detail, breaks, how)
			}
			if tellErr == nil {
				told = append(told, name+" "+status)
			}
			return tellErr
		},
	}
	for _, name := range []string{"aws", "claude", "codex", "slack", "r2", "vercel"} {
		d.checks = append(d.checks, loginCheck{
			name: name, breaks: "b", how: "h", quiet: name == "r2",
			check: func(float64, loginState) loginResult { return loginResult{status: status[name], detail: "detail"} },
		})
	}
	expect := func(want ...string) {
		t.Helper()
		told = nil
		if _, err := d.run(false, 1000); err != nil {
			t.Fatal(err)
		}
		if strings.Join(told, ", ") != strings.Join(want, ", ") {
			t.Fatalf("told %q, want %q", told, want)
		}
	}

	if _, err := d.run(true, 1000); err != nil || len(told) != 0 {
		t.Fatalf("dry run: told %v, %v", told, err)
	}
	tellErr = errors.New("disk full")
	expect()
	tellErr = nil
	expect("aws soon", "claude soon", "codex expired") // the failed messages are retried
	expect()                                           // and not repeated
	status["claude"], status["codex"] = loginExpired, loginSoon
	expect("claude expired") // expired to soon tells nothing
	status["claude"] = loginUnknown
	expect()
	status["claude"] = loginExpired // the same expiry seen again after an unknown run
	expect()
	status["claude"], status["codex"] = loginOK, loginOK
	expect()
	status["claude"], status["codex"] = loginSoon, loginExpired
	expect("claude soon", "codex expired")

	s := &server{cfg: config{loginsPath: d.statePath}}
	rec := httptest.NewRecorder()
	s.logins(rec, httptest.NewRequest(http.MethodGet, "/logins", nil))
	var got Logins
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got.Logins) != len(status) {
		t.Fatalf("logins %s", rec.Body)
	}
	for _, l := range got.Logins {
		if l.Status != status[l.Name] {
			t.Fatalf("%+v, want %s", l, status[l.Name])
		}
	}
}

// The real messages reach the inbox in the form the channel accepts, one per login, and point at the section
// of skill front-desk that renews them.
func TestDoctorMessageIsDeliverable(t *testing.T) {
	home := t.TempDir()
	d := newLoginDoctor(DefaultPlugins(), home)
	for _, c := range d.checks {
		if c.name != "claude" {
			continue
		}
		if err := d.tell(c.name, loginSoon, "session ends soon", c.breaks, c.how, 1000); err != nil {
			t.Fatal(err)
		}
	}
	lines := homeStore(t, home).inbox(context.Background(), primaryAdminLogin)
	want := []string{
		"The claude sign-in is soon: session ends soon. If it is not renewed: every Claude session here stops, the factory with it. To renew: sign Claude Code in again on factory-host (skill front-desk, Sign-ins).",
	}
	if len(lines) != len(want) {
		t.Fatalf("lines %+v", lines)
	}
	for i, l := range lines {
		if !regexp.MustCompile(`^msg_[0-9a-f]{32}$`).MatchString(l.ID) || l.Sender != "login-doctor" || l.Text != want[i] {
			t.Errorf("line %+v, want %q", l, want[i])
		}
	}
}

// No login's message, which Front desk may pass on to Admin, names a command.
func TestDoctorNamesNoCommand(t *testing.T) {
	for _, c := range loginChecks(DefaultPlugins(), t.TempDir()) {
		if strings.Contains(c.how, "`") || strings.Contains(c.how, " login") {
			t.Errorf("%s: %q", c.name, c.how)
		}
		if !c.quiet && (c.breaks == "" || c.how == "") {
			t.Errorf("%s says neither what breaks nor how to renew it", c.name)
		}
	}
}

// The newest result of a connector's tools decides it: a working call is ok, a later call refused for its sign-in expired.
func TestConnectorUsesReadTranscripts(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".claude", "projects", "p")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	use := func(id, name string) string { // members in another order than Claude writes them, which JSON allows
		return `{"type":"assistant","message":{"content":[{"name":"` + name + `", "input":{},"id":"` + id + `","type":"tool_use"}]}}` + "\n"
	}
	result := func(id, at string, isErr bool, text string) string {
		return fmt.Sprintf(`{"type":"user","timestamp":"%s","message":{"content":[{"type":"tool_result","tool_use_id":"%s","is_error":%t,"content":[{"type":"text","text":%q}]}]}}`+"\n", at, id, isErr, text)
	}
	transcript := use("old", "mcp__grafana__search_dashboards") + result("old", "2026-11-01T07:00:00Z", false, "ok") +
		use("a", "mcp__grafana__search_dashboards") + result("a", "2026-11-08T07:00:00Z", false, "ok") +
		use("b", "mcp__datadog__search_datadog_logs") + result("b", "2026-11-08T07:00:00Z", false, "ok") +
		use("c", "mcp__datadog__search_datadog_logs") + result("c", "2026-11-08T07:30:00Z", true, "401 Unauthorized") +
		use("d", "mcp__grafana__search_dashboards") + result("d", "2026-11-08T07:40:00Z", true, "channel_not_found")
	if err := os.WriteFile(filepath.Join(dir, "s.jsonl"), []byte(transcript), 0o600); err != nil {
		t.Fatal(err)
	}
	now := float64(time.Date(2026, 11, 8, 8, 0, 0, 0, time.UTC).Unix())
	c := connectorUses(home)
	if r := c.result("grafana", now); r.status != loginOK || r.detail != "connector last worked 1h ago" { // a failure that is no sign-in refusal keeps it ok
		t.Fatalf("grafana %+v", r)
	}
	if r := c.result("Datadog", now); r.status != loginExpired {
		t.Fatalf("datadog %+v", r)
	}
	if r := connectorUses(t.TempDir()).result("grafana", now); r.status != "" {
		t.Fatalf("no transcripts %+v", r)
	}
}

// A login is told when it turns bad and was not told since it was last ok, also across unknown runs.
func TestTellLogin(t *testing.T) {
	for _, c := range []struct {
		old, new string
		told     bool
		want     bool
	}{
		{"", loginExpired, false, true},
		{loginOK, loginSoon, false, true},
		{loginOK, loginExpired, false, true},
		{loginUnknown, loginExpired, false, true},
		{loginSoon, loginExpired, true, true},
		{loginSoon, loginSoon, true, false},
		{loginExpired, loginExpired, true, false},
		{loginExpired, loginSoon, true, false},
		{loginExpired, loginSoon, false, false},
		{loginUnknown, loginExpired, true, false},
		{loginExpired, loginUnknown, true, false},
		{loginExpired, loginOK, true, false},
		{loginOK, loginUnknown, false, false},
	} {
		if got := tellLogin(c.old, c.new, c.told); got != c.want {
			t.Errorf("%s -> %s (told %t): %t, want %t", c.old, c.new, c.told, got, c.want)
		}
	}
}

func TestCrosstalkHealth(t *testing.T) {
	for _, test := range []struct {
		code int
		body string
		want loginResult
	}{
		{http.StatusOK, "ok\n", loginResult{loginOK, "crosstalk broker answers"}},
		{http.StatusOK, "not ok", loginResult{loginExpired, "crosstalk broker does not answer"}},
		{http.StatusServiceUnavailable, "ok", loginResult{loginExpired, "crosstalk /healthz answers 503"}},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/healthz" {
				t.Errorf("%s %s", r.Method, r.URL.Path)
			}
			w.WriteHeader(test.code)
			_, _ = w.Write([]byte(test.body))
		}))
		url := srv.URL + "/healthz"
		if got := crosstalkHealth(url); got != test.want {
			t.Errorf("%d %q: got %+v, want %+v", test.code, test.body, got, test.want)
		}
		srv.Close()
		if got := crosstalkHealth(url); got != (loginResult{loginExpired, "crosstalk broker does not answer"}) {
			t.Errorf("no answer: %+v", got)
		}
	}
}
