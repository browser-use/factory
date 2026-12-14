package alerts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ShellWatch detects interactive shells, journal events and writes to shell histories.
// Alerts never include a command line, which may hold a secret.
type ShellConfig struct {
	Proc, WorkerExe, Host, WebComm, WebCause string
	Raise                                    func(context.Context, string, string, string) bool
	Histories                                []string
	Journal                                  func(context.Context, time.Time) ([]byte, error)
}

type ShellWatch struct {
	ShellConfig
	now   func() time.Time
	since time.Time         // start of the last journal read
	seen  map[string]string // each history file's size and time when first looked at, or after its last alert
}

// shellWatchEvery is short so a brief terminal session without sudo is still seen: reading /proc and a few journal lines
// costs milliseconds. A session shorter than this that runs no sudo can still slip through.
const shellWatchEvery = 5 * time.Second

func NewShellWatch(config ShellConfig) *ShellWatch {
	return &ShellWatch{ShellConfig: config, now: time.Now}
}

func (s *ShellWatch) Run(ctx context.Context) {
	s.since = s.now()
	for {
		s.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(shellWatchEvery):
		}
	}
}

func (s *ShellWatch) Tick(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	ok := true // every alert written: else the journal is read again from the same point next tick
	for _, sh := range s.terminalShells() {
		day := s.now().In(ist).Format("2006-01-02")
		ok = s.Raise(ctx, "shell-watch:shell:"+strconv.Itoa(sh.session)+":"+day, "Interactive shell on "+s.Host+": "+sh.tty,
			fmt.Sprintf("A %s shell (process %d, session %d) is running on terminal %s. The factory's sessions never use a terminal, so this is a person or an intruder. Check `ps -t %s` and who opened it; nothing was stopped.",
				sh.comm, sh.pid, sh.session, sh.tty, strings.TrimPrefix(sh.tty, "/dev/"))) && ok
	}
	ok = s.historyWritten(ctx) && ok
	start := s.now()
	out, err := s.Journal(ctx, s.since.Add(-time.Second)) // one second of overlap: the alert keys make a repeat a no-op
	if err != nil {
		slog.Error(fmt.Sprintf("shell watch: journal: %v", err))
		return // the next tick reads from the same point
	}
	for _, e := range journalTerminalEvents(out, s.WebComm) {
		day := e.at.In(ist).Format("2006-01-02")
		switch e.kind {
		case "sudo":
			ok = s.Raise(ctx, "shell-watch:sudo:"+e.tty+":"+day, "sudo from a terminal on "+s.Host+": "+e.tty,
				fmt.Sprintf("sudo ran from terminal %s at %s IST. The factory's sessions run sudo without a terminal, so this is a person or an intruder. Read the lines with `journalctl _COMM=sudo --since '%s'`; nothing was stopped.",
					e.tty, e.at.In(ist).Format("15:04:05"), e.at.UTC().Format("2006-01-02 15:04:05 UTC"))) && ok
		case "web":
			ok = s.Raise(ctx, "shell-watch:web:"+e.id+":"+day, "Web terminal opened on "+s.Host,
				fmt.Sprintf(s.WebCause,
					e.id, e.at.In(ist).Format("15:04:05"))) && ok
		}
	}
	if ok {
		s.since = start
	}
}

// historyWritten raises an alert for each history file whose size or time changed since the watch first looked at it, and
// says whether every alert was written; a file it can't read counts as unchanged.
func (s *ShellWatch) historyWritten(ctx context.Context) bool {
	if s.seen == nil {
		s.seen = map[string]string{}
	}
	ok := true
	for _, h := range s.Histories {
		now := ""
		if info, err := os.Stat(h); err == nil {
			now = fmt.Sprintf("%d %d", info.Size(), info.ModTime().UnixNano())
		}
		was, known := s.seen[h]
		if !known || was == now {
			s.seen[h] = now
			continue
		}
		sum := sha256.Sum256([]byte(h + " " + now))
		if s.Raise(ctx, "shell-watch:history:"+hex.EncodeToString(sum[:8]), "Shell history written on "+s.Host+": "+filepath.Base(h),
			fmt.Sprintf("%s changed at %s IST: an interactive shell exited. The factory's sessions never run one, so this is a person or an intruder, even if no terminal was seen. Read the new lines at its end; nothing was stopped.",
				h, s.now().In(ist).Format("2 Jan 15:04:05"))) {
			s.seen[h] = now
		} else {
			ok = false // tried again next tick
		}
	}
	return ok
}

type terminalShell struct {
	pid, session int
	comm, tty    string
}

