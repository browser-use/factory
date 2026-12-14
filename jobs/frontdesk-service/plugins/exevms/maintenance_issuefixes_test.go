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

// issueHome makes a home folder like the build-vm VM: a clone of a bare origin in ~/cloud and worktrees in ~/wt.
func issueHome(t *testing.T) (home string, git func(dir string, args ...string)) {
	home = t.TempDir()
	git = func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	origin := filepath.Join(home, "origin.git")
	git(home, "init", "-q", "--bare", "-b", "main", origin)
	git(home, "clone", "-q", origin, "cloud")
	clone := filepath.Join(home, "cloud")
	git(clone, "commit", "-q", "--allow-empty", "-m", "base")
	git(clone, "push", "-q", "origin", "HEAD:main")
	if err := os.MkdirAll(filepath.Join(home, "wt"), 0o755); err != nil {
		t.Fatal(err)
	}
	return home, git
}

func runIn(t *testing.T, home, script string) (string, error) {
	t.Helper()
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), "HOME="+home)
	out, err := cmd.Output()
	return string(out), err
}

// the scan reads every worktree in ~/wt and nothing else there, and the removal never takes a worktree that a running build works in
func TestIssueTreeScriptAndRemoval(t *testing.T) {
	home, git := issueHome(t)
	clone := filepath.Join(home, "cloud")
	for _, task := range []string{"done-task", "building-task", "dirty-task", "local-task"} {
		git(clone, "worktree", "add", "-q", "-b", task, filepath.Join(home, "wt", task))
	}
	os.WriteFile(filepath.Join(home, "wt", "dirty-task", "edit.go"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(clone, ".git", "info", "exclude"), []byte(".env\nnode_modules/\n.next/\n"), 0o644)
	os.MkdirAll(filepath.Join(home, "wt", "done-task", "web", "node_modules"), 0o755)
	os.WriteFile(filepath.Join(home, "wt", "done-task", "web", "node_modules", "dep.js"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(home, "wt", "done-task", "web", ".next"), 0o755)
	os.WriteFile(filepath.Join(home, "wt", "done-task", "web", ".next", "page.js"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(home, "wt", "local-task", ".env"), []byte("x"), 0o644)
	git(filepath.Join(home, "wt", "local-task"), "commit", "-q", "--allow-empty", "-m", "not pushed")
	os.Mkdir(filepath.Join(home, "wt", "notes"), 0o755)
	build := exec.Command("sleep", "60")
	build.Dir = filepath.Join(home, "wt", "building-task")
	if err := build.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { build.Process.Kill(); build.Wait() })

	out, err := runIn(t, home, issueTreeScript)
	if err != nil {
		t.Fatalf("scan: %v %s", err, out)
	}
	trees, err := parseIssueTrees(out)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]issueTree{}
	for _, tr := range trees {
		got[tr.Task] = tr
	}
	if len(trees) != 4 {
		t.Fatalf("trees %+v, want the four worktrees and not the notes folder", trees)
	}
	for task, want := range map[string]issueTree{
		"done-task":     {InMain: true},
		"building-task": {InMain: true, Busy: true},
		"dirty-task":    {InMain: true, Dirty: 1},
		"local-task":    {Ignored: 1},
	} {
		g := got[task]
		if g.InMain != want.InMain || g.Busy != want.Busy || g.Dirty != want.Dirty || g.Ignored != want.Ignored || g.Branch != task || g.Main != clone {
			t.Errorf("%s: got %+v, want %+v", task, g, want)
		}
	}

	bin := t.TempDir() // dropdb stands in for the VM's Postgres and records its arguments
	os.WriteFile(filepath.Join(bin, "dropdb"), []byte("#!/bin/sh\necho \"$@\" >> \"$HOME/dropped\"\n"), 0o755)
	moved := got["done-task"]
	moved.Head = strings.Repeat("0", 40)
	if _, err := runIn(t, home, "PATH="+bin+":$PATH; "+moved.remove()); err == nil {
		t.Error("removed a worktree whose HEAD moved after the scan")
	}
	for _, task := range []string{"done-task", "building-task", "dirty-task"} {
		_, err := runIn(t, home, "PATH="+bin+":$PATH; "+got[task].remove())
		_, statErr := os.Stat(got[task].Dir)
		if removed := statErr != nil; removed != (task == "done-task") || (err == nil) != removed {
			t.Errorf("%s: removed %v, err %v", task, removed, err)
		}
	}
	dropped, _ := os.ReadFile(filepath.Join(home, "dropped"))
	if string(dropped) != "-h 127.0.0.1 -U postgres --if-exists done_task\n" {
		t.Errorf("dropdb ran with %q", dropped)
	}
}

// a worktree goes only when its task is over and nothing in it is in use or missing from GitHub
func TestJudgeTree(t *testing.T) {
	s := taskFixtures(t)
	deployedTask(t, s, "done1")
	deployedTask(t, s, "done_1")
	deployedTask(t, s, "done-1")
	deployedTask(t, s, "done1-5")
	deployedTask(t, s, "solo-5")
	ctx := context.Background()
	s.add(Task{ID: "done1-2"})
	clean := issueTree{Task: "done1", Dir: "/h/wt/done1", Branch: "done1", Head: "abc", Repo: "o/r", InMain: true}
	m := issueMaintainer(t, s)
	m.agents = func(context.Context) ([]Agent, error) {
		return []Agent{{ID: "fd", Name: "Front desk", PID: 1, SessionID: "worked"}, {ID: "a", Name: "other-work", State: "working", SessionID: "elsewhere"}}, nil
	}
	if v := m.judgeTree(ctx, clean, time.Now()); !v.delete() || v.Task != "done1" {
		t.Fatalf("clean worktree kept: %+v", v)
	}
	bad := errors.New("down")
	for _, c := range []struct {
		name  string
		tree  func(*issueTree)
		tweak func(*Maintainer)
		why   string
	}{
		{"no task", func(t *issueTree) { t.Task = "nobody" }, nil, "matches no task"},
		{"waiting for the hour", nil, nil, "waiting for the hour"},
		{"running build", func(t *issueTree) { t.Busy = true }, nil, "a process works in it"},
		{"uncommitted", func(t *issueTree) { t.Dirty = 2 }, nil, "uncommitted"},
		{"ignored files", func(t *issueTree) { t.Ignored = 1 }, nil, "ignored files"},
		{"underscore id", func(t *issueTree) { t.Task = "done_1" }, nil, "not the plain id"},
		{"follow-up live", nil, func(m *Maintainer) {
			m.agents = func(context.Context) ([]Agent, error) {
				return []Agent{{ID: "a", Name: "done1-2", PID: 5, Status: "busy"}}, nil
			}
		}, "live session done1-2"},
		{"follow-up process", nil, func(m *Maintainer) {
			m.agents = func(context.Context) ([]Agent, error) {
				return []Agent{{ID: "a", Name: "done1-2", PID: 5, Status: "idle", State: "done"}}, nil
			}
		}, "session done1-2 of the task's family"},
		{"plain follow-up with no task or process", nil, func(m *Maintainer) {
			m.agents = func(context.Context) ([]Agent, error) {
				return []Agent{{ID: "a", Name: "done1-3", State: "blocked"}}, nil
			}
		}, "session done1-3 of the task's family"},
		{"sibling of a follow-up", func(t *issueTree) { t.Task = "done1-5" }, func(m *Maintainer) {
			m.agents = func(context.Context) ([]Agent, error) {
				return []Agent{{ID: "a", Name: "done1-7", State: "blocked"}}, nil
			}
		}, "session done1-7 of the task's family"},
		{"transcript names the folder", nil, func(m *Maintainer) {
			m.agents = func(context.Context) ([]Agent, error) {
				return []Agent{{ID: "a", Name: "other-work", State: "working", SessionID: "worked"}}, nil
			}
		}, "unfinished session other-work worked in wt/done1"},
		{"own session with a process", nil, func(m *Maintainer) {
			m.agents = func(context.Context) ([]Agent, error) {
				return []Agent{{ID: "a", Name: "done1", PID: 9, Status: "idle", State: "done"}}, nil
			}
		}, "session done1 of the task's family"},
		{"sibling task with another session name", func(t *issueTree) { t.Task = "solo-5" }, func(m *Maintainer) {
			s.add(Task{ID: "solo-7", Session: "worker-seven"})
			m.agents = func(context.Context) ([]Agent, error) { // the parent is known only by its finished session
				return []Agent{{ID: "p", Name: "solo", State: "done", Status: "idle"}, {ID: "a", Name: "worker-seven", State: "blocked", SessionID: "elsewhere"}}, nil
			}
		}, "session worker-seven of the task's family"},
		{"no transcript", nil, func(m *Maintainer) {
			m.agents = func(context.Context) ([]Agent, error) {
				return []Agent{{ID: "a", Name: "other-work", State: "working", SessionID: "missing"}}, nil
			}
		}, "no transcript"},
		{"shared database name", func(t *issueTree) { t.Task = "done-1" }, nil, "same database name"},
		{"not on GitHub", func(t *issueTree) { t.InMain = false }, nil, "commits not on GitHub"},
		{"lookup failed", func(t *issueTree) { t.InMain = false }, func(m *Maintainer) {
			m.covered = func(context.Context, string, string) (bool, error) { return false, bad }
		}, "commit lookup failed"},
		{"live session", nil, func(m *Maintainer) {
			m.agents = func(context.Context) ([]Agent, error) {
				return []Agent{{ID: "a", Name: "done1", PID: 5, Status: "busy"}}, nil
			}
		}, "session done1"},
	} {
		tree, m, now := clean, issueMaintainer(t, s), time.Now()
		if c.tree != nil {
			c.tree(&tree)
		}
		if c.tweak != nil {
			c.tweak(m)
		}
		if c.why == "waiting for the hour" {
			now = now.Add(-90 * time.Minute)
		}
		if v := m.judgeTree(ctx, tree, now); v.delete() || !strings.Contains(v.Why, c.why) {
			t.Errorf("%s: %+v", c.name, v)
		}
	}
}

// issueMaintainer is testMaintainer with two transcripts, one naming wt/done1 and one a longer folder.
func issueMaintainer(t *testing.T, s *testTasks) *Maintainer {
	m := testMaintainer(t, s)
	m.projects = filepath.Join(t.TempDir(), "projects")
	os.MkdirAll(filepath.Join(m.projects, "p"), 0o755)
	os.WriteFile(filepath.Join(m.projects, "p", "worked.jsonl"), []byte(`{"command":"cd ~/wt/done1 && go test ./..."}`+"\n"), 0o644)
	os.WriteFile(filepath.Join(m.projects, "p", "elsewhere.jsonl"), []byte(`{"command":"cd ~/wt/done1-red && go test"}`+"\n"), 0o644)
	return m
}

// a name split between two reads is still found, and a longer folder name never counts
func TestTranscriptNames(t *testing.T) {
	m := issueMaintainer(t, taskFixtures(t))
	for _, c := range []struct {
		text string
		want bool
	}{
		{strings.Repeat("x", 1<<20-5) + `"wt/done1"`, true},
		{strings.Repeat("x", 1<<20-9) + "wt/done1", true},
		{strings.Repeat("x", 1<<20-9) + "wt/done1-red", false},
		{"cd ~/wt/done1-red/web", false},
	} {
		os.WriteFile(filepath.Join(m.projects, "p", "s.jsonl"), []byte(c.text), 0o644)
		if got, err := m.transcriptNames("s", "done1"); err != nil || got != c.want {
			t.Errorf("text of %d bytes ending %q: got %v %v, want %v", len(c.text), c.text[max(0, len(c.text)-14):], got, err, c.want)
		}
	}
}

// in act mode the sweep removes only a worktree that passes twice, and a dry run removes nothing
func TestSweepIssueTrees(t *testing.T) {
	s := taskFixtures(t)
	deployedTask(t, s, "done1")
	deployedTask(t, s, "busy1")
	for _, act := range []bool{false, true} {
		m := issueMaintainer(t, s)
		m.log, m.issueMode, m.last = filepath.Join(t.TempDir(), "go.log"), filepath.Join(t.TempDir(), "mode"), map[string]string{}
		m.raise = (alertRecorder{path: filepath.Join(t.TempDir(), "tasks.db")}).raise
		if act {
			os.WriteFile(m.issueMode, []byte("act\n"), 0o644)
		}
		var ran []string
		m.sh = func(_ context.Context, host, script string) ([]byte, error) {
			if script == issueTreeScript {
				return []byte("WT\tdone1\t/h/wt/done1\t/h/cloud\to/r\tdone1\tabc\t1\t0\t0\t0\n" +
					"WT\tbusy1\t/h/wt/busy1\t/h/cloud\to/r\tbusy1\tabc\t1\t0\t0\t1\n"), nil
			}
			ran = append(ran, host+": "+script)
			return nil, nil
		}
		m.SweepBuildTrees(context.Background())
		logged, _ := os.ReadFile(m.real)
		if act && (len(ran) != 1 || !strings.Contains(ran[0], "worktree remove '/h/wt/done1'") || !strings.Contains(string(logged), "removed build-vm worktree /h/wt/done1 task done1 database done1")) {
			t.Errorf("act: ran %q, logged %q", ran, logged)
		}
		if !act && (len(ran) != 0 || len(logged) != 0) {
			t.Errorf("dry run: ran %q, logged %q", ran, logged)
		}
	}
}

// the load line reads the VM's numbers and finds a task blocked on heavy.lock
func TestIssueLoadScript(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home [1]*") // find -lname reads the path as a pattern
	os.Mkdir(home, 0o755)
	lock := filepath.Join(home, "heavy.lock")
	holder := exec.Command("flock", lock, "sleep", "60")
	if err := holder.Start(); err != nil {
		t.Skip("no flock:", err)
	}
	t.Cleanup(func() { holder.Process.Kill(); holder.Wait() })
	var waiter *exec.Cmd
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if waiter == nil {
			if locks, _ := os.ReadFile("/proc/locks"); strings.Contains(string(locks), fmt.Sprintf(" %d ", holder.Process.Pid)) {
				waiter = exec.Command("flock", lock, "true")
				if err := waiter.Start(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { waiter.Process.Kill(); waiter.Wait() })
			}
			continue
		}
		out, err := runIn(t, home, issueLoadScript)
		if err != nil {
			t.Fatal(err)
		}
		l, err := parseIssueLoad(out)
		if err != nil || l.Disk <= 0 || l.MemKB <= 0 || len(strings.Fields(l.Load)) != 3 {
			t.Fatalf("%q: %+v %v", out, l, err)
		}
		if l.LockWait >= time.Second {
			return
		}
	}
	t.Fatal("the blocked task never showed a wait on heavy.lock")
}

