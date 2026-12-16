package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func newForwardFixture(testContext *testing.T) *fixture {
	testContext.Helper()
	fixture := newFixture(testContext)
	signer, err := newLocalSigner(nil)
	if err != nil {
		fixture.Fatal(err)
	}
	fixture.gate.signer = signer
	fixture.gate.cfg.environment = "staging"
	return fixture
}

func forwardTo(fixture *fixture, upstream *httptest.Server) {
	fixture.Helper()
	target, err := url.Parse(upstream.URL)
	if err != nil {
		fixture.Fatal(err)
	}
	fixture.gate.cfg.frontdeskURL = target
}

func TestPromiseForward(testContext *testing.T) {
	testContext.Log(promiseForward)
	fixture := newForwardFixture(testContext)
	cookie, _ := fixture.ready(adminEmail)
	pending := fixture.signIn(staffEmail)
	result := fixture.call(http.MethodGet, "/public-key", firstIP, nil, "", http.StatusOK)
	var published forwardPublicKey
	if err := json.Unmarshal(result.Body.Bytes(), &published); err != nil || len(published.ID) != 12 {
		testContext.Fatalf("bad public key response: %s (%v)", result.Body, err)
	}
	der, err := base64.StdEncoding.Strict().DecodeString(published.PublicKey)
	if err != nil {
		testContext.Fatal(err)
	}
	parsed, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		testContext.Fatal(err)
	}
	public, ok := parsed.(ed25519.PublicKey)
	if !ok {
		testContext.Fatalf("expected an Ed25519 public key, got %T", parsed)
	}
	nonces := make(chan string, 5)
	const query = "x=first&space=a%20b&name='&x=second&plus=%2b"
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		body, err := io.ReadAll(incoming.Body)
		if err != nil || string(body) != "payload" || incoming.Method != http.MethodPatch || incoming.URL.RequestURI() != "/frontdesk/factory/a%2Fb?"+query {
			testContext.Errorf("upstream request %s %s %q: %v", incoming.Method, incoming.URL, body, err)
		}
		for _, name := range []string{"Cookie", vercelTokenHeader, "X-Real-IP", "Authorization", "X-Forwarded-For", "Origin"} {
			if len(incoming.Header.Values(name)) != 0 {
				testContext.Errorf("leaked %s", name)
			}
		}
		for name, want := range map[string]string{"Content-Type": "text/plain", "Accept": "application/json",
			"Last-Event-ID": "42", "X-Exedev-Authorization": "Bearer machine-token"} {
			if got := incoming.Header.Get(name); got != want {
				testContext.Errorf("%s = %q, want %q", name, got, want)
			}
		}
		parts := strings.Split(incoming.Header.Get("X-Factory-Gate"), ".")
		if len(parts) != 3 || parts[0] != "v1" {
			testContext.Errorf("malformed envelope: %q", parts)
			writer.WriteHeader(http.StatusInternalServerError)
			return
		}
		payload, payloadErr := base64.RawURLEncoding.Strict().DecodeString(parts[1])
		sig, sigErr := base64.RawURLEncoding.Strict().DecodeString(parts[2])
		if payloadErr != nil || sigErr != nil || !ed25519.Verify(public, []byte(parts[0]+"."+parts[1]), sig) {
			testContext.Error("envelope did not verify with the published key")
		}
		var claims map[string]any
		if err := json.Unmarshal(payload, &claims); err != nil {
			testContext.Error(err)
		}
		if _, present := claims["preview"]; present {
			testContext.Error("session forwarding included a preview claim")
		}
		bodyHash := sha256.Sum256(body)
		sessionHash := sha256.Sum256([]byte(digest(cookie.Value)))
		for name, want := range map[string]any{"email": adminEmail, "sid": hex.EncodeToString(sessionHash[:16]), "admin": true, "test": false,
			"method": incoming.Method, "path": "/factory/a/b?name=%27&plus=%2B&space=a+b&x=first&x=second",
			"body": hex.EncodeToString(bodyHash[:]), "iat": float64(fixture.now.Unix()), "env": "staging"} {
			if claims[name] != want {
				testContext.Errorf("claim %s = %v, want %v", name, claims[name], want)
			}
		}
		if _, exists := claims["approval"]; exists {
			testContext.Error("empty approval was not omitted")
		}
		nonce, _ := claims["nonce"].(string)
		if decoded, err := base64.RawURLEncoding.Strict().DecodeString(nonce); err != nil || len(decoded) != 16 {
			testContext.Errorf("bad nonce %q: %v", nonce, err)
		}
		nonces <- nonce
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("Cache-Control", "public, max-age=600")
		writer.Header().Set("Content-Disposition", "inline")
		writer.Header().Set("Content-Length", "2")
		writer.Header().Set("Set-Cookie", "upstream=secret")
		writer.Header().Set("X-Other", "ignored")
		writer.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(writer, "{}")
	}))
	testContext.Cleanup(upstream.Close)
	forwardTo(fixture, upstream)
	fixture.gate.cfg.frontdeskURL.Path = "/frontdesk"
	fixture.gate.cfg.frontdeskToken = "machine-token"
	auditBefore, err := fixture.gate.db.list(testContext.Context(), "audit", "", "", 0)
	if err != nil {
		testContext.Fatal(err)
	}
	const target = "/fd/a%2Fb?" + query
	fixture.call(http.MethodGet, target, firstIP, nil, "", http.StatusUnauthorized)
	fixture.call(http.MethodGet, target, firstIP, pending, "", http.StatusUnauthorized)
	fixture.callHeaders(http.MethodPatch, target, cookie, "payload", http.StatusForbidden, map[string]string{
		"X-Real-IP": firstIP, "Origin": testOrigin, vercelTokenHeader: "wrong",
	})
	fixture.callHeaders(http.MethodPatch, target, cookie, "payload", http.StatusForbidden, map[string]string{
		"X-Real-IP": firstIP, "Origin": testOrigin + "/",
	})
	fixture.call(http.MethodPatch, target, firstIP, cookie, strings.Repeat("x", (25<<20)+1), http.StatusRequestEntityTooLarge)
	canonicalOrigin := "https://" + strings.ToUpper(strings.TrimPrefix(testOrigin, "https://")) + ":443"
	for range 2 {
		result := fixture.callHeaders(http.MethodPatch, target, cookie, "payload", http.StatusAccepted, map[string]string{
			"X-Real-IP": firstIP, "Origin": canonicalOrigin, "Authorization": "Bearer browser-key", "X-Forwarded-For": otherIP,
			"X-Factory-Gate": "browser-header", "X-Exedev-Authorization": "Bearer browser-exe-token", "Content-Type": "text/plain",
			"Accept": "application/json", "Last-Event-ID": "42",
		})
		if result.Body.String() != "{}" || len(result.Header()) != 4 || result.Header().Get("Content-Type") != "application/json" ||
			result.Header().Get("Cache-Control") != "no-store" || result.Header().Get("Content-Disposition") != "inline" ||
			result.Header().Get("Content-Length") != "2" {
			testContext.Fatalf("unexpected response: %v %q", result.Header(), result.Body)
		}
	}
	if len(nonces) != 2 || <-nonces == <-nonces {
		testContext.Fatal("want exactly two distinct nonces")
	}
	fixture.call(http.MethodGet, target, otherIP, cookie, "", http.StatusUnauthorized)
	fixture.state(cookie, otherIP, "passkey_needed")
	auditAfter, err := fixture.gate.db.list(testContext.Context(), "audit", "", "", 0)
	if err != nil || len(auditAfter) != len(auditBefore) {
		testContext.Fatalf("forwarding changed audit length from %d to %d: %v", len(auditBefore), len(auditAfter), err)
	}
}