var shellNames = map[string]bool{"bash": true, "sh": true, "dash": true, "zsh": true, "fish": true, "ksh": true, "tcsh": true, "csh": true}

// terminalShells lists shells whose controlling terminal is a pseudo-terminal (major 136-143), read from /proc/<pid>/stat.
func (s *ShellWatch) terminalShells() []terminalShell {
	dirs, _ := os.ReadDir(s.Proc)
	var out []terminalShell
	for _, d := range dirs {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.Proc, d.Name(), "stat"))
		if err != nil {
			continue // gone already
		}
		comm, _, session, tty, ok := parseProcStat(raw)
		if !ok || !shellNames[comm] || s.workerSession(session) {
			continue
		}
		major := (tty >> 8) & 0xfff
		if major < 136 || major > 143 {
			continue
		}
		minor := (tty & 0xff) | ((tty >> 12) & 0xfff00)
		n := (major-136)*256 + minor
		out = append(out, terminalShell{pid: pid, session: session, comm: comm, tty: "pts/" + strconv.Itoa(n)})
	}
	return out
}

// workerSession recognizes the worker executable as the session leader, its terminal host, and its daemon (a child of init).
// It uses the real executable, not comm or argv. A worker launched from an interactive login shell still alerts.
func (s *ShellWatch) workerSession(session int) bool {
	pid := session
	for range 3 { // leader, terminal host, daemon
		exe, err := os.Readlink(filepath.Join(s.Proc, strconv.Itoa(pid), "exe"))
		// a running process whose binary was replaced by an update reads "<path> (deleted)"; the path is root-owned
		if err != nil || s.WorkerExe == "" || strings.TrimSuffix(exe, " (deleted)") != s.WorkerExe {
			return false
		}
		raw, err := os.ReadFile(filepath.Join(s.Proc, strconv.Itoa(pid), "stat"))
		if err != nil {
			return false
		}
		_, ppid, _, _, ok := parseProcStat(raw)
		if !ok {
			return false
		}
		pid = ppid
	}
	return pid == 1
}

// parseProcStat reads comm, ppid, session and tty_nr from /proc/<pid>/stat; comm is in parentheses and may hold spaces.
func parseProcStat(raw []byte) (comm string, ppid, session, tty int, ok bool) {
	open, end := bytes.IndexByte(raw, '('), bytes.LastIndexByte(raw, ')')
	if open < 0 || end < open {
		return "", 0, 0, 0, false
	}
	f := strings.Fields(string(raw[end+1:])) // state ppid pgrp session tty_nr ...
	if len(f) < 5 {
		return "", 0, 0, 0, false
	}
	ppid, err0 := strconv.Atoi(f[1])
	session, err1 := strconv.Atoi(f[3])
	tty, err2 := strconv.Atoi(f[4])
	return string(raw[open+1 : end]), ppid, session, tty, err0 == nil && err1 == nil && err2 == nil
}

type terminalEvent struct {
	kind, tty, id string
	at            time.Time
}

var (
	sudoTTY      = regexp.MustCompile(`^\s*\S+ : TTY=(pts/[0-9]{1,5}) ;`) // sudo's own field, right after the user, never the command's text
	webTerminal  = regexp.MustCompile(`spawned persistent terminal\b.*\bid=([A-Za-z0-9_-]{1,64})\b`)
	journalField = func(m map[string]any, k string) string { v, _ := m[k].(string); return v }
)

// journalTerminalEvents reads journalctl's JSON lines: sudo commands run from a pseudo-terminal, and terminals a web agent started.
// Lines have no length limit, so one huge line can't hide the ones after it.
func journalTerminalEvents(out []byte, webComm string) []terminalEvent {
	var events []terminalEvent
	for line := range bytes.SplitSeq(out, []byte("\n")) {
		var m map[string]any
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		us, err := strconv.ParseInt(journalField(m, "__REALTIME_TIMESTAMP"), 10, 64)
		if err != nil {
			continue
		}
		at, msg := time.UnixMicro(us), journalField(m, "MESSAGE")
		switch journalField(m, "_COMM") {
		case "sudo":
			if t := sudoTTY.FindStringSubmatch(msg); t != nil && strings.Contains(msg, "COMMAND=") {
				events = append(events, terminalEvent{kind: "sudo", tty: t[1], at: at})
			}
		case webComm:
			if t := webTerminal.FindStringSubmatch(msg); t != nil {
				events = append(events, terminalEvent{kind: "web", id: t[1], at: at})
			}
		}
	}
	return events
}
