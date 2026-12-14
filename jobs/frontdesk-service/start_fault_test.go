package frontdesk

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// A failed read of the saved asker never lets the parent lookup hand a restart to someone else.
func TestStartKeepsTheAskerWhenItsReadFails(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	for _, task := range []struct{ id, asker string }{{"parent", "bob"}, {"parent-build", "lena"}} {
		if err := st.update(ctx, task.id, newTask(task.id), nil, ""); err != nil {
			t.Fatal(err)
		}
		if err := st.setAsker(ctx, task.id, task.asker); err != nil {
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	socket := filepath.Join(home, "admin.sock")
	handler := adminHandler(adminTestKey, st, nil, nil, nil, nil)
	startTestAdmin(t, socket, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/tasks/parent-build/desk" && r.URL.Query().Get("parent") != "1" {
			http.Error(w, "database unavailable", 503)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	if err := os.Mkdir(filepath.Join(home, "software-factory"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "claude"), []byte("#!/bin/sh\nif [ \"$1\" = agents ]; then echo '[]'; fi\n"), 0o750); err != nil { //nolint:gosec // A test stub must be executable.
		t.Fatal(err)
	}
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	brief := filepath.Join(home, "brief")
	if err := os.WriteFile(brief, []byte("brief"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := runStartCommand(socket, home, []string{"parent-build", "-title", "build", "-brief", brief}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.askerOf(ctx, "parent-build"); got != "lena" {
		t.Fatalf("restart after a failed asker read recorded %q, want lena kept", got)
	}
}

// A follow-on task named by an alias inherits through the task the alias names.
func TestParentAskerResolvesAliases(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	for _, id := range []string{"parent", "parent-build"} {
		if err := st.update(ctx, id, newTask(id), nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.setAsker(ctx, "parent", "bob"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.writer.Exec("INSERT INTO aliases (alias, task_id) VALUES ('build-old', 'parent-build')"); err != nil {
		t.Fatal(err)
	}
	if got, err := st.parentAsker(ctx, "build-old"); err != nil || got != "bob" {
		t.Fatalf("parent asker of an alias = %q, %v; want bob", got, err)
	}
}
