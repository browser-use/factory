package frontdesk

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// Loops returns the collector's independent VM and customer-watch loops.
// ExportAlertIssueStart runs the registered alert command and the production checker,
// returning the task-recording request made by the real start command.
func ExportAlertIssueStart(t *testing.T, registrations []Registration) (string, []byte) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home+":/usr/bin:/bin")
	for _, dir := range []string{filepath.Dir(tasksDB(home)), filepath.Join(home, "factory-notes"), filepath.Join(home, "software-factory")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "claude"), []byte("#!/bin/sh\nif [ \"$1\" = agents ]; then echo '[]'; fi\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := openStore(registrations, t.Context(), tasksDB(home))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.close() })
	oldHold := sessionHold
	sessionHold = func() error { return nil }
	t.Cleanup(func() { sessionHold = oldHold })
	var path string
	var body []byte
	socket := filepath.Join(home, "admin.sock")
	startTestAdmin(t, socket, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		body, err = io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read start request: %v", err)
		}
		_, _ = io.WriteString(w, `{"asker":""}`)
	}))
	command := commandPlugins(registrations, home, tasksDB(home)).commands()["alert"]
	if command == nil {
		t.Fatal("alert command missing")
	}
	args := []string{"raise", "--key", "scheduled:job", "--title", "Scheduled job failed", "--source", "Alerts", "--cause", "failed", "--link", "Evidence=https://example.invalid", "--review", "--task", "alert-job", "--issue", "m:9"}
	if code := command(args, commandOutput(io.Discard, io.Discard)); code != 0 {
		t.Fatalf("raise alert: exit %d", code)
	}
	checker := newAlertChecker(home, socket, st)
	if err := checker.Investigate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return path, body
}

// testStoreWithRegistrations opens a local store with the supplied production plugins.
func testStoreWithRegistrations(t *testing.T, registrations []Registration) *store {
	t.Helper()
	st, err := openStore(registrations, t.Context(), filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.close() })
	return st
}
