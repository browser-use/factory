package frontdesk

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Chat backup: every hour each Claude transcript on this VM that changed is copied to R2, gzipped, one object per file,
// replaced when it changes and kept when its source is deleted. Sub-agent transcripts and saved tool output aren't
// copied: a resume reads neither, since the transcript holds each sub-agent's answer and a preview of each long output. It only reads the source files. A copy leaves
// out the lines and the field below, which `claude --resume` doesn't use and which are most of a transcript's compressed size. Line types it doesn't know are kept.

const (
	backupEvery     = time.Hour
	backupTimeout   = 30 * time.Minute
	chatBackupStale = 3 * time.Hour
)

var chatBackupDropped = map[string]bool{
	"api-request-blob": true, "api-request": true, "api-request-shape": true, "queue-operation": true, "file-history-snapshot": true,
}

// chatBackupLine is the line as it is backed up, or false for a line left out. Only the field's own bytes are cut, so the
// rest of the line stays exactly as Claude wrote it. A line that doesn't parse is kept as it is.
func chatBackupLine(line []byte) ([]byte, bool) {
	if !json.Valid(line) {
		return line, true
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return line, true
	}
	cutFrom, cutTo := int64(-1), int64(-1)
	for first := true; dec.More(); first = false {
		from := dec.InputOffset()
		key, err := dec.Token()
		if err != nil {
			return line, true
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return line, true
		}
		switch key {
		case "type":
			var typ string
			if json.Unmarshal(value, &typ) == nil && chatBackupDropped[typ] {
				return nil, false
			}
		case "toolUseResult":
			cutFrom, cutTo = from, dec.InputOffset()
			if first { // no comma before it, so the one after it goes
				cutTo += int64(bytes.IndexByte(line[cutTo:], ',') + 1)
			}
		}
	}
	if cutFrom < 0 {
		return line, true
	}
	return append(line[:cutFrom:cutFrom], line[cutTo:]...), true
}

