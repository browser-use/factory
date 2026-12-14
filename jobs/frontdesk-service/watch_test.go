package frontdesk

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/alerts"
)

func raiseChecked(t *testing.T, path string, extra ...string) Alert {
	t.Helper()
	args := append([]string{"raise", "--key", "k", "--title", "t", "--source", "s", "--cause", "c", "--link", "L=https://example.com"}, extra...)
	if err := runAlertCommand(context.Background(), path, args, io.Discard); err != nil {
		t.Fatal(err)
	}
	all, err := latestAlerts(context.Background(), path)
	if err != nil || len(all) != 1 {
		t.Fatalf("%+v %v", all, err)
	}
	return all[0]
}

func onlyAlert(t *testing.T, path string) Alert {
	t.Helper()
	all, err := latestAlerts(context.Background(), path)
	if err != nil || len(all) != 1 {
		t.Fatalf("%+v %v", all, err)
	}
	return all[0]
}

type errString string

func (e errString) Error() string { return string(e) }

func TestAlertClosesOnlyAfterItsCheckPassesInARow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	raiseChecked(t, path, "--check", "the check")
	code, output := 0, ""
	c := &alerts.Checker{CheckerConfig: alerts.CheckerConfig{Policy: alertPolicy, Command: alertCommandPath, FindingExample: "Not a regression: sample renderer unavailable", Brief: genericAlertBrief, Hold: sessionHold, Path: path, Now: func() time.Time { return time.Date(2026, 11, 6, 19, 12, 0, 0, ist) },
		RunCheck: func(context.Context, string) (int, string) { return code, output }}}
	pass := func(want string) Alert {
		t.Helper()
		if err := c.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
		a := onlyAlert(t, path)
		if got := a.Verify; got != want {
			t.Fatalf("verify = %q, want %q", got, want)
		}
		return a
	}
	code = 0
	pass("")
	pass("")
	code = 1 // failing resets the run
	if a := pass(""); a.Passes != 0 || a.ClearedAt != nil {
		t.Fatalf("%+v", a)
	}
	code, output = 2, "no data"
	if a := pass("can't verify: no data"); a.Passes != 0 || a.ClearedAt != nil {
		t.Fatalf("an unrunnable check must leave it open: %+v", a)
	}
	code = 0
	pass("")
	pass("")
	a := pass("")
	if a.ClearedAt == nil || a.ClosedReason != "check passed 3 times in a row, 19:12" {
		t.Fatalf("%+v", a)
	}
}

func TestAlertCheckResultForAnOldRaiseCountsForNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	a := raiseChecked(t, path, "--check", "old check")
	c := &alerts.Checker{CheckerConfig: alerts.CheckerConfig{Policy: alertPolicy, Command: alertCommandPath, FindingExample: "Not a regression: sample renderer unavailable", Brief: genericAlertBrief, Hold: sessionHold, Path: path, Now: time.Now}}
	args := []string{"raise", "--key", "k", "--title", "t", "--source", "s", "--cause", "worse now", "--link", "L=https://example.com", "--check", "new check"}
	if err := runAlertCommand(context.Background(), path, args, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := c.Record(context.Background(), a, 0, ""); err != nil {
		t.Fatal(err)
	}
	if got := onlyAlert(t, path); got.Passes != 0 {
		t.Fatalf("stale pass counted: %+v", got)
	}
}

