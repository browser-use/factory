package frontdesk

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestChatBackupLine(t *testing.T) {
	for _, c := range []struct {
		in, want string
		keep     bool
	}{
		{`{"type":"api-request-blob","x":1}`, "", false},
		{`{"a":1,"type":"queue-operation"}`, "", false},
		{`{"type":"user","z":{"type":"api-request"},"toolUseResult":{"type":"api-request","b":[1,","]},"a": 1}`, `{"type":"user","z":{"type":"api-request"},"a": 1}`, true},
		{`{"toolUseResult":"x, y","type":"user"}`, `{"type":"user"}`, true},
		{`{"type":"user","toolUseResult":null}`, `{"type":"user"}`, true},
		{`{"type":"some-new-type","toolUseResultish":1}`, `{"type":"some-new-type","toolUseResultish":1}`, true},
		{`not json`, `not json`, true},
		{`{"type":"user","toolUseResult":{`, `{"type":"user","toolUseResult":{`, true},
		{`{"type":"api-request",`, `{"type":"api-request",`, true},
		{`{"toolUseResult":1} garbage`, `{"toolUseResult":1} garbage`, true},
	} {
		got, keep := chatBackupLine([]byte(c.in))
		if keep != c.keep || string(got) != c.want {
			t.Errorf("%s: got %q %v", c.in, got, keep)
		}
		if keep && json.Valid([]byte(c.in)) && !json.Valid(got) {
			t.Errorf("%s: invalid result %s", c.in, got)
		}
	}
}

func gunzipped(t *testing.T, data []byte) string {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestRunChatBackup(t *testing.T) {
	dir := t.TempDir()
	projects, state, blobDir := filepath.Join(dir, "projects"), filepath.Join(dir, "state"), filepath.Join(dir, "blobs")
	folder := filepath.Join(projects, "-home-x")
	for _, d := range []string{folder, state} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	title := func(n string) string {
		return `{"type":"custom-title","customTitle":"` + n + `","sessionId":"s"}` + "\n"
	}
	write := func(name, content string) string {
		path := filepath.Join(folder, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	desk := write("desk.jsonl", title("Front desk")+`{"type":"api-request","x":1}`+"\n"+`{"type":"user","toolUseResult":1}`+"\n"+`{"type":"user","partial`)
	write("worker.jsonl", title("some-worker"))
	sub := filepath.Join(folder, "worker", "subagents")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(sub, "agent-a.jsonl"), []byte(title("x")), 0o600)
	blobs := dirBlobs(blobDir)
	objects := func() []string {
		var keys []string
		filepath.WalkDir(blobDir, func(p string, d os.DirEntry, _ error) error {
			if d != nil && !d.IsDir() {
				keys = append(keys, strings.TrimPrefix(p, blobDir+"/"))
			}
			return nil
		})
		return keys
	}
	var out bytes.Buffer
	if err := runChatBackup(projects, state, blobs, &out); err != nil {
		t.Fatal(err)
	}
	key := "chat-backup/-home-x/desk.jsonl.gz"
	if keys := objects(); len(keys) != 2 || keys[0] != key || keys[1] != "chat-backup/-home-x/worker.jsonl.gz" {
		t.Fatalf("objects: %v", keys)
	}
	data, err := blobs.get(key)
	if err != nil {
		t.Fatal(err)
	}
	// complete lines only, and the left-out line and field are gone
	if got, want := gunzipped(t, data), title("Front desk")+`{"type":"user"}`+"\n"; got != want {
		t.Fatalf("copy:\n%s\nwant:\n%s", got, want)
	}
	if _, err := os.Stat(filepath.Join(state, "last-ok")); err != nil {
		t.Fatal(err)
	}

	// a rerun copies nothing
	os.RemoveAll(blobDir)
	out.Reset()
	if err := runChatBackup(projects, state, blobs, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "copied 0 of 2") || len(objects()) != 0 {
		t.Fatalf("rerun: %s %v", out.String(), objects())
	}

	// an append copies it again; a deleted source leaves its copy
	f, err := os.OpenFile(desk, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`"}` + "\n")
	f.Close()
	if err := runChatBackup(projects, state, blobs, io.Discard); err != nil {
		t.Fatal(err)
	}
	data, _ = blobs.get(key)
	if !strings.HasSuffix(gunzipped(t, data), `{"type":"user","partial"}`+"\n") {
		t.Fatalf("after append: %s", gunzipped(t, data))
	}
	os.Remove(desk)
	if err := runChatBackup(projects, state, blobs, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := blobs.get(key); err != nil {
		t.Fatalf("copy of a deleted source: %v", err)
	}
}

func TestRunChatBackupOneAtATime(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "projects", "f")
	os.MkdirAll(folder, 0o700)
	os.WriteFile(filepath.Join(folder, "a.jsonl"), []byte(`{"type":"user"}`+"\n"), 0o600)
	held, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	blobs := dirBlobs(filepath.Join(dir, "blobs"))
	if err := runChatBackup(filepath.Join(dir, "projects"), dir, blobs, io.Discard); err == nil {
		t.Fatal("ran beside another run")
	}
	held.Close()
	if err := runChatBackup(filepath.Join(dir, "projects"), dir, blobs, io.Discard); err != nil {
		t.Fatal(err)
	}
}

type failingBlobs struct{ dirBlobs }

func (failingBlobs) put(string, []byte, string) error { return errors.New("r2 down") }

func TestRunChatBackupFailureLeavesNoMark(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "projects", "f")
	os.MkdirAll(folder, 0o700)
	os.WriteFile(filepath.Join(folder, "a.jsonl"), []byte(`{"type":"custom-title","customTitle":"Factory main"}`+"\n"), 0o600)
	if err := runChatBackup(filepath.Join(dir, "projects"), dir, failingBlobs{}, io.Discard); err == nil {
		t.Fatal("no error")
	}
	if _, err := os.Stat(filepath.Join(dir, "last-ok")); err == nil {
		t.Fatal("marked ok after a failed copy")
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); err == nil {
		t.Fatal("saved a failed copy")
	}
}

func TestRunChatBackupNoTranscriptsIsAFailure(t *testing.T) {
	dir := t.TempDir()
	if err := runChatBackup(filepath.Join(dir, "gone"), dir, dirBlobs(dir), io.Discard); err == nil {
		t.Fatal("no error")
	}
	if _, err := os.Stat(filepath.Join(dir, "last-ok")); err == nil {
		t.Fatal("marked ok with nothing to copy")
	}
}

func TestChatBackupStep(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 11, 7, 12, 0, 0, 0, ist)
	now := start
	runs := 0
	ok := false
	b := &backupLoop{name: "chat-backup", stale: chatBackupStale, title: "t", cause: "c", state: dir, alerts: filepath.Join(dir, "tasks.db"), now: func() time.Time { return now },
		run: func(context.Context) ([]byte, error) {
			runs++
			if ok {
				os.WriteFile(filepath.Join(dir, "last-ok"), nil, 0o600)
				os.Chtimes(filepath.Join(dir, "last-ok"), now, now)
				return []byte("copied"), nil
			}
			return []byte("failed"), errors.New("exit 1")
		}}
	b.prepare()
	tried := b.step(context.Background(), time.Time{})
	if runs != 1 {
		t.Fatalf("a first install runs at once: %d", runs)
	}
	now = now.Add(5 * time.Minute) // a failure waits an hour
	tried = b.step(context.Background(), tried)
	if runs != 1 {
		t.Fatalf("retried too soon: %d", runs)
	}
	if all, _ := latestAlerts(context.Background(), b.alerts); len(all) > 0 {
		t.Fatal("alert too soon")
	}
	// restarts don't push the alert back
	now = start.Add(time.Hour)
	b.prepare()
	b.step(context.Background(), time.Time{})
	if all, _ := latestAlerts(context.Background(), b.alerts); len(all) > 0 {
		t.Fatal("alert too soon")
	}
	now = start.Add(2*time.Hour + time.Minute)
	b.prepare()
	tried = b.step(context.Background(), time.Time{})
	raw, err := alertsJSON(b.alerts)
	if err != nil || !strings.Contains(string(raw), "chat-backup:stale") || !strings.Contains(string(raw), "failed") {
		t.Fatalf("no alert with its log: %s %v", raw, err)
	}
	ok = true
	now = now.Add(time.Hour)
	before := runs
	tried = b.step(context.Background(), tried)
	if runs != before+1 {
		t.Fatal("no run after an hour")
	}
	now = now.Add(20 * time.Minute) // done this hour: nothing to do
	b.step(context.Background(), tried)
	if runs != before+1 {
		t.Fatal("ran while fresh")
	}
	if over, err := runAlertCheck(dir, []string{"fresh", filepath.Join(dir, "last-ok"), "10800"}, now); err != nil || !over {
		t.Fatalf("check: %v %v", over, err)
	}
}

