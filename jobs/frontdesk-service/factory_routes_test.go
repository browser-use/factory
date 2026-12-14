package frontdesk

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func withGateUser(ctx context.Context, u gateUser) context.Context {
	return context.WithValue(ctx, gateUserKey{}, u)
}

func factoryTestRequest(method, route, body string, user gateUser) *http.Request {
	req := httptest.NewRequest(method, "/factory"+route, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if user.Email != "" {
		req = req.WithContext(withGateUser(req.Context(), user))
	}
	return req
}

func factoryTestCall(h http.Handler, method, route, body string, user gateUser) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, factoryTestRequest(method, route, body, user))
	return w
}

var factoryAdminUser = gateUser{Email: "admin@staff.example.com", Admin: true}

// A user put in the context by the caller is not an envelope: wrapRoutes still asks the gate.
func TestFactoryRoutesNeedTheGateEnvelope(t *testing.T) {
	s := newServer(config{})
	h := s.wrapRoutes(s.routes())
	for _, user := range []gateUser{{}, factoryAdminUser} {
		if w := factoryTestCall(h, "GET", "/status", "", user); w.Code != 401 {
			t.Fatalf("status = %d; want 401", w.Code)
		}
	}
}

func TestFactoryRoutePoliciesAndIdentity(t *testing.T) {
	t.Setenv("ENV", "production")
	// the voice routes answer here: their providers are a port nothing listens on, so no test call leaves the machine
	openAI, gemini := openAIVoice, geminiVoice
	openAIVoice, geminiVoice = "http://127.0.0.1:1", "http://127.0.0.1:1"
	t.Cleanup(func() { openAIVoice, geminiVoice = openAI, gemini })
	const msg = "msg_0123456789abcdef0123456789abcdef"
	const chat = "01234567-0123-0123-0123-0123456789ab"
	const signIn = "test-login-id-123456"
	const approval = "/approvals/123.456"
	const loginReply = `{"id":"` + signIn + `","provider":"codex","status":"pending","url":"https://example.test","user_code":"code","expires_at":123}`
	const orderReply = `{"ok":true,"saved_at":123}`
	for _, route := range []struct {
		method, browser, service, pattern string
		body, reply, rule, identity       string
		status                            int
	}{
		{"GET", "/desks?active=1", "/desks", "GET /desks", "", `{}`, "", "as", 200},
		{"GET", "/status", "/status", "GET /status", "", `{}`, "testJail", "as", 200},
		{"GET", "/notes/file", "/notes/file", "GET /notes/file", "", `{}`, "admin", "as", 200},
		{"GET", "/notes/image", "/notes/image", "GET /notes/image", "", `{}`, "admin", "as", 200},
		{"GET", "/slack-log", "/slack-log", "GET /slack-log", "", `{}`, "admin", "as", 200},
		{"GET", "/ai-usage", "/ai-usage", "GET /ai-usage", "", `{}`, "admin", "as", 200},
		{"GET", "/live/shipped", "/live/shipped", "GET /live/shipped", "", `{}`, "admin", "as", 200},
		{"GET", "/live/decided", "/live/decided", "GET /live/decided", "", `{}`, "admin", "as", 200},
		{"GET", "/live/incidents", "/live/incidents", "GET /live/incidents", "", `{}`, "admin", "as", 200},
		{"GET", "/live/issue-waits", "/live/issue-waits", "GET /live/issue-waits", "", `{}`, "admin", "as", 200},
		{"GET", "/crosstalk/agents", "/crosstalk/agents", "GET /crosstalk/agents", "", `{}`, "admin", "as", 200},
		{"GET", "/crosstalk/agents/agent/transcript?after=41&limit=200", "/crosstalk/agents/agent/transcript", "GET /crosstalk/agents/{id}/transcript", "", `{}`, "admin", "as", 200},
		{"GET", "/docs/file?path=reference.md", "/docs/file", "GET /docs/file", "", `{}`, "testJail", "as", 200},
		{"GET", "/media/123/0", "/chat-media/123/0", "GET /chat-media/{id}/{n}", "", `{}`, "testMedia", "as", 200},
		{"GET", "/task-images/123", "/task-images/123", "GET /task-images/{id}", "", `{}`, "", "as", 200},
		{"POST", "/messages?queued=1&task=thread&chat_only=1", "/messages", "POST /messages", `{"text":"Hello"}`, `{"id":"sent"}`, "", "sender", 202},
		{"PATCH", "/messages/" + msg, "/messages/" + msg, "PATCH /messages/{id}", `{"text":"Edit"}`, `{"id":"sent"}`, "", "as", 200},
		{"DELETE", "/messages/" + msg, "/messages/" + msg, "DELETE /messages/{id}", "", `{"id":"sent"}`, "", "as", 200},
		{"POST", "/messages/" + msg + "/up", "/messages/" + msg + "/up", "POST /messages/{id}/{action}", `{}`, `{"id":"sent"}`, "", "as", 200},
		{"POST", "/side-chat/" + chat, "/side-chat/" + chat, "POST /side-chat/{chat}", "multipart", `{"id":"sent"}`, "notTest", "sender", 202},
		{"POST", "/alerts/alert/close", "/alerts/alert/close", "POST /alerts/{id}/{action}", "", `{"id":"alert"}`, "notTest", "by", 200},
		{"POST", "/switch", "/switch", "POST /switch", `{"state":"off"}`, `{"state":"off"}`, "notTest", "sender", 200},
		{"POST", approval + "/answer", approval + "/answer", "POST /approvals/{ts}/answer", `{"kind":"approve"}`, `{"answered":"Approved"}`, "", "sender", 200},
		{"POST", approval + "/share", approval + "/share", "POST /approvals/{ts}/share", `{"teammates":["lena.w"]}`, `{"shared_with":["lena.w"],"dm_failed":[]}`, "share", "sender", 200},
		{"POST", approval + "/chat", approval + "/chat", "POST /approvals/{ts}/chat", `{"text":"Chat"}`, `{"answered":"Sent"}`, "", "sender", 200},
		{"POST", "/push/subscriptions", "/push/subscriptions", "POST /push/subscriptions", `{"endpoint":"push","p256dh":"p","auth":"a"}`, `{"subscribed":true}`, "notTest", "sender", 200},
		{"POST", "/push/test", "/push/test", "POST /push/test", `{"endpoint":"push"}`, `{"sent":true}`, "notTest", "sender", 200},
		{"POST", "/settings/card-reminders", "/settings/card-reminders", "POST /settings/card-reminders", `{"every":"hour"}`, `{"every":"hour"}`, "notTest", "sender", 200},
		{"POST", "/explainers/read", "/explainers/read", "POST /explainers/read", `{"id":"file"}`, `{"ok":true}`, "", "sender", 200},
		{"POST", "/explainers/unread", "/explainers/unread", "POST /explainers/unread", `{"id":"file"}`, `{"ok":true}`, "", "sender", 200},
		{"POST", "/explainers/read-all", "/explainers/read-all", "POST /explainers/read-all", `{}`, `{"ok":true}`, "", "sender", 200},
		{"POST", "/notes/file", "/notes/file", "POST /notes/file", `{"path":"note.md","text":"note"}`, `{"path":"note.md","modified":"2026-11-27T12:00:00Z"}`, "admin", "sender", 200},
		{"POST", "/account-logins", "/account-logins", "POST /account-logins", `{"provider":"codex"}`, loginReply, "admin", "sender", 200},
		{"POST", "/account-logins/" + signIn, "/account-logins/" + signIn, "POST /account-logins/{id}", `{"code":"abc"}`, loginReply, "admin", "sender", 200},
		{"GET", "/account-logins/" + signIn, "/account-logins/" + signIn, "GET /account-logins/{id}", "", loginReply, "admin", "as", 200},
		{"POST", "/ai-usage/order", "/ai-usage/order", "POST /ai-usage/order", `{"provider":"claude","accounts":["claude-id"]}`, orderReply, "admin", "sender", 200},
		{"POST", "/ai-usage/order", "/ai-usage/order", "POST /ai-usage/order", `{"provider":"claude","accounts":["claude-id"],"automatic":true}`, orderReply, "admin", "sender", 200},
		{"POST", "/ai-usage/remove", "/ai-usage/remove", "POST /ai-usage/remove", `{"provider":"claude","account":"claude-id"}`, orderReply, "admin", "sender", 200},
		{"POST", "/voice/session", "", "", `{}`, "", "notTest", "", 502},
		{"POST", "/voice/call", "", "", `{"engine":"gemini-live"}`, "", "notTest", "", 502},
		{"POST", "/reconnected", "/health/events", "POST /health/events", `{"ms":42000,"read":"status","status":0}`, `{"recorded":true}`, "", "sender", 204},
		{"POST", "/crosstalk/off", "/crosstalk/off", "POST /crosstalk/off", "", `{}`, "admin", "as", 200},
	} {
		t.Run(route.method+" "+route.browser, func(t *testing.T) {
			for _, who := range []struct {
				label, login string
				user         gateUser
			}{
				{"absent", "", gateUser{}},
				{"admin", primaryAdminLogin, factoryAdminUser},
				{"bob", secondaryAdminFixture, gateUser{Email: secondaryAdminFixture, Admin: true}},
				{"staff", lena, gateUser{Email: lena}},
			} {
				t.Run(who.label, func(t *testing.T) {
					service := http.NewServeMux()
					called := false
					if route.pattern != "" {
						service.HandleFunc(route.pattern, func(w http.ResponseWriter, r *http.Request) {
							called = true
							if r.URL.Path != route.service || r.Method != route.method || r.Header.Get("Authorization") != "" {
								t.Errorf("unexpected dispatched request: %s %s, headers %v", r.Method, r.URL, r.Header)
							}
							if r.URL.Query().Has("AS") || r.URL.Query().Has("sender") {
								t.Errorf("identity query was not removed: %s", r.URL)
							}
							got := r.URL.Query().Get("as")
							if route.body == "multipart" {
								sender, _, _, _, _, err := readUpload(w, r, filepath.Join(t.TempDir(), "upload"))
								if err != nil {
									t.Fatal(err)
								}
								got = sender
							} else if route.identity != "as" {
								var body map[string]any
								if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
									t.Fatal(err)
								}
								got, _ = body[route.identity].(string)
							}
							if got != who.login {
								t.Errorf("dispatched identity = %q; want %q", got, who.login)
							}
							if route.rule == "share" && !isAdmin(got) {
								w.WriteHeader(403)
								return
							}
							w.Header().Set("Content-Type", "application/json")
							if route.status == 202 {
								w.WriteHeader(202)
							}
							_, _ = io.WriteString(w, route.reply)
						})
					}
					h := newServer(config{}).factoryRoutes(service)
					path, sep := route.browser, "?"
					if strings.Contains(path, "?") {
						sep = "&"
					}
					body := route.body
					if strings.HasPrefix(body, "{") {
						body = `{"Sender":"spoof","as":"admin"` + strings.TrimPrefix(body, "{")
						if route.body != `{}` {
							body = strings.Replace(body, `"admin"`, `"admin",`, 1)
						}
					}
					req := factoryTestRequest(route.method, path+sep+"as=spoof&AS=admin&sender=spoof", body, who.user)
					req.Header.Set("Authorization", "Bearer fake")
					if route.body == "multipart" {
						factoryMultipart(t, req)
					}
					w := httptest.NewRecorder()
					h.ServeHTTP(w, req)
					want, wantCall := route.status, route.pattern != ""
					switch {
					case who.login == "":
						want, wantCall = 401, false
					case route.rule == "admin" && who.login != primaryAdminLogin:
						want, wantCall = 403, false
					case who.user.Test:
						want, wantCall = 403, false
					case route.rule == "testMedia" && who.user.Test:
						want, wantCall = 503, false
					case route.rule == "share" && !who.user.Admin:
						want = 403
					}
					if w.Code != want || called != wantCall {
						t.Fatalf("response %d, called=%v; want %d, called=%v: %s", w.Code, called, want, wantCall, w.Body)
					}
					if route.pattern == "GET /account-logins/{id}" && called && (strings.Contains(w.Body.String(), "user_code") || strings.Contains(w.Body.String(), "\"url\"")) {
						t.Fatalf("account login status exposed credentials: %s", w.Body)
					}
					if called && strings.HasPrefix(route.pattern, "POST /account-logins") &&
						(!strings.Contains(w.Body.String(), `"user_code":"code"`) || w.Header().Get("Cache-Control") != "no-store") {
						t.Fatalf("account login lost its code or cache policy: %s %s", w.Header(), w.Body)
					}
					if called && route.browser == "/reconnected" && w.Body.Len() != 0 {
						t.Fatalf("reconnect returned a body: %s", w.Body)
					}
				})
			}
		})
	}
}

