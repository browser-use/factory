package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
)

const (
	testOrigin = "https://factory.example.com"
	testExtra  = "https://next.factory.example.com"
	firstIP    = "192.0.2.1"
	otherIP    = "192.0.2.2"
	adminEmail = "admin@example.com"
	staffEmail = "member@example.com"
)

type fixture struct {
	*testing.T
	gate        *gate
	now         time.Time
	code        map[string]googleCode
	vercelToken string
}

type googleCode struct {
	claims      map[string]any
	redirectURI string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{T: t, now: time.Now().UTC().Truncate(time.Second), code: make(map[string]googleCode)}
	key := newP256(t)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/keys":
			_, _ = writer.Write(toJSON(t, map[string]any{"keys": []map[string]string{{
				"kty": "EC", "crv": "P-256", "kid": "test", "alg": "ES256", "use": "sig",
				"x": b64(key.X.FillBytes(make([]byte, 32))), "y": b64(key.Y.FillBytes(make([]byte, 32))),
			}}}))
		case "/token":
			code := f.code[req.PostFormValue("code")]
			challenge := sha256.Sum256([]byte(req.PostFormValue("code_verifier")))
			if code.claims == nil || code.claims["pkce"] != b64(challenge[:]) || req.PostFormValue("client_id") != "factory-client" ||
				req.PostFormValue("client_secret") != "factory-secret" || req.PostFormValue("redirect_uri") != code.redirectURI {
				http.Error(writer, "exchange rejected", http.StatusBadRequest)
				return
			}
			jwt := b64([]byte(`{"alg":"ES256","kid":"test"}`)) + "." + b64(toJSON(t, code.claims))
			hash := sha256.Sum256([]byte(jwt))
			first, second, err := ecdsa.Sign(rand.Reader, key, hash[:])
			if err != nil {
				t.Error(err)
				http.Error(writer, "signing failed", http.StatusInternalServerError)
				return
			}
			signature := first.FillBytes(make([]byte, 32))
			signature = append(signature, second.FillBytes(make([]byte, 32))...)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write(toJSON(t, map[string]string{"access_token": "fake", "token_type": "Bearer", "id_token": jwt + "." + b64(signature)}))
		default:
			http.NotFound(writer, req)
		}
	}))
	t.Cleanup(server.Close)
	cfg := config{origin: testOrigin, rpID: "factory.example.com", googleClient: "factory-client", googleSecret: "factory-secret",
		extraOrigins: []string{testExtra}, admins: map[string]bool{adminEmail: true}, deadline: f.now.Add(time.Hour),
		testSignInEmail: mintTestEmail}
	provider := newGoogle(t.Context(), cfg, server.Client())
	provider.oauth.Endpoint.TokenURL = server.URL + "/token"
	provider.verifier = oidc.NewVerifier("https://accounts.google.com", oidc.NewRemoteKeySet(t.Context(), server.URL+"/keys"),
		&oidc.Config{ClientID: cfg.googleClient, SupportedSigningAlgs: []string{"ES256"}, Now: func() time.Time { return f.now }})
	var err error
	f.gate, err = newGate(cfg, newMemory(), provider)
	if err != nil {
		t.Fatal(err)
	}
	f.gate.now = func() time.Time { return f.now }
	vercel := newVercelFixture(t)
	f.gate.vercel = newVercelOIDC(testVercel, vercel.keys)
	f.vercelToken = vercel.validToken()
	for _, email := range []string{adminEmail, staffEmail} {
		put, err := write(accountKey(email), makeAccount(email, "Name of "+email, "seed", f.now), time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.gate.db.apply(t.Context(), put); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *fixture) call(method, path, address string, cookie *http.Cookie, body string, want int) *httptest.ResponseRecorder {
	f.Helper()
	return f.callHeaders(method, path, cookie, body, want, map[string]string{"X-Real-IP": address, "Origin": testOrigin})
}

func (f *fixture) callHeaders(method, path string, cookie *http.Cookie, body string, want int, headers map[string]string) *httptest.ResponseRecorder {
	f.Helper()
	req := httptest.NewRequest(method, testOrigin+basePath+path, strings.NewReader(body))
	if f.vercelToken != "" {
		req.Header.Set(vercelTokenHeader, f.vercelToken)
	}
	req.Header.Set("User-Agent", "factory-gate test")
	for name, value := range headers {
		if name == vercelTokenHeader && value == "" {
			req.Header.Del(name)
		} else {
			req.Header.Set(name, value)
		}
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	result := httptest.NewRecorder()
	f.gate.ServeHTTP(result, req)
	if result.Code != want {
		f.Fatalf("%s %s: status %d, want %d: %s", method, path, result.Code, want, result.Body)
	}
	return result
}

func responseCookie(t *testing.T, result *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	response := result.Result()
	defer response.Body.Close()
	for _, cookie := range response.Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	t.Fatalf("missing %s cookie", name)
	return nil
}

func (f *fixture) startGoogle(back string) (*http.Cookie, url.Values) {
	f.Helper()
	return f.startGoogleWithHeaders(back, map[string]string{"X-Real-IP": firstIP, "Origin": testOrigin})
}

func (f *fixture) startGoogleWithHeaders(back string, headers map[string]string) (*http.Cookie, url.Values) {
	f.Helper()
	start := f.callHeaders("GET", "/signin/google?callbackUrl="+url.QueryEscape(back), nil, "", 302, headers)
	redirect, err := url.Parse(start.Header().Get("Location"))
	if err != nil {
		f.Fatal(err)
	}
	params := redirect.Query()
	if params.Get("code_challenge_method") != "S256" || params.Get("state") == "" || params.Get("nonce") == "" ||
		!strings.Contains(params.Get("claims"), "auth_time") {
		f.Fatalf("missing OAuth security parameters: %v", params)
	}
	if len(start.Header().Values("Set-Cookie")) != 1 {
		f.Fatal("Google sign-in must set only the session cookie")
	}
	return responseCookie(f.T, start, sessionCookie), params
}

func (f *fixture) googleSignIn(email, address, back string, override map[string]any, want int, headers map[string]string) *httptest.ResponseRecorder {
	f.Helper()
	flow, params := f.startGoogle(back)
	if headers == nil {
		headers = map[string]string{}
	}
	headers["X-Real-IP"] = address
	return f.callHeaders("GET", f.googleCallback(email, testOrigin, params, override), flow, "", want, headers)
}

func (f *fixture) googleCallback(email, origin string, params url.Values, override map[string]any) string {
	code := token()
	claims := map[string]any{"iss": "https://accounts.google.com", "aud": "factory-client", "sub": "test", "exp": f.now.Add(time.Minute).Unix(),
		"email": email, "email_verified": true, "nonce": params.Get("nonce"), "pkce": params.Get("code_challenge"), "auth_time": f.now.Add(-time.Hour).Unix()}
	for claim, value := range override {
		claims[claim] = value
	}
	f.code[code] = googleCode{claims: claims, redirectURI: origin + basePath + "/callback/google"}
	return "/callback/google?code=" + code + "&state=" + params.Get("state")
}

func (f *fixture) signIn(email string) *http.Cookie {
	f.Helper()
	return responseCookie(f.T, f.googleSignIn(email, firstIP, "/", nil, 302, nil), sessionCookie)
}

func TestGoogleRoutedOrigin(t *testing.T) {
	const header = "X-Factory-Origin"
	const callback = basePath + "/callback/google"
	t.Run("binds the flow to the normalized extra origin", func(t *testing.T) {
		f := newFixture(t)
		cookie, params := f.startGoogleWithHeaders(testExtra+"/work?tab=one", map[string]string{
			header: "https://Next.factory.example.com:443", "Origin": testOrigin,
		})
		if got := params.Get("redirect_uri"); got != testExtra+callback {
			t.Fatalf("unexpected redirect_uri: %q", got)
		}
		path := f.googleCallback(staffEmail, testExtra, params, nil)
		f.callHeaders("GET", path, cookie, "", 401, map[string]string{header: testOrigin})
		result := f.callHeaders("GET", path, cookie, "", 302, map[string]string{header: testExtra})
		if got := result.Header().Get("Location"); got != "/work?tab=one" {
			t.Fatalf("unexpected post-sign-in redirect: %q", got)
		}
	})
	t.Run("unknown origin falls back to the primary origin", func(t *testing.T) {
		f := newFixture(t)
		_, params := f.startGoogleWithHeaders("/", map[string]string{header: "https://unknown.factory.example.com"})
		if got := params.Get("redirect_uri"); got != testOrigin+callback {
			t.Fatalf("unexpected redirect_uri: %q", got)
		}
	})
	t.Run("does not trust the header without valid OIDC", func(t *testing.T) {
		f := newFixture(t)
		headers := map[string]string{header: testExtra, vercelTokenHeader: "invalid"}
		f.callHeaders("GET", "/signin/google", nil, "", 403, headers)
		headers[vercelTokenHeader] = ""
		f.callHeaders("GET", "/signin/google", nil, "", 403, headers)
		f.gate.cfg.localOIDCOff = true
		_, params := f.startGoogleWithHeaders("/", headers)
		if got := params.Get("redirect_uri"); got != testOrigin+callback {
			t.Fatalf("unexpected redirect_uri: %q", got)
		}
	})
}

func TestPromiseGoogleFlow(t *testing.T) {
	blocked := newFixture(t).callHeaders("GET", "/signin/google", nil, "", 403, map[string]string{"Sec-Fetch-Site": "cross-site"})
	if len(blocked.Result().Cookies()) != 0 {
		t.Fatal("cross-site sign-in changed the session cookie")
	}
	t.Log(promiseGoogleFlow)
	for _, test := range []struct {
		name, email string
		claims      map[string]any
		want        int
	}{
		{"domain alone", "outsider@example.com", nil, 403},
		{"unverified", staffEmail, map[string]any{"email_verified": false}, 401},
		{"wrong audience", staffEmail, map[string]any{"aud": "dashboard-client"}, 401},
		{"wrong issuer", staffEmail, map[string]any{"iss": "https://not-google.example"}, 401},
		{"expired", staffEmail, map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}, 401},
		{"wrong nonce", staffEmail, map[string]any{"nonce": "missing"}, 401},
		{"wrong PKCE", staffEmail, map[string]any{"pkce": "wrong"}, 401},
		{"Google bare issuer", staffEmail, map[string]any{"iss": "accounts.google.com"}, 302},
	} {
		t.Run(test.name, func(t *testing.T) {
			newFixture(t).googleSignIn(test.email, firstIP, "/", test.claims, test.want, nil)
		})
	}
	f := newFixture(t)
	flow, params := f.startGoogle("/")
	f.call("GET", "/callback/google?code=x&state=wrong", firstIP, flow, "", 401)
	f.call("GET", "/callback/google?code=x&state="+params.Get("state"), firstIP, nil, "", 401)
	f.call("GET", "/callback/google?code=x&state="+params.Get("state"), firstIP, flow, "", 401)
	if item, err := f.gate.db.get(t.Context(), key{"flow", digest(strings.TrimPrefix(flow.Value, flowPrefix))}); err != nil || item.version != "" {
		t.Fatalf("flow not consumed: %v, %v", item, err)
	}
	for _, test := range []struct{ back, want string }{
		{"/work?tab=one", "/work?tab=one"}, {testOrigin + "/work", "/work"},
		{"//evil.example", "/"}, {"/\\evil.example", "/"}, {"/%2fevil.example", "/"},
		{"/one/..//evil.example", "/"}, {"/one/%2e%2e//evil.example", "/"},
		{"https://evil.example/", "/"}, {"/api/gate/signin/google", "/"},
	} {
		if actual := safeCallback(test.back, testOrigin); actual != test.want {
			t.Errorf("safeCallback(%q)=%q, want %q", test.back, actual, test.want)
		}
	}
	result := f.googleSignIn(staffEmail, firstIP, "/work", nil, 302, nil)
	cookie := responseCookie(t, result, sessionCookie)
	if result.Header().Get("Location") != "/work" || !cookie.Secure || !cookie.HttpOnly || cookie.Path != "/" || cookie.Domain != "" ||
		cookie.SameSite != http.SameSiteLaxMode || cookie.MaxAge != int(staffLifetime.Seconds()) || len(result.Result().Cookies()) != 1 {
		t.Fatalf("bad redirect or cookies: %v", result.Header())
	}
	if len(cookie.Value) != 43 {
		t.Fatalf("unexpected ID length: %d", len(cookie.Value))
	}
	stored, err := load[session](t.Context(), f.gate.db, sessionKey(staffEmail, digest(cookie.Value)))
	if err != nil || stored.value.ID != digest(cookie.Value) || bytes.Contains(stored.data, []byte(cookie.Value)) || stored.expires != cookie.Expires.Unix() {
		t.Fatal("session key or TTL does not match the cookie hash and expiry")
	}
}

type authenticator struct {
	private *ecdsa.PrivateKey
	id      string
	count   atomic.Uint32
}

func newAuthenticator(t *testing.T) *authenticator {
	return &authenticator{private: newP256(t), id: token()}
}

func newP256(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func toJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func toCBOR(t *testing.T, value any) []byte {
	t.Helper()
	data, err := webauthncbor.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func b64(data []byte) string { return base64.RawURLEncoding.EncodeToString(data) }

func (auth *authenticator) response(t *testing.T, challenge, origin, rpID string, register, uv bool) string {
	t.Helper()
	kind := "webauthn.get"
	flags := byte(1)
	if uv {
		flags |= 4
	}
	if register {
		kind, flags = "webauthn.create", flags|0x40
	}
	client := toJSON(t, map[string]string{"type": kind, "challenge": challenge, "origin": origin})
	response := map[string]string{"clientDataJSON": b64(client)}
	rpHash := sha256.Sum256([]byte(rpID))
	data := binary.BigEndian.AppendUint32(append(rpHash[:], flags), auth.count.Add(1))
	if register {
		id, err := base64.RawURLEncoding.DecodeString(auth.id)
		if err != nil {
			t.Fatal(err)
		}
		public := toCBOR(t, map[int]any{1: 2, 3: -7, -1: 1, -2: auth.private.X.FillBytes(make([]byte, 32)), -3: auth.private.Y.FillBytes(make([]byte, 32))})
		data = append(data, make([]byte, 16)...)
		data = append(binary.BigEndian.AppendUint16(data, uint16(len(id))), id...)
		data = append(data, public...)
		response["attestationObject"] = b64(toCBOR(t, map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": data}))
	} else {
		clientHash := sha256.Sum256(client)
		assertionHash := sha256.Sum256(append(bytes.Clone(data), clientHash[:]...))
		signature, err := ecdsa.SignASN1(rand.Reader, auth.private, assertionHash[:])
		if err != nil {
			t.Fatal(err)
		}
		response["authenticatorData"], response["signature"] = b64(data), b64(signature)
	}
	return string(toJSON(t, map[string]any{"id": auth.id, "rawId": auth.id, "type": "public-key", "response": response}))
}

func (f *fixture) challenge(kind, address, origin string, cookie *http.Cookie) string {
	f.Helper()
	result := f.callHeaders("POST", "/passkey/"+kind+"/begin", cookie, "", 200, map[string]string{"Origin": origin, "X-Real-IP": address})
	var options struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
			RPID      string `json:"rpId"`
			RP        struct{ ID string }
			UV        string                            `json:"userVerification"`
			Selection struct{ UserVerification string } `json:"authenticatorSelection"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(result.Body.Bytes(), &options); err != nil {
		f.Fatal(err)
	}
	key := options.PublicKey
	if key.Challenge == "" || (kind == "login" && (key.RPID != f.gate.cfg.rpID || key.UV != "required")) ||
		(kind == "register" && (key.RP.ID != f.gate.cfg.rpID || key.Selection.UserVerification != "required")) {
		f.Fatalf("invalid WebAuthn options: %s", result.Body)
	}
	return key.Challenge
}

func (f *fixture) passkey(kind, address string, cookie *http.Cookie, auth *authenticator) {
	f.Helper()
	challenge := f.challenge(kind, address, testOrigin, cookie)
	body := auth.response(f.T, challenge, testOrigin, f.gate.cfg.rpID, kind == "register", true)
	f.call("POST", "/passkey/"+kind+"/finish", address, cookie, body, 204)
}

func (f *fixture) ready(email string) (*http.Cookie, *authenticator) {
	f.Helper()
	cookie, auth := f.signIn(email), newAuthenticator(f.T)
	f.passkey("register", firstIP, cookie, auth)
	f.passkey("login", firstIP, cookie, auth)
	return cookie, auth
}

func TestLocalGateWithoutOIDCBindsPeerAddress(t *testing.T) {
	f := newFixture(t)
	f.gate.cfg.localOIDCOff, f.vercelToken = true, ""
	cookie, _ := f.ready(staffEmail)
	f.state(cookie, otherIP, "ok")
}

func TestSessionPlace(t *testing.T) {
	f := newFixture(t)
	primary, auth := f.ready(staffEmail)
	result := f.googleSignIn(staffEmail, firstIP, "/", nil, 302, map[string]string{
		"X-Forwarded-For": otherIP, "X-Vercel-IP-Country": "%55%53", "X-Vercel-IP-City": "New%20York",
	})
	secondary := responseCookie(t, result, sessionCookie)
	id := digest(secondary.Value)
	type sessionView struct {
		ID        string    `json:"id"`
		Created   time.Time `json:"created"`
		Expires   time.Time `json:"expires"`
		Address   string    `json:"address"`
		Country   string    `json:"country"`
		City      string    `json:"city"`
		UserAgent string    `json:"user_agent"`
		Current   bool      `json:"current"`
	}
	check := func(cookie *http.Cookie, address, country, city string, current bool) {
		t.Helper()
		result := f.callHeaders("GET", "/sessions", cookie, "", 200, map[string]string{
			"X-Real-IP": address, "X-Vercel-IP-Country": "XX", "X-Vercel-IP-City": "Not%20a%20login",
		})
		var sessions []sessionView
		if err := json.Unmarshal(result.Body.Bytes(), &sessions); err != nil {
			t.Fatal(err)
		}
		want := sessionView{id, f.now, f.now.Add(staffLifetime), address, country, city, "factory-gate test", current}
		for _, view := range sessions {
			if view.ID == id {
				if view != want {
					t.Fatalf("session = %+v, want %+v", view, want)
				}
				return
			}
		}
		t.Fatalf("session not found: %s", result.Body)
	}
	check(primary, firstIP, "US", "New York", false)
	challenge := f.challenge("login", otherIP, testOrigin, secondary)
	body := auth.response(t, challenge, testOrigin, f.gate.cfg.rpID, false, true)
	headers := map[string]string{"Origin": testOrigin, "X-Real-IP": otherIP, "X-Forwarded-For": firstIP,
		"X-Vercel-IP-Country": strings.Repeat("%43", 65), "X-Vercel-IP-City": strings.Repeat("%C3%A9", 65),
		vercelTokenHeader: "invalid"}
	f.callHeaders("POST", "/passkey/login/finish", secondary, body, 403, headers)
	check(primary, firstIP, "US", "New York", false)
	delete(headers, vercelTokenHeader)
	f.callHeaders("POST", "/passkey/login/finish", secondary, body, 204, headers)
	check(secondary, otherIP, strings.Repeat("C", 64), strings.Repeat("é", 64), true)
}

func (f *fixture) state(cookie *http.Cookie, address, want string) {
	f.Helper()
	result := f.call("GET", "/session", address, cookie, "", 200)
	var view map[string]any
	if err := json.Unmarshal(result.Body.Bytes(), &view); err != nil || view["state"] != want || view["email"] == "" || view["name"] == "" || view["expires"] == "" {
		f.Fatalf("invalid session view: %s, want state %q", result.Body, want)
	}
}

func TestPromisePasskeyLogin(t *testing.T) {
	t.Log(promisePasskeyLogin)
	f := newFixture(t)
	cookie, auth := f.signIn(staffEmail), newAuthenticator(t)
	f.state(cookie, firstIP, "passkey_needed")
	for _, path := range []string{"/sessions", "/admin/staff", "/admin/audit"} {
		f.call("GET", path, firstIP, cookie, "", 403)
	}
	f.call("POST", "/signout", firstIP, cookie, "", 403)
	f.call("POST", "/sessions/end", firstIP, cookie, "", 403)
	f.passkey("register", firstIP, cookie, auth)
	f.state(cookie, firstIP, "passkey_needed")
	f.call("POST", "/passkey/register/begin", firstIP, cookie, "", 403)
	for _, test := range []struct {
		name, signerOrigin, rpID string
		uv                       bool
	}{
		{"no UV", testOrigin, f.gate.cfg.rpID, false},
		{"dashboard RP", "https://dashboard.example.com", "example.com", true},
		{"dashboard origin", "https://dashboard.example.com", f.gate.cfg.rpID, true},
		{"parent RP", testOrigin, "example.com", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			scoped := *f
			scoped.T = t
			challenge := scoped.challenge("login", firstIP, testOrigin, cookie)
			bad := auth.response(t, challenge, test.signerOrigin, test.rpID, false, test.uv)
			scoped.call("POST", "/passkey/login/finish", firstIP, cookie, bad, 403)
			good := auth.response(t, challenge, testOrigin, f.gate.cfg.rpID, false, true)
			scoped.call("POST", "/passkey/login/finish", firstIP, cookie, good, 403)
		})
	}
	challenge := f.challenge("login", firstIP, testExtra, cookie)
	body := auth.response(t, challenge, testExtra, f.gate.cfg.rpID, false, true)
	f.callHeaders("POST", "/passkey/login/finish", cookie, body, 403, map[string]string{"Origin": testExtra, "X-Real-IP": otherIP, "X-Forwarded-For": firstIP})
	f.callHeaders("POST", "/passkey/login/finish", cookie, body, 204, map[string]string{"Origin": "https://Next.Factory.example.com:443", "X-Real-IP": firstIP})
	f.state(cookie, firstIP, "ok")
	f.call("GET", "/admin/staff", firstIP, cookie, "", 403)
	result := f.callHeaders("GET", "/session", cookie, "", 200, map[string]string{"X-Real-IP": otherIP, "X-Forwarded-For": firstIP})
	if !strings.Contains(result.Body.String(), `"state":"passkey_needed"`) {
		t.Fatal(result.Body.String())
	}
	f.state(cookie, firstIP, "passkey_needed")
	f.passkey("login", otherIP, cookie, auth)
	f.state(cookie, otherIP, "ok")
	f.callHeaders("POST", "/signout", cookie, "", 403, map[string]string{"X-Real-IP": otherIP, "Origin": "https://dashboard.example.com"})
	f.callHeaders("GET", "/sessions", cookie, "", 403, map[string]string{"X-Forwarded-For": otherIP})
}

func TestPromiseRegistration(t *testing.T) {
	t.Log(promiseRegistration)
	for _, test := range []struct {
		name, address string
		age, deadline time.Duration
		want          int
	}{
		{"before deadline", firstIP, 9 * time.Minute, time.Hour, 200},
		{"at deadline", firstIP, time.Minute, time.Minute, 403},
		{"after deadline", firstIP, time.Minute, 0, 403},
		{"at ten minutes", firstIP, 10 * time.Minute, time.Hour, 403},
		{"different address", otherIP, time.Minute, time.Hour, 403},
		{"no address", "", time.Minute, time.Hour, 403},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			cookie := f.signIn(staffEmail)
			f.gate.cfg.deadline = f.now.Add(test.deadline)
			f.now = f.now.Add(test.age)
			f.checkFirstPasskeyEligibility(test.address, cookie, test.age >= test.deadline, test.want)
		})
	}
	f := newFixture(t)
	cookie, auth := f.signIn(staffEmail), newAuthenticator(t)
	challenge := f.challenge("register", firstIP, testOrigin, cookie)
	f.gate.cfg.deadline = f.now
	f.call("POST", "/passkey/register/finish", firstIP, cookie, auth.response(t, challenge, testOrigin, f.gate.cfg.rpID, true, true), 403)
	f.gate.cfg.deadline = f.now.Add(time.Hour)
	f.passkey("register", firstIP, cookie, auth)
	view := f.call("GET", "/session", firstIP, cookie, "", 200)
	if !strings.Contains(view.Body.String(), `"has_passkey":true`) || !strings.Contains(view.Body.String(), `"can_register":false`) {
		t.Fatalf("registration should show a login step: %s", view.Body)
	}
	f.passkey("login", firstIP, cookie, auth)
	f.now = f.now.Add(touchLifetime - time.Second)
	f.passkey("register", firstIP, cookie, newAuthenticator(t))
	spare := newAuthenticator(t)
	challenge = f.challenge("register", firstIP, testOrigin, cookie)
	f.now = f.now.Add(time.Second)
	f.call("POST", "/passkey/register/finish", firstIP, cookie, spare.response(t, challenge, testOrigin, f.gate.cfg.rpID, true, true), 403)
	f.call("POST", "/passkey/register/begin", firstIP, cookie, "", 403)
}

func (f *fixture) checkFirstPasskeyEligibility(address string, cookie *http.Cookie, enrolmentClosed bool, want int) {
	f.Helper()
	view := f.call("GET", "/session", address, cookie, "", http.StatusOK)
	var state struct {
		CanRegister     *bool `json:"can_register"`
		EnrolmentClosed bool  `json:"enrolment_closed"`
		HasPasskey      bool  `json:"has_passkey"`
	}
	if err := json.Unmarshal(view.Body.Bytes(), &state); err != nil || state.HasPasskey || state.CanRegister == nil ||
		*state.CanRegister != (want == http.StatusOK) || state.EnrolmentClosed != enrolmentClosed {
		f.Fatalf("inconsistent session eligibility: %s (%v)", view.Body, err)
	}
	f.call("POST", "/passkey/register/begin", address, cookie, "", want)
}

func TestPromiseRecovery(t *testing.T) {
	t.Log(promiseRecovery)
	t.Run("admin route rejection messages", checkAdminRejectionTexts)
	t.Run("cross-account short mark rejected", checkPasskeyShortRejectsCredentialFromAnotherAccount)
	t.Run("mark and unmark audited", checkPasskeyShortAudit)
	f := newFixture(t)
	admin, adminKey := f.ready(adminEmail)
	member, memberKey := f.ready(staffEmail)
	otherMember := f.signIn(staffEmail)
	const newcomer = "newcomer@example.com"
	f.call("POST", "/admin/staff/add", firstIP, admin, `{"email":"`+newcomer+`","name":"New"}`, 204)
	f.call("GET", "/admin/staff", firstIP, admin, "", 200)
	newSession := f.signIn(newcomer)
	f.call("POST", "/admin/staff/remove", firstIP, admin, `{"email":"`+newcomer+`"}`, 204)
	f.call("GET", "/session", firstIP, newSession, "", 401)
	f.googleSignIn(newcomer, firstIP, "/", nil, 403, nil)
	f.call("POST", "/admin/staff/add", firstIP, admin, `{"email":"`+newcomer+`"}`, 204)
	f.call("GET", "/session", firstIP, newSession, "", 401)
	f.call("POST", "/admin/enrolment/open", firstIP, admin, `{"email":"`+adminEmail+`","lost":true}`, 403)
	f.now = f.now.Add(touchLifetime)
	f.call("GET", "/admin/audit", firstIP, admin, "", 403)
	f.call("POST", "/admin/enrolment/open", firstIP, admin, `{"email":"`+staffEmail+`","lost":true}`, 403)
	f.passkey("login", firstIP, admin, adminKey)
	f.gate.cfg.deadline = f.now
	f.call("POST", "/admin/enrolment/open", firstIP, admin, `{"email":"`+staffEmail+`","lost":true}`, 204)
	f.call("GET", "/session", firstIP, member, "", 401)
	f.call("GET", "/session", firstIP, otherMember, "", 401)
	member = responseCookie(t, f.googleSignIn(staffEmail, otherIP, "/", nil, 302, nil), sessionCookie)
	f.call("POST", "/passkey/login/begin", firstIP, member, "", 403)
	replacement := newAuthenticator(t)
	f.passkey("register", firstIP, member, replacement)
	challenge := f.challenge("login", firstIP, testOrigin, member)
	f.call("POST", "/passkey/login/finish", firstIP, member, memberKey.response(t, challenge, testOrigin, f.gate.cfg.rpID, false, true), 403)
	f.passkey("login", firstIP, member, replacement)
	beforeApproval := f.signIn(newcomer)
	f.checkFirstPasskeyEligibility(otherIP, beforeApproval, true, http.StatusForbidden)
	f.now = f.now.Add(time.Second)
	f.call("POST", "/admin/enrolment/open", firstIP, admin, `{"email":"`+newcomer+`"}`, 204)
	f.checkFirstPasskeyEligibility(otherIP, beforeApproval, true, http.StatusOK)
	result := f.call("GET", "/admin/audit", firstIP, admin, "", 200)
	for _, entry := range []string{"sign_in", "failure", "passkey_added", "passkeys_removed", "staff_added", "staff_removed", "enrolment_opened", "sessions_ended"} {
		if !strings.Contains(result.Body.String(), `"event":"`+entry+`"`) {
			t.Errorf("missing audit event %q", entry)
		}
	}
	if !strings.Contains(result.Body.String(), `"google_auth_time":`) {
		t.Error("missing Google auth_time")
	}
	f.now = f.now.Add(windowLifetime)
	f.call("POST", "/passkey/register/begin", firstIP, f.signIn(newcomer), "", 403)
}

func TestPromiseSessions(t *testing.T) {
	t.Log(promiseSessions)
	t.Run("passkey session lifetime", checkPasskeySessionLifetime)
	t.Run("last use write failure", checkSessionLastUseWriteFailure)
	t.Run("session last use", checkSessionLastUse)
	t.Run("admin session listing", checkAdminSessions)
	f := newFixture(t)
	primary, _ := f.ready(staffEmail)
	secondary := f.signIn(staffEmail)
	foreign := f.signIn(adminEmail)
	result := f.call("GET", "/sessions", firstIP, primary, "", 200)
	if !strings.Contains(result.Body.String(), digest(secondary.Value)) || strings.Contains(result.Body.String(), digest(foreign.Value)) ||
		strings.Contains(result.Body.String(), primary.Value) || strings.Contains(result.Body.String(), secondary.Value) {
		t.Fatal(result.Body.String())
	}
	f.call("POST", "/sessions/end", firstIP, primary, `{"id":"`+digest(foreign.Value)+`"}`, 404)
	f.call("POST", "/sessions/end", firstIP, primary, `{"id":"`+digest(secondary.Value)+`"}`, 204)
	f.call("GET", "/session", firstIP, secondary, "", 401)
	result = f.call("POST", "/signout", firstIP, primary, "", 204)
	if cleared := responseCookie(t, result, sessionCookie); cleared.MaxAge >= 0 || !cleared.Secure {
		t.Fatal("session cookie was not securely cleared")
	}
	f.call("GET", "/session", firstIP, primary, "", 401)
	events, err := f.gate.db.list(t.Context(), "audit", "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	var ended int
	for _, event := range events {
		if bytes.Contains(event.data, []byte(`"event":"session_ended"`)) {
			ended++
		}
	}
	if ended != 2 {
		t.Fatalf("ended events = %d, want 2", ended)
	}
}

func TestAdminStaffListing(t *testing.T) {
	f := newFixture(t)
	adminSession, adminKey := f.ready(adminEmail)
	member, memberKey := f.ready(staffEmail)
	const newcomer = "newcomer@example.com"
	f.call("POST", "/admin/staff/add", firstIP, adminSession, `{"email":"`+newcomer+`","name":"New"}`, http.StatusNoContent)
	f.call("POST", "/admin/passkeys/short", firstIP, adminSession,
		`{"email":"`+staffEmail+`","credential_id":"`+memberKey.id+`","short":true}`, http.StatusNoContent)

	const path = "/admin/staff"
	result := f.call("GET", path, firstIP, adminSession, "", http.StatusOK)
	var entries []map[string]any
	if err := json.Unmarshal(result.Body.Bytes(), &entries); err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]any{
		adminEmail: {"email": adminEmail, "name": "Name of " + adminEmail, "active": true, "admin": true,
			"passkeys": []any{map[string]any{"credential_id": adminKey.id, "name": "Passkey", "short": false}}},
		staffEmail: {"email": staffEmail, "name": "Name of " + staffEmail, "active": true, "admin": false,
			"passkeys": []any{map[string]any{"credential_id": memberKey.id, "name": "Passkey", "short": true}}},
		newcomer: {"email": newcomer, "name": "New", "active": true, "admin": false, "passkeys": []any{}},
	}
	for _, entry := range entries {
		email, _ := entry["email"].(string)
		if !reflect.DeepEqual(entry, want[email]) {
			t.Errorf("staff entry for %q: got %v, want %v", email, entry, want[email])
		}
		delete(want, email)
	}
	if len(want) != 0 {
		t.Errorf("missing staff entries: %v", want)
	}

	f.call("GET", path, firstIP, member, "", http.StatusForbidden)
	f.call("GET", path, firstIP, f.signIn(adminEmail), "", http.StatusForbidden)
	f.now = f.now.Add(touchLifetime)
	f.call("GET", path, firstIP, adminSession, "", http.StatusForbidden)
}

func checkAdminRejectionTexts(t *testing.T) {
	f := newFixture(t)
	adminSession, _ := f.ready(adminEmail)
	member, _ := f.ready(staffEmail)
	pendingAdmin, pendingMember := f.signIn(adminEmail), f.signIn(staffEmail)
	check := func(cookie *http.Cookie, want string) {
		t.Helper()
		for path, selected := range routes {
			if selected.access != admin {
				continue
			}
			result := f.call(selected.method, strings.TrimPrefix(path, basePath), firstIP, cookie, "", http.StatusForbidden)
			if got := result.Body.String(); got != want+"\n" {
				t.Errorf("%s %s: body %q, want %q", selected.method, path, got, want+"\n")
			}
		}
	}
	check(pendingAdmin, "passkey needed")
	check(pendingMember, "passkey needed")
	check(member, "admin and fresh passkey touch required")
	f.now = f.now.Add(touchLifetime)
	check(adminSession, "admin and fresh passkey touch required")
}

func checkPasskeyShortRejectsCredentialFromAnotherAccount(t *testing.T) {
	f := newFixture(t)
	adminSession, _ := f.ready(adminEmail)
	_, memberKey := f.ready(staffEmail)
	body := string(toJSON(t, map[string]any{"email": adminEmail, "credential_id": memberKey.id, "short": true}))
	f.call("POST", "/admin/passkeys/short", firstIP, adminSession, body, http.StatusNotFound)

	member, err := load[account](t.Context(), f.gate.db, accountKey(staffEmail))
	if err != nil {
		t.Fatal(err)
	}
	credentials := member.value.Credentials
	if len(credentials) != 1 || b64(credentials[0].Key.ID) != memberKey.id || credentials[0].Short {
		t.Fatal("expected the member's credential to remain present and unmarked")
	}
	result := f.call("GET", "/admin/audit", firstIP, adminSession, "", http.StatusOK)
	var events []audit
	if err := json.Unmarshal(result.Body.Bytes(), &events); err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Event == "passkey_short_changed" {
			t.Fatalf("rejected mark audited as a change: %+v", event)
		}
	}
}

func checkPasskeySessionLifetime(t *testing.T) {
	f := newFixture(t)
	admin, regularKey := f.ready(adminEmail)
	shortKey := newAuthenticator(t)
	f.passkey("register", firstIP, admin, shortKey)
	const markPath = "/admin/passkeys/short"
	markBody := func(email, id string, short bool) string {
		return string(toJSON(t, map[string]any{"email": email, "credential_id": id, "short": short}))
	}
	f.call("POST", markPath, firstIP, admin, markBody(adminEmail, shortKey.id, true), 204)

	short, regular := f.signIn(adminEmail), f.signIn(adminEmail)
	created := f.now
	if pendingExpiry := short.Expires; !pendingExpiry.Equal(created.Add(staffLifetime)) {
		t.Fatalf("pending session expires at %v", pendingExpiry)
	}
	f.now = f.now.Add(time.Minute)
	challenge := f.challenge("login", firstIP, testOrigin, short)
	result := f.call("POST", "/passkey/login/finish", firstIP, short,
		shortKey.response(t, challenge, testOrigin, f.gate.cfg.rpID, false, true), 204)
	shortExpiry := created.Add(12 * time.Hour)
	updated := responseCookie(t, result, sessionCookie)
	if updated.Value != short.Value || !updated.Expires.Equal(shortExpiry) || updated.MaxAge != int(shortExpiry.Sub(f.now).Seconds()) {
		t.Fatalf("unexpected short-session cookie: %v", updated)
	}
	owner, err := f.gate.db.get(t.Context(), ownerKey(digest(short.Value)))
	if err != nil || owner.expires != shortExpiry.Unix() {
		t.Fatalf("short session owner TTL = %d, err = %v", owner.expires, err)
	}
	f.passkey("login", firstIP, regular, regularKey)
	f.checkSessionLifetime(short, shortExpiry, 12*time.Hour)
	f.checkSessionLifetime(regular, created.Add(7*24*time.Hour), 7*24*time.Hour)

	f.call("POST", markPath, firstIP, admin, markBody(adminEmail, shortKey.id, false), 204)
	restored := f.signIn(adminEmail)
	f.passkey("login", firstIP, restored, shortKey)
	f.checkSessionLifetime(restored, f.now.Add(7*24*time.Hour), 7*24*time.Hour)

	f.state(short, otherIP, "passkey_needed")
	f.passkey("login", firstIP, short, regularKey)
	f.checkSessionLifetime(short, shortExpiry, 12*time.Hour)

	f.now = shortExpiry.Add(-time.Second)
	f.state(short, firstIP, "ok")
	f.now = shortExpiry
	f.call("GET", "/session", firstIP, short, "", 401)
	f.state(regular, firstIP, "ok")
	f.now = created.Add(7*24*time.Hour - time.Second)
	f.passkey("login", firstIP, regular, regularKey)
	f.state(regular, firstIP, "ok")
	f.now = created.Add(7 * 24 * time.Hour)
	f.call("GET", "/session", firstIP, regular, "", 401)
}

func checkPasskeyShortAudit(t *testing.T) {
	f := newFixture(t)
	admin, _ := f.ready(adminEmail)
	spare := newAuthenticator(t)
	f.passkey("register", firstIP, admin, spare)
	for _, short := range []bool{true, false} {
		body := string(toJSON(t, map[string]any{"email": adminEmail, "credential_id": spare.id, "short": short}))
		f.call("POST", "/admin/passkeys/short", firstIP, admin, body, 204)
	}
	result := f.call("GET", "/admin/audit", firstIP, admin, "", 200)
	var events []struct {
		Event, Actor, Subject string
		CredentialID          string `json:"credential_id"`
		Short                 *bool  `json:"short"`
	}
	if err := json.Unmarshal(result.Body.Bytes(), &events); err != nil {
		t.Fatal(err)
	}
	marks := make(map[bool]bool)
	for _, event := range events {
		if event.Event == "passkey_short_changed" && event.Actor == adminEmail && event.Subject == adminEmail &&
			event.CredentialID == spare.id && event.Short != nil {
			marks[*event.Short] = true
		}
	}
	if !marks[true] || !marks[false] {
		t.Fatal("missing mark or unmark audit event")
	}
}

func (f *fixture) checkSessionLifetime(cookie *http.Cookie, expires time.Time, lifetime time.Duration) {
	f.Helper()
	result := f.call("GET", "/sessions", firstIP, cookie, "", 200)
	var sessions []struct {
		Current         bool
		Expires         time.Time
		LifetimeSeconds int64 `json:"lifetime_seconds"`
	}
	if err := json.Unmarshal(result.Body.Bytes(), &sessions); err != nil {
		f.Fatal(err)
	}
	for _, session := range sessions {
		if session.Current && session.Expires.Equal(expires) && session.LifetimeSeconds == int64(lifetime.Seconds()) {
			return
		}
	}
	f.Fatalf("missing current session with expiry %v and lifetime %v: %s", expires, lifetime, result.Body)
}
