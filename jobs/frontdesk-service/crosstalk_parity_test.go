package frontdesk

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

func TestCrosstalkPluginRegistration(t *testing.T) {
	want := factory.Plugin{Name: "plugins/crosstalk", Version: "1", Routes: []string{
		"GET /crosstalk/agents", "POST /crosstalk/off", "GET /crosstalk/agents/{id}/transcript",
	}, Ticks: []string{"inbox"}}
	registry := (&server{inbound: &inboundRuntime{deliver: func(context.Context, factory.InboundMessage) (bool, error) { return true, nil }}}).crosstalkRegistry()
	if len(registry) != 1 || !reflect.DeepEqual(registry[0].descriptor, want) {
		t.Fatalf("unexpected broker registration: %+v", registry)
	}
}

func TestCrosstalkLoadsAssignedToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credential")
	if err := os.WriteFile(path, []byte("Admin\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{inbound: &inboundRuntime{broker: loadCrosstalk(path, "https://fixture.invalid")}}
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/crosstalk/agents", nil))
	if rec.Code != 403 || rec.Body.String() != "{\"error\":\"the crosstalk agents are [token]'s only\"}\n" {
		t.Fatalf("assigned token was not used to redact the response: %d %s", rec.Code, rec.Body.String())
	}
}

type brokerTrace struct {
	t     *testing.T
	start time.Time
}

func (trace brokerTrace) log(format string, args ...any) {
	trace.t.Helper()
	trace.t.Logf("trace %s %s", time.Since(trace.start), fmt.Sprintf(format, args...))
}

func TestCrosstalkOfflineRoutes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		trace := brokerTrace{t: t, start: time.Now()}
		const token = "broker-token-fixture"
		var code int
		var body string
		var calls int
		broker := testCrosstalkClient(token, func(w http.ResponseWriter, r *http.Request) {
			calls++
			trace.log("broker %s %s", r.Method, r.URL.RequestURI())
			if r.Header.Get("Authorization") != "Bearer "+token {
				t.Error("broker request not authenticated")
			}
			if r.URL.Path == "/v1/agents" && code == http.StatusNoContent {
				_, _ = io.WriteString(w, `{"agents":[],"off":{"by":"broker-token-fixture","at":"2026-01-02T03:04:05Z"}}`)
				return
			}
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body)
		})
		const agentPath = "/crosstalk/agents"
		const transcript = agentPath + "/a/transcript"
		const off = "/crosstalk/off"
		const as = "?as=admin"
		const denied = `{"error":"the crosstalk agents are Admin's only"}`
		const unavailable = `{"error":"crosstalk unavailable"}`
		const unknown = `{"error":"unknown agent"}`
		const stopped = `{"off":{"at":"2026-01-02T03:04:05Z","by":"[token]"}}`
		s := &server{inbound: &inboundRuntime{broker: broker}}
		check := func(rec *httptest.ResponseRecorder, method, path string, status, gotCalls, wantCalls int, wantBody string) {
			t.Helper()
			const wantType = "application/json"
			wantBody += "\n"
			response := rec.Result()
			defer func() { _ = response.Body.Close() }()
			gotType, gotBody := response.Header.Values("Content-Type"), rec.Body.String()
			trace.log("route %s %s %d %q %q", method, path, response.StatusCode, response.Header.Get("Content-Type"), gotBody)
			if response.StatusCode != status || len(gotType) != 1 || gotType[0] != wantType || gotBody != wantBody || gotCalls != wantCalls {
				t.Errorf("%s %s: got %d %q %q (%d broker calls), want %d %q %q (%d broker calls)",
					method, path, response.StatusCode, gotType, gotBody, gotCalls, status, wantType, wantBody, wantCalls)
			}
		}
		call := func(method, path string, status, wantCalls int, wantBody string) {
			t.Helper()
			before := calls
			rec := httptest.NewRecorder()
			s.routes().ServeHTTP(rec, httptest.NewRequest(method, path, nil))
			check(rec, method, path, status, calls-before, wantCalls, wantBody)
		}
		call("GET", agentPath, 403, 0, denied)
		call("GET", transcript+"?as=admin&as=other", 403, 0, denied)
		call("POST", off+"?as=other", 403, 0, denied)
		code, body = 200, `{"agents":[{"id":"a","description":"<tag> broker-token-fixture"}]}`
		call("GET", agentPath+as, 200, 1, `{"agents":[{"id":"a","description":"<tag> [token]","online":false,"last_seen":null,"sent":0,"received":0,"unacked":0}],"off":null}`)
		code, body = 500, "broker refused Admin"
		call("GET", agentPath+as, 503, 1, unavailable)
		code, body = 200, `{"agent":"a","entries":[{"seq":7,"kind":"tool","text":"<tag> broker-token-fixture"}],"has_more":true}`
		call("GET", transcript+as+"&after=6&before=9&message=m_1&limit=2&ignored=1", 200, 1,
			`{"agent":"a","entries":[{"seq":7,"id":"","kind":"tool","status":"","text":"<tag> [token]","at":"0001-01-01T00:00:00Z"}],"has_more":true}`)
		call("GET", agentPath+"/BAD/transcript"+as, 404, 0, unknown)
		code, body = 404, "unknown agent\n"
		call("GET", transcript+as, 404, 1, unknown)
		body = "404 page not found"
		call("GET", transcript+as, 503, 1, unavailable)
		code, body = 400, "invalid page"
		call("GET", transcript+as, 400, 1, `{"error":"bad page"}`)
		code, body = 200, `{"off":{"by":"broker-token-fixture"}}`
		call("POST", off+as, 200, 1, `{"off":{"by":"[token]"}}`)
		code, body = 204, ""
		call("POST", off+as, 200, 2, stopped)
		public := s.factoryRoutes(s.routes())
		for _, fixture := range []struct {
			method, path, wantBody string
			wantCalls              int
		}{
			{"GET", agentPath, `{"agents":[],"off":{"at":"2026-01-02T03:04:05Z","by":"[token]"}}`, 1},
			{"GET", transcript, `{"agent":"a","entries":[],"has_more":false}`, 1},
			{"POST", off, stopped, 2},
		} {
			if fixture.path == transcript {
				code, body = 200, `{"agent":"a","entries":[]}`
			} else {
				code, body = 204, ""
			}
			before := calls
			rec := factoryTestCall(public, fixture.method, fixture.path, "", factoryAdminUser)
			check(rec, fixture.method, "/factory"+fixture.path, 200, calls-before, fixture.wantCalls, fixture.wantBody)
		}
		code, body = 500, "could not stop Admin"
		call("POST", off+as, 503, 1, `{"error":"could not stop crosstalk"}`)
		missing := loadCrosstalk(filepath.Join(t.TempDir(), "missing-token"), "https://fixture.invalid")
		if missing != nil {
			t.Fatal("missing token enabled the broker")
		}
		s.inbound.broker = missing
		call("GET", agentPath+as, 503, 0, unavailable)
		call("GET", transcript+as, 503, 0, unavailable)
		call("POST", off+as, 503, 0, unavailable)
		runCrosstalkFixtureLoop(s, t.Context())
		trace.log("missing token: inbox loop returned")
	})
}

type waitForBrokerCancel struct{ ctx context.Context }

func (wait waitForBrokerCancel) Read([]byte) (int, error) {
	<-wait.ctx.Done()
	return 0, wait.ctx.Err()
}

type brokerStreamTransport func(*http.Request) (*http.Response, error)

func (broker brokerStreamTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return broker(r)
}

func runCrosstalkFixtureLoop(s *server, ctx context.Context) {
	for _, loop := range s.crosstalkRegistry().loops() {
		loop(ctx)
	}
}
