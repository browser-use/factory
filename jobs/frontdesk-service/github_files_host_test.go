package frontdesk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestGitHubPullRequestFilesHost(t *testing.T) {
	count := 201
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.RequestURI())
		page := 0
		fmt.Sscanf(r.URL.Query().Get("page"), "%d", &page)
		n := min(100, max(0, count-(page-1)*100))
		if count == 301 {
			n = 101
		}
		batch := make([]map[string]string, n)
		for i := range batch {
			batch[i] = map[string]string{"filename": fmt.Sprintf("file-%d", (page-1)*100+i)}
		}
		_ = json.NewEncoder(w).Encode(batch)
	}))
	defer srv.Close()
	gh := newGitHub(srv.URL, srv.Client())
	repo := strings.Repeat("r", 255)
	host := pluginHost{githubFilesClient: gh, githubFilesRepos: map[string]bool{repo: true, repo + "x": true}}
	for _, n := range []int{0, 99, 100, 201, 300} {
		count = n
		requests = nil
		got, truncated, err := host.GitHubPullRequestFiles(context.Background(), repo, 1)
		if err != nil || len(got) != n || truncated != (n == 300) {
			t.Fatalf("count %d: %d %v %v", n, len(got), truncated, err)
		}
		for i, name := range got {
			if name != fmt.Sprintf("file-%d", i) {
				t.Fatalf("file %d: %s", i, name)
			}
		}
		wantPages := min(n/100+1, 3)
		if len(requests) != wantPages {
			t.Fatalf("count %d requests %v", n, requests)
		}
		for i, uri := range requests {
			if !strings.HasSuffix(uri, fmt.Sprintf("per_page=100&page=%d", i+1)) {
				t.Fatalf("request %s", uri)
			}
		}
	}
	count = 301
	if names, _, err := host.GitHubPullRequestFiles(context.Background(), repo, 1); err == nil || names != nil {
		t.Fatal("oversized page accepted")
	}
	for _, tc := range []struct {
		repo string
		n    int
	}{{repo + "x", 1}, {"unknown", 1}, {repo, 0}, {repo, -1}} {
		if _, _, err := host.GitHubPullRequestFiles(context.Background(), tc.repo, tc.n); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
	if _, _, err := (pluginHost{}).GitHubPullRequestFiles(context.Background(), repo, 1); err == nil {
		t.Fatal("unconfigured host accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := host.GitHubPullRequestFiles(ctx, repo, 1); !reflect.DeepEqual(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestGitHubPullRequestFilesResponseLimit(t *testing.T) {
	const limit = 16 << 20
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		extra := 0
		if strings.Contains(r.URL.Path, "/2/") {
			extra = 1
		}
		_, _ = w.Write([]byte("[" + strings.Repeat(" ", limit-2+extra) + "]"))
	}))
	defer srv.Close()
	host := pluginHost{githubFilesClient: newGitHub(srv.URL, srv.Client()), githubFilesRepos: map[string]bool{"org/repo": true}}
	for _, tc := range []struct {
		n   int
		bad bool
	}{{1, false}, {2, true}} {
		_, _, err := host.GitHubPullRequestFiles(context.Background(), "org/repo", tc.n)
		if (err != nil) != tc.bad {
			t.Errorf("number %d: %v", tc.n, err)
		}
	}
}