func TestPromiseForwardStreams(testContext *testing.T) {
	testContext.Log(promiseForwardStreams)
	fixture := newForwardFixture(testContext)
	cookie, _ := fixture.ready(adminEmail)
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		writer.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		_, _ = io.WriteString(writer, "data: first\n\n")
		writer.(http.Flusher).Flush()
		select {
		case <-release:
			_, _ = io.WriteString(writer, "data: second\n\n")
		case <-incoming.Context().Done():
		}
	}))
	defer upstream.Close()
	forwardTo(fixture, upstream)
	gateServer := httptest.NewServer(fixture.gate)
	defer gateServer.Close()
	ctx, cancel := context.WithTimeout(testContext.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, gateServer.URL+basePath+"/fd/stream", nil)
	if err != nil {
		testContext.Fatal(err)
	}
	req.AddCookie(cookie)
	req.Header.Set(vercelTokenHeader, fixture.vercelToken)
	req.Header.Set("X-Real-IP", firstIP)
	res, err := gateServer.Client().Do(req)
	if err != nil {
		testContext.Fatal(err)
	}
	defer res.Body.Close()
	stream := bufio.NewReader(res.Body)
	if first, err := stream.ReadString('\n'); err != nil || first != "data: first\n" {
		testContext.Fatalf("first event not streamed: %q, %v", first, err)
	}
	close(release)
	if rest, err := io.ReadAll(stream); err != nil || string(rest) != "\ndata: second\n\n" {
		testContext.Fatalf("remaining stream: %q, %v", rest, err)
	}
}

func TestForwardRefusesPathsTheProxyWouldRewrite(testContext *testing.T) {
	fixture := newForwardFixture(testContext)
	cookie, _ := fixture.ready(adminEmail)
	called := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called++ }))
	defer upstream.Close()
	forwardTo(fixture, upstream)
	for _, rest := range []string{"a/%2e%2e/b", "a/%2E/b", "a%2F%2Fb", "a%5Cb", "a/%2e%2e", "a%3Fb", "a%23b", "%FF"} {
		fixture.call(http.MethodGet, "/fd/"+rest, firstIP, cookie, "", http.StatusBadRequest)
	}
	if called != 0 {
		testContext.Fatalf("upstream called %d times for paths the proxy would rewrite", called)
	}
	fixture.call(http.MethodGet, "/fd/a/", firstIP, cookie, "", http.StatusOK)
	if called != 1 {
		testContext.Fatalf("a trailing slash must still be forwarded")
	}
}

func TestForwardRejectsMalformedQuery(testContext *testing.T) {
	fixture := newForwardFixture(testContext)
	cookie, _ := fixture.ready(adminEmail)
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		testContext.Error("forwarded a malformed query")
		writer.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()
	forwardTo(fixture, upstream)
	for _, query := range []string{"valid=1&invalid=%zz", "valid=1&invalid=a;b"} {
		fixture.call(http.MethodGet, "/fd/whoami?"+query, firstIP, cookie, "", http.StatusBadRequest)
	}
}
