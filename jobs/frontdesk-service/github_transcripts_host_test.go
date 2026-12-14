package frontdesk

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitHubTranscriptsHost(t *testing.T) {
	if !validTranscriptSession(strings.Repeat("s", 249)) || validTranscriptSession(strings.Repeat("s", 250)) {
		t.Fatal("session ID length bound")
	}
	ctx := context.Background()
	dir := t.TempDir()
	host := pluginHost{githubProjects: dir}
	for i := 0; i < 101; i++ {
		project := filepath.Join(dir, fmt.Sprintf("project-%03d", i))
		if err := os.Mkdir(project, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(project, "session.jsonl"), []byte("line\npartial"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ids, next, err := host.GitHubTranscriptSessions(ctx, "session", "")
	if err != nil || len(ids) != 100 || next != ids[99] {
		t.Fatalf("first page: %d %q %v", len(ids), next, err)
	}
	last, next, err := host.GitHubTranscriptSessions(ctx, "session", next)
	if err != nil || len(last) != 1 || next != "" {
		t.Fatalf("last page: %v %q %v", last, next, err)
	}
	data, size, err := host.GitHubTranscriptChunk(ctx, "session", ids[0], 5)
	if err != nil || string(data) != "partial" || size != 12 {
		t.Fatalf("chunk: %q %d %v", data, size, err)
	}
	path := filepath.Join(dir, "project-000", "session.jsonl")
	large := bytes.Repeat([]byte("x"), transcriptChunkSize+1)
	if err := os.WriteFile(path, large, 0600); err != nil {
		t.Fatal(err)
	}
	data, size, err = host.GitHubTranscriptChunk(ctx, "session", ids[0], 0)
	if err != nil || len(data) != transcriptChunkSize || size != int64(len(large)) {
		t.Fatalf("bounded chunk: %d %d %v", len(data), size, err)
	}
	data, _, err = host.GitHubTranscriptChunk(ctx, "session", ids[0], transcriptChunkSize)
	if err != nil || string(data) != "x" {
		t.Fatalf("tail: %q %v", data, err)
	}
	data, size, err = host.GitHubTranscriptChunk(ctx, "session", ids[0], int64(len(large)+1))
	if err != nil || len(data) != 0 || size != int64(len(large)) {
		t.Fatalf("truncation: %d %d %v", len(data), size, err)
	}
	if _, _, err := host.GitHubTranscriptSessions(ctx, strings.Repeat("s", 249), ""); err != nil {
		t.Fatal(err)
	}
	for _, session := range []string{"", "../session", "relative/session", path, strings.Repeat("s", 250)} {
		if _, _, err := host.GitHubTranscriptSessions(ctx, session, ""); err == nil {
			t.Fatalf("accepted session %q", session)
		}
		if _, _, err := host.GitHubTranscriptChunk(ctx, session, ids[0], 0); err == nil {
			t.Fatalf("accepted chunk session %q", session)
		}
	}
	id := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	if _, err := transcriptProject(id(strings.Repeat("p", 255))); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{id(strings.Repeat("p", 256)), id(".."), id("../x"), "!", path, "relative/transcript"} {
		if _, _, err := host.GitHubTranscriptSessions(ctx, "session", bad); err == nil {
			t.Fatalf("accepted cursor %q", bad)
		}
		if _, _, err := host.GitHubTranscriptChunk(ctx, "session", bad, 0); err == nil {
			t.Fatalf("accepted ID %q", bad)
		}
	}
	if _, _, err := host.GitHubTranscriptChunk(ctx, "session", ids[0], -1); err == nil {
		t.Fatal("negative offset")
	}
	if _, _, err := (pluginHost{}).GitHubTranscriptSessions(ctx, "session", ""); err == nil {
		t.Fatal("unconfigured sessions")
	}
	if _, _, err := (pluginHost{}).GitHubTranscriptChunk(ctx, "session", ids[0], 0); err == nil {
		t.Fatal("unconfigured chunk")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := host.GitHubTranscriptSessions(canceled, "session", ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, _, err := host.GitHubTranscriptChunk(canceled, "session", ids[0], 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestGitHubTranscriptSessionsSkipsUntraversableProjects(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "a-escape")); err != nil {
		t.Fatal(err)
	}
	unreadable := filepath.Join(dir, "b-unreadable")
	if err := os.Mkdir(unreadable, 0000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0700) })
	valid := filepath.Join(dir, "c-valid")
	if err := os.Mkdir(valid, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(valid, "session.jsonl"), []byte("transcript"), 0600); err != nil {
		t.Fatal(err)
	}
	ids, next, err := (pluginHost{githubProjects: dir}).GitHubTranscriptSessions(context.Background(), "session", "")
	if err != nil || next != "" || len(ids) != 1 || ids[0] != base64.RawURLEncoding.EncodeToString([]byte("c-valid")) {
		t.Fatalf("sessions: %v %q %v", ids, next, err)
	}
}