func TestFactoryWriteValidationWithService(t *testing.T) {
	s, _ := statementFixture(t, nil)
	h := s.factoryRoutes(s.routes())
	for _, test := range []struct{ path, body string }{
		{"/switch", `{"state":"paused"}`},
		{"/approvals/3.3/share", `{"teammates":[]}`},
		{"/settings/card-reminders", `{"every":"weekly"}`},
		{"/reconnected", `{"ms":1,"read":"invalid","status":0}`},
	} {
		if w := factoryTestCall(h, "POST", test.path, test.body, factoryAdminUser); w.Code != 422 {
			t.Errorf("%s: %d %s; want 422", test.path, w.Code, w.Body)
		}
	}
	req := factoryTestRequest("POST", "/approvals/3.3/chat", "", factoryAdminUser)
	factoryMultipart(t, req)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("cross-site card upload: %d %s; want 403", w.Code, w.Body)
	}
}

func TestFactoryMissingApprovalShare(t *testing.T) {
	service := http.NewServeMux()
	service.HandleFunc("POST /approvals/{ts}/share", func(w http.ResponseWriter, r *http.Request) {
		fail(w, 404, "no such card")
	})
	h := newServer(config{}).factoryRoutes(service)
	for _, test := range []struct {
		name, ts, detail string
		status           int
	}{
		{"invalid timestamp", "invalid", "Approval not found", 404},
		{"stale card", "3.3", "Factory unavailable", 503},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := factoryTestCall(h, http.MethodPost, "/approvals/"+test.ts+"/share", `{"teammates":["lena.w"]}`, factoryAdminUser)
			want := statementJSON(t, map[string]string{"detail": test.detail})
			if w.Code != test.status || strings.TrimSpace(w.Body.String()) != want {
				t.Errorf("share = %d %s; want %d %s", w.Code, w.Body, test.status, want)
			}
		})
	}
}

