package frontdesk

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The memory guard holds new sessions near a memory floor and makes the kernel kill workers before desks.

const (
	memFloor     = 4 << 30   // bytes that must stay available after the reserve, as chat-check kept before
	freshReserve = 550 << 20 // a new session grows to about 550 MB in its first minutes, after its start is checked
	freshWindow  = 10 * time.Minute
	workerOOMAdj = 500 // above the 200 that every Claude process inherits, and raising needs no privilege
	oomEvery     = 30 * time.Second
)

// errMemoryHeld: no session starts now, and the caller tries again later.
var errMemoryHeld = errors.New("held for memory")

// sessionHold is the shared floor for every start and resume except the watchdog's restarts, and main sets the real check.
var sessionHold = func() error { return nil }

// memHold is why a new session must wait, or "" when there is room.
func memHold(available int64, fresh int) string {
	if available-int64(fresh)*freshReserve >= memFloor {
		return ""
	}
	return fmt.Sprintf("%.1f GB available, %d sessions started in the last %d minutes still grow by about %.1f GB, and %d GB must stay free",
		float64(available)/(1<<30), fresh, int(freshWindow.Minutes()), float64(int64(fresh)*freshReserve)/(1<<30), memFloor>>30)
}

// memAvailable is MemAvailable from /proc/meminfo, in bytes.
func memAvailable(meminfo []byte) (int64, bool) {
	sc := bufio.NewScanner(bytes.NewReader(meminfo))
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) >= 2 && f[0] == "MemAvailable:" {
			kb, err := strconv.ParseInt(f[1], 10, 64)
			return kb << 10, err == nil
		}
	}
	return 0, false
}

type memGate struct {
	meminfo, sessions string
	say               bool // the service logs each change between held and free, and a command only returns the error
	mu                sync.Mutex
	held              bool
}

func (g *memGate) check() error {
	why := ""
	raw, err := os.ReadFile(g.meminfo)
	if available, ok := memAvailable(raw); err == nil && ok { // an unreadable meminfo is not low, so it never stops recovery
		fresh := 0
		for _, p := range liveSessionProcs(g.sessions) {
			if time.Since(p.started) < freshWindow {
				fresh++
			}
		}
		why = memHold(available, fresh)
	}
	g.mu.Lock()
	if g.say && (why != "") != g.held {
		if why != "" {
			slog.Warn("memory: new sessions held: " + why)
		} else {
			slog.Info("memory: new sessions start again")
		}
	}
	g.held = why != ""
	g.mu.Unlock()
	if why != "" {
		return fmt.Errorf("%w: %s; nothing was started, try again in a few minutes", errMemoryHeld, why)
	}
	return nil
}

// sessionProc is a session record in ~/.claude/sessions whose process still runs.
type sessionProc struct {
	pid     int
	name    string
	started time.Time
}

func liveSessionProcs(dir string) []sessionProc {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	var out []sessionProc
	for _, p := range paths {
		raw, err := os.ReadFile(p) //nolint:gosec // Session record paths come from the configured sessions directory.
		if err != nil {
			continue
		}
		var rec struct {
			PID       int    `json:"pid"`
			ProcStart string `json:"procStart"`
			StartedAt int64  `json:"startedAt"`
			Name      string `json:"name"`
		}
		// the start time must match, so a pid reused after a crash never counts as the session
		if json.Unmarshal(raw, &rec) != nil || rec.PID <= 0 || procStat(rec.PID, 19) != rec.ProcStart {
			continue
		}
		out = append(out, sessionProc{pid: rec.PID, name: rec.Name, started: time.UnixMilli(rec.StartedAt)})
	}
	return out
}

// procStat is field n of /proc/<pid>/stat, counted from 0 after the command name, or "" when it can't be read.
func procStat(pid, n int) string {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ""
	}
	_, rest, ok := bytes.Cut(raw, []byte(") ")) // the command name can hold spaces, so fields count from its end
	if f := strings.Fields(string(rest)); ok && n < len(f) {
		return f[n]
	}
	return ""
}

// oomTargets is every process of a session that is neither a desk nor a permanent session, helpers included.
func oomTargets(procs []sessionProc, permanent map[string]bool, parent map[int]int) []int {
	children := map[int][]int{}
	for pid, pp := range parent {
		children[pp] = append(children[pp], pid)
	}
	var out []int
	for _, p := range procs {
		if isDesk(p.name) || permanent[p.name] {
			continue
		}
		for queue := []int{p.pid}; len(queue) > 0; queue = queue[1:] {
			out = append(out, queue[0])
			queue = append(queue, children[queue[0]]...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func processParents() map[int]int {
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	parent := map[int]int{}
	for _, d := range dirs {
		pid, err := strconv.Atoi(filepath.Base(d))
		if err != nil {
			continue
		}
		if pp, err := strconv.Atoi(procStat(pid, 1)); err == nil {
			parent[pid] = pp
		}
	}
	return parent
}

// raiseOOMScore sets the process's oom_score_adj to workerOOMAdj, never lowering one already higher.
func raiseOOMScore(pid int) {
	path := fmt.Sprintf("/proc/%d/oom_score_adj", pid)
	raw, err := os.ReadFile(path) //nolint:gosec // The path is built from a numeric process ID.
	if v, perr := strconv.Atoi(strings.TrimSpace(string(raw))); err != nil || perr != nil || v >= workerOOMAdj {
		return
	}
	_ = os.WriteFile(path, []byte(strconv.Itoa(workerOOMAdj)), 0) // the process can end before the write
}

// guardOOM raises the workers' oom_score_adj on a timer, which covers every way a session starts and every helper it starts.
func guardOOM(ctx context.Context, sessions, watchdog string) {
	for {
		if permanent, err := permanentSessions(watchdog); err == nil { // an unreadable watchdog changes nothing
			for _, pid := range oomTargets(liveSessionProcs(sessions), permanent, processParents()) {
				raiseOOMScore(pid)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(oomEvery):
		}
	}
}
