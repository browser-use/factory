package frontdesk

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func pidRuns(pid int) bool {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	_, after, _ := strings.Cut(string(raw), ") ")
	return !strings.HasPrefix(after, "Z")
}

// start runs a script and returns its pid and the first line it prints, which it prints once it is ready.
func startScript(t *testing.T, script string, group bool) (int, string) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: group}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	go cmd.Wait() // reaps it, so a stopped child is gone rather than a zombie
	return cmd.Process.Pid, strings.TrimSpace(line)
}

// A plain child ends, one ignoring SIGTERM is killed, so is a group member ignoring it after its leader has gone, and a
// process that has left the family, as the Claude daemon does, stays.
func TestStopChildren(t *testing.T) {
	plain, _ := startScript(t, "echo ready; exec sleep 100", false)
	stubborn, _ := startScript(t, "trap '' TERM; echo ready; while :; do sleep 1; done", false)
	leader, line := startScript(t, "(trap '' TERM; while :; do sleep 1; done) & echo $!; wait", true)
	member, err := strconv.Atoi(line)
	if err != nil {
		t.Fatal(err)
	}
	_, line = startScript(t, "setsid sleep 100 >/dev/null 2>&1 & echo $!", false)
	daemon, err := strconv.Atoi(line)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Kill(daemon, syscall.SIGKILL)

	stopChildren(context.Background(), time.Second, 0)
	time.Sleep(200 * time.Millisecond)

	for name, pid := range map[string]int{"plain": plain, "stubborn": stubborn, "group leader": leader, "group member": member} {
		if pidRuns(pid) {
			t.Errorf("%s child %d still runs", name, pid)
		}
	}
	if !pidRuns(daemon) {
		t.Errorf("the detached process %d was stopped", daemon)
	}
}
