package frontdesk

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginStateBoundary(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	h := pluginHost{stateDir: filepath.Join(root, "state"), jobsDir: filepath.Join(root, "jobs")}
	for _, name := range []string{"other", "../cursor", "cursor/x", `cursor\x`, ""} {
		if _, err := h.ReadState(ctx, name); err == nil {
			t.Errorf("read allowed %q", name)
		}
		if _, err := h.ReadStateTail(ctx, name, 1); err == nil {
			t.Errorf("tail allowed %q", name)
		}
		if err := h.WriteState(ctx, name, nil); err == nil {
			t.Errorf("write allowed %q", name)
		}
		if err := h.AppendState(ctx, name, "x"); err == nil {
			t.Errorf("append allowed %q", name)
		}
		if err := h.RemoveState(ctx, name); err == nil {
			t.Errorf("remove allowed %q", name)
		}
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("rejected names touched filesystem: %v %v", entries, err)
	}
	for _, id := range []string{"ABCDEF01", "1234567", "123456789"} {
		dir := filepath.Join(h.jobsDir, id)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"name":"unexpected"}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"../../x", "/etc/pas", "ABCDEF01", "1234567", "123456789"} {
		if _, err := h.SessionName(ctx, id); err == nil {
			t.Errorf("allowed id %q", id)
		}
	}
	if _, err := h.ReadState(ctx, "cursor"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing read: %v", err)
	}
	if b, err := h.ReadStateTail(ctx, "inbox.jsonl", 1); err != nil || len(b) != 0 {
		t.Fatalf("missing tail: %q %v", b, err)
	}
	if err := h.RemoveState(ctx, "cursor"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing remove: %v", err)
	}
	if err := h.WriteState(ctx, "cursor", bytes.Repeat([]byte("a"), stateWriteMax)); err != nil {
		t.Fatal(err)
	}
	if err := h.WriteState(ctx, "cursor", bytes.Repeat([]byte("a"), stateWriteMax+1)); err == nil {
		t.Fatal("oversized write")
	}
	if info, err := os.Stat(filepath.Join(h.stateDir, "cursor")); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("mode %v %v", info, err)
	}
	if err := h.AppendState(ctx, "sent.jsonl", strings.Repeat("x", stateLineMax-3)); err != nil {
		t.Fatal(err)
	}
	if err := h.AppendState(ctx, "sent.jsonl", strings.Repeat("x", stateLineMax-2)); err == nil {
		t.Fatal("oversized line")
	}
	if _, err := h.ReadStateTail(ctx, "sent.jsonl", stateLineMax); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReadStateTail(ctx, "sent.jsonl", stateLineMax+1); err == nil {
		t.Fatal("oversized tail")
	}
	if err := os.WriteFile(filepath.Join(h.stateDir, "inbox.jsonl"), []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	if b, err := h.ReadStateTail(ctx, "inbox.jsonl", 2); err != nil || string(b) != "bc" {
		t.Fatalf("tail %q %v", b, err)
	}
	if b, _ := os.ReadFile(filepath.Join(h.stateDir, "inbox.jsonl")); string(b) != "abc\n" {
		t.Fatalf("repair %q", b)
	}
	f, err := os.Create(filepath.Join(h.stateDir, "cursor"))
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Truncate(stateReadMax); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if b, err := h.ReadState(ctx, "cursor"); err != nil || len(b) != stateReadMax {
		t.Fatalf("max read %d %v", len(b), err)
	}
	if err = os.Truncate(filepath.Join(h.stateDir, "cursor"), stateReadMax+1); err != nil {
		t.Fatal(err)
	}
	if b, err := h.ReadState(ctx, "cursor"); err != nil || len(b) >= stateReadMax {
		t.Fatalf("oversized read %d %v", len(b), err)
	}
	p := filepath.Join(h.jobsDir, "0123abcd", "state.json")
	if err = os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	job := append([]byte(`{"name":"test"}`), bytes.Repeat([]byte(" "), stateLineMax-len(`{"name":"test"}`))...)
	if err = os.WriteFile(p, job, 0600); err != nil {
		t.Fatal(err)
	}
	if name, err := h.SessionName(ctx, "0123abcd"); err != nil || name != "test" {
		t.Fatalf("session %q %v", name, err)
	}
	if err = os.WriteFile(p, append(job, ' '), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = h.SessionName(ctx, "0123abcd"); err == nil {
		t.Fatal("oversized job")
	}
}

// A log over the limit keeps its newest whole lines in view instead of reading as empty.
func TestReadStateLinesKeepsNewest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sent.jsonl")
	if err := os.WriteFile(path, []byte("old-1\nold-2\nnew-3\nnew-4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := readStateLines(path, 14)
	if err != nil || string(b) != "new-3\nnew-4\n" {
		t.Fatalf("newest lines: %q %v", b, err)
	}
	if b, err := readStateLines(path, 100); err != nil || string(b) != "old-1\nold-2\nnew-3\nnew-4\n" {
		t.Fatalf("whole file: %q %v", b, err)
	}
}

// A line that starts exactly at the window is kept.
func TestReadStateLinesBoundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.jsonl")
	if err := os.WriteFile(path, []byte("old\nnew\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := readStateLines(path, 4); err != nil || string(b) != "new\n" {
		t.Fatalf("line at the boundary: %q %v", b, err)
	}
	if b, err := readStateLines(path, 5); err != nil || string(b) != "new\n" {
		t.Fatalf("one byte into the previous line: %q %v", b, err)
	}
	if b, err := readStateLines(path, 3); err != nil || len(b) != 0 {
		t.Fatalf("no whole line in the window: %q %v", b, err)
	}
}
