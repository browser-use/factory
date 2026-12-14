package exevms

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sweepMaintainer(t *testing.T, s *testTasks) *Maintainer {
	m := testMaintainer(t, s)
	m.openPR = func(context.Context, string, string) (bool, error) { return false, nil }
	m.mergedPRs = func(_ context.Context, _, sha string) ([]int, error) {
		switch sha {
		case "abc":
			return []int{7}, nil
		case "ghi":
			return []int{8}, nil
		}
		return nil, nil
	}
	return m
}

func removes(p sweepPlan, part string) bool {
	for _, l := range p.Remove {
		if strings.Contains(l.What, part) {
			return true
		}
	}
	return false
}

func TestSweepRemovesOnlyWhatTheRulesName(t *testing.T) {
	tasks := taskFixtures(t)
	m := sweepMaintainer(t, tasks)
	ctx := context.Background()
	tree := func(name string, change func(*sweepTree)) sweepTree {
		tr := sweepTree{Root: "/h/r", Repo: "o/r", Path: "/h/r/wt/" + name, Sha: "abc", Branch: name, InMain: true}
		if change != nil {
			change(&tr)
		}
		return tr
	}
	m.openPR = func(_ context.Context, _, branch string) (bool, error) {
		if branch == "broken" {
			return false, errors.New("down")
		}
		return strings.HasPrefix(branch, "open"), nil
	}
	s := hostScan{
		Trees: []sweepTree{
			{Root: "/h/r", Repo: "o/r", Path: "/h/r", Sha: "abc", Branch: "main", InMain: true},
			tree("gone-merged", nil),
			tree("open-tree", nil),
			tree("unmerged", func(t *sweepTree) { t.InMain = false; t.Sha = "def" }),
			tree("fresh-on-main", func(t *sweepTree) { t.Sha = "main1" }),
			tree("moved-today", func(t *sweepTree) { t.HeadAt = time.Now().Add(-time.Hour).Unix() }),
			tree("live-worker", nil),
			tree("pr-of-live-task", func(t *sweepTree) { t.Sha = "ghi" }),
			tree("pr-of-done-task", func(t *sweepTree) { t.Sha = "ghi"; t.Branch = "x-done" }),
			tree("locked", func(t *sweepTree) { t.Locked = true }),
			tree("dirty", func(t *sweepTree) { t.Dirty = 2 }),
			tree("in-use", nil),
			tree("done-record", nil),
			tree("blocked-record", nil),
			tree("dead-record", nil),
			tree("broken", nil),
			tree("stale-preview", nil),
			tree("worker-preview", nil),
			tree("other-script", nil),
		},
		Branches: []sweepBranch{
			{"/h/r", "o/r", "main", "abc", true},
			{"/h/r", "o/r", "gone-merged", "abc", true},
			{"/h/r", "o/r", "stale-branch", "abc", true},
			{"/h/r", "o/r", "open-branch", "abc", true},
			{"/h/r", "o/r", "local-only", "def", false},
		},
		Procs: []sweepProc{
			{PID: 10, PPID: 1, Cwd: "/h/r/wt/in-use", Args: "bash"},
			{PID: 20, PPID: 1, Args: "/opt/chrome/chrome --headless"},
			{PID: 30, PPID: 99, Args: "/opt/chrome/chrome --headless"},
			{PID: 40, PPID: 1, Cwd: "/h/x (deleted)", Args: "node server/index.mjs"},
			{PID: 50, PPID: 1, Cwd: "/h/live", Args: "node server/index.mjs"},
			{PID: 51, PPID: 1, Args: "node --enable-source-maps /x/server/index.mjs"}, // cwd unreadable
			{PID: 52, PPID: 1, Cwd: "/h/r/wt/stale-preview", Args: "node server/index.mjs"},
			{PID: 53, PPID: 99, Cwd: "/h/r/wt/worker-preview", Args: "node server/index.mjs"},
			{PID: 54, PPID: 1, Args: "node /tmp/notserver/index.mjs"},
			{PID: 55, PPID: 1, Cwd: "/h/r/wt/other-script", Args: "node worker.js /app/server/index.mjs"},
			{PID: 60, PPID: 1, Cwd: "/h/r/wt/gone-merged", Args: "vim chrome"},
		},
	}
	agents := []Agent{
		{ID: "w", Name: "worker", PID: 99},
		{ID: "d", Name: "d", State: "done", Cwd: "/h/r/wt/done-record"},
		{ID: "b", Name: "b", State: "blocked", Cwd: "/h/r/wt/blocked-record"},
		{ID: "x", Name: "x", State: "failed", Cwd: "/h/r/wt/dead-record"},
		{ID: "l", Name: "live-worker", State: "working", Cwd: "/elsewhere"},
	}
	p := m.planHost(ctx, localHost, s, agents)
	for _, want := range []string{"wt/fresh-on-main", "wt/moved-today", "wt/live-worker"} {
		if removes(p, want) {
			t.Errorf("removes %q: %+v", want, p.Remove)
		}
	}
	// a merged pull request linked to a task keeps its worktree while that task's session (or a follow-up) is not finished
	if !removes(p, "wt/pr-of-done-task") {
		t.Errorf("unlinked pull request kept its worktree: %+v", p.Remove)
	}
	deployedTask(t, tasks, "t9")
	tasks.pr[8] = "t9"
	if p := m.planHost(ctx, localHost, s, append(agents, Agent{ID: "t", Name: "t9-2", State: "working"})); removes(p, "wt/pr-of-") {
		t.Errorf("removes a live task's worktree: %+v", p.Remove)
	}
	// a done record still at work is not finished, since only idle and done is
	if p := m.planHost(ctx, localHost, s, append(agents, Agent{ID: "t", Name: "t9-2", State: "done", Status: "busy", PID: 7})); removes(p, "wt/pr-of-") {
		t.Errorf("removes the worktree of a done session still at work: %+v", p.Remove)
	}
	for _, want := range []string{"worktree /h/r/wt/open-tree", "branch gone-merged", "branch main", "branch open-branch", "branch local-only", "wt/unmerged", "wt/locked", "wt/dirty", "wt/in-use", "wt/done-record", "wt/blocked-record", "pid 30", "pid 50", "pid 51", "pid 53", "pid", "browser", "preview", "wt/gone-merged", "wt/worker-preview", "wt/other-script", "wt/stale-preview"} {
		if removes(p, want) {
			t.Errorf("removes %q: %+v", want, p.Remove)
		}
	}
	for _, want := range []string{"branch stale-branch", "wt/dead-record"} {
		if !removes(p, want) {
			t.Errorf("does not remove %q: %+v", want, p.Remove)
		}
	}
	unsure := strings.Join(p.Unsure, "\n")
	for _, want := range []string{"wt/dirty", "wt/broken"} {
		if !strings.Contains(unsure, want) {
			t.Errorf("not unsure about %q: %s", want, unsure)
		}
	}
	// on another host ownership can't be read: no process is killed and a preview holds its worktree
	q := m.planHost(ctx, sweepHostVM, s, nil)
	for _, want := range []string{"pid", "wt/stale-preview"} {
		if removes(q, want) {
			t.Errorf("removes %q on %s: %+v", want, sweepHostVM, q.Remove)
		}
	}
}

