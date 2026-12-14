package frontdesk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPickSession(t *testing.T) {
	alive := func(pid int) bool { return pid == 42 }
	list := []agent{
		{Name: "Internal dashboard", SessionID: "old", StartedAt: 1},
		{Name: "Internal dashboard", SessionID: "live", StartedAt: 2, PID: 42},
		{Name: "Internal dashboard", SessionID: "stale-pid", StartedAt: 3, PID: 99},
		{Name: "Front desk", SessionID: "desk", StartedAt: 9, PID: 42},
	}
	if got, err := pickSession(list, "Internal dashboard", alive); err != nil || got != "live" {
		t.Fatalf("live session: got %q, %v", got, err)
	}
	dead := []agent{{Name: "A", SessionID: "one", StartedAt: 1}, {Name: "A", SessionID: "two", StartedAt: 2, PID: 99}}
	if got, err := pickSession(dead, "A", alive); err != nil || got != "two" {
		t.Fatalf("newest dead session: got %q, %v", got, err)
	}
	if _, err := pickSession(list, "Nobody", alive); err == nil {
		t.Fatal("a missing session must be an error")
	}
}

func TestWorkerArgs(t *testing.T) {
	if plain := workerArgs("t1", "/b.md", []string{"--settings", workerSettings("/h")}, nil, false); slices.Contains(plain, "--resume") {
		t.Fatalf("plain worker resumes: %v", plain)
	} else if p := plain[len(plain)-1]; p != "Read /b.md and do exactly what it says." {
		t.Fatalf("plain worker prompt: %q", p)
	}
	want := []string{"--bg", "-n", "t1", "--resume", "sid", "--fork-session", "--model", "claude-sonnet-5-5", "--settings", "/s.json",
		"--permission-mode", "bypassPermissions", forkFirst + "Read /b.md and do exactly what it says."}
	launch := []string{"--model", "claude-sonnet-5-5", "--settings", "/s.json"}
	if got := workerArgs("t1", "/b.md", launch, []string{"--resume", "sid", "--fork-session"}, false); !slices.Equal(got, want) {
		t.Fatalf("fork args:\n got %v\nwant %v", got, want)
	}
	restarted := workerArgs("t1", "/b.md", nil, nil, true)
	prompt := "Restarted from your brief because your earlier session was lost (no saved conversation to resume). Before redoing anything, read ~/factory-notes/t1/notes.md if it exists and check the task's events, open PRs and cards (`~/.local/bin/frontdesk-service task t1`), then carry on from where it stopped. Read /b.md and do exactly what it says."
	if got := restarted[len(restarted)-1]; got != prompt {
		t.Fatalf("restart prompt: %q; want %q", got, prompt)
	}
}

func TestReviveWorkerResumesOrLooksForBrief(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	check := newWaker(home).chatCheck
	notes := filepath.Join(home, "factory-notes")
	if err := os.MkdirAll(filepath.Dir(check), 0o750); err != nil {
		t.Fatal(err)
	}
	task := Task{ID: "task", Title: "Fix it", Session: "task-2", Events: []TaskEvent{{Text: workerStarted + "brief-new.md"}, {Text: workerStarted + "brief-old.md"}}}
	for _, code := range []int{0, 4, 3, 2} {
		if err := os.WriteFile(check, []byte(fmt.Sprintf("#!/bin/sh\n[ \"$*\" = 'wake task-2' ] || exit 1\nexit %d\n", code)), 0o750); err != nil {
			t.Fatal(err)
		}
		got, err := reviveWorker(ctx, "", home, task)
		switch code {
		case 0, 4:
			if err != nil || got != "worker resumed" {
				t.Fatalf("exit %d: %q, %v; want resume", code, got, err)
			}
		case 3:
			if err == nil || !strings.Contains(err.Error(), "try again") {
				t.Fatalf("exit %d: %q, %v; want retry error", code, got, err)
			}
		case 2:
			if err == nil || !strings.Contains(err.Error(), filepath.Join(notes, "brief-new.md")) {
				t.Fatalf("exit %d: %q, %v; want missing brief error", code, got, err)
			}
		}
	}
	task.Events = nil
	if got, err := reviveWorker(ctx, "", home, task); err == nil || !strings.Contains(err.Error(), filepath.Join(notes, "brief-task.md")) {
		t.Fatalf("fallback brief: %q, %v; want missing brief error", got, err)
	}
}

