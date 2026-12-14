package github

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

// A session's transcripts come from the last search while it is recent: a missing one is looked for again after
// missingAgain, a found one after foundAgain, and a session no longer listed is forgotten.
func TestLinkerRemembersTranscripts(t *testing.T) {
	dir := t.TempDir()
	k := NewLinker(LinkerConfig{}, transcriptTestHost{dir: dir})
	if got := k.transcripts(context.Background(), "s1"); len(got) != 0 {
		t.Fatalf("before the transcript: %v", got)
	}
	path := filepath.Join(dir, "-home-x", "s1.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := k.transcripts(context.Background(), "s1"); len(got) != 0 {
		t.Fatalf("searched again within missingAgain: %v", got)
	}
	k.found["s1"] = searched{at: time.Now().Add(-missingAgain)}
	if got := k.transcripts(context.Background(), "s1"); !slices.Equal(got, []string{path}) {
		t.Fatalf("after missingAgain: %v", got)
	}
	second := filepath.Join(dir, "-home-y", "s1.jsonl")
	if err := os.MkdirAll(filepath.Dir(second), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := k.transcripts(context.Background(), "s1"); !slices.Equal(got, []string{path}) {
		t.Fatalf("a found transcript is kept within foundAgain: %v", got)
	}
	k.found["s1"] = searched{paths: []string{path}, at: time.Now().Add(-foundAgain)}
	if got := k.transcripts(context.Background(), "s1"); !slices.Equal(got, []string{path, second}) {
		t.Fatalf("after foundAgain: %v", got)
	}
	k.forget([]factory.WorkerSession{{SessionID: "s2"}})
	if _, ok := k.found["s1"]; ok {
		t.Fatal("a session no longer listed is forgotten")
	}
}

type transcriptTestHost struct {
	factory.Host
	dir string
}

func (h transcriptTestHost) GitHubTranscriptSessions(_ context.Context, session, _ string) ([]string, string, error) {
	paths, err := filepath.Glob(filepath.Join(h.dir, "*", session+".jsonl"))
	return paths, "", err
}

type chunkTestHost struct {
	factory.Host
	data []byte
}

func (h *chunkTestHost) GitHubTranscriptChunk(_ context.Context, _, _ string, offset int64) ([]byte, int64, error) {
	size := int64(len(h.data))
	if offset >= size {
		return nil, size, nil
	}
	end := offset + 7
	if end > size {
		end = size
	}
	return h.data[offset:end], size, nil
}

func TestTranscriptScanChunksAndTruncation(t *testing.T) {
	host := &chunkTestHost{data: []byte("first\npartial")}
	scan := &prScan{creates: map[string]bool{}}
	if _, err := scan.read(context.Background(), host, "s", "id"); err != nil || scan.offset != 6 {
		t.Fatalf("first read offset=%d err=%v", scan.offset, err)
	}
	host.data = append(host.data, []byte(" line\n")...)
	if _, err := scan.read(context.Background(), host, "s", "id"); err != nil || scan.offset != int64(len(host.data)) {
		t.Fatalf("append offset=%d err=%v", scan.offset, err)
	}
	host.data = []byte("new\n")
	if _, err := scan.read(context.Background(), host, "s", "id"); err != nil || scan.offset != 4 {
		t.Fatalf("truncate offset=%d err=%v", scan.offset, err)
	}
}