func TestSweepRecords(t *testing.T) {
	s := taskFixtures(t)
	deployedTask(t, s, "closed1")
	deployedTask(t, s, "closed1", "closed")
	m := sweepMaintainer(t, s)
	now := time.Now()
	old := now.Add(-48 * time.Hour).UnixMilli()
	const main = "/h/r"
	p := m.planRecords(context.Background(), []Agent{
		{ID: "1", Name: "closed1", State: "stopped", StartedAt: old, Cwd: main},
		{ID: "2", Name: "closed1-2", State: "failed", StartedAt: old, Cwd: main},
		{ID: "3", Name: "closed1-3", State: "failed", StartedAt: now.UnixMilli(), Cwd: main},
		{ID: "4", Name: "Front desk", State: "stopped", StartedAt: old, Cwd: main},
		{ID: "5", Name: "Front desk – a", State: "stopped", StartedAt: old, Cwd: main},
		{ID: "6", Name: "done1", State: "done", StartedAt: old, Cwd: main},
		{ID: "7", Name: "closed1", State: "blocked", StartedAt: old, Cwd: main},
		{ID: "8", Name: "Frontend", State: "failed", StartedAt: old, Cwd: main},
		{ID: "9", Name: "Frontend", PID: 3, State: "working", StartedAt: now.UnixMilli(), Cwd: main},
		{ID: "10", Name: "nobody", State: "stopped", StartedAt: old, Cwd: main},
		{ID: "11", Name: "closed1-4", State: "failed", StartedAt: old, Cwd: main + "/wt/x"}, // rm would take its worktree
	}, []sweepTree{{Root: main, Path: main}, {Root: main, Path: main + "/wt/x"}}, now)
	got := map[string]bool{}
	for _, l := range p.Remove {
		got[l.Command] = true
	}
	for _, want := range []string{"claude rm '1'", "claude rm '2'", "claude rm '8'"} {
		if !got[want] {
			t.Errorf("missing %s: %+v", want, p.Remove)
		}
	}
	if len(p.Remove) != 3 {
		t.Errorf("removed too much: %+v", p.Remove)
	}
	if len(p.Unsure) != 1 || !strings.Contains(p.Unsure[0], "nobody") {
		t.Errorf("unsure: %v", p.Unsure)
	}
}

