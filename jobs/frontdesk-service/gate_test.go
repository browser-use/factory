package frontdesk

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFactoryGateLinkPreview(t *testing.T) {
	public, signer, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, cfg := fixture(t)
	store, ids := linkFixture(t)
	cfg.store = store
	cfg.gateVerifier = &gateVerifier{keys: map[string]ed25519.PublicKey{"production": public}, now: time.Now, nonces: make(map[[16]byte]int64)}
	handler := newHandler(cfg)
	if _, err := store.setLinkPreview(t.Context(), ids["ok"], "Calmer settings"); err != nil {
		t.Fatal(err)
	}
	send := func(method, path string, preview bool, email string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		target, err := canonicalTarget(req.URL.Path, req.URL.RawQuery)
		if err != nil {
			t.Fatal(err)
		}
		var nonce [16]byte
		rand.Read(nonce[:])
		body := sha256.Sum256(nil)
		claims := map[string]any{
			"preview": preview, "method": method, "path": target, "body": hex.EncodeToString(body[:]),
			"iat": time.Now().Unix(), "nonce": base64.RawURLEncoding.EncodeToString(nonce[:]), "env": "production",
		}
		if email != "" {
			claims["email"], claims["sid"] = email, strings.Repeat("ab", 16)
		}
		payload := "v1." + base64.RawURLEncoding.EncodeToString([]byte(jl(t, claims)))
		sig := ed25519.Sign(signer, []byte(payload))
		req.Header.Set("X-Factory-Gate", payload+"."+base64.RawURLEncoding.EncodeToString(sig))
		result := httptest.NewRecorder()
		handler.ServeHTTP(result, req)
		return result
	}
	path := "/factory/link-preview/" + ids["ok"]
	legacy := func(id string) *httptest.ResponseRecorder {
		return do(handler, http.MethodGet, "/artifact-previews/"+id, bearer, "")
	}
	for _, tc := range []struct {
		method, path, email string
		preview             bool
	}{
		{http.MethodGet, "/factory/whoami", "", true},
		{http.MethodGet, "/factory/layout", "member@staff.example.com", true},
		{http.MethodPost, "/factory/messages", "", true},
		{http.MethodPost, path, "", true},
		{http.MethodHead, path, "", true},
		{http.MethodGet, path + "/", "", true},
		{http.MethodGet, path + "?x=1", "", true},
		{http.MethodGet, path + "%2Fx", "", true},
		{http.MethodGet, path, "member@staff.example.com", true},
		{http.MethodGet, path, "member@staff.example.com", false},
	} {
		if got := send(tc.method, tc.path, tc.preview, tc.email); got.Code != http.StatusUnauthorized {
			t.Errorf("%s %s (preview=%v, email=%q): %d %s", tc.method, tc.path, tc.preview, tc.email, got.Code, got.Body)
		}
	}
	if got := do(handler, http.MethodGet, path, bearer, ""); got.Code != http.StatusUnauthorized {
		t.Errorf("bearer only: %d %s", got.Code, got.Body)
	}
	got, want := send(http.MethodGet, path, true, ""), legacy(ids["ok"])
	if got.Code != http.StatusOK || want.Code != got.Code || got.Body.String() != want.Body.String() || got.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("signed preview: %d %s; bearer preview: %d %s", got.Code, got.Body, want.Code, want.Body)
	}
	var metadata map[string]any
	if err := json.Unmarshal(got.Body.Bytes(), &metadata); err != nil || len(metadata) != 3 || metadata["title"] != "Calmer settings" ||
		metadata["kind"] != "Explainer" || metadata["date"] != "1 Jan 2000" {
		t.Fatalf("unexpected preview metadata: %s (%v)", got.Body, err)
	}
	if err := store.setCustomer(t.Context(), "ok", true); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"0123456789abcdef01234567", "nothex", ids["sales"], ids["ok"]} {
		got, want := send(http.MethodGet, "/factory/link-preview/"+id, true, ""), legacy(id)
		if got.Code != http.StatusNotFound || want.Code != got.Code || got.Body.String() != want.Body.String() {
			t.Errorf("%s: signed preview %d %s; bearer preview %d %s", id, got.Code, got.Body, want.Code, want.Body)
		}
	}
}

