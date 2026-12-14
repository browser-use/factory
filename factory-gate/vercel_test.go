package main

import (
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

var testVercel = vercelSettings{team: "test-team", project: "factory-ui", environment: "preview", teamID: "team_test", projectID: "prj_test"}

var testVercelKey = sync.OnceValues(func() (*rsa.PrivateKey, error) { return rsa.GenerateKey(rand.Reader, 2048) })

type vercelFixture struct {
	*testing.T
	key     *rsa.PrivateKey
	keys    *vercelKeys
	current atomic.Pointer[rsa.PublicKey]
	calls   atomic.Int32
}

func newVercelFixture(t *testing.T) *vercelFixture {
	t.Helper()
	key, err := testVercelKey()
	if err != nil {
		t.Fatal(err)
	}
	fixture := &vercelFixture{T: t, key: key}
	fixture.current.Store(&key.PublicKey)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		if incoming.URL.Path != "/test-team/.well-known/jwks" {
			http.NotFound(writer, incoming)
			return
		}
		fixture.calls.Add(1)
		public := fixture.current.Load()
		if public == nil {
			http.Error(writer, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = writer.Write(toJSON(t, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: public, KeyID: "test", Use: "sig", Algorithm: "RS256"}}}))
	}))
	t.Cleanup(server.Close)
	fixture.keys = newVercelKeys(server.URL + "/test-team/.well-known/jwks")
	return fixture
}

func (*vercelFixture) claims() map[string]any {
	now := time.Now()
	return map[string]any{
		"iss": "https://oidc.vercel.com/test-team", "aud": "https://vercel.com/test-team",
		"sub": "owner:test-team:project:factory-ui:environment:preview",
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
		"owner_id": "team_test", "project_id": "prj_test",
	}
}

func (fixture *vercelFixture) sign(key *rsa.PrivateKey, alg jose.SignatureAlgorithm, claims map[string]any) string {
	fixture.Helper()
	opts := (&jose.SignerOptions{}).WithHeader("kid", "test")
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: key}, opts)
	if err != nil {
		fixture.Fatal(err)
	}
	signed, err := signer.Sign(toJSON(fixture.T, claims))
	if err != nil {
		fixture.Fatal(err)
	}
	result, err := signed.CompactSerialize()
	if err != nil {
		fixture.Fatal(err)
	}
	return result
}

func (fixture *vercelFixture) validToken() string {
	fixture.Helper()
	return fixture.sign(fixture.key, jose.RS256, fixture.claims())
}

func TestVercelOIDCClaims(t *testing.T) {
	fixture := newFixture(t)
	vercel := newVercelFixture(t)
	fixture.gate.vercel = newVercelOIDC(testVercel, vercel.keys)
	badKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, claim string
		value       any
		key         *rsa.PrivateKey
		algorithm   jose.SignatureAlgorithm
		unpinned    bool
		want        int
	}{
		{name: "valid with matching ID pins", want: http.StatusFound},
		{name: "unpinned ID claims absent", claim: "ids", unpinned: true, want: http.StatusFound},
		{name: "small clock skew", claim: "iat", value: time.Now().Add(10 * time.Second).Unix(), want: http.StatusFound},
		{name: "wrong issuer", claim: "iss", value: "https://oidc.vercel.com/other-team"},
		{name: "wrong audience", claim: "aud", value: "https://vercel.com/other-team"},
		{name: "extra audience", claim: "aud", value: []string{"https://vercel.com/test-team", "another-audience"}},
		{name: "wrong project", claim: "sub", value: "owner:test-team:project:elsewhere:environment:preview"},
		{name: "wrong environment", claim: "sub", value: "owner:test-team:project:factory-ui:environment:production"},
		{name: "expired", claim: "exp", value: time.Now().Add(-time.Second).Unix()},
		{name: "missing expiry", claim: "exp"},
		{name: "future issued at", claim: "iat", value: time.Now().Add(time.Minute).Unix()},
		{name: "missing issued at", claim: "iat"},
		{name: "missing pinned team ID", claim: "owner_id"},
		{name: "missing pinned project ID", claim: "project_id"},
		{name: "wrong team ID", claim: "owner_id", value: "team_other"},
		{name: "wrong project ID", claim: "project_id", value: "prj_other"},
		{name: "non-string project ID", claim: "project_id", value: 42},
		{name: "bad signature", key: badKey},
		{name: "wrong algorithm", algorithm: jose.PS256},
		{name: "missing token"},
		{name: "duplicate token"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.unpinned {
				settings := testVercel
				settings.teamID, settings.projectID = "", ""
				fixture.gate.vercel = newVercelOIDC(settings, vercel.keys)
				t.Cleanup(func() { fixture.gate.vercel = newVercelOIDC(testVercel, vercel.keys) })
			}
			claims := vercel.claims()
			switch {
			case test.claim == "ids":
				delete(claims, "owner_id")
				delete(claims, "project_id")
			case test.value != nil:
				claims[test.claim] = test.value
			case test.claim != "":
				delete(claims, test.claim)
			}
			if test.key == nil {
				test.key = vercel.key
			}
			if test.algorithm == "" {
				test.algorithm = jose.RS256
			}
			incoming := httptest.NewRequest(http.MethodGet, basePath+"/signin/google", nil)
			if test.name != "missing token" {
				incoming.Header.Set(vercelTokenHeader, vercel.sign(test.key, test.algorithm, claims))
			}
			if test.name == "duplicate token" {
				incoming.Header.Add(vercelTokenHeader, incoming.Header.Get(vercelTokenHeader))
			}
			response := httptest.NewRecorder()
			fixture.gate.ServeHTTP(response, incoming)
			if test.want == 0 {
				test.want = http.StatusForbidden
			}
			if response.Code != test.want || (test.want == http.StatusForbidden && response.Body.String() != "vercel oidc required\n") {
				t.Fatalf("got %d %q; want %d", response.Code, response.Body, test.want)
			}
		})
	}
	if got := vercel.calls.Load(); got != 1 {
		t.Fatalf("JWKS fetches = %d; want 1", got)
	}
}