func factoryMultipart(t *testing.T, r *http.Request) {
	t.Helper()
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	for name, value := range map[string]string{"text": "Hello", "Sender": "spoof", "as": "admin"} {
		if err := form.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	file, err := form.CreateFormFile("files", "notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(file, "attachment"); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", form.FormDataContentType())
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Body = io.NopCloser(&buf)
}

func TestFactoryPasskeyAnswerUsesOnlyTheGateStatement(t *testing.T) {
	s, statement := statementFixture(t, nil)
	h := s.factoryRoutes(s.routes())
	path := "/approvals/" + statement.Card + "/answer"
	statement.Sig = "deliberately-not-verified-here"
	body := `{"sender":"spoof","kind":"approve","approval_statement":` + statementJSON(t, statement) + `}`
	answer := func(approval string) *httptest.ResponseRecorder {
		user := factoryAdminUser
		user.Approval = approval
		return factoryTestCall(h, "POST", path, body, user)
	}
	encode := func(value approvalStatement) string {
		return base64.RawURLEncoding.EncodeToString([]byte(statementJSON(t, value)))
	}
	for name, change := range map[string]func(*approvalStatement){
		"version": func(v *approvalStatement) { v.Version++ },
		"card":    func(v *approvalStatement) { v.Card = "1.1" },
		"choice":  func(v *approvalStatement) { v.Choice = "2" },
		"feature": func(v *approvalStatement) { v.Feature = "other" },
		"sender":  func(v *approvalStatement) { v.Sender = secondaryAdminFixture },
	} {
		t.Run(name, func(t *testing.T) {
			wrong := statement
			change(&wrong)
			if w := answer(encode(wrong)); w.Code != 400 {
				t.Fatalf("mismatch: %d %s", w.Code, w.Body)
			}
		})
	}
	for _, value := range []string{"", "invalid base64!"} {
		if w := answer(value); w.Code != 400 {
			t.Fatalf("missing or malformed: %d %s", w.Code, w.Body)
		}
	}
	if ledger := ledgerOf(t, s.cfg.store); len(ledger) != 0 {
		t.Fatalf("refused answer reached ledger: %+v", ledger)
	}
	if w := answer(encode(statement)); w.Code != 200 || w.Body.String() != "{\"answered\":\"Approved\"}\n" {
		t.Fatalf("matching approval: %d %s", w.Code, w.Body)
	}
	ledger := s.cfg.store.ledgerLines(context.Background())
	if len(ledger) != 1 || !reflect.DeepEqual(ledger[0].ApprovalStatement, &statement) {
		t.Fatalf("ledger: %+v", ledger)
	}
}

func TestFactoryPasskeyStatementByAnswerKind(t *testing.T) {
	for _, test := range []struct {
		kind, text, choice, summary string
		needsStatement              bool
	}{
		{kind: "approve", summary: "Approved", needsStatement: true},
		{kind: "choose", choice: "A", summary: "Build A", needsStatement: true},
		{kind: "changes", text: "Not yet", summary: "Changes requested"},
		{kind: "cancelled", summary: "Closed"},
		{kind: "backlog", summary: "Filed as m:7; its worker starts in priority order"},
		{kind: "done", summary: "Done"},
	} {
		t.Run(test.kind, func(t *testing.T) {
			for _, withStatement := range []bool{false, true} {
				name := "without statement"
				if withStatement {
					name = "with statement"
				}
				t.Run(name, func(t *testing.T) {
					var choices []choice
					if test.choice != "" {
						choices = []choice{{test.choice, "A plan"}}
					}
					s, statement := statementCardFixture(t, choices, test.kind == "done")
					path := "/approvals/" + statement.Card + "/answer"
					if test.kind == "backlog" {
						factory := filepath.Join(t.TempDir(), "factory")
						if err := os.WriteFile(factory, []byte("#!/bin/sh\necho '{\"id\":\"m:7\"}'\n"), 0o700); err != nil {
							t.Fatal(err)
						}
						s.cfg.answers.factory = factory
					}
					h := s.factoryRoutes(s.routes())
					user := factoryAdminUser
					if test.choice != "" {
						statement.Choice = test.choice
					} else if !test.needsStatement {
						statement.Card = "1.1"
					}
					if withStatement {
						user.Approval = base64.RawURLEncoding.EncodeToString([]byte(statementJSON(t, statement)))
					}
					body := statementJSON(t, map[string]string{"kind": test.kind, "text": test.text, "choice": test.choice})
					w := factoryTestCall(h, "POST", path, body, user)
					ledger := s.cfg.store.ledgerLines(context.Background())
					if test.needsStatement && !withStatement {
						if w.Code != 400 || !strings.Contains(w.Body.String(), dashboardApprovalRequired) || len(ledger) != 0 {
							t.Fatalf("missing statement: %d %s; ledger: %+v", w.Code, w.Body, ledger)
						}
						return
					}
					if w.Code != 200 || w.Body.String() != statementJSON(t, map[string]string{"answered": test.summary})+"\n" {
						t.Fatalf("answer: %d %s; want 200 %q", w.Code, w.Body, test.summary)
					}
					if test.needsStatement {
						if len(ledger) != 1 || !reflect.DeepEqual(ledger[0].ApprovalStatement, &statement) {
							t.Fatalf("statement not stored: %+v", ledger)
						}
					} else {
						for _, line := range ledger {
							if line.ApprovalStatement != nil {
								t.Fatal("non-approval stored a statement")
							}
						}
					}
				})
			}
		})
	}
}

func TestFactoryMessageTextDetails(t *testing.T) {
	s := newServer(config{})
	h := s.factoryRoutes(s.routes())
	for _, test := range []struct {
		name, text, detail string
		status             int
	}{
		{"empty", "", "text is required", 422},
		{"whitespace", " \t", "text is required", 422},
		{"over byte limit", strings.Repeat("é", 4096) + "x", "text must be at most 8192 bytes", 413},
		{"NUL", "hello\x00world", "text must be valid UTF-8 without NUL", 422},
		{"NUL and over the limit", strings.Repeat("a", 8192) + "\x00", "text must be valid UTF-8 without NUL", 422},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := statementJSON(t, map[string]string{"text": test.text})
			w := factoryTestCall(h, "POST", "/messages", body, factoryAdminUser)
			if w.Code != test.status || w.Body.String() != statementJSON(t, map[string]string{"detail": test.detail})+"\n" {
				t.Fatalf("got %d %s; want %d %q", w.Code, w.Body, test.status, test.detail)
			}
		})
	}
}

