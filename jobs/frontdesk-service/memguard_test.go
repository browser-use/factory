package frontdesk

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A check at a session's start sees too little: sessions started in the last minutes count as still growing.
func TestMemGateCountsRecentStartsAsGrowing(t *testing.T) {
	self := os.Getpid()
	for _, c := range []struct {
		name      string
		available string // MemAvailable in kB
		procStart string // the record's process start: the test process's own, or another
		startedAt time.Duration
		held      bool
	}{
		{"room above the floor and the reserve", "4800000", procStat(self, 19), -time.Minute, false},
		{"a fresh session's growth takes the room", "4400000", procStat(self, 19), -time.Minute, true},
		{"a session past the window has grown already", "4400000", procStat(self, 19), -11 * time.Minute, false},
		{"a reused pid is no session", "4400000", "1", -time.Minute, false},
		{"under the floor with no fresh session", "4000000", procStat(self, 19), -11 * time.Minute, true},
		{"an unreadable meminfo never holds", "", procStat(self, 19), -time.Minute, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if c.available != "" { // no file: an unreadable meminfo
				os.WriteFile(filepath.Join(dir, "meminfo"), []byte("MemTotal: 32000000 kB\nMemAvailable:   "+c.available+" kB\n"), 0o644)
			}
			rec := fmt.Sprintf(`{"pid":%d,"procStart":%q,"startedAt":%d,"name":"w"}`, self, c.procStart, time.Now().Add(c.startedAt).UnixMilli())
			os.MkdirAll(filepath.Join(dir, "sessions"), 0o755)
			os.WriteFile(filepath.Join(dir, "sessions", strconv.Itoa(self)+".json"), []byte(rec), 0o644)
			err := (&memGate{meminfo: filepath.Join(dir, "meminfo"), sessions: filepath.Join(dir, "sessions")}).check()
			if errors.Is(err, errMemoryHeld) != c.held {
				t.Fatalf("held %v, want %v: %v", err != nil, c.held, err)
			}
		})
	}
}

func TestOOMTargetsAreWorkersAndTheirHelpers(t *testing.T) {
	procs := []sessionProc{{pid: 10, name: "Front desk"}, {pid: 20, name: "Front desk – alice"}, {pid: 30, name: "Factory main"}, {pid: 40, name: "issue-m-875"}}
	parent := map[int]int{11: 10, 21: 20, 31: 30, 41: 40, 42: 41, 50: 1}
	got := oomTargets(procs, map[string]bool{"Factory main": true}, parent)
	if !slices.Equal(got, []int{40, 41, 42}) {
		t.Fatalf("targets %v, want the worker, its helper and the helper's child", got)
	}
}

// The protection boundary: an unprivileged write raises a worker, and a value set higher stays.
func TestRaiseOOMScoreNeedsNoPrivilegeAndNeverLowers(t *testing.T) {
	for _, before := range []int{400, 800} { // both raise the inherited value, so neither write needs privilege
		cmd := exec.Command("sleep", "60")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		path := fmt.Sprintf("/proc/%d/oom_score_adj", cmd.Process.Pid)
		if err := os.WriteFile(path, []byte(strconv.Itoa(before)), 0); err != nil {
			t.Fatal(err)
		}
		raiseOOMScore(cmd.Process.Pid)
		raw, _ := os.ReadFile(path)
		want := max(before, workerOOMAdj)
		if got := strings.TrimSpace(string(raw)); got != strconv.Itoa(want) {
			t.Fatalf("oom_score_adj %s, want %d", got, want)
		}
	}
}
