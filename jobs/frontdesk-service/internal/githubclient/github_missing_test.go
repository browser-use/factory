package githubclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// A repo the integration does not serve is asked about once; its later reads are skipped without a request, while a 404
// inside a served repo skips nothing.
func TestGitHubSkipsRepoOutsideIntegration(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/repos/sample/service", "/repos/sample/service/pulls/1":
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	g := &Client{base: srv.URL, client: srv.Client()}
	ctx := context.Background()
	if _, err := g.Pull(ctx, "sample/site", 852); err == nil || errors.Is(err, ErrRepoUnreadable) {
		t.Fatalf("first read: %v", err)
	}
	if calls.Load() != 2 { // the pull, then the repo
		t.Fatalf("first read made %d requests", calls.Load())
	}
	for range 3 {
		if _, err := g.Pull(ctx, "sample/site", 852); !errors.Is(err, ErrRepoUnreadable) {
			t.Fatalf("later read: %v", err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("skipped reads made requests: %d", calls.Load())
	}
	if _, err := g.Pull(ctx, "sample/service", 2); err == nil || errors.Is(err, ErrRepoUnreadable) {
		t.Fatalf("missing pull in a served repo: %v", err)
	}
	if _, err := g.Pull(ctx, "sample/service", 1); err != nil {
		t.Fatalf("served repo after a 404 inside it: %v", err)
	}
	if _, err := g.Text(ctx, "/repos/sample/site/actions/jobs/1/logs"); !errors.Is(err, ErrRepoUnreadable) {
		t.Fatalf("a text read of a skipped repo: %v", err)
	}
}

// A repo that has served a read is never skipped, so two passing 404s (the pull, then the repo) cannot hide it.
func TestGitHubKeepsServedRepoThroughPassing404s(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n := calls.Add(1); n == 2 || n == 3 {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	g := &Client{base: srv.URL, client: srv.Client()}
	ctx := context.Background()
	if _, err := g.Pull(ctx, "sample/service", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Pull(ctx, "sample/service", 1); !errors.Is(err, errNotFound) {
		t.Fatalf("a passing 404: %v", err)
	}
	if _, err := g.Pull(ctx, "sample/service", 1); err != nil {
		t.Fatalf("after passing 404s the served repo is read: %v", err)
	}
}

// The proxy's 403 for a repo outside the integration skips the repo at once; GitHub's own 403 (a rate limit) skips nothing.
func TestGitHubSkipsRepoTheProxyRefuses(t *testing.T) {
	const refusal = "configured fixture proxy refusal"
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/repos/sample/site/pulls/852":
			http.Error(w, refusal+" (trace: x)", http.StatusForbidden)
		default:
			w.Header().Set("X-RateLimit-Remaining", "0")
			http.Error(w, `{"message":"API rate limit exceeded"}`, http.StatusForbidden)
		}
	}))
	defer srv.Close()
	g := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client(), NotServed: refusal})
	ctx := context.Background()
	for range 3 {
		if _, err := g.Pull(ctx, "sample/site", 852); !errors.Is(err, ErrRepoUnreadable) {
			t.Fatalf("read of a refused repo: %v", err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("a refused repo was asked %d times", calls.Load())
	}
	for range 2 {
		if _, err := g.Pull(ctx, "sample/service", 1); err == nil || errors.Is(err, ErrRepoUnreadable) {
			t.Fatalf("a rate limit skipped the repo: %v", err)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("rate-limited reads made %d requests, want 2 more", calls.Load()-1)
	}
}
