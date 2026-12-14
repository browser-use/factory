package exevms

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// only a finished session's tmp, untouched for a week, unopened and holding no unpushed commit, goes; the rest of its folder stays
func TestSweepJobs(t *testing.T) {
	m := testMaintainer(t, taskFixtures(t))
	m.jobs = t.TempDir()
	old := time.Now().Add(-8 * 24 * time.Hour)
	var agents []Agent
	job := func(id, state, record string, change func(dir string, ag *Agent)) {
		t.Helper()
		dir := filepath.Join(m.jobs, id)
		os.MkdirAll(filepath.Join(dir, "tmp", "ro"), 0o755)
		os.WriteFile(filepath.Join(dir, "tmp", "ro", "f"), []byte(strings.Repeat("x", 9000)), 0o644)
		os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"state":"`+state+`"}`), 0o644)
		os.WriteFile(filepath.Join(dir, "timeline.jsonl"), []byte("{}"), 0o644)
		ag := Agent{ID: id, Name: id, State: record}
		if change != nil {
			change(dir, &ag)
		}
		if ag.ID != "" {
			agents = append(agents, ag)
		}
		filepath.WalkDir(dir, func(p string, _ os.DirEntry, _ error) error { return os.Chtimes(p, old, old) })
	}
	job("finished", "done", "done", func(dir string, _ *Agent) { os.Chmod(filepath.Join(dir, "tmp", "ro"), 0o555) })
	job("stopped", "stopped", "stopped", nil)
	job("failed", "failed", "failed", nil)
	job("blocked", "blocked", "blocked", nil)
	job("working", "working", "working", nil)
	job("only-state-done", "done", "working", nil)
	job("only-record-done", "blocked", "done", nil)
	job("has-process", "done", "done", func(_ string, ag *Agent) { ag.PID = 7 })
	job("frontdesk", "done", "done", func(_ string, ag *Agent) { ag.Name = "Front desk – x" })
	job("odd-record", "done", "paused", nil)
	job("no-name", "done", "done", func(_ string, ag *Agent) { ag.Name = "" })
	job("empty", "odd", "done", func(dir string, _ *Agent) { os.RemoveAll(filepath.Join(dir, "tmp", "ro")) })
	job("recent", "done", "done", nil)
	os.WriteFile(filepath.Join(m.jobs, "recent", "timeline.jsonl"), []byte("{}"), 0o644)
	job("opened", "done", "done", nil)
	f, err := os.Open(filepath.Join(m.jobs, "opened", "tmp", "ro", "f"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	job("commits", "done", "done", func(dir string, _ *Agent) {
		// git 2.47 and later start a detached maintenance run after a commit, which can touch .git after the folder is aged.
		for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@t", "-c", "maintenance.auto=false", "commit", "-q", "--allow-empty", "-m", "x"}} {
			cmd := exec.Command("git", args...)
			cmd.Dir = filepath.Join(dir, "tmp")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
		}
	})
	job("no-record", "done", "done", func(_ string, ag *Agent) { ag.ID = "" })
	job("no-state", "done", "done", func(dir string, _ *Agent) { os.Remove(filepath.Join(dir, "state.json")) })
	job("link", "done", "done", func(dir string, _ *Agent) {
		os.Rename(filepath.Join(dir, "tmp"), filepath.Join(dir, "real"))
		os.Symlink("real", filepath.Join(dir, "tmp"))
	})
	m.agents = func(context.Context) ([]Agent, error) { return agents, nil }

	has := func(id, name string) bool {
		_, err := os.Lstat(filepath.Join(m.jobs, id, name))
		return err == nil
	}
	if r := m.sweepJobs(context.Background(), time.Now(), false); len(r.Freed) != 3 || !has("finished", "tmp") {
		t.Fatalf("dry run: %+v", r)
	}
	m.hold = filepath.Join(t.TempDir(), "incident-hold")
	os.WriteFile(m.hold, nil, 0o644)
	if r := m.sweepJobs(context.Background(), time.Now(), true); len(r.Freed) != 0 || !has("finished", "tmp") {
		t.Fatalf("incident hold: freed %+v", r.Freed)
	}
	os.Remove(m.hold)
	r := m.sweepJobs(context.Background(), time.Now(), true)
	gone := map[string]bool{"finished": true, "stopped": true, "failed": true}
	for _, ag := range agents {
		if has(ag.ID, "tmp") == gone[ag.ID] {
			t.Errorf("%s: tmp kept %v", ag.ID, !gone[ag.ID])
		}
		if ag.ID != "no-state" && (!has(ag.ID, "state.json") || !has(ag.ID, "timeline.jsonl")) {
			t.Errorf("%s: lost a file outside tmp", ag.ID)
		}
	}
	if len(r.Freed) != 3 || r.bytes() < 3*9000 {
		t.Errorf("freed %+v", r.Freed)
	}
	if kept := strings.Join(r.Kept, "\n"); len(r.Kept) != 2 || !strings.Contains(kept, "opened: in use") || !strings.Contains(kept, "commits on no remote") {
		t.Errorf("kept: %s", kept)
	}
	if unsure := strings.Join(r.Unsure, "\n"); len(r.Unsure) != 5 || !has("no-record", "tmp") || !strings.Contains(unsure, "no-record") || !strings.Contains(unsure, "no-state") || !strings.Contains(unsure, "link") ||
		!strings.Contains(unsure, "odd-record") || !strings.Contains(unsure, "no-name") {
		t.Errorf("unsure: %s", unsure)
	}
	if raw, _ := os.ReadFile(m.real); !strings.Contains(string(raw), "job tmp: freed 3 folders") {
		t.Errorf("log: %s", raw)
	}
}
