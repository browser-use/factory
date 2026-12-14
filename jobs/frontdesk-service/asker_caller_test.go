package frontdesk

import (
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A desk's start and task calls record the desk they come from as the asker of a task that has none; a session name is
// never an asker.
func TestAskerIsTheCallingDesk(t *testing.T) {
	st := testStore(t)
	st.deskKnown = func(id string) bool { return id == primaryAdminLogin || id == "alice" || id == "bob" }
	ctx := t.Context()
	if err := st.update(ctx, "theirs", newTask("theirs"), nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.setAsker(ctx, "theirs", "bob"); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	socket := filepath.Join(home, "admin.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: adminHandler(adminTestKey, st, nil, nil, nil, nil)}
	go srv.Serve(ln)
	defer srv.Close()
	if err := os.Mkdir(filepath.Join(home, "software-factory"), 0o750); err != nil {
		t.Fatal(err)
	}
	agents := `[{"name":"Front desk","sessionId":"s-admin"},{"name":"Front desk – alice","sessionId":"s-alice"},{"name":"factory-main","sessionId":"s-main"}]`
	if err := os.WriteFile(filepath.Join(home, "claude"), []byte("#!/bin/sh\nif [ \"$1\" = agents ]; then echo '"+agents+"'; fi\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	brief := filepath.Join(home, "brief.md")
	if err := os.WriteFile(brief, []byte("brief"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ session, cmd, id, want string }{
		{"s-admin", "start", "from-admin", "admin"},
		{"s-alice", "start", "from-alice", "alice"},
		{"s-main", "start", "from-main", ""},
		{"", "start", "from-shell", ""},
		{"s-alice", "start", "theirs", "bob"},
		{"s-alice", "task", "recorded", "alice"},
		{"s-admin", "task", "theirs", "bob"},
		{"s-main", "task", "by-main", ""},
	} {
		t.Setenv("CLAUDE_CODE_SESSION_ID", c.session)
		if c.cmd == "start" {
			err = runStartCommand(socket, home, []string{c.id, "-title", c.id, "-brief", brief}, io.Discard)
		} else {
			err = runTaskCommand(socket, []string{c.id, "-title", c.id}, io.Discard)
		}
		if err != nil {
			t.Fatalf("%s %s: %v", c.cmd, c.id, err)
		}
		if got := st.askerOf(ctx, c.id); got != c.want {
			t.Errorf("%s %s from %q: asker %q, want %q", c.cmd, c.id, c.session, got, c.want)
		}
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s-alice")
	if err := runTaskCommand(socket, []string{"from-alice", "-asker", "bob"}, io.Discard); err != nil || st.askerOf(ctx, "from-alice") != "bob" {
		t.Errorf("an explicit -asker files on that desk: %v, asker %q", err, st.askerOf(ctx, "from-alice"))
	}
	for _, bad := range []string{"front-desk", "frontdesk", "factory-main", "Front desk"} {
		err := runTaskCommand(socket, []string{"theirs", "-asker", bad}, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "not a desk in the registry") {
			t.Errorf("-asker %q: err %v, want refused", bad, err)
		}
		if err := runStartCommand(socket, home, []string{"bad-" + strings.ReplaceAll(bad, " ", ""), "-title", "t", "-brief", brief, "-asker", bad}, io.Discard); err == nil {
			t.Errorf("start -asker %q was accepted", bad)
		}
	}
	if got := st.askerOf(ctx, "theirs"); got != "bob" {
		t.Errorf("a refused asker changed the task: %q", got)
	}
}

// The desk's claim never replaces an asker set meanwhile, a follow-on takes its parent's asker before the calling desk, and a
// task with no asker is never recorded when the calling desk cannot be read.
func TestDeskClaimNeverReplacesAnAsker(t *testing.T) {
	st := testStore(t)
	ctx := t.Context()
	for _, id := range []string{"set-meanwhile", "parent"} {
		if err := st.update(ctx, id, newTask(id), nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.setAsker(ctx, "set-meanwhile", "bob"); err != nil {
		t.Fatal(err)
	}
	if got, err := st.claimAsker(ctx, "set-meanwhile", "alice"); err != nil || got != "bob" || st.askerOf(ctx, "set-meanwhile") != "bob" {
		t.Errorf("claim over an asker: %v, asker %q, want bob", err, st.askerOf(ctx, "set-meanwhile"))
	}
	if err := st.setAsker(ctx, "parent", "bob"); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	socket := filepath.Join(home, "admin.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: adminHandler(adminTestKey, st, nil, nil, nil, nil)}
	go srv.Serve(ln)
	defer srv.Close()
	if err := os.Mkdir(filepath.Join(home, "software-factory"), 0o750); err != nil {
		t.Fatal(err)
	}
	agents := `[{"name":"Front desk – alice","sessionId":"s-alice"}]`
	if err := os.WriteFile(filepath.Join(home, "claude"), []byte("#!/bin/sh\nif [ \"$1\" = agents ]; then echo '"+agents+"'; fi\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s-alice")
	brief := filepath.Join(home, "brief.md")
	if err := os.WriteFile(brief, []byte("brief"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runStartCommand(socket, home, []string{"parent-build", "-title", "t", "-brief", brief}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := st.askerOf(ctx, "parent-build"); got != "bob" {
		t.Errorf("follow-on started from alice's desk: asker %q, want its parent's bob", got)
	}
	if err := os.WriteFile(filepath.Join(home, "claude"), []byte("#!/bin/sh\nexit 1\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := runTaskCommand(socket, []string{"no-list", "-title", "t"}, io.Discard); err == nil {
		t.Error("a task with no asker was recorded although the calling desk could not be read")
	}
}
