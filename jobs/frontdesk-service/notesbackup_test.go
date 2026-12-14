package frontdesk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// countingBlobs records puts and can fail them.
type countingBlobs struct {
	dirBlobs
	mu       sync.Mutex
	puts     []string
	fail     bool
	inFlight int
	most     int // the most puts in flight at once
}

func (c *countingBlobs) put(key string, data []byte, typ string) error {
	if c.fail {
		return errors.New("r2 down")
	}
	c.mu.Lock()
	c.puts = append(c.puts, key)
	c.inFlight++
	c.most = max(c.most, c.inFlight)
	c.mu.Unlock()
	time.Sleep(time.Millisecond) // long enough for the next upload to start alongside
	defer func() { c.mu.Lock(); c.inFlight--; c.mu.Unlock() }()
	return c.dirBlobs.put(key, data, typ)
}

func (c *countingBlobs) serve(w http.ResponseWriter, r *http.Request, key string) bool {
	return c.dirBlobs.serve(w, r, key)
}

func readTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil || !fi.Mode().IsRegular() {
			return err
		}
		data, err := os.ReadFile(p)
		rel, _ := filepath.Rel(root, p)
		out[rel] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNotesBackupAndRestore(t *testing.T) {
	dir := t.TempDir()
	notes, state := filepath.Join(dir, "notes"), filepath.Join(dir, "state")
	blobs := &countingBlobs{dirBlobs: dirBlobs(filepath.Join(dir, "blobs"))}
	write := func(rel, body string) {
		p := filepath.Join(notes, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.md", "one")
	write("task/notes.md", "two")
	write("task/copy.md", "one")
	write(".env", "SECRET=1")
	write("task/server.pem", "key")
	if err := os.Symlink("/etc", filepath.Join(notes, "link")); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 11, 9, 10, 20, 0, 0, time.UTC)
	if err := runNotesBackup([]backupRoot{{name: "factory-notes", dir: notes, required: true}}, state, blobs, t0, io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(blobs.puts) != 3 { // two distinct contents and the manifest
		t.Fatalf("puts: %v", blobs.puts)
	}
	want1 := map[string]string{"factory-notes/a.md": "one", "factory-notes/task/notes.md": "two", "factory-notes/task/copy.md": "one"}

	// an hour later only the changed file goes, and a failed run writes nothing and marks nothing
	write("task/notes.md", "three")
	blobs.puts, blobs.fail = nil, true
	if err := runNotesBackup([]backupRoot{{name: "factory-notes", dir: notes, required: true}}, state, blobs, t0.Add(time.Hour), io.Discard); err == nil {
		t.Fatal("a failed upload is a failed run")
	}
	blobs.fail = false
	os.Remove(filepath.Join(state, "last-ok"))
	if err := runNotesBackup([]backupRoot{{name: "factory-notes", dir: notes, required: true}}, state, blobs, t0.Add(time.Hour), io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(blobs.puts) != 2 || !strings.HasPrefix(blobs.puts[0], notesBlobs) {
		t.Fatalf("puts: %v", blobs.puts)
	}
	if _, err := os.Stat(filepath.Join(state, "last-ok")); err != nil {
		t.Fatal("no last-ok after a good run")
	}

	now := t0.Add(time.Hour + 5*time.Minute)
	restore := func(at, out string) error {
		args := []string{"-o", out}
		if at != "" {
			args = append(args, "-at", at)
		}
		return runNotesRestore(blobs, args, now, io.Discard)
	}
	if err := restore("", filepath.Join(dir, "now")); err != nil {
		t.Fatal(err)
	}
	if got := readTree(t, filepath.Join(dir, "now")); len(got) != 3 || got["factory-notes/task/notes.md"] != "three" {
		t.Fatalf("latest: %v", got)
	}
	if err := restore("2026-11-09T10:59:00Z", filepath.Join(dir, "then")); err != nil {
		t.Fatal(err)
	}
	if got := readTree(t, filepath.Join(dir, "then")); len(got) != 3 || got["factory-notes/task/notes.md"] != want1["factory-notes/task/notes.md"] {
		t.Fatalf("an hour ago: %v", got)
	}
	if err := restore("", notes); err == nil {
		t.Fatal("restored over a folder that exists")
	}
	if err := restore("2026-11-08T05:00:00Z", filepath.Join(dir, "old")); err == nil {
		t.Fatal("restored from before the kept day")
	}

	// a day on, the first hour and the blob only it named are gone; the rest stays
	later := t0.Add(27 * time.Hour)
	if err := runNotesBackup([]backupRoot{{name: "factory-notes", dir: notes, required: true}}, state, blobs, later, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := blobs.get(notesHourKey(t0)); !os.IsNotExist(err) {
		t.Fatal("old manifest kept")
	}
	if _, err := blobs.get(notesBlobs + sha256Hex("two")); !os.IsNotExist(err) {
		t.Fatal("old blob kept")
	}
	now = later
	if err := restore("", filepath.Join(dir, "later")); err != nil {
		t.Fatal(err)
	}
	if got := readTree(t, filepath.Join(dir, "later")); got["factory-notes/a.md"] != "one" || got["factory-notes/task/notes.md"] != "three" {
		t.Fatalf("after pruning: %v", got)
	}
}

func TestNotesBackupStep(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	now := start
	b := newNotesBackupLoop(dir)
	b.state, b.alerts, b.now = dir, filepath.Join(dir, "tasks.db"), func() time.Time { return now }
	b.run = func(context.Context) ([]byte, error) { return []byte("failed"), errors.New("exit 1") }
	alerted := func() bool {
		raw, err := alertsJSON(b.alerts)
		return err == nil && strings.Contains(string(raw), "notes-backup:stale")
	}
	b.prepare()
	tried := b.step(context.Background(), time.Time{}) // first failure
	for now = start.Add(5 * time.Minute); now.Before(start.Add(time.Hour)); now = now.Add(5 * time.Minute) {
		tried = b.step(context.Background(), tried)
	}
	if alerted() {
		t.Fatal("alert after one failure")
	}
	for ; now.Before(start.Add(time.Hour + 25*time.Minute)); now = now.Add(5 * time.Minute) {
		tried = b.step(context.Background(), tried) // second failure, then the alert
	}
	if !alerted() {
		t.Fatal("no alert after two failures")
	}
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// failManifest fails only manifest puts, and keepManifests ignores manifest deletes.
type pickyBlobs struct {
	countingBlobs
	failManifest, keepManifests bool
}

func (p *pickyBlobs) put(key string, data []byte, typ string) error {
	if p.failManifest && !strings.HasPrefix(key, notesBlobs) {
		return errors.New("r2 down")
	}
	return p.countingBlobs.put(key, data, typ)
}

func (p *pickyBlobs) remove(key string) {
	if p.keepManifests && !strings.HasPrefix(key, notesBlobs) {
		return
	}
	p.countingBlobs.remove(key)
}

func TestNotesBackupEdges(t *testing.T) {
	dir := t.TempDir()
	notes, state := filepath.Join(dir, "notes"), filepath.Join(dir, "state")
	blobs := &pickyBlobs{countingBlobs: countingBlobs{dirBlobs: dirBlobs(filepath.Join(dir, "blobs"))}}
	os.MkdirAll(notes, 0o755)
	f := filepath.Join(notes, "a.md")
	os.WriteFile(f, []byte("old"), 0o644)
	mt := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	os.Chtimes(f, mt, mt)
	t0 := time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC)
	run := func(at time.Time) error {
		return runNotesBackup([]backupRoot{{name: "factory-notes", dir: notes, required: true}}, state, blobs, at, io.Discard)
	}
	if err := run(t0); err != nil {
		t.Fatal(err)
	}
	// the same size and times, new content
	os.WriteFile(f, []byte("new"), 0o644)
	os.Chtimes(f, mt, mt)
	if err := run(t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := blobs.get(notesBlobs + sha256Hex("new")); err != nil {
		t.Fatal("a change with the same size and times was missed")
	}
	// a manifest that may have reached R2 keeps its blobs, even if its put reported failure
	os.WriteFile(f, []byte("newer"), 0o644)
	blobs.failManifest = true
	if err := run(t0.Add(24 * time.Hour)); err == nil {
		t.Fatal("a failed manifest is a failed run")
	}
	blobs.failManifest = false
	os.WriteFile(f, []byte("newest"), 0o644)
	if err := run(t0.Add(26 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := blobs.get(notesBlobs + sha256Hex("newer")); err != nil {
		t.Fatal("the blob of a counted manifest was removed")
	}
	// a manifest whose delete failed is never restored from
	blobs.keepManifests = true
	if err := run(t0.Add(52 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := blobs.get(notesHourKey(t0.Add(26 * time.Hour))); err != nil {
		t.Fatal("test setup: the old manifest should still be there")
	}
	err := runNotesRestore(blobs, []string{"-o", filepath.Join(dir, "r"), "-at", "2026-11-10T02:30:00Z"}, t0.Add(52*time.Hour), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "no backup") {
		t.Fatalf("restored from a manifest past the cutoff: %v", err)
	}
}

func TestNotesBackupAlertAfterDowntime(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().Add(-6 * time.Hour).Truncate(time.Hour) // file times are real: the clock must not run ahead of them
	b := newNotesBackupLoop(dir)
	b.state, b.alerts, b.now = dir, filepath.Join(dir, "tasks.db"), func() time.Time { return now }
	b.run = func(context.Context) ([]byte, error) { return nil, nil }
	b.prepare()
	b.step(context.Background(), time.Time{})
	// the service is down for hours, then one run fails
	now = now.Add(5 * time.Hour)
	b = newNotesBackupLoop(dir)
	b.state, b.alerts, b.now = dir, filepath.Join(dir, "tasks.db"), func() time.Time { return now }
	b.run = func(context.Context) ([]byte, error) { return []byte("failed"), errors.New("exit 1") }
	b.prepare()
	tried := b.step(context.Background(), time.Time{})
	if raw, _ := alertsJSON(b.alerts); strings.Contains(string(raw), "notes-backup:stale") {
		t.Fatal("alert after one failure")
	}
	// a restart between failures still counts them
	now = now.Add(time.Hour)
	b.fails = 0
	b.prepare()
	b.step(context.Background(), tried)
	if raw, _ := alertsJSON(b.alerts); !strings.Contains(string(raw), "notes-backup:stale") {
		t.Fatal("no alert after two failures across a restart")
	}
}

// A good run outside the loop (by hand) after two failures stops the alert coming back before the loop's next run.
func TestNotesBackupGoodRunByHandStopsTheAlert(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().Truncate(time.Hour)
	b := newNotesBackupLoop(dir)
	b.state, b.alerts, b.now = dir, filepath.Join(dir, "tasks.db"), func() time.Time { return now }
	b.run = func(context.Context) ([]byte, error) { return []byte("failed"), errors.New("exit 1") }
	b.prepare()
	tried := b.step(context.Background(), time.Time{})
	now = now.Add(time.Hour)
	tried = b.step(context.Background(), tried)
	if raw, _ := alertsJSON(b.alerts); !strings.Contains(string(raw), "notes-backup:stale") {
		t.Fatal("no alert after two failures")
	}
	earlier := time.Now().Add(-time.Minute) // file times are coarse: the count is made plainly older than the good run
	os.Chtimes(filepath.Join(dir, "failures"), earlier, earlier)
	os.WriteFile(filepath.Join(dir, "last-ok"), nil, 0o600)
	b.alerts = filepath.Join(dir, "after.db")
	now = now.Add(5 * time.Minute)
	b.step(context.Background(), tried)
	if raw, _ := alertsJSON(b.alerts); strings.Contains(string(raw), "notes-backup:stale") {
		t.Fatal("raised again after a good run by hand")
	}
	// the loop's next run fails: one failure after the good run, not three
	now = now.Add(time.Hour)
	b.step(context.Background(), tried)
	if b.fails != 1 || backupFails(dir) != 1 {
		t.Fatalf("a failure after a good run by hand counted %d (saved %d), want 1", b.fails, backupFails(dir))
	}
}

// A count that can't be written is kept in memory: an older saved count and a newer last-ok don't clear it.
func TestNotesBackupUnwritableCountStillAlerts(t *testing.T) {
	dir := t.TempDir()
	failures := filepath.Join(dir, "failures")
	os.Mkdir(failures, 0o700) // a folder in its place: the write fails even as root
	old := time.Now().Add(-time.Hour)
	os.Chtimes(failures, old, old)
	os.WriteFile(filepath.Join(dir, "last-ok"), nil, 0o600)
	now := time.Now().Truncate(time.Hour)
	b := newNotesBackupLoop(dir)
	b.state, b.alerts, b.now = dir, filepath.Join(dir, "tasks.db"), func() time.Time { return now }
	b.run = func(context.Context) ([]byte, error) { return nil, errors.New("failed") }
	b.prepare()
	tried := b.step(context.Background(), time.Time{})
	now = now.Add(5 * time.Minute)
	b.step(context.Background(), tried)
	now = now.Add(time.Hour)
	b.step(context.Background(), tried)
	if raw, _ := alertsJSON(b.alerts); b.fails != 2 || !strings.Contains(string(raw), "notes-backup:stale") {
		t.Fatalf("two failures with an unwritable count: %d, no alert", b.fails)
	}
}

func TestBackupFailsAndCheck(t *testing.T) {
	dir := t.TempDir()
	check := func() bool {
		over, err := runAlertCheck(dir, []string{"backup-ok", dir}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return over
	}
	if check() {
		t.Fatal("a folder with no success is not over")
	}
	old := time.Now().Add(-time.Hour)
	os.WriteFile(filepath.Join(dir, "last-ok"), nil, 0o600)
	os.Chtimes(filepath.Join(dir, "last-ok"), old, old)
	os.WriteFile(filepath.Join(dir, "failures"), []byte("2"), 0o600)
	if backupFails(dir) != 2 || check() {
		t.Fatal("two failures after a recent success are not over")
	}
	// a success after the count, before the service could write 0
	os.WriteFile(filepath.Join(dir, "last-ok"), nil, 0o600)
	os.Chtimes(filepath.Join(dir, "last-ok"), time.Now().Add(time.Second), time.Now().Add(time.Second))
	if backupFails(dir) != 0 || !check() {
		t.Fatal("a later success clears the count")
	}
}

func TestNotesBackupRunCrossingAnHour(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 9, 10, 59, 0, 0, time.UTC)
	runs := 0
	b := newNotesBackupLoop(dir)
	b.state, b.alerts, b.now = dir, filepath.Join(dir, "tasks.db"), func() time.Time { return now }
	b.run = func(context.Context) ([]byte, error) {
		runs++
		now = now.Add(2 * time.Minute) // finishes at 11:01
		os.WriteFile(filepath.Join(dir, "last-ok"), nil, 0o600)
		os.Chtimes(filepath.Join(dir, "last-ok"), now, now)
		return nil, nil
	}
	b.prepare()
	tried := b.step(context.Background(), time.Time{})
	now = now.Add(3 * time.Minute)
	b.step(context.Background(), tried)
	if runs != 2 {
		t.Fatalf("the 11:00 hour got no run: %d", runs)
	}
}

func TestBackupStoppedWithTheServiceIsNoFailure(t *testing.T) {
	dir := t.TempDir()
	b := newNotesBackupLoop(dir)
	b.state, b.alerts = dir, filepath.Join(dir, "tasks.db")
	b.run = func(ctx context.Context) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "sh", "-c", "kill -TERM $$")
		return cmd.CombinedOutput()
	}
	b.prepare()
	b.step(context.Background(), time.Time{})
	if b.fails != 0 || backupFails(dir) != 0 {
		t.Fatalf("a run stopped with the service counted as a failure: %d", b.fails)
	}
}

func TestFactoryBackupRoots(t *testing.T) {
	t.Setenv("FRONTDESK_BACKUP_SSH", "review-worker.example.com")
	home := t.TempDir()
	state := filepath.Join(home, ".local", "state", "notes-backup")
	write := func(rel, body string) {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{
		"factory-notes/a.md",
		".local/state/approvals/ledger.jsonl", ".local/state/front-desk/files/x.webp", ".local/state/front-desk/desks.json",
		".local/state/front-desk/tasks.db", ".local/state/front-desk/tasks.db-wal", ".local/state/front-desk/.tasks.db-litestream/generation",
		".local/state/watchdog/lock", ".local/state/gh/refresh.lock", ".local/state/claude/locks/2.1.lock",
		".local/state/notes-backup/runs.log",
		".claude/jobs/abc/state.json", ".claude/jobs/abc/timeline.jsonl", ".claude/jobs/abc/tmp/big.bin", ".claude/jobs/abc/other.txt",
		".claude/jobs/stray.json",
	} {
		write(f, f)
	}
	if err := os.MkdirAll(filepath.Join(state, "review-worker"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "review-worker", "state.db"), []byte("SQLite format 3\x00 old"), 0o600); err != nil {
		t.Fatal(err)
	}
	roots := factoryBackupRoots(home, state)
	fetched := 0
	roots[3].fetch = func() error { fetched++; return errors.New("review-worker down") } // never ssh from a test
	dir := t.TempDir()
	blobs := &countingBlobs{dirBlobs: dirBlobs(filepath.Join(dir, "blobs"))}
	now := time.Now().Truncate(time.Hour).Add(5 * time.Minute)
	err := runNotesBackup(roots, state, blobs, now, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "review-worker down") || fetched != 1 {
		t.Fatalf("a failed fetch must fail the run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(state, "last-ok")); err == nil {
		t.Fatal("last-ok after a failed fetch")
	}
	// the manifest still went, with the last copy
	if err := runNotesRestore(blobs, []string{"-o", filepath.Join(dir, "home")}, now, io.Discard); err != nil {
		t.Fatal(err)
	}
	got := readTree(t, filepath.Join(dir, "home"))
	want := []string{"factory-notes/a.md", ".local/state/approvals/ledger.jsonl", ".local/state/front-desk/files/x.webp",
		".local/state/front-desk/desks.json", ".claude/jobs/abc/state.json", ".claude/jobs/abc/timeline.jsonl", "review-worker/state.db"}
	if len(got) != len(want) {
		t.Fatalf("restored %v, want %v", got, want)
	}
	for _, f := range want {
		if _, ok := got[f]; !ok {
			t.Fatalf("%s missing from %v", f, got)
		}
	}
}

func TestWaitForEarlierRun(t *testing.T) {
	dir := t.TempDir()
	lastOK := filepath.Join(dir, "last-ok")
	started := time.Now().Truncate(time.Second)
	polls := 0
	ends := func(after int) func() (time.Time, bool) {
		polls = 0
		return func() (time.Time, bool) { polls++; return started, polls < after }
	}
	// it ends without marking last-ok: a failure
	if _, waited, err := waitForEarlierRun(context.Background(), ends(3), lastOK, time.Millisecond); err == nil || !waited || polls != 3 {
		t.Fatalf("an earlier run that failed: %v after %d polls", err, polls)
	}
	// a mark from before the run started doesn't count
	old := started.Add(-time.Hour)
	os.WriteFile(lastOK, nil, 0o600)
	os.Chtimes(lastOK, old, old)
	if _, _, err := waitForEarlierRun(context.Background(), ends(2), lastOK, time.Millisecond); err == nil {
		t.Fatal("an old last-ok counted as the earlier run's success")
	}
	// it marked last-ok, even before the first look, and ended: a success
	os.Chtimes(lastOK, started, started)
	if _, _, err := waitForEarlierRun(context.Background(), ends(2), lastOK, time.Millisecond); err != nil {
		t.Fatalf("an earlier run that succeeded: %v", err)
	}
	// no earlier run: nothing to wait for
	if _, waited, _ := waitForEarlierRun(context.Background(), ends(1), lastOK, time.Millisecond); waited {
		t.Fatal("waited with no earlier run")
	}
	// an emptied notes folder fails the run, though other roots have files
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "notes"), 0o755)
	os.MkdirAll(filepath.Join(home, "other"), 0o755)
	os.WriteFile(filepath.Join(home, "other", "x"), []byte("x"), 0o644)
	roots := []backupRoot{{name: "factory-notes", dir: filepath.Join(home, "notes"), required: true}, {name: "other", dir: filepath.Join(home, "other")}}
	blobs := &countingBlobs{dirBlobs: dirBlobs(filepath.Join(home, "blobs"))}
	if err := runNotesBackup(roots, filepath.Join(home, "state"), blobs, time.Now(), io.Discard); err == nil || !strings.Contains(err.Error(), "no files") {
		t.Fatalf("an empty required root: %v", err)
	}
}

// TestFetchReviewDBRetriesRefusedLogin: a login exe.dev refused is tried again and the copy lands; any other failure is
// returned at once and keeps the last copy.
func TestFetchReviewDBRetriesRefusedLogin(t *testing.T) {
	t.Setenv("FRONTDESK_BACKUP_SSH", "review-worker.example.com")
	old := sshRetryWait
	sshRetryWait = time.Millisecond
	t.Cleanup(func() { sshRetryWait = old })
	for _, c := range []struct {
		name   string
		stderr string
		ok     bool
		tries  int
	}{
		{"refused once", "None of the SSH keys offered is registered with exe.dev.", true, 2},
		{"refused, line amid 80 kB of stderr", strings.Repeat("d", 40000) + "\nNone of the SSH keys offered is registered with exe.dev.\n" + strings.Repeat("d", 40000), true, 2},
		{"refused under BatchMode", "exedev@review-worker.example.com: Permission denied (publickey,keyboard-interactive).", true, 2},
		{"other ssh failure", "ssh: connect to host review-worker.example.com port 22: Connection refused", false, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			count := filepath.Join(dir, "count")
			script := fmt.Sprintf("#!/bin/sh\necho x >>%q\nif [ \"$(wc -l <%q)\" -le 1 ]; then printf %%s %q >&2; exit 255; fi\nprintf 'SQLite format 3\\000rest'\n", count, count, c.stderr)
			if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil { //nolint:gosec // A test helper must be executable.
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			dst := filepath.Join(dir, "out", "state.db")
			err := fetchReviewDB(dst)
			if (err == nil) != c.ok {
				t.Fatalf("got %v", err)
			}
			if _, statErr := os.Stat(dst); (statErr == nil) != c.ok {
				t.Fatalf("copy written %v, want %v", statErr == nil, c.ok)
			}
			if !c.ok && !strings.Contains(err.Error(), "Connection refused") {
				t.Fatalf("error lost ssh's stderr: %v", err)
			}
			raw, _ := os.ReadFile(count)
			if n := strings.Count(string(raw), "\n"); n != c.tries {
				t.Fatalf("ssh ran %d times, want %d", n, c.tries)
			}
		})
	}
}

// TestNotesBackupUploadsInParallel: a batch of new files goes to R2 several at a time, never past notesUploads, and each
// content once; restore reads them back several at a time, never past notesGets, and tries a failed read again.
func TestNotesBackupUploadsInParallel(t *testing.T) {
	home := t.TempDir()
	notes, state := filepath.Join(home, "factory-notes"), filepath.Join(home, "state")
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		if err := os.WriteFile(filepath.Join(notes, fmt.Sprintf("f%d", i)), []byte(fmt.Sprint(i%30)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	blobs := &countingBlobs{dirBlobs: dirBlobs(filepath.Join(home, "r2"))}
	if err := runNotesBackup([]backupRoot{{name: "factory-notes", dir: notes, required: true}}, state, blobs, time.Now(), io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := len(blobs.puts); got != 31 { // 30 contents and the manifest
		t.Fatalf("puts = %d, want 31", got)
	}
	if blobs.most < 2 || blobs.most > notesUploads {
		t.Fatalf("most uploads at once = %d, want 2..%d", blobs.most, notesUploads)
	}
	flaky := &flakyGets{blobStore: blobs, failed: map[string]bool{}}
	if err := runNotesRestore(flaky, []string{"-o", filepath.Join(home, "restored")}, time.Now(), io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := readTree(t, filepath.Join(home, "restored")); len(got) != 40 || got["factory-notes/f39"] != "9" {
		t.Fatalf("restored %d files, f39 = %q; want 40 and 9", len(got), got["factory-notes/f39"])
	}
	if flaky.most < 2 || flaky.most > notesGets {
		t.Fatalf("most reads at once = %d, want 2..%d", flaky.most, notesGets)
	}
}

// flakyGets fails the first get of each key, as R2 does now and then with a 500, and counts the gets in flight.
type flakyGets struct {
	blobStore
	mu       sync.Mutex
	failed   map[string]bool
	inFlight int
	most     int
}

func (f *flakyGets) get(key string) ([]byte, error) {
	f.mu.Lock()
	first := !f.failed[key]
	f.failed[key] = true
	f.inFlight++
	f.most = max(f.most, f.inFlight)
	f.mu.Unlock()
	time.Sleep(time.Millisecond) // long enough for the next read to start alongside
	defer func() { f.mu.Lock(); f.inFlight--; f.mu.Unlock() }()
	if first {
		return nil, errors.New("r2 get " + key + ": 500 Internal Server Error")
	}
	return f.blobStore.get(key)
}

// Blobs go up gzipped; restore reads them and the plain ones sent before, including a plain file that is itself gzip.
func TestNotesBlobContent(t *testing.T) {
	text := []byte(strings.Repeat("a log line\n", 1000))
	gz, err := gzipBytes(text)
	if err != nil || len(gz) >= len(text)/10 {
		t.Fatalf("gzip: %d bytes, %v", len(gz), err)
	}
	if got, ok := notesBlobContent(gz, sha256Hex(string(text))); !ok || string(got) != string(text) {
		t.Fatal("a gzipped blob does not restore")
	}
	if got, ok := notesBlobContent(text, sha256Hex(string(text))); !ok || string(got) != string(text) {
		t.Fatal("a plain blob does not restore")
	}
	if got, ok := notesBlobContent(gz, sha256Hex(string(gz))); !ok || string(got) != string(gz) { // a .gz file sent plain
		t.Fatal("a plain gzip file does not restore as itself")
	}
	if _, ok := notesBlobContent([]byte("other"), sha256Hex(string(text))); ok {
		t.Fatal("wrong content accepted")
	}
}