func TestVercelJWKSRefresh(t *testing.T) {
	fixture := newFixture(t)
	vercel := newVercelFixture(t)
	fixture.gate.vercel = newVercelOIDC(testVercel, vercel.keys)
	now := time.Now()
	vercel.keys.now = func() time.Time { return now }
	original := vercel.validToken()
	rotatedKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rotated := vercel.sign(rotatedKey, jose.RS256, vercel.claims())
	call := func(token string, status int, fetches int32) {
		t.Helper()
		fixture.callHeaders(http.MethodGet, "/session", nil, "", status, map[string]string{vercelTokenHeader: token})
		if got := vercel.calls.Load(); got != fetches {
			t.Fatalf("JWKS fetches = %d; want %d", got, fetches)
		}
	}
	call(original, http.StatusUnauthorized, 1)
	vercel.current.Store(&rotatedKey.PublicKey)
	call(rotated, http.StatusForbidden, 1)
	now = now.Add(vercelKeyRetry)
	call(rotated, http.StatusUnauthorized, 2)
	call(original, http.StatusForbidden, 2)
	now = now.Add(vercelKeyTTL)
	vercel.current.Store(nil)
	call(rotated, http.StatusForbidden, 3)
	call(rotated, http.StatusForbidden, 3)
}

func TestLocalOIDCDoesNotTrustLocation(t *testing.T) {
	setConfigEnv(t)
	t.Setenv("GATE_LOCAL_OIDC", "off")
	t.Setenv("GATE_VERCEL_TEAM", "")
	if _, err := readConfig(false); err == nil || !strings.Contains(err.Error(), "GATE_VERCEL_TEAM") {
		t.Fatalf("Lambda must still require Vercel settings: %v", err)
	}
	cfg, err := readConfig(true)
	if err != nil {
		t.Fatal(err)
	}
	gate, err := newGate(cfg, newMemory(), nil)
	if err != nil {
		t.Fatal(err)
	}
	incoming := httptest.NewRequest(http.MethodGet, basePath+"/session", nil)
	incoming.Header.Set("X-Real-IP", otherIP)
	incoming.Header.Set("X-Vercel-IP-Country", "US")
	incoming.Header.Set("X-Vercel-IP-City", "Test")
	response := httptest.NewRecorder()
	gate.ServeHTTP(response, incoming)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("local request did not reach session check: %d %s", response.Code, response.Body)
	}
	req := request{gate: gate, Request: incoming}
	if !req.checkVercel(incoming.Context()) || req.address != firstIP || req.country != "" || req.city != "" {
		t.Fatalf("local bypass trusted location: %q %q %q", req.address, req.country, req.city)
	}
}