// chatBackupCopy gzips the complete lines in the first size bytes of a file: a line still being appended is left for
// the next run, which sees the file changed.
func chatBackupCopy(path string, size int64) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // The transcript path comes from the configured projects directory.
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	r := bufio.NewReaderSize(io.LimitReader(f, size), 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if kept, ok := chatBackupLine(line); ok {
			if _, err := gz.Write(kept); err != nil {
				return nil, err
			}
		}
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type chatFile struct {
	Size    int64 `json:"size"`
	ModTime int64 `json:"mod_time"`
}

// runChatBackup copies what changed, one file at a time, and marks last-ok only if every copy succeeded.
func runChatBackup(projects, state string, blobs blobStore, out io.Writer) error {
	started := time.Now()
	lock, err := lockBackupState(state)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	statePath := filepath.Join(state, "state.json")
	saved := map[string]chatFile{}
	if raw, err := os.ReadFile(statePath); err == nil { //nolint:gosec // The backup cursor path comes from the operator state directory.
		if err := json.Unmarshal(raw, &saved); err != nil {
			return fmt.Errorf("read %s: %w", statePath, err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	paths, err := filepath.Glob(filepath.Join(projects, "*", "*.jsonl"))
	if err != nil {
		return err
	}
	if len(paths) == 0 { // not a success: the alert must not stay quiet if the transcripts have moved
		return fmt.Errorf("no transcripts in %s", projects)
	}
	var copied, sent int64
	var failed []string
	for _, path := range paths {
		project, err := os.Lstat(filepath.Dir(path))
		if err != nil || !project.IsDir() {
			continue
		}
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() || notesSecret(fi.Name()) {
			continue // deleted since the listing; its copy stays
		}
		key := "chat-backup/" + filepath.Base(filepath.Dir(path)) + "/" + filepath.Base(path) + ".gz"
		now := chatFile{Size: fi.Size(), ModTime: fi.ModTime().UnixNano()}
		if saved[key] == now {
			continue
		}
		data, err := chatBackupCopy(path, fi.Size())
		if err == nil {
			err = blobs.put(key, data, "application/gzip")
		}
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", key, err))
			continue
		}
		copied++
		sent += int64(len(data))
		saved[key] = now
		raw, err := json.Marshal(saved)
		if err != nil {
			return err
		}
		if err := writeFileAtomic(statePath, raw); err != nil {
			return err
		}
	}
	summary := fmt.Sprintf("copied %d of %d transcripts, %d bytes, in %s", copied, len(paths), sent, time.Since(started).Round(time.Millisecond))
	if len(failed) > 0 {
		return fmt.Errorf("%s; %d copies failed: %s", summary, len(failed), strings.Join(failed, "; "))
	}
	// marked before printing: a run left going by a service restart dies of SIGPIPE when it writes to the closed pipe
	if err := os.WriteFile(filepath.Join(state, "last-ok"), nil, 0o600); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, summary)
	return nil
}

// lockBackupState makes the state folder and holds its lock, so a run left going by a service restart keeps a second run
// from starting beside it until it ends.
func lockBackupState(state string) (*os.File, error) {
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(state, "lock"), os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // The lock path comes from the operator backup state directory.
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("another run is still going: %w", err)
	}
	return lock, nil
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// backupLoop runs a backup job (the service command of its name) once in every clock hour, at low priority, so the VM's sessions go first. Each run is its own transient systemd unit (factory-<name>), not a child
// of the service, so a service restart, which stops the service's children, leaves it going: the next start waits for it
// and counts it by whether it marked last-ok. A start skips the job when a run that began this hour has succeeded
// (lastGoodStart), so a restart doesn't send the changed files again: the service restarts dozens of times a day. A copy is either in R2 and saved, or done again by the next run. A good run marks last-ok in the job's state folder. With alertAfter
// set, it raises an alert after that many failed runs in a row (counted in the state folder, see backupFails, and in
// memory if that can't be written), which closes after a good run; otherwise when no run has succeeded for stale, which
// closes once last-ok is fresher than that.
type backupLoop struct {
	name          string
	alertAfter    int
	fails         int
	unsaved       bool // the last count couldn't be written, so only memory has it
	stale         time.Duration
	title, cause  string
	state, alerts string
	now           func() time.Time
	run           func(ctx context.Context) ([]byte, error)
}

func newBackupLoop(home, name string, alertAfter int, stale time.Duration, title, cause string) *backupLoop {
	return &backupLoop{
		name: name, alertAfter: alertAfter, stale: stale, title: title, cause: cause,
		state: filepath.Join(home, ".local", "state", name), alerts: tasksDB(home), now: time.Now,
		run: func(ctx context.Context) ([]byte, error) {
			unit := "factory-" + name
			running := func() (time.Time, bool) {
				if exec.CommandContext(ctx, "systemctl", "--user", "--quiet", "is-active", unit).Run() != nil { //nolint:gosec // The unit name is fixed.
					return time.Time{}, false
				}
				out, _ := exec.CommandContext(ctx, "systemctl", "--user", "show", unit, "--timestamp=unix", "--value", "-p", "ActiveEnterTimestamp").Output() //nolint:gosec // The unit name is fixed.
				sec, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(string(out)), "@"), 10, 64)
				if err != nil {
					return time.Now(), true // unknown start: only a mark from now on counts
				}
				return time.Unix(sec, 0), true
			}
			if out, waited, err := waitForEarlierRun(ctx, running, filepath.Join(home, ".local", "state", name, "last-ok"), 10*time.Second); waited {
				return out, err
			}
			// marked only when a run starts here, so a run waited for above keeps its own start; a run whose start can't
			// be marked doesn't start (a stale mark could let a restart skip it), and counts as a failure
			if err := os.WriteFile(filepath.Join(home, ".local", "state", name, "started"), nil, 0o600); err != nil {
				return nil, fmt.Errorf("mark the start: %w", err)
			}
			cmd := exec.CommandContext(ctx, "systemd-run", "--user", "--quiet", "--collect", "--wait", "--pipe", "--unit="+unit, //nolint:gosec // The backup executable path comes from the operator home.
				"-p", "Nice=19", "-p", "IOSchedulingClass=idle", "-p", fmt.Sprintf("RuntimeMaxSec=%d", int(backupTimeout.Seconds())),
				"-E", "GOMAXPROCS=1", filepath.Join(home, ".local", "bin", "frontdesk-service"), name)
			return cmd.CombinedOutput()
		},
	}
}

// waitForEarlierRun waits for a run a service restart left going, if there is one (waited), and reports it: a good run
// marks last-ok as it ends, so a mark at or after the run's start (whole seconds, as systemd gives it) is its success.
// Its output went to the journal (journalctl --user -u factory-<name>).
func waitForEarlierRun(ctx context.Context, running func() (time.Time, bool), lastOK string, poll time.Duration) (out []byte, waited bool, err error) {
	started, ok := running()
	if !ok {
		return nil, false, nil
	}
	for ; ok; _, ok = running() {
		select {
		case <-ctx.Done():
			return nil, true, fmt.Errorf("the run from before the restart is still going: %w", ctx.Err())
		case <-time.After(poll):
		}
	}
	if fi, err := os.Stat(lastOK); err == nil && !fi.ModTime().Before(started) {
		return []byte("the run from before the restart finished"), true, nil
	}
	return nil, true, errors.New("the run from before the restart failed (journalctl --user -u for its output)")
}

func newChatBackupLoop(home string) *backupLoop {
	return newBackupLoop(home, "chat-backup", 0, chatBackupStale, "Chat backup to R2 has not succeeded for over 3 hours",
		"The Claude transcripts on this VM are not reaching R2; sessions are unaffected. The service retries every hour and this closes after a good run.")
}

// lastOK is the zero time when there is no mark, which counts as stale.
func (b *backupLoop) lastOK() time.Time {
	if fi, err := os.Stat(filepath.Join(b.state, "last-ok")); err == nil {
		return fi.ModTime()
	}
	return time.Time{}
}

