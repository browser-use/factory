package alerts

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeProc writes /proc/<pid>/stat files: comm, session and tty_nr are what the watch reads.
func fakeProc(t *testing.T, procs map[int][3]string) string {
	dir := t.TempDir()
	for pid, p := range procs {
		d := filepath.Join(dir, strconv.Itoa(pid))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		stat := strconv.Itoa(pid) + " (" + p[0] + ") S 1 " + p[1] + " " + p[1] + " " + p[2] + " 0 0 0"
		if err := os.WriteFile(filepath.Join(d, "stat"), []byte(stat), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "self"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func journalLine(comm, msg string, at time.Time) string {
	b, _ := json.Marshal(map[string]string{"_COMM": comm, "MESSAGE": msg, "__REALTIME_TIMESTAMP": strconv.FormatInt(at.UnixMicro(), 10)})
	return string(b)
}

const pts3, pts300 = "34819", "35116" // pts/3 is major 136 minor 3; pts/300 is major 137 minor 44

func TestShellWatchFindsOnlyShellsOnPseudoTerminals(t *testing.T) {
	s := &ShellWatch{ShellConfig: ShellConfig{Proc: fakeProc(t, map[int][3]string{
		10: {"bash", "10", pts3},               // a person's shell
		11: {"bash", "11", "0"},                // a Bash tool call: no terminal
		12: {"claude", "12", pts3},             // a Claude session holds a terminal but is no shell
		13: {"my shell (x)", "13", pts3},       // comm with spaces and parentheses
		14: {"zsh", "14", pts300},              // a high pts number
		15: {"bash", "15", strconv.Itoa(1025)}, // tty1 (major 4): a console, not a pseudo-terminal
	})}}
	got := map[string]bool{}
	for _, sh := range s.terminalShells() {
		got[sh.comm+" "+sh.tty] = true
	}
	if len(got) != 2 || !got["bash pts/3"] || !got["zsh pts/300"] {
		t.Fatalf("want bash pts/3 and zsh pts/300, got %v", got)
	}
}

func TestJournalTerminalEvents(t *testing.T) {
	at := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	out := strings.Join([]string{
		journalLine("sudo", "operator : TTY=pts/31 ; PWD=/home/operator ; USER=root ; COMMAND=/usr/bin/grep -rIoE sk-ant-FAKE ~/.config", at),
		journalLine("sudo", "operator : PWD=/home/operator ; USER=root ; COMMAND=/usr/bin/true", at),                 // an automated session
		journalLine("sudo", "operator : PWD=/home/operator ; USER=root ; COMMAND=/bin/echo TTY=pts/9 ;", at),         // TTY only in the command
		`{"_COMM":"sudo","MESSAGE":"` + strings.Repeat("x", 2<<20) + `"}`,                                            // a line over any scanner limit
		journalLine("sudo", "pam_unix(sudo:session): session opened for user root(uid=0) by operator(uid=1000)", at), // no command
		journalLine("web-agent", `time=2000-01-01T00:00:00.000Z level=INFO msg="spawned persistent terminal" engine=web-terminal id=test-terminal-001 command="echo synthetic fixture"`, at),
		journalLine("web-agent", `level=INFO msg="Discovered an integration"`, at),
		"not json",
	}, "\n")
	ev := journalTerminalEvents([]byte(out), "web-agent")
	if len(ev) != 2 || ev[0].kind != "sudo" || ev[0].tty != "pts/31" || ev[1].kind != "web" || ev[1].id != "test-terminal-001" || !ev[0].at.Equal(at) {
		t.Fatalf("want one sudo from pts/31 and one web terminal, got %+v", ev)
	}
}

// One alert per shell session, sudo terminal and web terminal, with no command text; a second tick adds nothing.
func TestShellWatchRaisesOncePerSessionWithoutCommandText(t *testing.T) {
	now := time.Date(2026, 11, 27, 21, 5, 0, 0, time.UTC)
	db := filepath.Join(t.TempDir(), "tasks.db")
	reads := 0
	s := &ShellWatch{now: func() time.Time { return now }, since: now.Add(-time.Minute), ShellConfig: ShellConfig{Proc: fakeProc(t, map[int][3]string{10: {"bash", "10", pts3}}), Raise: shellTestRaise(db), Host: "host-a", WebComm: "web-agent", WebCause: "Web terminal %s at %s IST",
		Journal: func(context.Context, time.Time) ([]byte, error) {
			reads++
			return []byte(journalLine("sudo", "operator : TTY=pts/31 ; USER=root ; COMMAND=/usr/bin/cat /home/operator/.config/agent-settings/credentials.json sk-ant-FAKE", now) + "\n" +
				journalLine("web-agent", `msg="spawned persistent terminal" engine=web-terminal id=abc123`, now)), nil
		}}}
	s.Tick(context.Background())
	s.Tick(context.Background())
	raw, err := alertsJSON(db)
	if err != nil {
		t.Fatal(err)
	}
	var all []Alert
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || reads != 2 {
		t.Fatalf("want 3 alerts over two ticks, got %d: %s", len(all), raw)
	}
	for _, bad := range []string{"sk-ant", "credentials.json", "agent-settings", "bash works"} {
		if strings.Contains(string(raw), bad) {
			t.Fatalf("alert holds command text %q: %s", bad, raw)
		}
	}
}

// A failed alert write keeps the journal window, so the next tick raises it.
func TestShellWatchRetriesAfterAFailedAlert(t *testing.T) {
	now := time.Date(2026, 11, 27, 21, 5, 0, 0, time.UTC)
	dir := t.TempDir()
	db := filepath.Join(dir, "tasks.db")
	var asked []time.Time
	s := &ShellWatch{now: func() time.Time { return now }, since: now.Add(-time.Minute), ShellConfig: ShellConfig{Proc: fakeProc(t, nil), Raise: shellTestRaise(dir), Host: "host-a", WebComm: "web-agent", WebCause: "Web terminal %s at %s IST",
		Journal: func(_ context.Context, since time.Time) ([]byte, error) {
			asked = append(asked, since)
			return []byte(journalLine("sudo", "operator : TTY=pts/31 ; USER=root ; COMMAND=/usr/bin/id", now)), nil
		}}}
	s.Tick(context.Background())
	s.Raise = shellTestRaise(db)
	now = now.Add(shellWatchEvery)
	s.Tick(context.Background())
	if len(asked) != 2 || !asked[1].Equal(asked[0]) {
		t.Fatalf("want the same window read again after a failed alert, got %v", asked)
	}
	raw, err := alertsJSON(db)
	if err != nil || !strings.Contains(string(raw), "pts/31") {
		t.Fatalf("want the sudo alert on the retry, got %s %v", raw, err)
	}
}

// A history file written after the first look raises one alert: an interactive shell exited between /proc looks.
func TestShellWatchSeesAWrittenHistory(t *testing.T) {
	now := time.Date(2026, 11, 27, 21, 5, 0, 0, time.UTC)
	dir := t.TempDir()
	db, hist := filepath.Join(dir, "tasks.db"), filepath.Join(dir, ".bash_history")
	if err := os.WriteFile(hist, []byte("ls\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &ShellWatch{now: func() time.Time { return now }, since: now, ShellConfig: ShellConfig{Proc: fakeProc(t, nil), Raise: shellTestRaise(db), Host: "host-a", WebComm: "web-agent", WebCause: "Web terminal %s at %s IST",
		Histories: []string{hist, filepath.Join(dir, ".zsh_history")},
		Journal:   func(context.Context, time.Time) ([]byte, error) { return nil, nil }}}
	s.Tick(context.Background()) // first look: no alert
	s.Tick(context.Background())
	if err := os.WriteFile(hist, []byte("ls\ncat ~/.config/x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Tick(context.Background())
	s.Tick(context.Background())
	raw, err := alertsJSON(db)
	if err != nil {
		t.Fatal(err)
	}
	var all []Alert
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || !strings.Contains(all[0].Title, ".bash_history") || strings.Contains(string(raw), "cat ~/.config") {
		t.Fatalf("want one history alert without its lines, got %s", raw)
	}
}

// A shell on a Claude background session's terminal is the factory's own: the leader, its terminal host and the daemon all
// run the claude binary, and the daemon's parent is init. Processes merely named claude, a chain not rooted at init, and claude
// run from a person's login shell all still alert.
func TestShellWatchSkipsClaudeBackgroundSessions(t *testing.T) {
	const claude = "/opt/fixture/claude"
	proc := fakeProc(t, map[int][3]string{
		19: {"claude", "19", "0"},    // claude daemon run, child of init
		20: {"claude", "20", "0"},    // claude bg-pty-host
		21: {"claude", "21", pts3},   // claude bg-spare, session leader on the terminal
		22: {"sh", "21", pts3},       // its tool shell: skipped
		30: {"bash", "30", pts300},   // a person's login shell
		31: {"claude", "30", pts300}, // claude run from it
		32: {"sh", "30", pts300},     // claude's tool shell: same session as the login shell
		40: {"claude", "40", "0"},    // renamed to claude, not the binary
		41: {"claude", "41", pts3},   // renamed leader
		42: {"bash", "41", pts3},     // alerts
		50: {"bash", "50", "0"},      // a person's process that runs the real claude chain below it
		51: {"claude", "51", "0"},
		52: {"claude", "52", "0"},
		53: {"claude", "53", pts3},
		54: {"sh", "53", pts3}, // alerts: the daemon is not a child of init
	})
	link := func(pid, ppid int, exe string) {
		d := filepath.Join(proc, strconv.Itoa(pid))
		raw, err := os.ReadFile(filepath.Join(d, "stat"))
		if err != nil {
			t.Fatal(err)
		}
		f := strings.SplitN(string(raw), ") S 1 ", 2)
		if err := os.WriteFile(filepath.Join(d, "stat"), []byte(f[0]+") S "+strconv.Itoa(ppid)+" "+f[1]), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(exe, filepath.Join(d, "exe")); err != nil {
			t.Fatal(err)
		}
	}
	link(19, 1, claude)
	link(20, 19, claude)
	link(21, 20, claude)
	link(31, 30, claude)
	link(40, 1, "/usr/bin/python3")
	link(41, 40, "/usr/bin/python3")
	link(51, 50, claude)
	link(52, 51, claude)
	link(53, 52, claude)
	s := &ShellWatch{ShellConfig: ShellConfig{Proc: proc, WorkerExe: claude}}
	got := map[int]bool{}
	for _, sh := range s.terminalShells() {
		got[sh.pid] = true
	}
	if len(got) != 4 || !got[30] || !got[32] || !got[42] || !got[54] {
		t.Fatalf("want shells 30, 32, 42 and 54, got %v", got)
	}
}

func shellTestRaise(path string) func(context.Context, string, string, string) bool {
	return func(ctx context.Context, key, title, cause string) bool {
		return testPolicy.RaiseOnceClosed(ctx, path, key, "Terminal watch", title, cause, "Evidence=https://example.com")
	}
}

// alertsJSON is every alert in the database at path, as JSON.
func alertsJSON(path string) ([]byte, error) {
	all, err := Latest(context.Background(), path)
	if err != nil {
		return nil, err
	}
	return json.Marshal(all)
}