func TestIssueLoadAlarms(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		load   issueLoad
		memLow time.Time
		want   string
	}{
		{issueLoad{Disk: 82, MemKB: 8 << 20}, time.Time{}, ""}, // build caches the disk clean removes, 22 GB free (alert 309525e396e8)
		{issueLoad{Disk: 90, MemKB: 8 << 20}, time.Time{}, ""},
		{issueLoad{Disk: 91, MemKB: 8 << 20}, time.Time{}, "disk 91% full"},
		{issueLoad{Disk: 50, MemKB: 1 << 20}, now.Add(-14 * time.Minute), ""},
		{issueLoad{Disk: 50, MemKB: 1 << 20}, now.Add(-15 * time.Minute), "memory available 1.0 GB"},
		{issueLoad{Disk: 50, MemKB: 8 << 20, LockWait: 20 * time.Minute}, time.Time{}, ""},
		{issueLoad{Disk: 50, MemKB: 8 << 20, LockWait: 21 * time.Minute}, time.Time{}, "waits 21m0s for heavy.lock"},
	} {
		got := strings.Join(c.load.alarms(c.memLow, now), "; ")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v since %v: got %q, want %q", c.load, c.memLow, got, c.want)
		}
	}
}

// memory counts as low only after it stayed under the floor across samples, and one good sample resets it
func TestCheckIssueLoadMemoryWindow(t *testing.T) {
	m := testMaintainer(t, taskFixtures(t))
	raised := alertRecorder{path: filepath.Join(t.TempDir(), "tasks.db")}
	m.raise = raised.raise
	m.log, m.last = filepath.Join(t.TempDir(), "go.log"), map[string]string{}
	mem := "1000000"
	m.sh = func(context.Context, string, string) ([]byte, error) {
		return []byte("40\t" + mem + "\t1.0 1.0 1.0\t0\n"), nil
	}
	start := time.Now()
	m.checkIssueLoad(context.Background(), start)
	m.checkIssueLoad(context.Background(), start.Add(10*time.Minute))
	if !m.memLow.Equal(start) {
		t.Fatalf("memLow %v, want %v", m.memLow, start)
	}
	mem = "9000000"
	m.checkIssueLoad(context.Background(), start.Add(15*time.Minute))
	if !m.memLow.IsZero() {
		t.Fatalf("memLow %v after a good sample", m.memLow)
	}
	if logged, _ := os.ReadFile(m.log); strings.Count(string(logged), "load build-vm: disk 40%") < 1 {
		t.Errorf("no load line: %q", logged)
	}
}

