package frontdesk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGitHubMergedPullRequestsHost(t *testing.T) {
	from := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	total, pageSize, incomplete := 1000, 100, false
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/search/issues" || !strings.Contains(r.URL.Query().Get("q"), " is:pr is:merged merged:2026-11-01T09:00:00Z..2026-11-04T09:00:00Z") || r.URL.Query().Get("per_page") != "100" {
			t.Errorf("unexpected request: %s", r.URL.String())
		}
		items := make([]any, pageSize)
		for i := range items {
			items[i] = map[string]any{"number": i + 1, "title": "Title", "html_url": "https://example.test/pr", "pull_request": map[string]any{"merged_at": "2026-11-02T00:00:00Z"}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": total, "incomplete_results": incomplete, "items": items})
	}))
	defer srv.Close()
	host := pluginHost{githubFilesClient: newGitHub(srv.URL, srv.Client()), githubFilesRepos: map[string]bool{"org/repo": true, strings.Repeat("a", 255): true, strings.Repeat("a", 256): true}}
	to := from.Add(72 * time.Hour)
	got, more, err := host.GitHubMergedPullRequests(context.Background(), "org/repo", from, to, 1)
	if err != nil || len(got) != 100 || calls != 1 || !more || got[0].Number != 1 || got[0].Title != "Title" || got[0].URL != "https://example.test/pr" || !got[0].MergedAt.Equal(time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("search: len=%d calls=%d err=%v", len(got), calls, err)
	}
	for _, tc := range []struct {
		total, size int
		incomplete  bool
	}{{1001, 100, false}, {100, 101, false}, {1, 1, true}} {
		total, pageSize, incomplete = tc.total, tc.size, tc.incomplete
		if got, _, err := host.GitHubMergedPullRequests(context.Background(), "org/repo", from, to, 1); err == nil || got != nil {
			t.Errorf("expected rejection: %+v", tc)
		}
	}
	for _, tc := range []struct {
		repo string
		end  time.Time
	}{{"other/repo", to}, {strings.Repeat("a", 256), to}, {"org/repo", to.Add(time.Nanosecond)}, {"org/repo", from.Add(-time.Nanosecond)}} {
		if _, _, err := host.GitHubMergedPullRequests(context.Background(), tc.repo, from, tc.end, 1); err == nil {
			t.Errorf("accepted invalid search: %s", fmt.Sprint(tc))
		}
	}
	for _, page := range []int{0, 11} {
		if _, _, err := host.GitHubMergedPullRequests(context.Background(), "org/repo", from, to, page); err == nil {
			t.Errorf("accepted page %d", page)
		}
	}
	// A 255-byte configured identifier is accepted at the boundary.
	total, pageSize, incomplete = 0, 0, false
	_, _, err = host.GitHubMergedPullRequests(context.Background(), strings.Repeat("a", 255), from, to, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := (pluginHost{}).GitHubMergedPullRequests(context.Background(), "org/repo", from, to, 1); err == nil {
		t.Error("unconfigured host accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := host.GitHubMergedPullRequests(ctx, "org/repo", from, to, 1); err != context.Canceled {
		t.Errorf("cancellation: %v", err)
	}
}

func TestGitHubMergedPullRequestsResponseLimit(t *testing.T) {
	const limit = 16 << 20
	extra := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{" + strings.Repeat(" ", limit-2+extra) + "}"))
	}))
	defer srv.Close()
	host := pluginHost{githubFilesClient: newGitHub(srv.URL, srv.Client()), githubFilesRepos: map[string]bool{"org/repo": true}}
	for _, extra = range []int{0, 1} {
		_, _, err := host.GitHubMergedPullRequests(context.Background(), "org/repo", time.Time{}, time.Time{}, 1)
		if (err != nil) != (extra == 1) {
			t.Errorf("extra %d: %v", extra, err)
		}
	}
}
