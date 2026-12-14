package frontdesk

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/crosstalk"
)

// crosstalkStub is the broker: it keeps what front-desk sends and acks, and streams the messages queued for it.
type crosstalkStub struct {
	failSend     bool
	failWithdraw bool
	failAck      int // acks to refuse before accepting
	mu           sync.Mutex
	sent         []map[string]any
	acked        []string
	withdrawn    []string
	inbox        []crosstalk.Message
	wake         chan struct{}
}

func (b *crosstalkStub) start(t *testing.T) *crosstalk.Client {
	t.Helper()
	b.wake = make(chan struct{}, 1)
	srv := httptest.NewServer(b.handler())
	t.Cleanup(srv.Close)
	return crosstalk.New(crosstalk.Config{BaseURL: srv.URL, Token: "tok", NewID: newID})
}

func (b *crosstalkStub) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/mcp":
			var req struct {
				Params struct {
					Name      string         `json:"name"`
					Arguments map[string]any `json:"arguments"`
				} `json:"params"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			b.mu.Lock()
			var result any
			switch req.Params.Name {
			case "agent_send":
				b.sent = append(b.sent, req.Params.Arguments)
				if b.failSend {
					b.mu.Unlock()
					http.Error(w, "broker down", http.StatusServiceUnavailable)
					return
				}
				result = map[string]any{"message_id": brokerMessageID(len(b.sent))}
			case "agent_ack":
				if b.failAck > 0 {
					b.failAck--
					b.mu.Unlock()
					http.Error(w, "broker down", http.StatusServiceUnavailable)
					return
				}
				ids := req.Params.Arguments["message_ids"].([]any)
				b.acked = append(b.acked, ids[0].(string))
				result = map[string]any{"acked": ids}
			case "agent_withdraw":
				if b.failWithdraw {
					b.mu.Unlock()
					http.Error(w, "broker down", http.StatusServiceUnavailable)
					return
				}
				for _, id := range req.Params.Arguments["message_ids"].([]any) {
					b.withdrawn = append(b.withdrawn, id.(string))
				}
				result = map[string]any{"withdrawn": b.withdrawn}
			}
			b.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"structuredContent": result}})
		case "/v1/events":
			w.Header().Set("Content-Type", "text/event-stream")
			var after int64
			_, _ = fmt.Sscan(r.URL.Query().Get("after"), &after)
			for {
				b.mu.Lock()
				for _, m := range b.inbox {
					if m.Seq > after && !strings.Contains(strings.Join(b.acked, " "), m.ID) {
						raw, _ := json.Marshal(m)
						_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", raw)
						after = m.Seq
					}
				}
				b.mu.Unlock()
				w.(http.Flusher).Flush()
				select {
				case <-b.wake:
				case <-r.Context().Done():
					return
				}
			}
		}
	}
}

func (b *crosstalkStub) deliver(m crosstalk.Message) {
	b.mu.Lock()
	m.Seq = int64(len(b.inbox) + 1)
	b.inbox = append(b.inbox, m)
	b.mu.Unlock()
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

func (b *crosstalkStub) sentTexts() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, m := range b.sent {
		out = append(out, fmt.Sprint(m["recipients"])+" "+m["message"].(string))
	}
	return out
}

func brokerMessageID(number int) string { return fmt.Sprintf("m_%024d", number) }

func brokerReply(number int, body string, at time.Time) crosstalk.Message {
	return crosstalk.Message{ID: fmt.Sprintf("m_reply_%d", number), From: "review-agent", ReplyTo: brokerMessageID(number), Body: body, CreatedAt: at}
}

func (b *crosstalkStub) checkRequests(t *testing.T, ids ...string) {
	t.Helper()
	got := b.sentTexts()
	if len(got) != len(ids) {
		t.Fatalf("broker got %q, want requests %v", got, ids)
	}
	for idx, id := range ids {
		if !strings.Contains(got[idx], "\n\n(Request "+id+" from Front desk.") {
			t.Errorf("broker got %q, want request %s", got[idx], id)
		}
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func TestCrosstalkRedactsEscapedToken(t *testing.T) {
	const secret = "secret-token"
	const escaped = `sec\u0072et-token`
	const body = `{"off":{"by":"Bearer ` + escaped + `"}}`
	c := testCrosstalkClient(secret, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, body)
	})
	s := newServer(config{})
	s.inbound = &inboundRuntime{broker: c}
	res := approvalsCall(s.routes(), http.MethodPost, "/crosstalk/off?as=admin", "")
	var decoded struct{ Off struct{ By string } }
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &decoded) != nil || decoded.Off.By != "Bearer [token]" {
		t.Fatalf("off did not redact the decoded token: %d %s", res.Code, res.Body)
	}
}

func TestCrosstalkEmptyTokenFileIsOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t")
	_ = os.WriteFile(path, []byte(" \n"), 0o600)
	if c := loadCrosstalk(path, "https://x"); c != nil {
		t.Fatal("an empty token file turned the route on")
	}
}

// GET /crosstalk/agents passes on the broker's list, to Admin only; without a broker it is a plain 503 and nothing of
// the broker's answer or the token shows.
func TestCrosstalkAgents(t *testing.T) {
	const list = `{"agents":[{"id":"a","description":"A","online":true,"last_seen":"2026-01-02T03:04:05Z","sent":1,"received":2,"unacked":1},{"id":"b","description":"","online":false,"last_seen":null,"sent":0,"received":0,"unacked":0}],"off":{"at":"2026-01-02T03:04:05Z","by":"front-desk"}}`
	code, body, reads := 200, list, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		if r.URL.Path != "/v1/agents" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("broker got %s %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	s := &server{inbound: &inboundRuntime{broker: crosstalk.New(crosstalk.Config{BaseURL: srv.URL, Token: "tok", NewID: newID})}}
	get := func(as string) (int, string) {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/crosstalk/agents"+as, nil))
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}
	for _, as := range []string{"", "?as=teammate@staff.example.com", "?as=factory-test", "?as=local-codex", "?as=admin&as=x"} {
		if c, b := get(as); c != 403 {
			t.Errorf("%q: %d %s", as, c, b)
		}
	}
	if reads != 0 {
		t.Errorf("the broker was read %d times for refused callers", reads)
	}
	if c, b := get("?as=admin"); c != 200 || b != list {
		t.Errorf("admin: %d %s", c, b)
	}
	for _, bad := range []struct {
		code int
		body string
	}{{500, "oops tok"}, {403, "no"}, {200, "not json"}, {200, "{}"}, {200, `{"agents":[{"last_seen":"tok"}]}`}} {
		code, body = bad.code, bad.body
		if c, b := get("?as=admin"); c != 503 || !strings.Contains(b, "crosstalk unavailable") || strings.Contains(b, "tok") {
			t.Errorf("broker %d %q: %d %s", bad.code, bad.body, c, b)
		}
	}
	code, body = 200, `{"agents":[{"id":"a","description":"tok"}]}`
	if c, b := get("?as=admin"); c != 200 || strings.Contains(b, `"tok"`) {
		t.Errorf("echoed token: %d %s", c, b)
	}
	body = `{"agents":[{"last_seen":"tok"}]}`
	if _, err := s.inbound.broker.Agents(context.Background()); err == nil || strings.Contains(err.Error(), `"tok"`) {
		t.Errorf("error quotes the token: %v", err)
	}
	s.inbound.broker = nil
	if c, _ := get("?as=admin"); c != 503 {
		t.Errorf("no token: %d", c)
	}
}

// GET /crosstalk/agents/{id}/transcript passes on the broker's page and its cursors, to Admin only.
func TestCrosstalkTranscript(t *testing.T) {
	const page = `{"agent":"a","entries":[{"seq":7,"id":"t/c","thread_id":"th","turn_id":"t","kind":"tool","status":"completed","name":"shell","input":"ls <x>","text":"ok","duration_ms":12,"at":"2026-01-02T03:04:05Z"},{"seq":8,"id":"t","kind":"turn","status":"completed","at":"2026-01-02T03:04:06Z"}],"has_more":true}`
	code, body, asked := 200, page, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.RequestURI()
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("broker got %q", r.Header.Get("Authorization"))
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	s := &server{inbound: &inboundRuntime{broker: crosstalk.New(crosstalk.Config{BaseURL: srv.URL, Token: "tok", NewID: newID})}}
	get := func(agent, query string) (int, string) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/crosstalk/agents/"+url.PathEscape(agent)+"/transcript"+query, nil)
		if agent == "" {
			req.Pattern = "GET /crosstalk/agents/{id}/transcript"
			s.crosstalkRegistry()[0].route.ServeHTTP(rec, req)
		} else {
			s.routes().ServeHTTP(rec, req)
		}
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}
	for _, as := range []string{"", "?as=teammate@staff.example.com", "?as=factory-test", "?as=local-codex", "?as=admin&as=x"} {
		if c, b := get("a", as); c != 403 || asked != "" {
			t.Errorf("%q: %d %s, broker asked %q", as, c, b, asked)
		}
	}
	c, b := get("a", "?as=admin&after=6&limit=2&other=1")
	var got, want any
	_, _ = json.Unmarshal([]byte(b), &got), json.Unmarshal([]byte(page), &want)
	if c != 200 || !reflect.DeepEqual(got, want) || asked != "/v1/agents/a/transcript?after=6&limit=2" {
		t.Errorf("%d %s, broker asked %s", c, b, asked)
	}
	if _, _ = get("a", "?as=admin&message=m_1"); asked != "/v1/agents/a/transcript?message=m_1" {
		t.Errorf("broker asked %s", asked)
	}
	asked = ""
	for _, bad := range []string{"../x", "A", ""} {
		if c, _ := get(bad, "?as=admin"); c != 404 || asked != "" {
			t.Errorf("agent %q: %d, broker asked %q", bad, c, asked)
		}
	}
	for _, x := range []struct {
		code int
		body string
		want int
	}{{404, "unknown agent\n", 404}, {404, "404 page not found", 503}, {400, "after must be", 400}, {403, "no tok", 503}, {500, "tok", 503}, {200, "{}", 503}, {200, "no", 503}} {
		code, body = x.code, x.body
		if c, b := get("a", "?as=admin"); c != x.want || strings.Contains(b, "tok") {
			t.Errorf("broker %d %q: %d %s", x.code, x.body, c, b)
		}
	}
	s.inbound.broker = nil
	if c, _ := get("a", "?as=admin"); c != 503 {
		t.Errorf("no token: %d", c)
	}
}

func testCrosstalkClient(token string, handler http.HandlerFunc) *crosstalk.Client {
	transport := brokerStreamTransport(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		handler(rec, r)
		return rec.Result(), nil
	})
	return crosstalk.New(crosstalk.Config{BaseURL: "https://example.invalid", Token: token, Transport: transport})
}