// heavy runs two at a time, each on its own half of the CPUs; a third waits on heavy.lock, where the load check sees it, until a slot frees
func TestHeavyTwoSlots(t *testing.T) {
	helper := filepath.Join("..", "..", "..", "heavy", "heavy")
	if _, err := os.Stat(helper); errors.Is(err, os.ErrNotExist) {
		t.Skip("the external heavy helper is not shipped in this checkout")
	} else if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("no flock")
	}
	home, bin := t.TempDir(), t.TempDir()
	// systemd-run and taskset stand-ins: run the command, and record the CPUs it was given
	os.WriteFile(filepath.Join(bin, "systemd-run"), []byte("#!/bin/sh\nwhile [ \"$1\" != -- ]; do shift; done\nshift\nexec \"$@\"\n"), 0o755)
	os.WriteFile(filepath.Join(bin, "taskset"), []byte("#!/bin/sh\nexport CPUS=$2\nshift 2\nexec \"$@\"\n"), 0o755)
	// each run records its CPUs and holds its slot until its own release file appears
	run := func(name string) *exec.Cmd {
		cmd := exec.Command("bash", helper, "sh", "-c", `echo "$CPUS" > "$HOME/$0.cpus"; until [ -e "$HOME/$0.go" ]; do sleep 0.1; done`, name)
		cmd.Env = append(os.Environ(), "HOME="+home, "PATH="+bin+":"+os.Getenv("PATH"))
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
		return cmd
	}
	cpus := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(home, name+".cpus"))
		return strings.TrimSpace(string(b))
	}
	waitFor := func(what string, ok func() bool) {
		for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(what)
			}
		}
	}
	run("a")
	run("b")
	waitFor("two runs never both started", func() bool { return cpus("a") != "" && cpus("b") != "" })
	if got := cpus("a") + " " + cpus("b"); got != "0-7 8-15" && got != "8-15 0-7" {
		t.Fatalf("CPUs %q, want the two halves", got)
	}
	run("c")
	waitFor("the third run never showed a wait", func() bool {
		out, err := runIn(t, home, issueLoadScript)
		l, perr := parseIssueLoad(out)
		return err == nil && perr == nil && l.LockWait >= time.Second
	})
	if cpus("c") != "" {
		t.Fatal("a third run started while both slots were held")
	}
	first := "a"
	if cpus("a") != "0-7" {
		first = "b"
	}
	os.WriteFile(filepath.Join(home, first+".go"), nil, 0o644)
	waitFor("the third run never took the freed slot", func() bool { return cpus("c") == "0-7" })
}