func TestShellCheckCodesAndHungChild(t *testing.T) {
	if code, _ := runShellCheck(context.Background(), "exit 0"); code != 0 {
		t.Fatal(code)
	}
	if code, _ := runShellCheck(context.Background(), "exit 1"); code != 1 {
		t.Fatal(code)
	}
	if code, out := runShellCheck(context.Background(), "echo nope; exit 7"); code != 7 || out != "nope" {
		t.Fatal(code, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if code, _ := runShellCheck(ctx, "sleep 30 & wait"); code == 0 || code == 1 {
		t.Fatalf("a hung check read as an answer: %d", code)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("a hung child held the checker for %s", time.Since(start))
	}
}

func TestReviewThatCannotStartSaysSo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	raiseChecked(t, path, "--review")
	c := &alerts.Checker{CheckerConfig: alerts.CheckerConfig{Policy: alertPolicy, Command: alertCommandPath, FindingExample: "Not a regression: sample renderer unavailable", Brief: genericAlertBrief, Hold: sessionHold, Path: path, Now: time.Now, StartCheck: func([]Alert, func(error)) error { return errString("claude missing") }}}
	if err := c.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := onlyAlert(t, path); !strings.Contains(got.Verify, "can't verify") || !strings.Contains(got.Verify, "claude missing") {
		t.Fatalf("%+v", got)
	}
}

func TestAlertHasNoBlindCloseAndDismissDoesNotVerify(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	if err := runAlertCommand(context.Background(), path, []string{"raise", "--key", "k", "--title", "t", "--source", "s", "--cause", "c", "--link", "L=https://example.com"}, io.Discard); err == nil {
		t.Fatal("an alert with no way to close was accepted")
	}
	a := raiseChecked(t, path, "--check", "false")
	if err := runAlertCommand(context.Background(), path, []string{"clear", "--key", "k"}, io.Discard); err == nil {
		t.Fatal("blind clear still works")
	}
	if err := runAlertCommand(context.Background(), path, []string{"close", "--id", a.ID, "--reason", "looks fine"}, io.Discard); err == nil {
		t.Fatal("a written reason closed a machine-checked alert")
	}
	now := time.Now()
	a.DismissedAt = &now
	putAlert(t, path, a)
	all, _ := latestAlerts(context.Background(), path)
	if open := openAlerts(all); len(open) != 1 {
		t.Fatalf("dismissing closed it: %+v", open)
	}
}

func TestReviewAlertStartsASessionAndClosesWithAReason(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	a := raiseChecked(t, path, "--review")
	now := time.Date(2026, 11, 6, 19, 0, 0, 0, ist)
	started := 0
	c := &alerts.Checker{CheckerConfig: alerts.CheckerConfig{Policy: alertPolicy, Command: alertCommandPath, FindingExample: "Not a regression: sample renderer unavailable", Brief: genericAlertBrief, Hold: sessionHold, Path: path, Now: func() time.Time { return now }, StartCheck: func(_ []Alert, done func(error)) error {
		defer done(nil)
		started++
		return nil
	}}}
	c.Pass(context.Background())
	now = now.Add(30 * time.Minute)
	c.Pass(context.Background())
	if started != 1 {
		t.Fatalf("started %d sessions in 30 minutes", started)
	}
	now = now.Add(31 * time.Minute)
	c.Pass(context.Background())
	if started != 2 {
		t.Fatalf("started %d sessions after an hour", started)
	}
	if err := runAlertCommand(context.Background(), path, []string{"note", "--id", a.ID, "--reason", "still failing"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := onlyAlert(t, path); got.ClearedAt != nil || !strings.Contains(got.Verify, "still failing") {
		t.Fatalf("%+v", got)
	}
	if err := runAlertCommand(context.Background(), path, []string{"close", "--id", a.ID, "--reason", "fixed at 19:40"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := onlyAlert(t, path); got.ClearedAt == nil || !strings.Contains(got.ClosedReason, "fixed at 19:40") {
		t.Fatalf("%+v", got)
	}
}

func TestAlertCheckFreshAndScheduled(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	file := filepath.Join(home, "ok")
	if over, err := runAlertCheck(home, []string{"fresh", file, "60"}, now); err != nil || over {
		t.Fatalf("missing file: %v %v", over, err)
	}
	os.WriteFile(file, nil, 0o644)
	if over, err := runAlertCheck(home, []string{"fresh", file, "60"}, now); err != nil || !over {
		t.Fatalf("fresh file: %v %v", over, err)
	}
	if over, err := runAlertCheck(home, []string{"fresh", file, "60"}, now.Add(2*time.Minute)); err != nil || over {
		t.Fatalf("old file: %v %v", over, err)
	}
	dir := filepath.Join(home, ".local", "state", "alerts")
	os.MkdirAll(dir, 0o755)
	inbox := filepath.Join(dir, "inbox.jsonl")
	os.WriteFile(inbox, []byte(`{"job":"api","event":"failing"}`+"\n"+`{"job":"e2e","event":"recovered"}`+"\n"), 0o644)
	if over, err := runAlertCheck(home, []string{"scheduled", "api"}, now); err != nil || over {
		t.Fatalf("failing job: %v %v", over, err)
	}
	if over, err := runAlertCheck(home, []string{"scheduled", "e2e"}, now); err != nil || !over {
		t.Fatalf("recovered job: %v %v", over, err)
	}
	if _, err := runAlertCheck(home, []string{"scheduled", "never"}, now); err == nil {
		t.Fatal("no event must mean can't tell")
	}
}