func TestFactoryGate(testContext *testing.T) {
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		testContext.Fatal(err)
	}
	_, otherKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		testContext.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		testContext.Fatal(err)
	}
	path := filepath.Join(testContext.TempDir(), "gate.pub")
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(der)+"\n"), 0600); err != nil {
		testContext.Fatal(err)
	}
	verifier, err := loadGateVerifier(path, "production", "")
	if err != nil {
		testContext.Fatal(err)
	}
	now := time.Unix(1800000000, 0)
	verifier.now = func() time.Time { return now }
	allowlist := filepath.Join(testContext.TempDir(), "allowed-ips")
	writeLines(testContext, allowlist, "192.0.2.1")
	server := newServer(config{gateVerifier: verifier, key: "old", allowedIPs: allowlist})
	handler := server.handler()
	for _, test := range []struct {
		name string
		want int
	}{
		{"valid", 200}, {"with approval", 200}, {"wrong key", 401}, {"prehashed", 401}, {"tampered claims", 401}, {"method", 401}, {"path", 401},
		{"query", 401}, {"empty query", 200}, {"body", 401}, {"stale", 401}, {"future", 401}, {"env", 401}, {"missing", 401},
		{"proxy strips prefix", 200}, {"signed proxy prefix", 401},
		{"old bearer", 401}, {"oversized", 413}, {"replay", 401}, {"no pin", 401}, {"escaped prefix", 401}, {"no email", 401},
		{"device read", 200}, {"device with query", 403}, {"device elsewhere", 403},
	} {
		testContext.Run(test.name, func(testContext *testing.T) {
			const target = "/factory/whoami?x=%2F&x=2"
			body := "payload"
			digest := sha256.Sum256([]byte(body))
			nonce := make([]byte, 16)
			rand.Read(nonce)
			approval := ""
			testSession := test.name == "with approval"
			claims := map[string]any{"email": "member@example.com", "sid": strings.Repeat("ab", 16), "admin": true, "test": false,
				"method": "GET", "path": target, "body": hex.EncodeToString(digest[:]), "iat": now.Unix(),
				"nonce": base64.RawURLEncoding.EncodeToString(nonce), "env": "production"}
			if testSession {
				approval = base64.RawURLEncoding.EncodeToString([]byte("signed approval"))
				claims["approval"] = approval
			}
			signer := key
			switch test.name {
			case "no email":
				delete(claims, "email")
			case "wrong key":
				signer = otherKey
			case "stale":
				claims["iat"] = now.Unix() - 61
			case "future":
				claims["iat"] = now.Unix() + 61
			case "env":
				claims["env"] = "staging"
			case "signed proxy prefix":
				claims["path"] = "/frontdesk" + target
			case "empty query", "device read":
				claims["path"] = "/factory/whoami"
			case "device elsewhere":
				claims["path"] = "/factory/tasks"
			}
			if strings.HasPrefix(test.name, "device") {
				claims["device"] = true
			}
			payload := "v1." + base64.RawURLEncoding.EncodeToString([]byte(jl(testContext, claims)))
			message := []byte(payload)
			if test.name == "prehashed" {
				hash := sha256.Sum256(message)
				message = hash[:]
			}
			sig := ed25519.Sign(signer, message)
			method, requestTarget := http.MethodGet, target
			serve := handler
			switch test.name {
			case "tampered claims":
				claims["admin"] = false
				payload = "v1." + base64.RawURLEncoding.EncodeToString([]byte(jl(testContext, claims)))
			case "method":
				method = http.MethodPost
			case "path":
				requestTarget = "/factory/other?x=%2F&x=2"
			case "query":
				requestTarget = "/factory/whoami?x=%2f&x=3"
			case "empty query":
				requestTarget = "/factory/whoami?&&"
			case "device read":
				requestTarget = "/factory/whoami"
			case "device elsewhere":
				requestTarget = "/factory/tasks"
			case "proxy strips prefix", "signed proxy prefix":
				requestTarget = "/frontdesk" + target
				serve = http.StripPrefix("/frontdesk", handler)
			case "body":
				body = "different"
			case "oversized":
				body = strings.Repeat("x", (25<<20)+1)
			case "no pin":
				serve = newServer(config{key: "old", allowedIPs: allowlist}).handler()
			case "escaped prefix":
				requestTarget = "/%66actory/whoami"
			}
			makeRequest := func() *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, requestTarget, strings.NewReader(body))
				if test.name == "oversized" {
					req.ContentLength = -1
				}
				if test.name != "missing" && test.name != "old bearer" && test.name != "escaped prefix" {
					req.Header.Set("X-Factory-Gate", payload+"."+base64.RawURLEncoding.EncodeToString(sig))
				}
				if test.name == "old bearer" || test.name == "escaped prefix" {
					req.Header.Set("Authorization", "Bearer old")
					req.Header.Set("X-Forwarded-For", "192.0.2.1")
				}
				result := httptest.NewRecorder()
				serve.ServeHTTP(result, req)
				return result
			}
			if test.name == "replay" && makeRequest().Code != http.StatusOK {
				testContext.Fatal("first use of nonce was refused")
			}
			result := makeRequest()
			if result.Code != test.want {
				testContext.Fatalf("status %d, want %d: %s", result.Code, test.want, result.Body)
			}
			if test.name == "valid" || testSession {
				var identity map[string]any
				if err := json.Unmarshal(result.Body.Bytes(), &identity); err != nil || len(identity) != 5 ||
					identity["email"] != claims["email"] || identity["sid"] != claims["sid"] || identity["admin"] != true ||
					identity["test"] != false || identity["approval"] != (approval != "") {
					testContext.Fatalf("bad identity: %s (%v)", result.Body, err)
				}
				rand.Read(nonce)
				claims["nonce"] = base64.RawURLEncoding.EncodeToString(nonce)
				payload = "v1." + base64.RawURLEncoding.EncodeToString([]byte(jl(testContext, claims)))
				sig = ed25519.Sign(signer, []byte(payload))
				serve = server.gate(http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
					user, ok := gateUserFrom(incoming)
					if !ok || user.Email != claims["email"] || user.SID != claims["sid"] || !user.Admin ||
						user.Test || user.Approval != approval {
						testContext.Fatalf("bad gate user: %+v, present %t", user, ok)
					}
					data, err := io.ReadAll(incoming.Body)
					if err != nil || string(data) != body {
						testContext.Fatalf("restored body %q: %v", data, err)
					}
					writer.WriteHeader(http.StatusNoContent)
				}))
				if result := makeRequest(); result.Code != http.StatusNoContent {
					testContext.Fatalf("body check refused: %s", result.Body)
				}
			}
		})
	}
	for _, test := range []struct {
		bearer, address string
		want            int
	}{
		{"Bearer old", "192.0.2.1", 204}, {"Bearer old", "192.0.2.2", 403}, {"", "192.0.2.1", 401},
	} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /legacy", func(writer http.ResponseWriter, _ *http.Request) { writer.WriteHeader(http.StatusNoContent) })
		req := httptest.NewRequest("GET", "/legacy", nil)
		req.Header.Set("Authorization", test.bearer)
		req.Header.Set("X-Forwarded-For", test.address)
		result := httptest.NewRecorder()
		server.wrapRoutes(mux).ServeHTTP(result, req)
		if result.Code != test.want {
			testContext.Fatalf("legacy status %d, want %d", result.Code, test.want)
		}
	}
}

