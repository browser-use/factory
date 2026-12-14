package frontdesk

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/usage"
)

func TestAIUsageIsAdminsOnly(t *testing.T) {
	var reads atomic.Int32
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads.Add(1)
		_, _ = io.WriteString(w, `{"generated_at":1795929000,"accounts":[],"pool_estimates":[]}`)
	}))
	t.Cleanup(router.Close)
	key := func(context.Context) (string, error) { return "router-key", nil }
	s := newServer(config{aiUsage: usage.RouterSource{URL: router.URL, Key: key}})
	for _, as := range []string{"", "?as=teammate@staff.example.com", "?as=factory-test", "?as=local-codex", "?as=admin&as=x"} {
		rec := httptest.NewRecorder()
		s.accounts.GetUsage(rec, httptest.NewRequest(http.MethodGet, "/ai-usage"+as, nil))
		if rec.Code != 403 {
			t.Errorf("%q: %d %s", as, rec.Code, rec.Body)
		}
	}
	if n := reads.Load(); n != 0 {
		t.Fatalf("the router was read %d times for refused callers", n)
	}
	rec := httptest.NewRecorder()
	s.accounts.GetUsage(rec, httptest.NewRequest(http.MethodGet, "/ai-usage?as="+primaryAdminLogin, nil))
	if rec.Code != 200 {
		t.Fatalf("admin: %d %s", rec.Code, rec.Body)
	}
}

func TestAIOrderRefusesAnyoneButAdminAndAnOutdatedList(t *testing.T) {
	assertAccountEditAuthorization(t, "/ai-usage/order", `"accounts":["sample"]`)
}

func TestAIRemoveRefusesAnyoneButAdminAndAnUnlistedAccount(t *testing.T) {
	assertAccountEditAuthorization(t, "/ai-usage/remove", `"account":"sample"`)
}

func TestAIOrderSetsPrioritiesThroughMainRoutes(t *testing.T) {
	assertAccountEditReachesRouter(t, "/ai-usage/order", `"accounts":["claude-c","claude-a","claude-b"]`, []string{
		"GET /admin/usage",
		`POST /admin/priority {"account":"claude-c","priority":0,"provider":"claude"}`,
		`POST /admin/priority {"account":"claude-a","priority":1,"provider":"claude"}`,
		`POST /admin/priority {"account":"claude-b","priority":2,"provider":"claude"}`,
		"GET /admin/usage",
	})
}

func TestAIRemoveRemovesOneListedAccountThroughMainRoutes(t *testing.T) {
	assertAccountEditReachesRouter(t, "/ai-usage/remove", `"account":"claude-c"`, []string{
		"GET /admin/usage",
		`POST /admin/accounts/remove {"account":"claude-c","provider":"claude"}`,
		"GET /admin/usage",
	})
}

func assertAccountEditReachesRouter(t *testing.T, path, accountField string, wantCalls []string) {
	t.Helper()
	const routerKey = "test-router-router-key"
	var mu sync.Mutex
	var calls []string
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+routerKey || r.Header.Get("Origin") != "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading router request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		request := r.Method + " " + r.URL.RequestURI()
		mu.Lock()
		calls = append(calls, strings.TrimSpace(request+" "+string(body)))
		mu.Unlock()
		switch request {
		case "GET /admin/usage":
			_, _ = io.WriteString(w, `{"generated_at":1795929000,"accounts":[
				{"id":"claude-a","name":"a@example.com","provider":"claude","priority":0,"disabled":false,"windows":[]},
				{"id":"claude-b","name":"b@example.com","provider":"claude","priority":0,"disabled":false,"windows":[]},
				{"id":"claude-c","name":"c@example.com","provider":"claude","priority":100,"disabled":true,"windows":[]},
				{"id":"codex-a","name":"x@example.com","provider":"codex","priority":0,"disabled":false,"windows":[]}],"pool_estimates":[]}`)
		case "POST /admin/priority", "POST /admin/accounts/remove":
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(router.Close)
	key := func(context.Context) (string, error) { return routerKey, nil }
	s := newServer(config{aiUsage: usage.RouterSource{URL: router.URL + "/admin/usage", Key: key}, routerAdmin: accountLogins{base: router.URL, key: key}})
	routes := s.routes()
	rec := httptest.NewRecorder()
	routes.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"sender":"admin","provider":"claude",`+accountField+`}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}
	var reply struct {
		OK      bool  `json:"ok"`
		SavedAt int64 `json:"saved_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || !reply.OK || reply.SavedAt <= 0 || strings.Contains(rec.Body.String(), routerKey) {
		t.Fatalf("unexpected success reply: %s (decode error: %v)", rec.Body, err)
	}
	view := httptest.NewRecorder()
	routes.ServeHTTP(view, httptest.NewRequest(http.MethodGet, "/ai-usage?as="+primaryAdminLogin, nil))
	if view.Code != http.StatusOK {
		t.Fatalf("usage after edit: code %d: %s", view.Code, view.Body)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(calls, wantCalls) {
		t.Fatalf("router calls %q, want %q", calls, wantCalls)
	}
}

func assertAccountEditAuthorization(t *testing.T, path, accountField string) {
	t.Helper()
	var writes atomic.Int32
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
			w.WriteHeader(500)
			return
		}
		_, _ = io.WriteString(w, `{"generated_at":1795929000,"accounts":[]}`)
	}))
	t.Cleanup(router.Close)
	key := func(context.Context) (string, error) { return "router-key", nil }
	s := newServer(config{aiUsage: usage.RouterSource{URL: router.URL, Key: key}, routerAdmin: accountLogins{base: router.URL, key: key}})
	for _, test := range []struct {
		sender string
		code   int
	}{
		{"teammate", 403}, {"local-codex", 403}, {primaryAdminLogin, 409},
	} {
		rec := httptest.NewRecorder()
		h := s.accounts.SetOrder
		if path == "/ai-usage/remove" {
			h = s.accounts.RemoveAccount
		}
		h(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"sender":"`+test.sender+`","provider":"claude",`+accountField+`}`)))
		if rec.Code != test.code {
			t.Errorf("%s: %d %s, want %d", test.sender, rec.Code, rec.Body, test.code)
		}
	}
	if writes.Load() != 0 {
		t.Fatal("a refused edit still changed the router")
	}
}
