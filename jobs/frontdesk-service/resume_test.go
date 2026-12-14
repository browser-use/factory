package frontdesk

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newResumeFake is a resumer whose claude records each start, with an open task Bob asked for and a brief for each id.
func newResumeFake(t *testing.T, ids ...string) (r *resumer, agents, calls string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	os.MkdirAll(bin, 0o755)
	agents, calls = filepath.Join(dir, "agents.json"), filepath.Join(dir, "calls")
	os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nif [ \"$1\" = agents ]; then cat "+agents+"; else echo \"$@\" >> "+calls+"; fi\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	st := testStore(t)
	os.MkdirAll(filepath.Dir(pointsRegistry(dir)), 0o755)
	os.WriteFile(pointsRegistry(dir), []byte(`[{"id":"bob"}]`), 0o644)
	notes := filepath.Join(dir, "notes")
	os.MkdirAll(notes, 0o755)
	for _, id := range ids {
		st.update(context.Background(), id, func(x *Task) { x.Title, x.Session, x.Owner = "T", id, id }, nil, "")
		st.setAsker(context.Background(), id, "bob")
		os.WriteFile(filepath.Join(notes, "brief-"+id+".md"), []byte("# brief\n"), 0o644)
	}
	r = &resumer{notes: notes, jobs: dir, projects: dir, workdir: dir, home: dir, st: st}
	return r, agents, calls
}

// startsIn counts the workers the fake claude started.
func startsIn(calls string) int {
	raw, _ := os.ReadFile(calls)
	return strings.Count(string(raw), "--bg")
}

// An answer to a task whose worker was retired starts one fresh worker from the brief, once, and repoints the task; an
// answer whose worker is alive starts none, then or later.
func TestResumeStartsOneWorkerPerAnswer(t *testing.T) {
	r, agents, calls := newResumeFake(t, "t1")
	started := func() int { return startsIn(calls) }
	st, brief := r.st, filepath.Join(r.notes, "brief-t1.md")

	os.WriteFile(agents, []byte(`[{"name":"t1","state":"working","pid":0}]`), 0o644) // retired: listed without a process
	for range 2 {
		r.resume("t1", "1.1", "approved", "a1")
		r.retryPending(context.Background())
	}
	if n := started(); n != 1 {
		t.Fatalf("%d workers started for one answer", n)
	}
	if raw, _ := os.ReadFile(calls); !strings.Contains(string(raw), workerSettings(r.home)+" ") {
		t.Fatalf("the resumed worker lacks the default settings: %s", raw)
	}
	if b, _ := os.ReadFile(brief); strings.Count(string(b), "## CONTINUED") != 1 {
		t.Fatalf("brief: %s", b)
	}
	if task, _ := st.task(context.Background(), "t1"); task.Session != "t1-2" {
		t.Fatalf("task points at %q", task.Session)
	}

	os.WriteFile(agents, []byte(`[{"name":"t1-2","state":"working","pid":`+itoa(os.Getpid())+`}]`), 0o644) // alive
	r.resume("t1", "2.2", "shorter please", "")
	r.retryPending(context.Background())
	os.WriteFile(agents, []byte(`[{"name":"t1-2","state":"working","pid":0}]`), 0o644) // retired later
	r.retryPending(context.Background())
	if n := started(); n != 1 {
		t.Fatalf("an answer its live worker had read started a worker later: %d starts", n)
	}
}

// Each resume checks the memory floor, so a pass stops at the start that would cross it, and the held answer starts later.
func TestResumeChecksTheFloorBeforeEachStart(t *testing.T) {
	r, agents, calls := newResumeFake(t, "t1", "t2")
	started := func() int { return startsIn(calls) }
	os.WriteFile(agents, []byte(`[{"name":"t1","state":"working","pid":0},{"name":"t2","state":"working","pid":0}]`), 0o644)
	checks := 0
	sessionHold = func() error {
		if checks++; checks > 1 {
			return errMemoryHeld
		}
		return nil
	}
	t.Cleanup(func() { sessionHold = func() error { return nil } })
	r.resume("t1", "1.1", "approved", "")
	r.resume("t2", "2.2", "approved", "")
	r.retryPending(context.Background())
	if n := started(); n != 1 {
		t.Fatalf("%d workers started past the floor, want 1", n)
	}
	sessionHold = func() error { return nil }
	r.retryPending(context.Background())
	if n := started(); n != 2 {
		t.Fatalf("%d workers started once the hold ended, want 2", n)
	}
}