func testGatePin(t *testing.T) (string, ed25519.PrivateKey) {
	t.Helper()
	public, signer, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "gate.pub")
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(der)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return path, signer
}

func TestFactoryGateEnvironmentPins(t *testing.T) {
	productionPin, productionSigner := testGatePin(t)
	stagingPin, stagingSigner := testGatePin(t)
	for _, test := range []struct {
		name, primaryPin, primaryEnv, stagingPin, claimEnv string
		signer                                             ed25519.PrivateKey
		test, preview                                      bool
		want                                               int
	}{
		{"production only", productionPin, "production", "", "production", productionSigner, false, false, http.StatusOK},
		{"production only rejects staging", productionPin, "production", "", "staging", stagingSigner, true, false, http.StatusUnauthorized},
		{"legacy staging test", stagingPin, "staging", "", "staging", stagingSigner, true, false, http.StatusUnauthorized},
		{"legacy staging member", stagingPin, "staging", "", "staging", stagingSigner, false, false, http.StatusOK},
		{"legacy staging preview", stagingPin, "staging", "", "staging", stagingSigner, true, true, http.StatusUnauthorized},
		{"staging only", "", "", stagingPin, "staging", stagingSigner, false, false, http.StatusOK},
		{"staging only rejects production", "", "", stagingPin, "production", productionSigner, false, false, http.StatusUnauthorized},
		{"dual pin production", productionPin, "production", stagingPin, "production", productionSigner, false, false, http.StatusOK},
		{"dual pin staging test", productionPin, "production", stagingPin, "staging", stagingSigner, true, false, http.StatusUnauthorized},
		{"dual pin staging member", productionPin, "production", stagingPin, "staging", stagingSigner, false, false, http.StatusOK},
		{"dual pin staging preview", productionPin, "production", stagingPin, "staging", stagingSigner, true, true, http.StatusUnauthorized},
		{"staging signer claiming production", productionPin, "production", stagingPin, "production", stagingSigner, true, false, http.StatusUnauthorized},
		{"production signer claiming staging", productionPin, "production", stagingPin, "staging", productionSigner, true, false, http.StatusUnauthorized},
	} {
		t.Run(test.name, func(t *testing.T) {
			verifier, err := loadGateVerifier(test.primaryPin, test.primaryEnv, test.stagingPin)
			if err != nil {
				t.Fatal(err)
			}
			verifier.now = func() time.Time { return time.Unix(1800000000, 0) }
			claims := gateClaims{
				Email: "factory-test@staff.example.com", SID: strings.Repeat("ab", 16),
				Test: test.test, Preview: test.preview, Method: http.MethodGet, Path: "/factory/whoami",
				Issued: verifier.now().Unix(), Env: test.claimEnv,
			}
			if test.preview {
				claims.Email, claims.SID, claims.Path = "", "", "/factory/link-preview/example"
			}
			digest := sha256.Sum256(nil)
			claims.Body = hex.EncodeToString(digest[:])
			claims.Nonce = base64.RawURLEncoding.EncodeToString(make([]byte, 16))
			data, err := json.Marshal(claims)
			if err != nil {
				t.Fatal(err)
			}
			payload := "v1." + base64.RawURLEncoding.EncodeToString(data)
			signature := ed25519.Sign(test.signer, []byte(payload))
			request := httptest.NewRequest(claims.Method, claims.Path, nil)
			request.Header.Set("X-Factory-Gate", payload+"."+base64.RawURLEncoding.EncodeToString(signature))
			user, status, reason, env := verifier.verify(httptest.NewRecorder(), request, test.preview)
			if status != test.want || status == http.StatusOK && (user.Test != test.test || user.Email != claims.Email || user.Staging != (test.claimEnv == "staging")) {
				t.Fatalf("status %d, want %d; user %+v", status, test.want, user)
			}
			switch test.name {
			case "production only rejects staging":
				if reason != "unknown env" || env != "" {
					t.Errorf("reason %q, env %q; want unknown env without environment", reason, env)
				}
			case "dual pin staging test", "dual pin staging preview":
				if reason != "test sign-in unsupported" || env != "staging" {
					t.Errorf("reason %q, env %q; want test sign-in unsupported with staging environment", reason, env)
				}
			case "staging signer claiming production", "production signer claiming staging":
				if reason != "signature" || env != "" {
					t.Errorf("reason %q, env %q; want signature without environment", reason, env)
				}
			}
		})
	}
	if _, err := loadGateVerifier(productionPin, "production", productionPin); err == nil {
		t.Error("same key must not be pinned for both environments")
	}
	if _, err := loadGateVerifier(productionPin, "staging", stagingPin); err == nil {
		t.Error("different keys must not be pinned for the same environment")
	}
}

