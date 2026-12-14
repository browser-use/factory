package frontdesk

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	ghclient "github.com/browser-use/factory/jobs/frontdesk-service/internal/githubclient"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	ghplugin "github.com/browser-use/factory/jobs/frontdesk-service/plugins/github"
)

// ghHost is the GitHub host every read and gh call here goes to: GH_HOST, else the gh-stopgap integration, the one attached to
// factory-host (github.services.example.com is not), so a command a session runs reads what the service reads.
func ghHost() string {
	if host := os.Getenv("GH_HOST"); host != "" {
		return host
	}
	return cmp.Or(stopgapHost, "github.com")
}

var stopgapHost = env("FRONTDESK_GITHUB_PROXY_HOST", "")

// ghEnv points a gh call at ghHost. gh wants a token for any host but github.com; the stopgap integration ignores it, so it
// gets a placeholder, while another host keeps whatever credential gh already has for it.
func ghEnv() []string {
	if host := ghHost(); stopgapHost == "" || host != stopgapHost || os.Getenv("GH_ENTERPRISE_TOKEN") != "" {
		return []string{"GH_HOST=" + host}
	}
	return []string{"GH_HOST=" + stopgapHost, "GH_ENTERPRISE_TOKEN=x"}
}

// ghAPI is the GitHub API every read goes to: GITHUB_API_URL, else the API of ghHost.
func ghAPI() string {
	host := ghHost()
	if host == "github.com" {
		return env("GITHUB_API_URL", "https://api.github.com")
	}
	return env("GITHUB_API_URL", "https://"+host+"/api/v3")
}

type github = ghclient.Client
type pull = ghclient.Pull
type run = ghclient.Run

var (
	errRepoUnreadable = ghclient.ErrRepoUnreadable
	errUnprocessable  = ghclient.ErrUnprocessable
	shortSHA          = ghclient.ShortSHA
	splitRepoRef      = ghclient.SplitRepoRef
)

// notServed is the integration's 403 text for a repo it does not serve.
const notServed = "integration not found or not attached"

func githubToken() string {
	if ghHost() != "github.com" && ghHost() != stopgapHost {
		return cmp.Or(os.Getenv("GH_ENTERPRISE_TOKEN"), os.Getenv("GITHUB_ENTERPRISE_TOKEN"))
	}
	return cmp.Or(os.Getenv("GH_TOKEN"), os.Getenv("GITHUB_TOKEN"))
}

func githubEnabled() bool {
	return strings.TrimSpace(githubOrg) != "" && strings.TrimSpace(githubToken()) != ""
}

type githubTransport struct {
	next  http.RoundTripper
	base  *url.URL
	token string
}

func (t githubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.base == nil {
		return nil, errRepoUnreadable
	}
	if t.token != "" && req.URL.Scheme == t.base.Scheme && req.URL.Host == t.base.Host {
		req = req.Clone(req.Context())
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	return t.next.RoundTrip(req)
}

// configuredGitHub spaces its searches 3 s apart: 20 a minute, leaving the rest of the search limit to other sessions.
func configuredGitHub(transport http.RoundTripper, st *store) *github {
	base := ghAPI()
	var endpoint *url.URL
	if githubEnabled() {
		endpoint, _ = url.Parse(base)
	}
	if transport == nil {
		transport = http.DefaultTransport
	}
	cfg := ghclient.Config{BaseURL: base, HTTPClient: &http.Client{Timeout: 20 * time.Second, Transport: githubTransport{transport, endpoint, githubToken()}},
		NotServed: notServed, SearchGap: 3 * time.Second}
	if st != nil {
		cfg.Kept = st
	}
	return ghclient.New(cfg)
}

const githubReadSchema = `
CREATE TABLE IF NOT EXISTS github_reads (
	url  TEXT PRIMARY KEY,
	etag TEXT NOT NULL,
	body BLOB NOT NULL,
	at   TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS github_reads_at ON github_reads (at);`

// keptGitHubReads bounds the table that every GitHub client of the service shares; past it the oldest answers go.
const keptGitHubReads = 1000

// KeptRead is the last answer kept for a GitHub API URL, so a restart sends If-None-Match instead of a full read.
func (s *store) KeptRead(ctx context.Context, url string) (etag string, body []byte, ok bool) {
	err := s.db.QueryRowContext(ctx, "SELECT etag, body FROM github_reads WHERE url = ?", url).Scan(&etag, &body)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("GitHub: read a kept answer", "url", url, "err", err)
	}
	return etag, body, err == nil
}

