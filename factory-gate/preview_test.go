package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testPreviewOrigin = "https://factory-ui-git-gate-preview-test-team.vercel.app"

// previewFixture is the staging gate with previews on: its own environment is staging, so the fixture's main token
// (environment staging) stands for staging.factory and previewToken for a branch preview.
func previewFixture(t *testing.T) (*fixture, mintVector, string) {
	t.Helper()
	f, vector := testMintFixture(t)
	seedMintStaff(f)
	vercel := newVercelFixture(t)
	settings := testVercel
	settings.environment = "staging"
	f.gate.vercel = newVercelOIDC(settings, vercel.keys)
	f.gate.vercel.previews = true
	f.gate.cfg.previews = true
	f.gate.cfg.previewOrigins = []string{testPreviewOrigin}
	claims := vercel.claims()
	claims["sub"] = "owner:test-team:project:factory-ui:environment:staging"
	f.vercelToken = vercel.sign(vercel.key, "RS256", claims)
	claims["sub"] = "owner:test-team:project:factory-ui:environment:preview"
	return f, vector, vercel.sign(vercel.key, "RS256", claims)
}

func onPreview(token string, extra map[string]string) map[string]string {
	headers := map[string]string{vercelTokenHeader: token, "X-Real-IP": firstIP, "X-Factory-Origin": testPreviewOrigin}
	for name, value := range extra {
		headers[name] = value
	}
	return headers
}

