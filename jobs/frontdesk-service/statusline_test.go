package frontdesk

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// After a restart nothing is remembered, and hundreds of closed tasks must not each start a Haiku call: only a live session
// that did something after its task closed gets one, and its prompt names the owner of the desk that asked for it.
func TestRestartWithManyClosedTasksStartsNoBurst(t *testing.T) {
	st := testStore(t)
	projects := t.TempDir()
	dir := filepath.Join(projects, "p")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	transcript := []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"working"}]}}`)
	var agents []agent
	add := func(name string, a agent, mtime time.Time) {
		if err := st.update(context.Background(), name, func(t *Task) { newTask(name)(t); t.Session = name }, nil, ""); err != nil {
			t.Fatal(err)
		}
		closeIf(st, name, "done")
		a.Name, a.SessionID = name, "sid-"+name
		agents = append(agents, a)
		path := filepath.Join(dir, a.SessionID+".jsonl")
		if err := os.WriteFile(path, transcript, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	for i := range 200 { // finished, its last words written after the close
		add(fmt.Sprintf("finished-%d", i), agent{State: "done"}, now.Add(time.Hour))
	}
	for i := range 20 { // alive, and quiet since before the close
		add(fmt.Sprintf("quiet-%d", i), agent{State: "working", Status: "idle", PID: 1}, now.Add(-time.Hour))
	}
	add("active", agent{State: "working", Status: "busy", PID: 1}, now.Add(time.Hour))
	st.deskOwner = func(id string) string { return map[string]string{"sales": "mia"}[id] }
	if err := st.setAsker(context.Background(), "active", "sales"); err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	prompt := filepath.Join(bin, "prompt")
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\ncat > "+prompt+"\necho '{\"result\":\"A line.\"}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	var calls atomic.Int32
	s := newStatusLines(st, projects, func(ctx context.Context, title, about, waitsOn, recent string) (string, error) {
		calls.Add(1)
		return nowWithHaiku(ctx, title, about, waitsOn, recent)
	})
	if err := s.sync(context.Background(), agents, now); err != nil {
		t.Fatal(err)
	}
	for {
		s.mu.Lock()
		running := len(s.running)
		s.mu.Unlock()
		if running == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("%d Haiku calls after the restart, want 1 for the one active session", n)
	}
	if got, err := os.ReadFile(prompt); err != nil || !strings.Contains(string(got), "The person the task waits on: the person who asked for it, desk mia\n") {
		t.Errorf("the prompt does not name desk mia as the person the task waits on (%v):\n%s", err, got)
	}
}