func TestFactoryReadOnlyViewer(t *testing.T) {
	service := http.NewServeMux()
	service.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("as"); got != primaryAdminLogin {
			t.Errorf("viewer = %q", got)
		}
		respond(w, 200, struct{}{})
	})
	h := newServer(config{}).factoryRoutes(service)
	user := gateUser{Email: factoryCheck}
	for _, route := range []struct {
		method, path string
		code         int
	}{
		{"GET", "/status?as=spoof", 200},
		{"GET", "/slack-log", 403},
		{"GET", "/notes/file", 403},
		{"POST", "/messages", 403},
		{"POST", "/layout", 403},
	} {
		if w := factoryTestCall(h, route.method, route.path, `{}`, user); w.Code != route.code {
			t.Errorf("%s %s: %d, want %d: %s", route.method, route.path, w.Code, route.code, w.Body)
		}
	}
}

func TestFactoryMediaPreservesRangeAndSandbox(t *testing.T) {
	service := http.NewServeMux()
	service.HandleFunc("GET /chat-media/{id}/{n}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Cache-Control", "private, max-age=123")
		http.ServeContent(w, r, "clip.mp4", time.Time{}, strings.NewReader("abcdef"))
	})
	service.HandleFunc("GET /artifacts/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=123")
		_, _ = io.WriteString(w, "<p>artifact</p>")
	})
	h := newServer(config{}).factoryRoutes(service)
	for _, test := range []struct {
		value, body, contentRange string
		status                    int
	}{
		{"bytes=1-3", "bcd", "bytes 1-3/6", 206},
		{"bytes=0-1,3-4", "abcdef", "", 200},
	} {
		req := factoryTestRequest("GET", "/media/asset/0", "", factoryAdminUser)
		req.Header.Set("Range", test.value)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != test.status || w.Body.String() != test.body || w.Header().Get("Content-Range") != test.contentRange ||
			w.Header().Get("Cache-Control") != "private, max-age=123" || w.Header().Get("Content-Security-Policy") != filePolicy || w.Header().Get("Content-Type") != "video/mp4" {
			t.Errorf("range %q: %d %v %q", test.value, w.Code, w.Header(), w.Body.String())
		}
	}
	w := factoryTestCall(h, "GET", "/artifacts/asset", "", factoryAdminUser)
	if w.Code != 200 || w.Body.String() != "<p>artifact</p>" || w.Header().Get("Cache-Control") != "private, no-store" ||
		w.Header().Get("Content-Security-Policy") != filePolicy || w.Header().Get("Content-Disposition") != "attachment" {
		t.Errorf("artifact: %d %v %q", w.Code, w.Header(), w.Body.String())
	}
}