func TestFactoryGateSigningVector(testContext *testing.T) {
	const (
		claims    = `{"email":"member@example.com","sid":"abababababababababababababababab","admin":true,"test":false,"method":"GET","path":"/factory/a/b?name=%27\u0026` + `plus=%2B\u0026` + `space=a+b\u0026x=first\u0026x=second","body":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","iat":1800000000,"nonce":"AAAAAAAAAAAAAAAAAAAAAA","env":"production"}`
		pin       = "MCowBQYDK2VwAyEAiojj3XQJ8ZX9UtstPLpdcspnCb8dlBIb83SIAbQPb1w="
		signature = "Idm9aqpgjJb-u1yvHZUlfxob7RjU3LLEdJoDmznW-2ivsvJtpF21qZgaHHkyVkT9dZJK3xTJ99FdxBknIHyZAw"
		original  = "/factory/a%2Fb?x=first&space=a%20b&name='&x=second&plus=%2b"
		reordered = "/factory/a%2fb?plus=%2B&x=first&name='&x=second&space=a+b"
	)
	path := filepath.Join(testContext.TempDir(), "gate.pub")
	if err := os.WriteFile(path, []byte(pin), 0600); err != nil {
		testContext.Fatal(err)
	}
	for _, test := range []struct {
		name, target string
		want         int
	}{
		{"original", original, 200},
		{"reordered", reordered, 200},
		{"changed value", strings.Replace(reordered, "plus=%2B", "plus=+", 1), 401},
		{"added key", reordered + "&extra=1", 401},
		{"changed repeated value order", strings.Replace(reordered, "x=first&name='&x=second", "x=second&name='&x=first", 1), 401},
		{"malformed escape", reordered + "&invalid=%zz", 401},
		{"malformed separator", reordered + "&invalid=a;b", 401},
	} {
		testContext.Run(test.name, func(testContext *testing.T) {
			verifier, err := loadGateVerifier(path, "production", "")
			if err != nil {
				testContext.Fatal(err)
			}
			verifier.now = func() time.Time { return time.Unix(1800000000, 0) }
			proxyURL, err := url.Parse(test.target)
			if err != nil {
				testContext.Fatal(err)
			}
			proxyURL.RawQuery = strings.ReplaceAll(proxyURL.RawQuery, "'", "%27")
			request := httptest.NewRequest(http.MethodGet, proxyURL.String(), nil)
			request.Header.Set("X-Factory-Gate", "v1."+base64.RawURLEncoding.EncodeToString([]byte(claims))+"."+signature)
			user, status, reason, env := verifier.verify(httptest.NewRecorder(), request, false)
			if status != test.want || status == http.StatusOK && (user.Email != "member@example.com" || !user.Admin) {
				testContext.Fatalf("golden envelope: status %d, want %d; user %+v", status, test.want, user)
			}
			if status == http.StatusUnauthorized && (reason != "path" || env != "production") {
				testContext.Errorf("reason %q, env %q; want path with production environment", reason, env)
			}
		})
	}
}

func TestGateLogRoute(testContext *testing.T) {
	for path, want := range map[string]string{
		"/factory/account-logins/abc123":      "account-logins",
		"/factory/whoami":                     "whoami",
		"/other/x":                            "(other)",
		"/factory/" + strings.Repeat("a", 90): "(other)",
		"/factory/someone@staff.example.com":  "(other)",
		"/factory/0a1b2c3d4e5f":               "(other)",
	} {
		if got := gateLogRoute(path); got != want {
			testContext.Fatalf("gateLogRoute(%q) = %q, want %q", path, got, want)
		}
	}
}
