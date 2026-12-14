package frontdesk

import (
	"context"
	"fmt"
	ghclient "github.com/browser-use/factory/jobs/frontdesk-service/internal/githubclient"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Requests count by endpoint and answer, with numbers and SHAs folded; a 304 is not counted against the limit.
func TestGitHubRequestsCountedByEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	count := &RequestCount{next: srv.Client().Transport, host: strings.TrimPrefix(srv.URL, "http://")}
	g := ghclient.New(ghclient.Config{BaseURL: srv.URL + "/api/v3", HTTPClient: &http.Client{Transport: count}})
	for _, p := range []string{"/repos/o/r/pulls/1", "/repos/o/r/pulls/1", "/repos/o/r/pulls/2", "/repos/o/r/commits/0123456789abcdef0123456789abcdef01234567/status", "/repos/o/r/compare/abc...main"} {
		var v any
		if err := g.Get(context.Background(), p, &v); err != nil {
			t.Fatal(err)
		}
	}
	host := pluginHost{githubCount: count}
	got, err := host.GitHubRequestReport(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{": 5, 4 answered other than 304", "GET /repos/o/r/pulls/N 200: 2", "GET /repos/o/r/pulls/N 304: 1", "GET /repos/o/r/commits/SHA/status 200: 1", "GET /repos/o/r/compare/RANGE 200: 1"} {
		if !strings.Contains(got, want) {
			t.Errorf("report %q lacks %q", got, want)
		}
	}
	count.host = "api.example" // a request to another host than the API's is not counted
	if resp, err := (&http.Client{Transport: count}).Get(srv.URL); err == nil {
		_ = resp.Body.Close()
	}
	if again, err := host.GitHubRequestReport(context.Background()); err != nil || !strings.Contains(again, ": 0, 0 answered") {
		t.Errorf("second report %q", again)
	}
}

func TestGitHubRequestReportBounds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	count := NewRequestCount(srv.URL)
	host := pluginHost{githubCount: count}
	client := &http.Client{Transport: count}
	for i := 0; i <= maxCountKeys; i++ {
		resp, err := client.Get(fmt.Sprintf("%s/path-%d", srv.URL, i))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if len(count.n) != maxCountKeys+1 || count.n["other 200"] != 1 {
		t.Fatalf("counter bound: %d keys, other %d", len(count.n), count.n["other 200"])
	}
	report, err := host.GitHubRequestReport(context.Background())
	if err != nil || !strings.Contains(report, ": 301, 301 answered") || strings.Count(report, ": 1") != 12 {
		t.Fatalf("report: %q, %v", report, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := host.GitHubRequestReport(ctx); err != context.Canceled {
		t.Fatalf("cancellation: %v", err)
	}
	if _, err := (pluginHost{}).GitHubRequestReport(context.Background()); err == nil {
		t.Fatal("unconfigured host")
	}
}

// Factory main hears once per window when an answer leaves less than a fifth of the core limit, and the search limit is ignored.
func TestGitHubBudgetLowToldOncePerWindow(t *testing.T) {
	answers := []struct{ resource, left string }{{"core", "1000"}, {"search", "1"}, {"core", "999"}, {"core", "998"}}
	i := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := answers[i]
		i++
		w.Header().Set("X-RateLimit-Resource", a.resource)
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Remaining", a.left)
		w.Header().Set("X-RateLimit-Reset", "1796562913")
	}))
	defer srv.Close()
	var told []string
	count := NewRequestCount(srv.URL)
	count.low = func(text string) { told = append(told, text) }
	for range answers {
		resp, err := (&http.Client{Transport: count}).Get(srv.URL + "/repos/o/r/pulls/7")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	want := "GitHub budget low: 999 of 5000 requests left until 18:45 IST; busiest since the last count: GET /repos/o/r/pulls/N 200: 3"
	if len(told) != 1 || told[0] != want {
		t.Fatalf("told %q, want once %q", told, want)
	}
}