func TestChatBackupAlertsWithoutAStateFolder(t *testing.T) {
	dir := t.TempDir()
	blocked := filepath.Join(dir, "file")
	os.WriteFile(blocked, nil, 0o600)
	b := &backupLoop{name: "chat-backup", stale: chatBackupStale, title: "t", cause: "c", state: filepath.Join(blocked, "state"), alerts: filepath.Join(dir, "tasks.db"), now: time.Now,
		run: func(context.Context) ([]byte, error) { return nil, errors.New("exit 1") }}
	b.prepare()
	b.step(context.Background(), time.Time{})
	if raw, err := alertsJSON(b.alerts); err != nil || !strings.Contains(string(raw), "chat-backup:stale") {
		t.Fatalf("no alert: %s %v", raw, err)
	}
}

// A service start skips the job only when a run that began this hour has succeeded: the service restarts dozens of
// times a day, and each run sends every changed file again.
func TestBackupLoopStartSkipsADoneHour(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 2, 0, 0, time.UTC) // hours are UTC clock hours
	at := func(m int) time.Time { return now.Add(time.Duration(m) * time.Minute) }
	for _, tc := range []struct {
		name            string
		started, lastOK time.Time // zero: no mark
		want            int
	}{
		{"good run this hour", at(-1), at(0), 0},
		{"good run from last hour, ending this hour", at(-3), at(-1), 1},
		{"run this hour still going or failed", at(-1), at(-30), 1},
		{"no start mark (before this change)", time.Time{}, at(-1), 1},
		{"first install", time.Time{}, time.Time{}, 1},
	} {
		dir := t.TempDir()
		for name, tm := range map[string]time.Time{"started": tc.started, "last-ok": tc.lastOK} {
			if !tm.IsZero() {
				os.WriteFile(filepath.Join(dir, name), nil, 0o600)
				os.Chtimes(filepath.Join(dir, name), tm, tm)
			}
		}
		runs := 0
		b := &backupLoop{name: "chat-backup", stale: chatBackupStale, title: "t", cause: "c", state: dir, alerts: filepath.Join(dir, "tasks.db"), now: func() time.Time { return now },
			run: func(context.Context) ([]byte, error) { runs++; return []byte("copied"), nil }}
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // follow takes one step, then stops
		b.follow(ctx)
		if runs != tc.want {
			t.Errorf("%s: %d runs, want %d", tc.name, runs, tc.want)
		}
	}
}
