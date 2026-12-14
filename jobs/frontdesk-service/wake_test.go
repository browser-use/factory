package frontdesk

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// wakeFixture is a waker whose chat-check is a script that records its arguments and exits with code.
func wakeFixture(t *testing.T, code int) (waker, string) {
	t.Helper()
	dir := t.TempDir()
	w := waker{watchdog: filepath.Join(dir, "watchdog"), chatCheck: filepath.Join(dir, "chat-check")}
	called := filepath.Join(dir, "called")
	os.WriteFile(w.watchdog, []byte(watchdogFixture), 0o644)
	os.WriteFile(w.chatCheck, []byte(fmt.Sprintf("#!/bin/sh\necho \"$@\" > %s\nexit %d\n", called, code)), 0o755)
	return w, called
}

var wakeTasks = []taskView{
	{ID: "open", Session: "worker", State: "running"},
	{ID: "old", Session: "finished", State: "done", Closed: "done"},
	{ID: "dropped", Session: "dropped", State: "cancelled", Closed: "cancelled"},
	{ID: "shown-done", Session: "deployed", State: "done"},
}

// An on-demand session needs no task: the watchdog leaves it to its senders.
func TestWakeResumesAWorkerOrAnOnDemandSession(t *testing.T) {
	for _, name := range []string{"worker", "Browser-harness"} {
		w, called := wakeFixture(t, 0)
		var out bytes.Buffer
		if err := w.wake(name, wakeTasks, &out); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(called); strings.TrimSpace(string(got)) != "wake "+name || !strings.Contains(out.String(), "woke "+name) {
			t.Fatalf("chat-check got %q, said %q", got, out.String())
		}
	}
}

func TestWakeRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, session string
		setup         func(w waker)
		want          string
	}{
		{"desk", "Front desk – zz", nil, "is a desk"},
		{"Front desk", "Front desk", nil, "is a desk"},
		{"permanent", "Frontend", nil, "permanent session"},
		{"no task", "stranger", nil, "no open task"},
		{"closed task", "finished", nil, "no open task"},
		{"cancelled task", "dropped", nil, "no open task"},
		{"done task", "deployed", nil, "no open task"},
		{"unreadable watchdog", "worker", func(w waker) { os.Remove(w.watchdog) }, "permanent sessions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, called := wakeFixture(t, 0)
			if tc.setup != nil {
				tc.setup(w)
			}
			err := w.wake(tc.session, wakeTasks, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want %q", err, tc.want)
			}
			if _, err := os.Stat(called); err == nil {
				t.Fatal("chat-check ran")
			}
		})
	}
}

// chat-check makes the checks that must hold under the lock: 4 running, 5 switch off, 6 low memory, 3 lock busy, 2 nothing
// saved, other a failure.
func TestWakeReadsChatCheckExits(t *testing.T) {
	for code, want := range map[int]string{4: "", 5: "factory switch is off", 6: "held for memory", 3: "try again in a minute", 2: "no saved conversation", 1: "wake worker"} {
		w, _ := wakeFixture(t, code)
		var out bytes.Buffer
		err := w.wake("worker", wakeTasks, &out)
		if want == "" {
			if err != nil || !strings.Contains(out.String(), "is running") {
				t.Fatalf("exit %d: err %v, said %q", code, err, out.String())
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("exit %d: err %v, want %q", code, err, want)
		}
	}
}
