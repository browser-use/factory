package frontdesk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	ghplugin "github.com/browser-use/factory/jobs/frontdesk-service/plugins/github"
)

func TestGitHubRegistration(t *testing.T) {
	manifest := factory.Plugin{Name: "plugins/github", Version: "1", Routes: []string{"POST /webhook/github"}, Ticks: []string{"request-count", "pr-sides"}}
	if got := ghplugin.Plugin(); !reflect.DeepEqual(got, manifest) {
		t.Fatalf("plugin manifest = %+v; want %+v", got, manifest)
	}
	ingress := githubIngress(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, "{\"status\":\"accepted\"}\n")
	}))
	background := githubBackground(nil, nil)
	if len(ingress) != 1 || len(background) != 1 {
		t.Fatalf("overlay counts: ingress %d, background %d", len(ingress), len(background))
	}
	wantIngress, wantBackground := manifest, manifest
	wantIngress.Ticks, wantBackground.Routes = nil, nil
	if !reflect.DeepEqual(ingress[0].descriptor, wantIngress) || ingress[0].run != nil || ingress[0].command != nil ||
		!reflect.DeepEqual(background[0].descriptor, wantBackground) || background[0].route != nil || background[0].command != nil || len(background.loops()) != 2 {
		t.Fatalf("unexpected overlays: ingress %+v / background %+v", ingress[0].descriptor, background[0].descriptor)
	}
	mux := http.NewServeMux()
	if err := ingress.mountAdmin(mux); err != nil {
		t.Fatal(err)
	}
	assertGitHubResponse(t, "manifest ingress", do(mux, "POST", "/webhook/github", "", ""), 202, "{\"status\":\"accepted\"}\n")
	for _, binding := range builtinPlugins(DefaultPlugins(), "", "").pluginRegistry {
		if binding.descriptor.Name == manifest.Name {
			t.Fatal("webhook must not be mounted by the admin/CLI registry")
		}
	}
}

func TestGitHubBackgroundBindings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		previous := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
		defer slog.SetDefault(previous)
		st := testStore(t)
		now := time.Now()
		var queries []string
		client := newGitHub("https://fixture.invalid/api/v3", &http.Client{Transport: githubParityTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "fixture.invalid" || r.Method != "GET" {
				return nil, fmt.Errorf("unexpected request: %s %s", r.Method, r.URL)
			}
			body := `[{"filename":"internal-dashboard/a.go"}]`
			if r.URL.Path != "/api/v3/repos/"+cloudRepo+"/pulls/7/files" {
				if r.URL.Path != "/api/v3/search/issues" {
					return nil, fmt.Errorf("unexpected request: %s %s", r.Method, r.URL)
				}
				query := r.URL.Query().Get("q")
				queries = append(queries, query)
				items := "[]"
				if strings.HasPrefix(query, "repo:"+cloudRepo+" ") {
					items = `[{"number":7,"title":"Side PR","html_url":"https://fixture.invalid/pr/7","pull_request":{"merged_at":"1999-12-31T20:00:00Z"}}]`
				}
				body = `{"items":` + items + `}`
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		for _, repo := range githubSides.Repos() { // read before: the poll reads its last days
			if _, err := st.sideCursor(ctx, repo, now.Add(-24*time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
		loops := githubBackground(st, client).loops()
		go loops[0](ctx)
		synctest.Wait()
		if len(queries) != 0 {
			t.Fatal("first slot must be the request counter, not GraphQL")
		}
		go loops[1](ctx)
		synctest.Wait()
		prs, err := st.prSides(ctx, now.Add(-24*time.Hour))
		want := []PRSide{{Repo: cloudRepo, PR: 7, Title: "Side PR", URL: "https://fixture.invalid/pr/7", MergedAt: "1999-12-31T20:00:00Z", Factory: true}}
		if err != nil || !reflect.DeepEqual(prs, want) || len(queries) != len(githubSides.Repos()) {
			t.Fatalf("first poll: %d queries, stored %+v, err %v", len(queries), prs, err)
		}
		queries = nil
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if len(queries) != len(githubSides.Repos()) || !strings.Contains(log.String(), "GitHub requests in the last 10m0s") {
			t.Fatalf("second poll = %v; request counter log = %s", queries, log.String())
		}
		for _, q := range queries {
			if !strings.HasSuffix(q, "merged:1999-12-30T00:00:00Z..2000-01-01T00:10:00Z") {
				t.Fatalf("next query didn't start at overlap from saved cursor: %s", q)
			}
		}
	})
}

func TestGitHubProxyMarkerBinding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var requests []string
		client := newGitHub("https://fixture.invalid/api/v3", &http.Client{Transport: githubParityTransport(func(r *http.Request) (*http.Response, error) {
			requests = append(requests, r.URL.String())
			body := "rate limited"
			if strings.Contains(r.URL.Path, "/refused/") {
				body = "integration not found or not attached to this VM (trace: fixture)"
			}
			return &http.Response{StatusCode: 403, Status: "403 Forbidden", Body: io.NopCloser(strings.NewReader(body))}, nil
		})})
		for range 2 {
			if _, err := client.Pull(t.Context(), "fixture/refused", 7); !errors.Is(err, errRepoUnreadable) {
				t.Fatalf("refused repository: %v", err)
			}
			if _, err := client.Pull(t.Context(), "fixture/limited", 8); err == nil || errors.Is(err, errRepoUnreadable) {
				t.Fatalf("rate-limited repository: %v", err)
			}
		}
		want := []string{"https://fixture.invalid/api/v3/repos/fixture/refused/pulls/7", "https://fixture.invalid/api/v3/repos/fixture/limited/pulls/8", "https://fixture.invalid/api/v3/repos/fixture/limited/pulls/8"}
		if !reflect.DeepEqual(requests, want) {
			t.Fatalf("requests = %q, want %q", requests, want)
		}
	})
}

func TestGitHubRequestCountUsesConfiguredHost(t *testing.T) {
	const base = "offline://fixture.invalid/api/v3"
	count := githubRequestCount(base)
	for _, address := range []string{base + "/repos/fixture/service/pulls/7", "offline://other.invalid/api/v3/ignore"} {
		if _, err := count.RoundTrip(httptest.NewRequest("GET", address, nil)); err == nil {
			t.Fatalf("offline scheme unexpectedly accepted: %s", address)
		}
	}
	if got := count.Report(); got != "GitHub requests in the last 10m0s: 1, 0 answered other than 304; busiest: GET /repos/fixture/service/pulls/N no answer: 1" {
		t.Fatalf("report = %q", got)
	}
}