// KeepRead keeps an answer GitHub sent with an ETag; a failure only costs a full read after the next restart.
func (s *store) KeepRead(ctx context.Context, url, etag string, body []byte) {
	s.writing.Lock()
	defer s.writing.Unlock()
	_, err := s.writer.ExecContext(ctx, `INSERT INTO github_reads (url, etag, body, at) VALUES (?, ?, ?, ?)
		ON CONFLICT (url) DO UPDATE SET etag = excluded.etag, body = excluded.body, at = excluded.at`,
		url, etag, body, time.Now().UTC().Format(timeFormat))
	if err == nil {
		_, err = s.writer.ExecContext(ctx, "DELETE FROM github_reads WHERE at <= (SELECT at FROM github_reads ORDER BY at DESC LIMIT 1 OFFSET ?)", keptGitHubReads)
	}
	if err != nil {
		slog.Warn("GitHub: keep an answer", "url", url, "err", err)
	}
}

// ghCalls counts the requests of the server's GitHub clients: the one its loops share, the promoter's and the issue
// starter's.
var ghCalls = githubRequestCount(ghAPI())

func githubRequestCount(base string) *RequestCount {
	return NewRequestCount(base)
}

var githubSides = ghplugin.SidesConfig{CloudRepo: cloudRepo, FactoryRepos: factoryRepos, ProductRepos: productRepos, DashboardDir: dashboardDir}

func githubSidebarRepos() map[string]bool {
	repos := make(map[string]bool)
	for _, repo := range githubSides.Repos() {
		repos[repo] = true
	}
	return repos
}

func githubBackground(st *store, gh *github) pluginRegistry {
	descriptor := ghplugin.Plugin()
	descriptor.Routes = nil
	return pluginRegistry{{descriptor: descriptor, run: func(ctx context.Context, tick string) {
		githubSides.Tick(ctx, tick, gh, pluginHost{store: st, githubCount: ghCalls, githubFilesClient: gh, githubFilesRepos: githubSidebarRepos()})
	}}}
}

func githubIngress(handler http.Handler) pluginRegistry {
	descriptor := ghplugin.Plugin()
	descriptor.Ticks = nil
	return pluginRegistry{{descriptor: descriptor, route: handler}}
}

func newGitHubWebhook(secret []byte, track *tracker, pull func()) http.Handler {
	return verifiedGitHubWebhook(secret, ghplugin.NewWebhook(ghplugin.WebhookConfig{FactoryRepo: factoryRepo}, pluginHost{tracker: track, githubRefresh: pull}))
}

func verifiedGitHubWebhook(secret []byte, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(secret) == 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, "{\"error\":\"webhook not configured\"}\n")
			return
		}
		unauthorized := func() {
			w.Header().Set("Connection", "close")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, "{\"error\":\"unauthorized\"}\n")
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil {
			unauthorized()
			return
		}
		// A request without a well-formed signature is refused before any hashing.
		sig, ok := strings.CutPrefix(r.Header.Get("X-Hub-Signature-256"), "sha256=")
		if !ok {
			unauthorized()
			return
		}
		got, err := hex.DecodeString(sig)
		if err != nil {
			unauthorized()
			return
		}
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write(body)
		if !hmac.Equal(got, mac.Sum(nil)) {
			unauthorized()
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(w, r)
	})
}

func newLinker(st *store, track *tracker, home string) *ghplugin.Linker {
	return ghplugin.NewLinker(ghplugin.LinkerConfig{AlternatePullHost: env("FRONTDESK_GITHUB_PULL_HOST", ""),
		Flatten: flatten}, pluginHost{home: home, store: st, tracker: track, githubProjects: filepath.Join(home, ".claude", "projects")})
}

func followPRLinks(ctx context.Context, links *ghplugin.Linker, agents []agent) {
	workers := make([]factory.WorkerSession, 0, len(agents))
	for _, ag := range agents {
		workers = append(workers, factory.WorkerSession{Name: ag.Name, SessionID: ag.SessionID, StartedAt: ag.StartedAt})
	}
	links.Follow(ctx, workers)
}
