package frontdesk

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// maxChildren is far above normal: the service normally runs only a handful of children.
const maxChildren = 30

// watchChildren checks the service's child processes every minute. Too many raises an alert; a count within the limit
// marks okFile, which the alert's check reads, so the alert closes only once the count has really come down.
func watchChildren(ctx context.Context, alerts, okFile string) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		n, err := countChildren(context.WithoutCancel(ctx))
		if err == nil {
			err = recordChildren(ctx, n, alerts, okFile)
		}
		if err != nil {
			slog.Error(fmt.Sprintf("child processes: %v", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func countChildren(ctx context.Context) (int, error) {
	// pgrep exits 1 when it counts none, so its answer is what it printed
	out, err := exec.CommandContext(ctx, "pgrep", "-c", "-P", strconv.Itoa(os.Getpid())).Output() //nolint:gosec // The pgrep argument is the current process ID.
	n, parseErr := strconv.Atoi(strings.TrimSpace(string(out)))
	if parseErr != nil {
		return 0, fmt.Errorf("pgrep: %v", err) //nolint:errorlint // err is nil when pgrep printed something unparsable; keep the text
	}
	return n, nil
}

func recordChildren(ctx context.Context, n int, alerts, okFile string) error {
	if n <= maxChildren {
		return os.WriteFile(okFile, nil, 0o644)
	}
	_ = os.Remove(okFile) // only a count within the limit after this can close the alert
	return runAlertCommand(ctx, alerts, []string{"raise", "--key", "frontdesk:children",
		"--title", "Front desk service has too many child processes on factory-host", "--source", "Front desk service",
		"--cause", fmt.Sprintf("%d child processes, limit %d: something is starting them without a limit, and it can overload the VM. Nothing stops them automatically; look with ps --ppid and journalctl --user -u factory-frontdesk.", n, maxChildren),
		"--link", "Front desk=" + frontDeskPage,
		"--check", alertCheckCommand("fresh", okFile, "90")}, io.Discard)
}

// stopChildren ends what the service is running as it stops, and whatever a side chat started in its process group: their
// time limits live in this process, so a child left behind by a restart would have none. Only direct children are told; the
// Claude daemon has left the family, so it and its sessions stay (the unit's KillMode=process). Any child still there after
// wait is killed, and so is the rest of each group, which can outlive its leader.
func stopChildren(ctx context.Context, wait time.Duration, successor int) {
	stopProcesses(wait, func() []int { return childPIDs(ctx, successor) })
}

func stopSideChats(ctx context.Context, wait time.Duration, successor int) {
	sideChatLaunch.Lock()
	defer sideChatLaunch.Unlock()
	stopProcesses(wait, func() []int {
		return slices.DeleteFunc(childPIDs(ctx, successor), func(pid int) bool {
			group, err := syscall.Getpgid(pid)
			return err != nil || group != pid
		})
	})
}

func stopProcesses(wait time.Duration, children func() []int) {
	groups := signalChildren(children(), syscall.SIGTERM)
	for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if len(children()) == 0 {
			break
		}
	}
	signalChildren(children(), syscall.SIGKILL)
	for _, g := range groups {
		_ = syscall.Kill(-g, syscall.SIGKILL)
	}
}

func childPIDs(ctx context.Context, successor int) []int {
	// pgrep exits 1 when it finds none, so its answer is what it printed
	out, _ := exec.CommandContext(ctx, "pgrep", "-P", strconv.Itoa(os.Getpid())).Output() //nolint:gosec // The pgrep argument is the current process ID.
	var pids []int
	for _, field := range strings.Fields(string(out)) {
		pid, err := strconv.Atoi(field)
		if err == nil && pid != successor {
			pids = append(pids, pid)
		}
	}
	return pids
}

// signalChildren signals each child, with its group if it leads one (like a side chat), and returns those groups.
func signalChildren(pids []int, sig syscall.Signal) []int {
	var groups []int
	for _, pid := range pids {
		if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
			groups = append(groups, pid)
			pid = -pid
		}
		_ = syscall.Kill(pid, sig)
	}
	return groups
}