func TestFactoryHTMLFilesDownload(t *testing.T) {
	service := http.NewServeMux()
	for _, pattern := range []string{"GET /task-images/{id}", "GET /docs/file"} {
		service.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Disposition", "inline")
			_, _ = io.WriteString(w, "<p>preview</p>")
		})
	}
	h := newServer(config{}).factoryRoutes(service)
	for _, route := range []string{"/task-images/asset", "/docs/file?path=templates/example.html"} {
		t.Run(route, func(t *testing.T) {
			w := factoryTestCall(h, http.MethodGet, route, "", factoryAdminUser)
			if w.Code != 200 || w.Body.String() != "<p>preview</p>" || w.Header().Get("Content-Type") != "text/html; charset=utf-8" ||
				w.Header().Get("Content-Disposition") != "attachment" || w.Header().Get("Content-Security-Policy") != filePolicy ||
				w.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("HTML file = %d %v %q", w.Code, w.Header(), w.Body.String())
			}
		})
	}
}

func TestFactoryStreamFlushesInProcess(t *testing.T) {
	service := http.NewServeMux()
	w := httptest.NewRecorder()
	service.HandleFunc("GET /live/stream", func(out http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("as"); got != lena {
			t.Errorf("viewer = %q", got)
		}
		out.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(out, "event: snapshot\ndata: {}\n\n")
		if err := http.NewResponseController(out).Flush(); err != nil || !w.Flushed || w.Body.Len() == 0 {
			t.Fatalf("stream event did not flush before service returned: %v", err)
		}
	})
	h := newServer(config{}).factoryRoutes(service)
	h.ServeHTTP(w, factoryTestRequest("GET", "/live/stream?as=admin", "", gateUser{Email: lena}))
	if w.Code != 200 || w.Header().Get("Content-Type") != "text/event-stream" || w.Header().Get("X-Accel-Buffering") != "no" ||
		w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
		t.Errorf("stream: %d %v", w.Code, w.Header())
	}
}