func TestWorkerSettingsDenyWorkAccess(t *testing.T) {
	name := filepath.Base(workerSettings(t.TempDir()))
	raw, err := os.ReadFile(filepath.Join("..", name))
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Denied []struct {
			Name string `json:"serverName"`
		} `json:"deniedMcpServers"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatal(err)
	}
	if len(settings.Denied) != 1 || settings.Denied[0].Name != "work-access" {
		t.Errorf("%s does not deny work-access", name)
	}
}

func TestStartAsker(t *testing.T) {
	st := testStore(t)
	ctx := t.Context()
	for id, asker := range map[string]string{
		"issue-m-803": "admin", "issue-m-803-deploy": "", "issue-m-803-restart": "lena", "issue-m-10": "bob",
		"sticker-print": "bob", "sticker-print-weekly": "lena",
	} {
		var event *TaskEvent
		if id == "sticker-print-weekly" {
			event = &TaskEvent{Text: "done", Kind: eventDone}
		}
		if err := st.update(ctx, id, newTask(id), event, ""); err != nil {
			t.Fatal(err)
		}
		if err := st.setAsker(ctx, id, asker); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.writer.ExecContext(ctx, "INSERT INTO aliases (alias, task_id) VALUES ('old-schedules', 'sticker-print-weekly')"); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	socket := filepath.Join(home, "admin.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: adminHandler(adminTestKey, st, nil, nil, nil, nil)}
	go srv.Serve(ln)
	defer srv.Close()
	if err := os.Mkdir(filepath.Join(home, "software-factory"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "claude"), []byte("#!/bin/sh\nif [ \"$1\" = agents ]; then echo '[]'; fi\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	brief := filepath.Join(home, "brief.md")
	if err := os.WriteFile(brief, []byte("brief"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		id, want string
		flags    []string
	}{
		{"issue-m-803-build", "admin", nil},
		{"issue-m-803-deploy-run", "admin", nil},
		{"sticker-print-weekly-2", "lena", nil},
		{"issue-m-1-x", "", nil},
		{"no-parent", "", nil},
		{"old-schedules-work", "", nil},
		{"issue-m-803-restart", "lena", nil},
		{"issue-m-803-restart", "alice", []string{"-asker", "alice"}},
		{"issue-m-803-explicit-empty", "admin", []string{"-asker", ""}}, // empty is no asker given, as before
	} {
		args := append([]string{test.id, "-title", test.id, "-brief", brief}, test.flags...)
		if err := runStartCommand(socket, home, args, io.Discard); err != nil {
			t.Fatalf("start %s: %v", test.id, err)
		}
		if got := st.askerOf(ctx, test.id); got != test.want {
			t.Errorf("asker of %s = %q, want %q", test.id, got, test.want)
		}
	}
	// a task that answers an issue already filed is linked as it is recorded, so the issue cycle never sees it unlinked
	if err := runStartCommand(socket, home, []string{"slack-answer", "-title", "t", "-brief", brief, "-issue-link", "m:7"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if links, err := st.issueLinks(ctx); err != nil || !slices.ContainsFunc(links, func(l issueLink) bool { return l.task == "slack-answer" && l.issue == "m:7" }) {
		t.Fatalf("links %+v %v", links, err)
	}
}

// A start held for memory records no task, so nothing waits for a worker that never came.
func TestStartHeldForMemoryRecordsNoTask(t *testing.T) {
	sessionHold = func() error { return errMemoryHeld }
	t.Cleanup(func() { sessionHold = func() error { return nil } })
	brief := filepath.Join(t.TempDir(), "brief.md")
	os.WriteFile(brief, []byte("b"), 0o644)
	err := runStartCommand(filepath.Join(t.TempDir(), "no.sock"), t.TempDir(), []string{"w", "-title", "T", "-brief", brief}, io.Discard)
	if !errors.Is(err, errMemoryHeld) {
		t.Fatalf("err %v, want the hold before the task is recorded", err)
	}
}

// A start refuses a task whose worker is alive under its own or a resumed name; a dead worker or another task's session does not block it.
func TestStartRefusesATaskWithALiveWorker(t *testing.T) {
	dir := t.TempDir()
	bin, calls := filepath.Join(dir, "bin"), filepath.Join(dir, "calls")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nif [ \"$1\" = agents ]; then cat "+filepath.Join(dir, "agents.json")+"; else echo \"$@\" >> "+calls+"; fi\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	brief := filepath.Join(dir, "brief.md")
	os.WriteFile(brief, []byte("b"), 0o644)
	for _, c := range []struct {
		name string
		pid  int
		want string
	}{{"w", os.Getpid(), "already has a live worker"}, {"w-2", os.Getpid(), "already has a live worker"}, {"w", 0, "record the task"}, {"w-x", os.Getpid(), "record the task"}} {
		os.WriteFile(filepath.Join(dir, "agents.json"), []byte(fmt.Sprintf(`[{"id":"a1","name":%q,"kind":"background","state":"working","pid":%d}]`, c.name, c.pid)), 0o644)
		err := runStartCommand(filepath.Join(dir, "no.sock"), dir, []string{"w", "-title", "T", "-brief", brief}, io.Discard)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("worker %s pid %d: err %v, want %q", c.name, c.pid, err, c.want)
		}
	}
	if startsIn(calls) != 0 {
		t.Errorf("started %d workers, want none", startsIn(calls))
	}
}
