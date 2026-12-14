package frontdesk

import (
	"context"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An investigation's task isn't done while an alert only its verdict closes is open; `alert result --over` closes those
// with its line, and leaves an alert with a check to that check.
func TestInvestigationDoneNeedsItsVerdict(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "tasks.db")
	st, err := openStore(DefaultPlugins(), ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.close() })
	const id = "alert-inv"
	if err := st.update(ctx, id, newTask("Investigate: key in a run"), nil, ""); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"raise", "--key", "review", "--title", "t", "--source", "s", "--cause", "c", "--link", "L=https://example.com", "--review"},
		{"raise", "--key", "checked", "--title", "t", "--source", "s", "--cause", "c", "--link", "L=https://example.com", "--check", "false"},
		{"raise", "--key", "other", "--title", "t", "--source", "s", "--cause", "c", "--link", "L=https://example.com", "--review"},
	} {
		if err := runAlertCommand(ctx, path, args, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if err := updateAlerts(ctx, path, func(a Alert) bool { return a.Key != "other" }, func(a *Alert) { a.Investigation = id }); err != nil {
		t.Fatal(err)
	}
	h := adminHandler(adminTestKey, st, nil, nil, nil, nil)
	done := func() *httptest.ResponseRecorder {
		return do(h, "POST", "/tasks/"+id, "Bearer "+adminTestKey, `{"state":"done"}`)
	}

	if resp := done(); resp.Code != 409 || !strings.Contains(resp.Body.String(), "--over") || !strings.Contains(resp.Body.String(), "ask on a card and wait") {
		t.Fatalf("done with its review alert open: %d %s, want 409 with verdict and card instructions", resp.Code, resp.Body)
	}
	if err := runAlertCommand(ctx, path, []string{"result", "--task", id, "--text", "Likely a false alarm; payload unread"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if code := done().Code; code != 409 {
		t.Fatalf("done after a finding without --over: %d, want 409", code)
	}
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, ist)
	if err := runAlertResult(ctx, path, id, "Not ours: a third-party key", true, false, now); err != nil {
		t.Fatal(err)
	}
	all, err := latestAlerts(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range all {
		closed := a.ClearedAt != nil
		if want := a.Key == "review"; closed != want {
			t.Fatalf("alert %s closed %v, want %v", a.Key, closed, want)
		}
		if a.Key == "review" && (!a.ClearedAt.Equal(now) || !strings.Contains(a.ClosedReason, "investigation alert-inv: Not ours")) {
			t.Fatalf("closed %v %q", a.ClearedAt, a.ClosedReason)
		}
	}
	if code := done().Code; code != 200 {
		t.Fatalf("done after the verdict: %d, want 200 (an alert with a check waits for its check)", code)
	}
	if _, err := st.writer.ExecContext(ctx, `DROP TABLE alerts`); err != nil {
		t.Fatal(err)
	}
	if code := done().Code; code != 500 {
		t.Fatalf("done when the alert query fails: %d, want 500", code)
	}
}

func TestInvestigationVerdictCommand(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "tasks.db")
	for _, args := range [][]string{nil, {"result", "--over"}} {
		if err := runAlertCommand(ctx, path, args, io.Discard); err == nil || !strings.Contains(err.Error(), `--text "<one line>" [--over] [--false]`) {
			t.Fatalf("alert %v usage: %v, want optional --over and --false", args, err)
		}
	}
	raiseAlert(t, path, "review", "Verdict", "fixture", "c", "--review")
	if err := updateAlerts(ctx, path, func(Alert) bool { return true }, func(a *Alert) { a.Investigation = "inv" }); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Truncate(time.Second)
	if err := runAlertCommand(ctx, path, []string{"result", "--task", "inv", "--text", "Not ours", "--over"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	all, err := latestAlerts(ctx, path)
	if err != nil || len(all) != 1 {
		t.Fatalf("read alert: %v, %v", all, err)
	}
	closed := all[0].ClearedAt
	if closed == nil || closed.Before(before) || closed.After(time.Now()) || closed.Nanosecond() != 0 || closed.Format("-07:00") != "+05:30" || all[0].ClosedReason != "investigation inv: Not ours" {
		t.Fatalf("CLI verdict closed at %v with reason %q, want current IST second and the finding", closed, all[0].ClosedReason)
	}
}