func TestFactoryRequestValidation(t *testing.T) {
	s, _ := statementFixture(t, nil)
	h := s.factoryRoutes(s.routes())
	msg := "/messages/msg_0123456789abcdef0123456789abcdef"
	for _, test := range []struct {
		method, path, body, contentType string
		status                          int
	}{
		{"GET", "/conversation?desk=a&desk=b", "", "", 422},
		{"GET", "/conversation?Desk=a", "", "", 422},
		{"GET", "/notes%2Ffile", "", "", 404},
		{"POST", "/messages?queued=yes", `{"text":"later"}`, "application/json", 422},
		{"POST", "/messages?task=../wrong", `{"text":"reply"}`, "application/json", 422},
		{"POST", "/messages", `{"text":"a","text":"b","Sender":"spoof"}`, "application/json", 422},
		{"POST", "/messages", `{"text":"x","ref":"[]"}`, "application/json", 422},
		{"PATCH", msg, `text=x`, "application/x-www-form-urlencoded", 415},
		{"PATCH", msg, `{"Text":"x"}`, "application/json", 422},
		{"POST", msg + "/answer", "", "application/json", 422},
		{"POST", msg + "/steer", "not-json", "application/json", 422},
		{"POST", "/approvals/3.3/chat", `text=x`, "application/x-www-form-urlencoded", 415},
		{"POST", "/account-logins/short", `{"code":"x"}`, "application/json", 404},
		{"POST", "/reconnected", `{"phase":"failed","ms":-1,"read":"status","status":0}`, "application/json", 422},
		{"POST", "/reconnected", `{"read":"status"}`, "application/json", 422},
		{"POST", "/random-write", `{}`, "application/json", 405},
	} {
		req := factoryTestRequest(test.method, test.path, test.body, factoryAdminUser)
		req.Header.Set("Content-Type", test.contentType)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != test.status {
			t.Errorf("%s %s: %d; want %d: %s", test.method, test.path, w.Code, test.status, w.Body)
		}
	}
}
