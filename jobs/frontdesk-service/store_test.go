package frontdesk

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testStore(t *testing.T) *store {
	t.Helper()
	s, err := openStore(DefaultPlugins(), context.Background(), filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.close() })
	return s
}

func newTask(title string) func(*Task) {
	return func(t *Task) { t.Title = title }
}

func TestTaskImagesAboutMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "tasks.db")
	db, err := openTasksWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `CREATE TABLE task_images (id TEXT PRIMARY KEY, task_id TEXT NOT NULL,
		label TEXT NOT NULL, kind TEXT NOT NULL, type TEXT NOT NULL, at TEXT NOT NULL);
		INSERT INTO task_images VALUES ('old', 't1', 'Demo', 'fyi', 'video/mp4', '2026-11-08T00:00:00Z');`)
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		st, err := openStore(DefaultPlugins(), ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		var about string
		err = st.db.QueryRowContext(ctx, "SELECT about FROM task_images WHERE id = 'old'").Scan(&about)
		if cerr := st.close(); cerr != nil {
			t.Fatal(cerr)
		}
		if err != nil || about != "" {
			t.Fatalf("legacy row about = %q (%v)", about, err)
		}
	}
}

func TestStoreSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	s, _ := openStore(DefaultPlugins(), context.Background(), path)
	s.update(context.Background(), "a", newTask("A"), &TaskEvent{Text: "one"}, "r1")
	s.close()
	s, err := openStore(DefaultPlugins(), context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	got, err := s.task(context.Background(), "a")
	if err != nil || got.Title != "A" || len(got.Events) != 1 {
		t.Fatalf("after reopen: %+v %v", got, err)
	}
}

func TestLiveRoutesNeedStoreAndKey(t *testing.T) {
	h, cfg := fixture(t)
	cfg.store = nil
	h = newHandler(cfg)
	for _, path := range []string{"/live/tasks", "/live/stream"} {
		if w := do(h, "GET", path, "", ""); w.Code != 401 {
			t.Errorf("%s without key: %d", path, w.Code)
		}
		if w := do(h, "GET", path, bearer, ""); w.Code != 503 {
			t.Errorf("%s without store: %d", path, w.Code)
		}
	}
	cfg.store = testStore(t)
	cfg.store.update(context.Background(), "a", newTask("A"), nil, "")
	h = newHandler(cfg)
	w := do(h, "GET", "/live/tasks?as=admin", bearer, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"title":"A"`) || strings.Contains(w.Body.String(), "session") {
		t.Fatalf("live tasks: %d %s", w.Code, w.Body)
	}
}

func TestAdminSocketAndCommand(t *testing.T) {
	s := testStore(t)
	sock := filepath.Join(t.TempDir(), "admin.sock")
	startTestAdmin(t, sock, adminHandler(adminTestKey, s, newTracker(s, nil, "", ""), nil, nil, nil))
	if fi, err := os.Stat(sock); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket: %v %v", fi, err)
	}
	var out bytes.Buffer
	if err := runTaskCommand(sock, []string{"a", "-title", "A", "-session", "worker-a", "-owner", "worker-a"}, &out); err != nil {
		t.Fatal(err)
	}
	if err := runTaskCommand(sock, []string{"a", "-state", "cancelled", "-event", "not needed", "-url", "https://x/1"}, &out); err != nil {
		t.Fatal(err)
	}
	got, _ := s.task(context.Background(), "a")
	if got.Title != "A" || got.Session != "worker-a" || got.Step != "building" || got.State != "cancelled" || len(got.Events) != 1 {
		t.Fatalf("task: %+v", got)
	}
	if err := runTaskCommand(sock, []string{"a", "-state", "blocked"}, &out); err == nil {
		t.Error("a state that is worked out accepted")
	}
	if err := runTaskCommand(sock, []string{"a", "-state", "running"}, &out); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.task(context.Background(), "a"); got.State != "running" {
		t.Fatalf("reopened: %+v", got)
	}
	// a new task without a title, or with a bad step, is refused and says why
	if err := runTaskCommand(sock, []string{"b"}, &out); err == nil {
		t.Error("task without title accepted")
	}
	if err := runTaskCommand(sock, []string{"a", "-step", "shipped"}, &out); err == nil {
		t.Error("bad step accepted")
	}
	if err := runTaskCommand(sock, nil, &out); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Errorf("no id: %v", err)
	}
}

func TestSecondAdminListenerLeavesTheLiveSocketAlone(t *testing.T) {
	s := testStore(t)
	sock := filepath.Join(t.TempDir(), "admin.sock")
	startTestAdmin(t, sock, adminHandler(adminTestKey, s, newTracker(s, nil, "", ""), nil, nil, nil))
	if ln, err := listenAdmin(sock); err == nil {
		_ = ln.Close()
		t.Fatal("a second listener took the socket")
	}
	var out bytes.Buffer
	if err := runTaskCommand(sock, []string{"a", "-title", "A"}, &out); err != nil {
		t.Fatalf("the first service stopped answering: %v", err)
	}
}
