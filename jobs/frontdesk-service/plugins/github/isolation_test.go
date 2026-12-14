package github

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	ghclient "github.com/browser-use/factory/jobs/frontdesk-service/internal/githubclient"
)

type isolationHost struct {
	factory.Host
	calls map[string]int
}

func (h *isolationHost) hit(s string) { h.calls[s]++ }
func (h *isolationHost) GitHubMergedPullRequests(context.Context, string, time.Time, time.Time, int) ([]factory.GitHubMergedPullRequest, bool, error) {
	h.hit("merged")
	return []factory.GitHubMergedPullRequest{{Number: 1}}, false, nil
}
func (h *isolationHost) GitHubPullRequestFiles(context.Context, string, int) ([]string, bool, error) {
	h.hit("files")
	return []string{"app.go"}, false, nil
}
func (h *isolationHost) PullRequestSnapshotCursor(_ context.Context, _ string, initial time.Time) (time.Time, error) {
	return initial, nil
}
func (h *isolationHost) SavePullRequestSnapshots(context.Context, string, time.Time, []factory.PullRequestSnapshot) error {
	h.hit("save")
	return nil
}
func (h *isolationHost) GitHubRefreshCheckout(context.Context) error { h.hit("refresh"); return nil }
func (h *isolationHost) GitHubRequestReport(context.Context) (string, error) {
	h.hit("report")
	return "fixture", nil
}
func (h *isolationHost) GitHubTranscriptSessions(context.Context, string, string) ([]string, string, error) {
	h.hit("sessions")
	return []string{"opaque"}, "", nil
}
func (h *isolationHost) GitHubTranscriptChunk(context.Context, string, string, int64) ([]byte, int64, error) {
	h.hit("chunk")
	return []byte("{}\n"), 3, nil
}

type isolationTransport struct{ t *testing.T }

func (r isolationTransport) RoundTrip(_ *http.Request) (*http.Response, error) {
	r.t.Error("plugin attempted network access")
	return nil, fmt.Errorf("network disabled")
}

func TestFlowsUseHostIsolation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	bin := t.TempDir()
	marker := filepath.Join(t.TempDir(), "executed")
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nprintf called > "+marker+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	ctx := context.Background()
	host := &isolationHost{calls: map[string]int{}}
	client := ghclient.New(ghclient.Config{BaseURL: "http://127.0.0.1:1", HTTPClient: &http.Client{Timeout: time.Second, Transport: isolationTransport{t}}})
	cfg := SidesConfig{CloudRepo: "o/r"}
	cfg.Sync(ctx, client, host, time.Now())
	req := httptest.NewRequest("POST", "/webhook/github", strings.NewReader(`{"repository":{"full_name":"o/r"},"ref":"refs/heads/main"}`))
	req.Header.Set("X-GitHub-Event", "push")
	w := httptest.NewRecorder()
	NewWebhook(WebhookConfig{FactoryRepo: "o/r"}, host).ServeHTTP(w, req)
	if w.Code != 202 {
		t.Fatal(w.Code)
	}
	linker := NewLinker(LinkerConfig{}, host)
	ids := linker.transcripts(ctx, "session")
	if len(ids) != 1 {
		t.Fatal(ids)
	}
	scan := prScan{creates: map[string]bool{}}
	if _, err := scan.read(ctx, host, "session", ids[0]); err != nil {
		t.Fatal(err)
	}
	reportRequests(ctx, host)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("plugin ran git: %v", err)
	}
	for _, name := range []string{"merged", "files", "save", "refresh", "sessions", "chunk", "report"} {
		if host.calls[name] == 0 {
			t.Errorf("%s not called", name)
		}
	}
}