// lastGoodStart is when the last run the loop started began, if it has since succeeded; otherwise the zero time. A run
// still going, failed or stopped doesn't count, so a start runs the job, or waits for the one still going. The start, not
// the end, counts: a run from 09:59 to 10:01 is the 09:00 backup.
func (b *backupLoop) lastGoodStart() time.Time {
	fi, err := os.Stat(filepath.Join(b.state, "started"))
	if err != nil || b.lastOK().Before(fi.ModTime()) {
		return time.Time{}
	}
	return fi.ModTime()
}

// prepare reads the failure count and gives a first install a mark an hour old: the first run starts now, and a run
// that keeps failing raises the alert in time, however often the service restarts meanwhile.
func (b *backupLoop) prepare() {
	b.fails = backupFails(b.state)
	okFile := filepath.Join(b.state, "last-ok")
	if _, err := os.Stat(okFile); !os.IsNotExist(err) {
		return
	}
	err := os.MkdirAll(b.state, 0o700)
	if err == nil {
		err = os.WriteFile(okFile, nil, 0o600)
	}
	if err == nil {
		old := b.now().Add(-backupEvery)
		err = os.Chtimes(okFile, old, old)
	}
	if err != nil {
		slog.Error(fmt.Sprintf("%s: %v", b.name, err))
	}
}

func (b *backupLoop) follow(ctx context.Context) {
	b.prepare()
	tried := b.lastGoodStart()
	tick := time.NewTicker(5 * time.Minute)
	defer tick.Stop()
	for {
		tried = b.step(ctx, tried)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// step runs the job once in each clock hour, then raises the alert if due.
func (b *backupLoop) step(ctx context.Context, tried time.Time) time.Time {
	if b.fails > 0 && !b.unsaved && succeededSince(b.state) {
		b.fails = 0 // a run outside the loop, such as one by hand, succeeded since: the alert's check closed it, so don't raise it again
	}
	now := b.now()
	hour := now.Truncate(backupEvery)
	if tried.Before(hour) {
		tried = now
		runCtx, cancel := context.WithTimeout(ctx, backupTimeout+time.Minute) // the unit's own limit comes first
		output, err := b.run(runCtx)
		cancel()
		line := fmt.Sprintf("%s IST %s", now.In(ist).Format("2006-01-02 15:04"), strings.TrimSpace(string(output)))
		var exit *exec.ExitError
		switch {
		case errors.As(err, &exit) && exit.Sys().(syscall.WaitStatus).Signal() == syscall.SIGTERM:
			line += " (stopped with the service; not a failure)" // the next start runs it again
		case err != nil:
			line += fmt.Sprintf(" (%v)", err)
			b.fails++
		default:
			b.fails = 0
		}
		err = os.WriteFile(filepath.Join(b.state, "failures"), []byte(strconv.Itoa(b.fails)), 0o600)
		if b.unsaved = err != nil; b.unsaved {
			slog.Error(fmt.Sprintf("%s: %v", b.name, err))
		}
		if f, err := os.OpenFile(filepath.Join(b.state, "runs.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			_, _ = fmt.Fprintln(f, line)
			_ = f.Close()
		}
	}
	if (b.alertAfter > 0 && b.fails >= b.alertAfter) || (b.alertAfter == 0 && b.now().Sub(b.lastOK()) > b.stale) {
		args := []string{"raise", "--key", b.name + ":stale", "--title", b.title, "--source", "Front desk service", "--cause", b.cause,
			"--link", "Front desk=" + frontDeskPage,
			"--check", alertCheckCommand("fresh", filepath.Join(b.state, "last-ok"), fmt.Sprint(int(b.stale.Seconds())))}
		if b.alertAfter > 0 {
			args[len(args)-1] = alertCheckCommand("backup-ok", b.state)
		}
		if logFile := filepath.Join(b.state, "runs.log"); fileExists(logFile) { // a state folder it can't write must still alert
			args = append(args, "--log", logFile)
		}
		if err := runAlertCommand(ctx, b.alerts, args, io.Discard); err != nil {
			slog.Error(fmt.Sprintf("%s alert: %v", b.name, err))
		}
	}
	return tried
}

// backupFails is the count of failed runs in a row saved in a backup state folder. A last-ok newer than the count means
// a run succeeded after it, so none, even if the service stopped before writing 0.
func backupFails(state string) int {
	if succeededSince(state) {
		return 0
	}
	raw, err := os.ReadFile(filepath.Join(state, "failures")) //nolint:gosec // The path comes from the operator state directory.
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	return n
}

// succeededSince says whether last-ok is newer than the saved failure count: a run succeeded after the last one counted.
func succeededSince(state string) bool {
	fails, err := os.Stat(filepath.Join(state, "failures"))
	if err != nil {
		return false
	}
	ok, err := os.Stat(filepath.Join(state, "last-ok"))
	return err == nil && ok.ModTime().After(fails.ModTime())
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
