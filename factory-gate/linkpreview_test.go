package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPromiseLinkPreview(t *testing.T) {
	t.Log(promiseLinkPreview)
	fixture := newForwardFixture(t)
	const id = "0123456789abcdef01234567"
	const missing = "000000000000000000000000"
	const path = "/link-preview/" + id
	const metadata = `{"title":"Public title","kind":"Explainer","date":"1 Jan 2000"}`
	public := fixture.gate.signer.(*localSigner).key.Public().(ed25519.PublicKey)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		calls.Add(1)
		parts := strings.Split(incoming.Header.Get("X-Factory-Gate"), ".")
		if len(parts) != 3 || parts[0] != "v1" {
			t.Error("missing signed envelope")
			writer.WriteHeader(http.StatusInternalServerError)
			return
		}
		payload, payloadErr := base64.RawURLEncoding.DecodeString(parts[1])
		sig, sigErr := base64.RawURLEncoding.DecodeString(parts[2])
		var claims map[string]any
		if payloadErr != nil || sigErr != nil || !ed25519.Verify(public, []byte(parts[0]+"."+parts[1]), sig) || json.Unmarshal(payload, &claims) != nil {
			t.Error("invalid signed envelope")
		}
		bodyHash := sha256.Sum256(nil)
		signedPath := strings.TrimPrefix(incoming.URL.RequestURI(), "/frontdesk")
		if claims["preview"] != true || claims["email"] != nil || claims["sid"] != nil ||
			claims["method"] != http.MethodGet || claims["path"] != signedPath || claims["body"] != hex.EncodeToString(bodyHash[:]) ||
			incoming.Method != http.MethodGet || incoming.ContentLength != 0 {
			t.Errorf("unexpected preview request: %s %s %v", incoming.Method, incoming.URL, claims)
		}
		switch incoming.URL.RequestURI() {
		case "/frontdesk/factory" + path:
			_, _ = io.WriteString(writer, strings.TrimSuffix(metadata, "}")+`,"body":"private"}`)
		case "/frontdesk/factory/link-preview/" + missing:
			http.NotFound(writer, incoming)
		default:
			t.Errorf("unexpected upstream target: %s", incoming.URL)
			http.NotFound(writer, incoming)
		}
	}))
	t.Cleanup(upstream.Close)
	forwardTo(fixture, upstream)
	fixture.gate.cfg.frontdeskURL.Path = "/frontdesk"

	fixture.callHeaders(http.MethodGet, path, nil, "", http.StatusForbidden, map[string]string{vercelTokenHeader: ""})
	fixture.call(http.MethodPost, path, firstIP, nil, "", http.StatusMethodNotAllowed)
	fixture.call(http.MethodGet, "/fd"+path, firstIP, nil, "", http.StatusUnauthorized)
	for _, bad := range []string{"", "ABCDEF6789abcdef01234567", id + "/x", id[:23]} {
		fixture.call(http.MethodGet, "/link-preview/"+bad, firstIP, nil, "", http.StatusNotFound)
	}
	if calls.Load() != 0 {
		t.Fatal("a refused request reached Front desk")
	}

	var pending sync.WaitGroup
	for range 12 {
		pending.Go(func() {
			request := httptest.NewRequest(http.MethodGet, basePath+path, nil)
			request.Header.Set(vercelTokenHeader, fixture.vercelToken)
			record := httptest.NewRecorder()
			fixture.gate.ServeHTTP(record, request)
			if record.Code != http.StatusOK || record.Body.String() != metadata || record.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("preview: %d %s", record.Code, record.Body)
			}
		})
	}
	pending.Wait()
	for range 2 {
		fixture.call(http.MethodGet, "/link-preview/"+missing, firstIP, nil, "", http.StatusNotFound)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("wanted a single upstream call per id, got %d calls", got)
	}

	fixture.now = fixture.now.Add(time.Minute)
	for range 300 {
		fixture.call(http.MethodGet, path, firstIP, nil, "", http.StatusOK)
	}
	fixture.callHeaders(http.MethodGet, path, nil, "", http.StatusTooManyRequests, map[string]string{"X-Real-IP": firstIP, "X-Forwarded-For": otherIP})
	for range 300 {
		fixture.call(http.MethodGet, "/link-preview/"+missing, otherIP, nil, "", http.StatusNotFound)
	}
	fixture.call(http.MethodGet, path, "192.0.2.99", nil, "", http.StatusTooManyRequests)
	if got := calls.Load(); got != 4 {
		t.Fatalf("expired hit and miss should each be fetched once, got %d total calls", got)
	}
	fixture.now = fixture.now.Add(time.Minute)
	fixture.call(http.MethodGet, path, firstIP, nil, "", http.StatusOK)
}
