package frontdesk

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	fakeRouterKey = "router-master-key-for-tests"
	loginA        = "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_abcde"
	codexStart    = `{"id":"` + loginA + `","provider":"codex","status":"pending","expires_at":1794250000,"sign_in_url":"https://auth.openai.com/codex/device","user_code":"QX7P-K2MD"}`
	claudeStart   = `{"id":"` + loginA + `","provider":"claude","status":"pending","expires_at":1794250000,"sign_in_url":"https://claude.ai/oauth/authorize?client_id=x&response_type=code&redirect_uri=https%3A%2F%2Fplatform.claude.com%2Foauth%2Fcode%2Fcallback&scope=user%3Ainference&code=true&state=s&code_challenge=c&code_challenge_method=S256"}`
	googleURL     = "https://accounts.google.com/o/oauth2/auth?access_type=offline&client_id=x&code_challenge=c&code_challenge_method=S256&prompt=consent&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&response_type=code&scope=x&state=s"
	googleStart   = `{"id":"` + loginA + `","provider":"google","status":"pending","expires_at":1794250000,"sign_in_url":"` + googleURL + `"}`
)

type routerAnswer struct {
	code int
	body string
}

// fakeRouter answers the router's admin login routes for each "METHOD path", and records what it got. It refuses a request
// without the master key or with an Origin header, as the router does.
func fakeRouter(t *testing.T, answers map[string]routerAnswer) (*server, *[]string) {
	t.Helper()
	var got []string
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+fakeRouterKey || r.Header.Get("Origin") != "" {
			w.WriteHeader(401)
			return
		}
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+string(b))
		a, ok := answers[r.Method+" "+r.URL.Path]
		if !ok {
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"error":{"code":"login_not_found"}}`)
			return
		}
		w.WriteHeader(a.code)
		_, _ = io.WriteString(w, a.body)
	}))
	t.Cleanup(router.Close)
	key := func(context.Context) (string, error) { return fakeRouterKey, nil }
	return newServer(config{logins: accountLogins{base: router.URL, key: key}}), &got
}

func serve(s *server, method, target, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.SetPathValue("id", strings.TrimPrefix(strings.SplitN(target, "?", 2)[0], "/account-logins/"))
	switch {
	case method == http.MethodPost && target == "/account-logins":
		s.startLogin(rec, req)
	case method == http.MethodPost:
		s.finishLogin(rec, req)
	default:
		s.loginStatus(rec, req)
	}
	return rec
}

func decodeLogin(t *testing.T, rec *httptest.ResponseRecorder) AccountLogin {
	t.Helper()
	var l AccountLogin
	if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil {
		t.Fatalf("%d %s: %v", rec.Code, rec.Body, err)
	}
	return l
}

func TestStartLoginGivesTheLinkAndCode(t *testing.T) {
	s, got := fakeRouter(t, map[string]routerAnswer{"POST /admin/accounts/login/start": {201, codexStart}})
	rec := serve(s, http.MethodPost, "/account-logins", `{"sender":"admin","provider":"codex"}`)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	want := AccountLogin{ID: loginA, Provider: "codex", Status: "pending", URL: "https://auth.openai.com/codex/device", UserCode: "QX7P-K2MD", ExpiresAt: 1794250000}
	if l := decodeLogin(t, rec); l != want {
		t.Errorf("got %+v, want %+v", l, want)
	}
	if len(*got) != 1 || (*got)[0] != `POST /admin/accounts/login/start {"provider":"codex"}` {
		t.Errorf("router got %q", *got)
	}
	if strings.Contains(rec.Body.String(), fakeRouterKey) {
		t.Error("the router key reached the answer")
	}
}

func TestStartGoogleLogin(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		status       int
	}{
		{"valid", googleStart, 200},
		{"wrong host", strings.Replace(googleStart, "accounts.google.com", "evil.example", 1), 503},
		{"wrong path", strings.Replace(googleStart, "/o/oauth2/auth", "/other", 1), 503},
		{"wrong redirect", strings.Replace(googleStart, "antigravity.google", "evil.example", 1), 503},
		{"extra key", strings.Replace(googleStart, "&state=s", "&state=s&code=true", 1), 503},
		{"duplicate key", strings.Replace(googleStart, "&state=s", "&state=s&state=t", 1), 503},
		{"missing key", strings.Replace(googleStart, "&state=s", "", 1), 503},
		{"user code", strings.TrimSuffix(googleStart, "}") + `,"user_code":"QX7P-K2MD"}`, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, got := fakeRouter(t, map[string]routerAnswer{"POST /admin/accounts/login/start": {201, tc.answer}})
			rec := serve(s, http.MethodPost, "/account-logins", `{"sender":"admin","provider":"google"}`)
			if rec.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if len(*got) != 1 || (*got)[0] != `POST /admin/accounts/login/start {"provider":"google"}` {
				t.Errorf("router got %q", *got)
			}
			if rec.Code == 200 {
				want := AccountLogin{ID: loginA, Provider: "google", Status: "pending", URL: googleURL, ExpiresAt: 1794250000}
				if l := decodeLogin(t, rec); l != want || strings.Contains(rec.Body.String(), "user_code") {
					t.Errorf("got %s, want %+v without user_code", rec.Body, want)
				}
			}
		})
	}
}

// Only Admin adds accounts: a teammate's word, an unknown provider or a bad body never reaches the router.
func TestLoginRefusesEveryoneButAdmin(t *testing.T) {
	s, got := fakeRouter(t, map[string]routerAnswer{"POST /admin/accounts/login/start": {201, codexStart}})
	for _, c := range []struct {
		method, target, body string
		code                 int
	}{
		{"POST", "/account-logins", `{"sender":"bob@staff.example.com","provider":"codex"}`, 403},
		{"POST", "/account-logins", `{"sender":"","provider":"codex"}`, 403},
		{"POST", "/account-logins", `{"sender":"admin","provider":"gemini"}`, 400},
		{"POST", "/account-logins", `{"sender":"admin","provider":"codex","extra":1}`, 400},
		{"POST", "/account-logins", `{"sender":"admin","provider":"codex"}{}`, 400},
		{"POST", "/account-logins/" + loginA, `{"sender":"bob@staff.example.com","code":"abc"}`, 403},
		{"POST", "/account-logins/" + loginA, `{"sender":"admin","code":"  "}`, 400},
		{"POST", "/account-logins/..%2fusage", `{"sender":"admin","code":"abc"}`, 404},
		{"GET", "/account-logins/" + loginA + "?as=bob@staff.example.com", "", 403},
		{"GET", "/account-logins/" + loginA, "", 403},
		{"GET", "/account-logins/short?as=admin", "", 404},
	} {
		if rec := serve(s, c.method, c.target, c.body); rec.Code != c.code {
			t.Errorf("%s %s %s: %d, want %d", c.method, c.target, c.body, rec.Code, c.code)
		}
	}
	if len(*got) != 0 {
		t.Errorf("router was asked: %q", *got)
	}
}

// A router answer that doesn't look like a new sign-in, such as a link to another page, is not passed to the page.
func TestStartLoginRefusesAnOddAnswer(t *testing.T) {
	for _, a := range []string{
		strings.Replace(codexStart, "auth.openai.com", "evil.example", 1),
		strings.Replace(codexStart, "https://", "http://", 1),
		strings.Replace(codexStart, "/codex/device", "/codex/device?key=MASTER", 1),
		strings.Replace(codexStart, "/codex/device", "/other", 1),
		strings.Replace(codexStart, `"QX7P-K2MD"`, `"<script>"`, 1),
		strings.Replace(codexStart, `,"user_code":"QX7P-K2MD"`, ``, 1), // Codex always has a code
		strings.Replace(codexStart, `"pending"`, `"succeeded"`, 1),
		strings.Replace(codexStart, `"pending"`, `"weird"`, 1),
		strings.Replace(codexStart, loginA, "../x", 1),
		strings.Replace(codexStart, `"expires_at":1794250000,`, ``, 1),
		strings.Replace(codexStart, `"provider":"codex"`, `"provider":"claude"`, 1),
		codexStart + `garbage`,
		codexStart + strings.Repeat(" ", 64<<10) + `garbage`,
		`not json`,
	} {
		s, _ := fakeRouter(t, map[string]routerAnswer{"POST /admin/accounts/login/start": {201, a}})
		if rec := serve(s, http.MethodPost, "/account-logins", `{"sender":"admin","provider":"codex"}`); rec.Code != 503 {
			t.Errorf("%s: %d, want 503", a, rec.Code)
		}
	}
	// Claude's authorize link carries the OAuth request and nothing else
	for _, a := range []string{
		strings.Replace(claudeStart, "client_id=x", "key=MASTER&client_id=x", 1),
		strings.Replace(claudeStart, "https%3A%2F%2Fplatform.claude.com%2Foauth%2Fcode%2Fcallback", "https%3A%2F%2Fevil.example%2Fcb", 1),
		strings.Replace(claudeStart, "&state=s", "&state=s&state=t", 1),
	} {
		s, _ := fakeRouter(t, map[string]routerAnswer{"POST /admin/accounts/login/start": {201, a}})
		if rec := serve(s, http.MethodPost, "/account-logins", `{"sender":"admin","provider":"claude"}`); rec.Code != 503 {
			t.Errorf("%s: %d, want 503", a, rec.Code)
		}
	}
	s, _ := fakeRouter(t, map[string]routerAnswer{"POST /admin/accounts/login/start": {201, claudeStart}})
	if l := decodeLogin(t, serve(s, http.MethodPost, "/account-logins", `{"sender":"admin","provider":"claude"}`)); !strings.HasPrefix(l.URL, "https://claude.ai/oauth/authorize?") || l.UserCode != "" {
		t.Errorf("claude start: %+v", l)
	}
}

// Finishing hands over the trimmed code and answers with the sign-in as it then stands; status answers never carry the
// link or the code, and the router's refusals reach the page with their meaning.
func TestLoginFinishAndStatus(t *testing.T) {
	installing := `{"id":"` + loginA + `","provider":"claude","status":"installing","expires_at":1794250000,"sign_in_url":"https://claude.ai/oauth/authorize","user_code":"LEAK","access_token":"secret"}`
	s, got := fakeRouter(t, map[string]routerAnswer{
		"POST /admin/accounts/login/" + loginA + "/finish": {202, `{"id":"` + loginA + `","status":"processing"}`},
		"GET /admin/accounts/login/" + loginA:              {200, installing},
	})
	rec := serve(s, http.MethodPost, "/account-logins/"+loginA, `{"sender":"admin","code":" pasted-code#state "}`)
	l := decodeLogin(t, rec)
	if rec.Code != 200 || l.Status != "installing" || l.URL != "" || l.UserCode != "" || strings.Contains(rec.Body.String(), "secret") {
		t.Errorf("finish: %d %s", rec.Code, rec.Body)
	}
	if (*got)[0] != `POST /admin/accounts/login/`+loginA+`/finish {"code":"pasted-code#state"}` {
		t.Errorf("router got %q", *got)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("a sign-in answer may be cached")
	}
	rec = serve(s, http.MethodGet, "/account-logins/"+loginA+"?as=admin", "")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "LEAK") || strings.Contains(rec.Body.String(), "https://") {
		t.Errorf("status: %d %s", rec.Code, rec.Body)
	}
	if rec := serve(s, http.MethodGet, "/account-logins/ZZZZZZZZZZZZZZZZZZZZZZZZZ?as=admin", ""); rec.Code != 404 {
		t.Errorf("unknown sign-in: %d", rec.Code)
	}
	// a finish acceptance that isn't one is not passed on
	s, _ = fakeRouter(t, map[string]routerAnswer{
		"POST /admin/accounts/login/" + loginA + "/finish": {202, `{"id":"` + loginA + `","status":"BOGUS"}`},
		"GET /admin/accounts/login/" + loginA:              {200, installing},
	})
	if rec := serve(s, http.MethodPost, "/account-logins/"+loginA, `{"sender":"admin","code":"x"}`); rec.Code != 503 {
		t.Errorf("bogus acceptance: %d", rec.Code)
	}
	for code, want := range map[int]int{400: 400, 401: 503, 403: 503, 409: 409, 410: 410, 429: 429, 502: 503} {
		s, _ := fakeRouter(t, map[string]routerAnswer{"POST /admin/accounts/login/" + loginA + "/finish": {code, `{"error":{}}`}})
		if rec := serve(s, http.MethodPost, "/account-logins/"+loginA, `{"sender":"admin","code":"x"}`); rec.Code != want {
			t.Errorf("router %d: %d, want %d", code, rec.Code, want)
		}
	}
	// an answer about another sign-in is not this one's
	other := strings.Replace(installing, loginA, "OtherOtherOtherOtherOther", 1)
	s, _ = fakeRouter(t, map[string]routerAnswer{"GET /admin/accounts/login/" + loginA: {200, other}})
	if rec := serve(s, http.MethodGet, "/account-logins/"+loginA+"?as=admin", ""); rec.Code != 503 {
		t.Errorf("other sign-in's answer: %d", rec.Code)
	}
}
