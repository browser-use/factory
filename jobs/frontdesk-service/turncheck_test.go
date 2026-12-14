package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A worker whose open task has no card and no running wait is stopped once; a card, a wait, a finished task, a desk, a
// permanent session and the turn after a block all pass.
func TestTurnCheckBlocksOnceWithoutAnOutcome(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	s.watchdog = filepath.Join(t.TempDir(), "watchdog")
	os.WriteFile(s.watchdog, []byte("SESSIONS=\"Monitor|monitor\""), 0o644)
	cards := map[string]bool{}
	s.cards = func() (map[string]bool, error) { return cards, nil }
	s.update(context.Background(), "fix", func(x *Task) { newTask("Fix login")(x); x.Session = "fix-login" }, nil, "")
	s.update(context.Background(), "mon", func(x *Task) { newTask("Watch")(x); x.Session = "Monitor" }, nil, "")
	s.syncThreads(context.Background(), []agent{{Name: "fix-login", Kind: "background", State: "working", Status: "idle", PID: 2}})
	check := func(session string) turnVerdict {
		t.Helper()
		v, err := s.turnCheck(context.Background(), session, now)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := check("fix-login"); !v.Block || v.Task != "fix" || !strings.Contains(v.Reason, "frontdesk-service wait fix") {
		t.Fatalf("no outcome: %+v", v)
	}
	for _, name := range []string{"Monitor", "Front desk", "no-task"} {
		if v := check(name); v.Block {
			t.Fatalf("%s was blocked", name)
		}
	}
	cards["fix"] = true
	if check("fix-login").Block {
		t.Fatal("blocked with an open card")
	}
	cards["fix"] = false
	if _, err := s.writer.Exec("INSERT INTO cards (ts, task, kind, posted_at) VALUES ('1.1', 'fix', 'ask', '2026-11-06T08:00:00Z')"); err != nil {
		t.Fatal(err)
	}
	if check("fix-login").Block {
		t.Fatal("blocked with an open card record")
	}
	s.writer.Exec("UPDATE cards SET answered_at = '2026-11-06T08:05:00Z' WHERE ts = '1.1'")
	if err := s.setWait(context.Background(), "fix", now.Add(time.Hour), "the review"); err != nil {
		t.Fatal(err)
	}
	if check("fix-login").Block {
		t.Fatal("blocked during a wait")
	}
	if v, _ := s.turnCheck(context.Background(), "fix-login", now.Add(2*time.Hour)); !v.Block {
		t.Fatal("not blocked after the wait ended")
	}
	s.setWait(context.Background(), "fix", now.Add(time.Hour), "the review")
	closeIf(s, "fix", "done")
	if check("fix-login").Block {
		t.Fatal("blocked on a finished task")
	}
	if !s.waitUntil(context.Background(), "fix").IsZero() {
		t.Fatal("a finished task kept its wait, which a reopened run would inherit")
	}

	// the hook command: the session's name comes from its record; the turn after a block and any failure pass
	s.update(context.Background(), "again", func(x *Task) { newTask("Again")(x); x.Session = "fix-login" }, nil, "")
	dir := t.TempDir()
	socket := filepath.Join(dir, "admin.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: adminHandler(adminTestKey, s, nil, nil, nil, nil)}
	go srv.Serve(ln)
	defer srv.Close()
	sessions := t.TempDir()
	os.WriteFile(filepath.Join(sessions, "2.json"), []byte(`{"pid":2,"sessionId":"abc","name":"fix-login"}`), 0o644)
	hook := func(sock, in string) string {
		var out bytes.Buffer
		runTurnCheckCommand(sock, sessions, strings.NewReader(in), &out)
		return out.String()
	}
	if got := hook(socket, `{"session_id":"abc","stop_hook_active":false}`); !strings.Contains(got, `"decision":"block"`) || !strings.Contains(got, "again") {
		t.Fatalf("hook: %q", got)
	}
	for _, in := range []string{`{"session_id":"abc","stop_hook_active":true}`, `{"session_id":"other"}`, `not json`} {
		if got := hook(socket, in); got != "" {
			t.Fatalf("%s: %q", in, got)
		}
	}
	if got := hook(filepath.Join(dir, "none.sock"), `{"session_id":"abc"}`); got != "" {
		t.Fatalf("no service: %q", got)
	}
}

// A failed open-cards read keeps a card-waiting task blocked and makes the turn check fail, never block the worker.
func TestFailedCardReadKeepsTheLastKnownCards(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	st.watchdog = filepath.Join(t.TempDir(), "watchdog")
	os.WriteFile(st.watchdog, []byte("SESSIONS=\"Monitor|monitor\""), 0o644)
	st.update(ctx, "fix", func(x *Task) { newTask("Fix login")(x); x.Session = "fix-login" }, nil, "")
	raw, _ := json.Marshal(postLine{TS: "1.1", Task: "fix", Note: "Go?", Title: "Go?", At: 1793840000, Images: []string{}})
	if err := st.recordCard(ctx, "1.1", cardWrite{Action: "posted", Task: "fix", Title: "Go?", Kind: "approval", Post: string(raw)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	st.cards = func() (map[string]bool, error) { return openCards(ctx, st) }
	agents := []agent{{Name: "fix-login", Kind: "background", State: "working", Status: "idle", PID: 2}}
	if err := st.syncThreads(ctx, agents); err != nil {
		t.Fatal(err)
	}
	if _, err := st.writer.Exec("DROP TABLE card_shares"); err != nil {
		t.Fatal(err)
	}
	if err := st.syncThreads(ctx, agents); err == nil {
		t.Fatal("sync passed with a failed card read")
	}
	if got, _ := st.task(ctx, "fix"); got.State != "blocked" {
		t.Fatalf("state %q after a failed card read, want blocked", got.State)
	}
	if _, err := st.turnCheck(ctx, "fix-login", time.Now()); err == nil {
		t.Fatal("turn check passed with a failed card read")
	}
}
