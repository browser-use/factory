package frontdesk

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	ghclient "github.com/browser-use/factory/jobs/frontdesk-service/internal/githubclient"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitHubReadsRequireOrgAndToken(t *testing.T) {
	requests := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Header.Get("Authorization")
		fmt.Fprint(w, `{}`)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GH_HOST", "github.com")
	t.Setenv("GITHUB_API_URL", srv.URL)
	t.Setenv("GITHUB_TOKEN", "")
	originalOrg := githubOrg
	t.Cleanup(func() { githubOrg = originalOrg })
	for _, tc := range []struct{ org, token string }{
		{"", ""}, {"example", ""}, {"", "test-token"},
	} {
		githubOrg = tc.org
		t.Setenv("GH_TOKEN", tc.token)
		if err := configuredGitHub(nil, nil).Get(t.Context(), "/repos/example/app", &struct{}{}); !errors.Is(err, errRepoUnreadable) {
			t.Fatalf("unconfigured read = %v", err)
		}
	}
	if len(requests) != 0 {
		t.Fatal("unconfigured GitHub client sent a request")
	}
	githubOrg = "example"
	if err := configuredGitHub(nil, nil).Get(t.Context(), "/repos/example/app", &struct{}{}); err != nil {
		t.Fatal(err)
	}
	if got := <-requests; got != "Bearer test-token" {
		t.Fatal("configured GitHub client omitted its bearer token")
	}
}

// newGitHub is a client of base with no search gap, for tests.
func newGitHub(base string, client *http.Client) *github {
	return ghclient.New(ghclient.Config{BaseURL: base, HTTPClient: client, NotServed: notServed})
}

func writeGitHubFixture(t *testing.T, file, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func sendGitHubFixture(h http.Handler, event, delivery, body string, secret []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/webhook/github", strings.NewReader(body))
	r.Header.Set("X-GitHub-Event", event)
	r.Header.Set("X-GitHub-Delivery", delivery)
	if secret != nil {
		mac := hmac.New(sha256.New, secret)
		mac.Write([]byte(body))
		r.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// A restarted client confirms a kept answer with If-None-Match instead of reading it in full again.
func TestGitHubAnswerKeptAcrossRestart(t *testing.T) {
	st := testStore(t)
	full := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		full++
		w.Header().Set("ETag", `"v1"`)
		fmt.Fprint(w, `{"number":7}`)
	}))
	defer srv.Close()
	t.Setenv("GITHUB_API_URL", srv.URL)
	t.Setenv("GH_HOST", "github.com")
	t.Setenv("GH_TOKEN", "test-token")
	for range 2 {
		p, err := configuredGitHub(nil, st).Pull(context.Background(), "o/r", 7)
		if err != nil || p.Number != 7 {
			t.Fatalf("pull: %+v, %v", p, err)
		}
	}
	if full != 1 {
		t.Fatalf("full reads: %d, want 1", full)
	}
}

func TestGitHubWiringWebhook(t *testing.T) {
	st := testStore(t)
	track := newTracker(st, nil, "", "")
	secret := []byte("local-fixture")
	refreshes := 0
	h := newGitHubWebhook(secret, track, func() { refreshes++ })
	push := fmt.Sprintf(`{"repository":{"full_name":%q},"ref":"refs/heads/main"}`, factoryRepo)
	status := fmt.Sprintf(`{"repository":{"full_name":%q},"sha":"head-commit"}`, cloudRepo)
	for _, tc := range []struct {
		event, delivery, payload string
		key                      []byte
		code                     int
		body                     string
	}{
		{"push", "push", push, nil, 401, "{\"error\":\"unauthorized\"}\n"},
		{"push", "push", push, []byte("wrong"), 401, "{\"error\":\"unauthorized\"}\n"},
		{"push", "push", push, secret, 202, "{\"status\":\"accepted\"}\n"},
		{"push", "push", push, secret, 202, "{\"status\":\"duplicate\"}\n"},
		{"unknown", "unknown", status, secret, 202, "{\"status\":\"accepted\"}\n"},
		{"status", "status", status, secret, 202, "{\"status\":\"accepted\"}\n"},
	} {
		w := sendGitHubFixture(h, tc.event, tc.delivery, tc.payload, tc.key)
		if w.Code != tc.code || w.Body.String() != tc.body || w.Header().Get("Content-Type") != "application/json" ||
			(w.Header().Get("Connection") == "close") != (tc.code == 401) {
			t.Fatalf("%s (%s): %d %q %v", tc.event, tc.delivery, w.Code, w.Body.String(), w.Header())
		}
	}
	if len(track.pending) != 0 || len(track.due) != 1 || !track.due[cloudRepo]["head-commit"] {
		t.Fatalf("webhook queue: pending %v, due %v", track.pending, track.due)
	}
	if refreshes != 1 {
		t.Fatalf("checkout refresh requests = %d, want 1", refreshes)
	}
}

func workerPRTranscript(host, repo string, number int) string {
	return fmt.Sprintf(`{"message":{"content":[{"type":"tool_use","id":"pr","name":"Bash","input":{"command":"gh pr create"}}]}}
{"message":{"content":[{"type":"tool_result","tool_use_id":"pr","content":[{"type":"text","text":"https://%s/%s/pull/%d"}]}]}}
`, host, repo, number)
}

func TestGitHubWiringLinksWorkerTranscripts(t *testing.T) {
	t.Setenv("FRONTDESK_GITHUB_PULL_HOST", "github.services.example.com")
	ctx := context.Background()
	home := t.TempDir()
	st := testStore(t)
	for id, session := range map[string]string{"work": "worker", "keep": "permanent"} {
		if err := st.update(ctx, id, func(task *Task) { newTask(id)(task); task.Session = session }, nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	writeGitHubFixture(t, filepath.Join(home, "factory-live", "jobs", "watchdog", "watchdog"), "SESSIONS=\"permanent|tool\"\n", 0o600)
	writeTranscript := func(session, host string, number int) {
		writeGitHubFixture(t, filepath.Join(home, ".claude", "projects", "projection", session+".jsonl"), workerPRTranscript(host, cloudRepo, number), 0o600)
	}
	writeTranscript("latest", "github.services.example.com", 17)
	writeTranscript("older", "github.com", 18)
	writeTranscript("always", "github.com", 19)
	track := newTracker(st, nil, "", "")
	followPRLinks(ctx, newLinker(st, track, home), []agent{
		{Name: "worker", SessionID: "latest", StartedAt: 2},
		{Name: "worker", SessionID: "older", StartedAt: 1},
		{Name: "permanent", SessionID: "always", StartedAt: 3},
	})
	rows, err := st.linkedPRs(ctx, false)
	if err != nil || len(rows) != 1 || rows[0].TaskID != "work" || rows[0].key() != (prKey{cloudRepo, 17}) || !track.pending[prKey{cloudRepo, 17}] {
		t.Fatalf("worker links: %+v, pending %v, %v", rows, track.pending, err)
	}
}