func TestPromisePreviewSignIn(t *testing.T) {
	t.Log(promisePreviewSignIn)
	f, vector, preview := previewFixture(t)
	path := "/test-signin?t=" + vector.Token
	result := f.callHeaders(http.MethodGet, path, nil, "", http.StatusFound, onPreview(preview, nil))
	if result.Header().Get("Location") != "/factory" {
		t.Fatalf("preview test sign-in went to %q, want /factory", result.Header().Get("Location"))
	}
	cookie := responseCookie(t, result, sessionCookie)
	expires := f.now.Add(2 * time.Hour)
	if !cookie.Expires.Equal(expires) || cookie.MaxAge != 7200 {
		t.Fatalf("unexpected preview session cookie: %v", cookie)
	}
	item, err := load[session](t.Context(), f.gate.db, sessionKey(mintTestEmail, digest(cookie.Value)))
	if err != nil || item.value.Kind != previewKind || !item.value.Preview || !item.value.Test || !item.value.PasskeyAt.IsZero() {
		t.Fatalf("expected a preview test session: %+v, %v", item.value, err)
	}
	view := f.callHeaders(http.MethodGet, "/session", cookie, "", http.StatusOK, onPreview(preview, nil))
	var state struct{ State string }
	if json.Unmarshal(view.Body.Bytes(), &state) != nil || state.State != "ok" {
		t.Fatalf("preview session state: %s", view.Body)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		_, envelope, _ := strings.Cut(req.Header.Get("X-Factory-Gate"), ".")
		encoded, _, _ := strings.Cut(envelope, ".")
		data, decodeErr := base64.RawURLEncoding.DecodeString(encoded)
		var claims forwardClaims
		if err := json.Unmarshal(data, &claims); decodeErr != nil || err != nil || !claims.Test || claims.Preview ||
			claims.Email != mintTestEmail || claims.Env != "staging" {
			t.Errorf("wrong forwarded identity: %+v", claims)
		}
		writer.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(upstream.Close)
	forwardTo(f, upstream)
	f.callHeaders(http.MethodGet, "/fd/whoami", cookie, "", http.StatusNoContent, onPreview(preview, nil))
	// another address, staging.factory's token, or another origin: refused
	f.callHeaders(http.MethodGet, "/fd/whoami", cookie, "", http.StatusUnauthorized, onPreview(preview, map[string]string{"X-Real-IP": otherIP}))
	f.callHeaders(http.MethodGet, "/fd/whoami", cookie, "", http.StatusUnauthorized, map[string]string{"X-Real-IP": firstIP})
	f.callHeaders(http.MethodPost, "/fd/messages", cookie, "{}", http.StatusForbidden, onPreview(preview, map[string]string{"Origin": testOrigin}))
	// the preview serves nothing else
	for _, route := range []string{"/sessions", "/admin/staff", "/signin/google", "/devices/pair/poll", "/link-preview/0123456789abcdef01234567"} {
		f.callHeaders(http.MethodGet, route, cookie, "", http.StatusNotFound, onPreview(preview, nil))
	}
	f.callHeaders(http.MethodPost, "/passkey/login/begin", cookie, "", http.StatusNotFound, onPreview(preview, map[string]string{"Origin": testPreviewOrigin}))
	f.callHeaders(http.MethodPost, "/signout", cookie, "", http.StatusNoContent, onPreview(preview, map[string]string{"Origin": testPreviewOrigin}))
	f.callHeaders(http.MethodGet, "/session", cookie, "", http.StatusUnauthorized, onPreview(preview, nil))
}

func TestPreviewSignInRefusals(t *testing.T) {
	f, vector, preview := previewFixture(t)
	path := "/test-signin?t=" + vector.Token
	// staging.factory's own token still gets the passkey step
	result := f.call(http.MethodGet, path, firstIP, nil, "", http.StatusFound)
	if result.Header().Get("Location") != "/auth/passkey" {
		t.Fatalf("staging.factory test sign-in went to %q, want the passkey step", result.Header().Get("Location"))
	}
	staging := responseCookie(t, result, sessionCookie)
	// a staging.factory session, a staff session and a staff passkey session are refused on a preview
	f.callHeaders(http.MethodGet, "/session", staging, "", http.StatusUnauthorized, onPreview(preview, nil))
	staff, _ := f.ready(staffEmail)
	f.callHeaders(http.MethodGet, "/session", staff, "", http.StatusUnauthorized, onPreview(preview, nil))
	f.callHeaders(http.MethodGet, "/fd/whoami", staff, "", http.StatusUnauthorized, onPreview(preview, nil))
	// a preview origin outside factory-ui's branch aliases is not one
	for _, origin := range []string{"https://factory-ui-test-team.vercel.app", "https://evil-factory-ui-git-x-test-team.vercel.app",
		"https://factory-ui-git-x-test-team.vercel.app.evil.com", "http://factory-ui-git-x-test-team.vercel.app",
		"https://factory-ui-git-unlisted-test-team.vercel.app", testOrigin} {
		f.callHeaders(http.MethodPost, "/signout", nil, "", http.StatusForbidden, onPreview(preview, map[string]string{"Origin": origin}))
	}
	// a preview request through any other host, or naming none, is refused before any route
	for _, routed := range []string{"https://evil.example", testOrigin, ""} {
		headers := onPreview(preview, map[string]string{"X-Factory-Origin": routed})
		if routed == "" {
			delete(headers, "X-Factory-Origin")
		}
		f.callHeaders(http.MethodGet, path, nil, "", http.StatusForbidden, headers)
	}
	// previews off (production, or staging without the setting): the preview token is no token
	f.gate.cfg.previews = false
	f.callHeaders(http.MethodGet, path, nil, "", http.StatusForbidden, onPreview(preview, nil))
	f.gate.cfg.previews = true
	f.gate.cfg.environment = "production"
	f.callHeaders(http.MethodGet, path, nil, "", http.StatusForbidden, onPreview(preview, nil))
	f.gate.cfg.environment = "staging"
	f.gate.vercel.previews = false
	f.callHeaders(http.MethodGet, path, nil, "", http.StatusForbidden, onPreview(preview, nil))
	f.gate.vercel.previews = true
	// a used link, and a link for anyone but factory-test, sign no one in on a preview
	f.callHeaders(http.MethodGet, path, nil, "", http.StatusUnauthorized, onPreview(preview, nil))
	payload := toJSON(t, map[string]any{"email": staffEmail, "env": "staging", "exp": vector.Iat + 60, "nonce": "another-nonce"})
	mac := hmac.New(sha256.New, []byte(vector.Key))
	mac.Write(payload)
	f.callHeaders(http.MethodGet, "/test-signin?t="+b64(payload)+"."+b64(mac.Sum(nil)), nil, "", http.StatusUnauthorized, onPreview(preview, nil))
}

func TestPreviewConfig(t *testing.T) {
	base := map[string]string{"GATE_ENV": "staging", "GATE_ORIGIN": "https://staging.factory.example.com", "GATE_FRONTDESK_URL": "https://frontdesk.example",
		"GATE_ADMINS": adminEmail, "GATE_GOOGLE_CLIENT_ID": "client", "GATE_PASSKEY_DEADLINE": "2030-01-01T00:00:00Z", "GATE_TABLE": "t",
		"GATE_GOOGLE_SECRET_PARAM": "p", "GATE_VERCEL_TEAM": "team", "GATE_VERCEL_PROJECT": "factory-ui", "GATE_VERCEL_ENVIRONMENT": "staging",
		"GATE_TEST_MINT_KEY_PARAM": "mint", "GATE_PREVIEW_TEST_SIGNIN": "on", "GATE_PREVIEW_ORIGINS": "https://factory-ui-git-a-branch-team.vercel.app"}
	for _, test := range []struct {
		name   string
		change map[string]string
		ok     bool
	}{
		{"staging with the mint key", nil, true},
		{"production", map[string]string{"GATE_ENV": "production", "GATE_ORIGIN": "https://factory.example.com", "GATE_VERCEL_ENVIRONMENT": "production"}, false},
		{"no mint key", map[string]string{"GATE_TEST_MINT_KEY_PARAM": ""}, false},
		{"no preview aliases", map[string]string{"GATE_PREVIEW_ORIGINS": ""}, false},
		{"other project", map[string]string{"GATE_PREVIEW_ORIGINS": "https://other-ui-git-a-branch-team.vercel.app"}, false},
		{"preview as the gate's own environment", map[string]string{"GATE_VERCEL_ENVIRONMENT": "preview"}, false},
		{"not on", map[string]string{"GATE_PREVIEW_TEST_SIGNIN": "yes"}, false},
		{"non-DNS team", map[string]string{"GATE_VERCEL_TEAM": "invalid_team"}, false},
	} {
		for name, value := range base {
			t.Setenv(name, value)
		}
		for name, value := range test.change {
			t.Setenv(name, value)
		}
		cfg, err := readConfig(false)
		if (err == nil) != test.ok || (test.ok && (!cfg.previews || len(cfg.previewOrigins) != 1 || cfg.previewOrigins[0] != base["GATE_PREVIEW_ORIGINS"])) {
			t.Errorf("%s: previews %v, err %v", test.name, cfg.previews, err)
		}
	}
}