func TestSweepScanScript(t *testing.T) {
	home := t.TempDir()
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	origin := filepath.Join(t.TempDir(), "origin.git")
	r := filepath.Join(home, "repo")
	git(home, "init", "-q", "--bare", "-b", "main", origin)
	git(home, "clone", "-q", origin, r)
	git(r, "commit", "-q", "--allow-empty", "-m", "base")
	git(r, "push", "-q", "origin", "HEAD:main")
	git(r, "branch", "merged-one")
	git(r, "worktree", "add", "-q", filepath.Join(r, "wt"), "-b", "side")
	git(filepath.Join(r, "wt"), "commit", "-q", "--allow-empty", "-m", "unmerged")
	// a review's scratch is not a change
	os.MkdirAll(filepath.Join(r, "wt", ".rv", "gocache"), 0o755)
	os.WriteFile(filepath.Join(r, "wt", ".rv", "gocache", "f"), []byte("x"), 0o644)
	run := func() (string, error) {
		cmd := exec.Command("bash", "-s")
		cmd.Env = append(os.Environ(), "HOME="+home)
		cmd.Stdin = strings.NewReader(sweepScanScript)
		out, err := cmd.Output()
		return string(out), err
	}
	out, err := run()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	s, err := parseHostScan(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Trees) != 2 || s.Trees[1].Branch != "side" || s.Trees[1].InMain || s.Trees[1].Dirty != 0 {
		t.Fatalf("trees: %+v", s.Trees)
	}
	if len(s.Branches) != 3 || len(s.Procs) == 0 {
		t.Fatalf("branches %+v, %d procs", s.Branches, len(s.Procs))
	}
	// a tracked file under .rv is work: changing it counts
	wt := filepath.Join(r, "wt")
	git(wt, "add", "-f", ".rv/gocache/f")
	git(wt, "commit", "-q", "-m", "tracked scratch")
	os.WriteFile(filepath.Join(wt, ".rv", "gocache", "f"), []byte("changed"), 0o644)
	if out, err = run(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if s, err = parseHostScan(out); err != nil || len(s.Trees) != 2 || s.Trees[1].Dirty != 1 {
		t.Fatalf("tracked .rv change not counted: %+v %v", s.Trees, err)
	}
	// a repository that can't fetch is reported and reads nothing else from it
	os.Rename(origin, origin+".gone")
	out, err = run()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if s, err = parseHostScan(out); err != nil || len(s.Unread) != 1 || len(s.Trees)+len(s.Branches) != 0 {
		t.Fatalf("%+v %v", s, err)
	}
	if p := sweepMaintainer(t, taskFixtures(t)).planHost(context.Background(), localHost, s, nil); len(p.Unsure) != 1 {
		t.Fatalf("not unsure: %+v", p)
	}
}

// act mode removes only what a second look still names, and a scan of this machine that fails judges no record
func TestSweepActsOnWhatBothPlansName(t *testing.T) {
	s := taskFixtures(t)
	deployedTask(t, s, "closed1")
	deployedTask(t, s, "closed1", "closed")
	dir := t.TempDir()
	m := sweepMaintainer(t, s)
	m.jobs = t.TempDir()
	raised := alertRecorder{path: filepath.Join(dir, "tasks.db")}
	m.raise = raised.raise
	m.log, m.mode, m.last = filepath.Join(dir, "go"), filepath.Join(dir, "mode"), map[string]string{}
	m.agents = func(context.Context) ([]Agent, error) {
		return []Agent{{ID: "1", Name: "closed1", State: "stopped", StartedAt: time.Now().Add(-48 * time.Hour).UnixMilli(), Cwd: "/h/r"}}, nil
	}
	var ran []string
	m.runOn = func(_ context.Context, _, command string) error { ran = append(ran, command); return nil }
	both := func(context.Context, string) (hostScan, error) {
		return hostScan{Trees: []sweepTree{{Root: "/h/r", Path: "/h/r"}}}, nil
	}
	m.hostScan = both
	m.SweepLeftovers(context.Background(), time.Now())
	if len(ran) > 0 {
		t.Fatalf("dry run ran %v", ran)
	}
	os.WriteFile(m.mode, []byte("act"), 0o644)
	calls := 0
	m.hostScan = func(ctx context.Context, host string) (hostScan, error) {
		if host == localHost {
			if calls++; calls == 2 {
				return hostScan{}, errors.New("down")
			}
		}
		return both(ctx, host)
	}
	m.SweepLeftovers(context.Background(), time.Now())
	if len(ran) > 0 {
		t.Fatalf("removed with a failed second look: %v", ran)
	}
	if raw, _ := os.ReadFile(raised.path); !strings.Contains(string(raw), "maintenance-sweep") {
		t.Fatalf("a failed second look raised no alert: %s", raw)
	}
	m.hostScan = both
	m.SweepLeftovers(context.Background(), time.Now())
	if len(ran) != 1 || ran[0] != "claude rm '1'" {
		t.Fatalf("act ran %v", ran)
	}
}

// during an incident hold the sweep removes only the worktrees made after the hold began, and leaves records and branches
func TestSweepHeldRemovesOnlyNewWorktrees(t *testing.T) {
	s := taskFixtures(t)
	deployedTask(t, s, "closed1")
	deployedTask(t, s, "closed1", "closed")
	dir := t.TempDir()
	m := sweepMaintainer(t, s)
	m.jobs = t.TempDir()
	m.raise = alertRecorder{path: filepath.Join(dir, "tasks.db")}.raise
	m.log, m.mode, m.hold, m.last = filepath.Join(dir, "go"), filepath.Join(dir, "mode"), filepath.Join(dir, "incident-hold"), map[string]string{}
	os.WriteFile(m.mode, []byte("act"), 0o644)
	os.WriteFile(m.hold, []byte("alert-x: open\n"), 0o644)
	m.agents = func(context.Context) ([]Agent, error) {
		return []Agent{{ID: "1", Name: "closed1", State: "stopped", StartedAt: time.Now().Add(-48 * time.Hour).UnixMilli(), Cwd: "/h/r"}}, nil
	}
	m.hostScan = func(context.Context, string) (hostScan, error) {
		return hostScan{
			Trees: []sweepTree{{Root: "/h/r", Path: "/h/r"},
				{Root: "/h/r", Repo: "o/r", Path: "/h/r/wt/before", Sha: "abc", Branch: "before", InMain: true},
				{Root: "/h/r", Repo: "o/r", Path: "/h/r/wt/after", Sha: "abc", Branch: "after", InMain: true}},
			Branches: []sweepBranch{{"/h/r", "o/r", "stale-branch", "abc", true}},
		}, nil
	}
	m.sh = func(_ context.Context, _, script string) ([]byte, error) {
		if !strings.Contains(script, "held=@") || !strings.Contains(script, "prior() {") {
			return nil, errors.New("unexpected script")
		}
		if strings.Contains(script, "prior '/h/r/wt/after'") {
			return []byte("after\n"), nil
		}
		return []byte("prior\n"), nil
	}
	var ran []string
	m.runOn = func(_ context.Context, _, command string) error { ran = append(ran, command); return nil }
	m.SweepLeftovers(context.Background(), time.Now())
	// both hosts scan the same, so the new worktree goes on each
	if len(ran) != 2 || !strings.HasSuffix(ran[0], "worktree remove '/h/r/wt/after'") || ran[1] != ran[0] {
		t.Fatalf("held sweep ran %v", ran)
	}
}

func TestKeptForHold(t *testing.T) {
	m := &Maintainer{hold: filepath.Join(t.TempDir(), "incident-hold")}
	var sent string
	answer := "after\n"
	m.sh = func(_ context.Context, _, script string) ([]byte, error) { sent = script; return []byte(answer), nil }
	if why := m.keptForHold(context.Background(), "vm", "/p"); why != "" || sent != "" {
		t.Fatalf("no hold: %q, sent %q", why, sent)
	}
	os.WriteFile(m.hold, nil, 0o644)
	start := time.Date(2026, 12, 2, 8, 36, 23, 940234415, time.UTC)
	os.Chtimes(m.hold, start, start)
	if why := m.keptForHold(context.Background(), "vm", "/p"); why != "" || !strings.HasPrefix(sent, "held=@1796200583.940234415\n") {
		t.Fatalf("after the hold: %q, sent %q", why, sent)
	}
	answer = "prior\n"
	if why := m.keptForHold(context.Background(), "vm", "/p"); why != "kept, existed before the incident hold" {
		t.Fatalf("before the hold: %q", why)
	}
	// a hold file that can't be read counts as begun now
	os.Chmod(m.hold, 0)
	defer os.Chmod(m.hold, 0o644)
	if start, held := m.holdStart(); !held || time.Since(start) > time.Minute {
		t.Fatalf("unreadable hold: %v %v", start, held)
	}
	// the shell function itself: a path made before the start stays, one made after goes, and an unreadable one stays
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "before"), nil, 0o644)
	cut := ctime(t, filepath.Join(d, "before"))
	time.Sleep(20 * time.Millisecond)
	os.MkdirAll(filepath.Join(d, "after", "sub"), 0o755)
	os.MkdirAll(filepath.Join(d, "shut", "x"), 0o755)
	os.Chmod(filepath.Join(d, "shut"), 0)
	defer os.Chmod(filepath.Join(d, "shut"), 0o755)
	script := fmt.Sprintf("held=@%d.%09d\n%sfor p in before after shut; do if prior %q/$p; then echo prior; else echo after; fi; done", cut.Unix(), cut.Nanosecond(), holdPrior, d)
	out, err := exec.Command("bash", "-c", script).Output()
	if want := "prior\nafter\nprior\n"; err != nil || string(out) != want {
		t.Fatalf("prior: %q %v, want %q", out, err, want)
	}
}
