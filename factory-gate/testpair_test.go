package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func pairLink(t *testing.T, vector mintVector, env, code, nonce string) string {
	t.Helper()
	claims := map[string]any{"email": mintTestEmail, "env": env, "exp": vector.Iat + 60, "nonce": nonce}
	if code != "" {
		claims["pair"] = code
	}
	payload := toJSON(t, claims)
	mac := hmac.New(sha256.New, []byte(vector.Key))
	mac.Write(payload)
	return "/test-signin?t=" + b64(payload) + "." + b64(mac.Sum(nil))
}

const (
	deviceNonce  = "dEvIcE-nOnCe_0123456789abcdefghijkl"
	deviceNonce2 = "aNoThEr-NoNcE_0123456789abcdefghijk"
)

func startBody(nonce string) string { return `{"nonce":"` + nonce + `"}` }

func TestPromisePreviewCodeSignIn(t *testing.T) {
	t.Log(promisePreviewCodeSignIn)
	f, vector, preview := previewFixture(t)
	post := onPreview(preview, map[string]string{"Origin": testPreviewOrigin})
	var started struct{ Flow, Code string }
	result := f.callHeaders(http.MethodPost, "/test-pair", nil, startBody(deviceNonce), http.StatusOK, post)
	if json.Unmarshal(result.Body.Bytes(), &started) != nil || started.Flow == "" || started.Code != "" {
		t.Fatalf("nonce sign-in start: %s", result.Body)
	}
	poll := `{"flow":"` + started.Flow + `"}`
	result = f.callHeaders(http.MethodPost, "/test-pair", nil, poll, http.StatusOK, post)
	if result.Body.String() != `{"state":"waiting"}` || len(result.Result().Cookies()) != 0 {
		t.Fatalf("unapproved poll: %s", result.Body)
	}
	// a wrong nonce, a sign-in link, staging.factory or another address approve nothing
	f.callHeaders(http.MethodGet, pairLink(t, vector, testPairEnv, deviceNonce2, "n1"), nil, "", http.StatusUnauthorized, onPreview(preview, nil))
	f.callHeaders(http.MethodGet, pairLink(t, vector, testPairEnv, "", "n3"), nil, "", http.StatusUnauthorized, onPreview(preview, nil))
	f.callHeaders(http.MethodGet, pairLink(t, vector, testPairEnv, deviceNonce, "n4"), nil, "", http.StatusUnauthorized, map[string]string{"X-Real-IP": firstIP})
	f.callHeaders(http.MethodPost, "/test-pair", nil, poll, http.StatusOK, post)
	// the approval, from anywhere on a preview, sets no cookie of its own
	approve := pairLink(t, vector, testPairEnv, deviceNonce, "n5")
	result = f.callHeaders(http.MethodGet, approve, nil, "", http.StatusOK, onPreview(preview, map[string]string{"X-Real-IP": otherIP}))
	if len(result.Result().Cookies()) != 0 {
		t.Fatalf("the approval set a cookie")
	}
	f.callHeaders(http.MethodGet, approve, nil, "", http.StatusUnauthorized, onPreview(preview, nil))
	f.callHeaders(http.MethodGet, pairLink(t, vector, testPairEnv, deviceNonce, "n6"), nil, "", http.StatusUnauthorized, onPreview(preview, nil))
	// another address can't take the session; the page's own poll gets it once
	f.callHeaders(http.MethodPost, "/test-pair", nil, poll, http.StatusGone, onPreview(preview, map[string]string{"Origin": testPreviewOrigin, "X-Real-IP": otherIP}))
	result = f.callHeaders(http.MethodPost, "/test-pair", nil, poll, http.StatusOK, post)
	cookie := responseCookie(t, result, sessionCookie)
	item, err := load[session](t.Context(), f.gate.db, sessionKey(mintTestEmail, digest(cookie.Value)))
	if err != nil || item.value.Kind != previewKind || !item.value.Preview || !item.value.Test || item.value.Address != firstIP {
		t.Fatalf("expected factory-test's preview session at the page's address: %+v, %v", item.value, err)
	}
	f.callHeaders(http.MethodGet, "/session", cookie, "", http.StatusOK, onPreview(preview, nil))
	f.callHeaders(http.MethodGet, "/session", cookie, "", http.StatusUnauthorized, map[string]string{"X-Real-IP": firstIP})
	f.callHeaders(http.MethodPost, "/test-pair", nil, poll, http.StatusGone, post)
	// the nonce never starts another request
	f.callHeaders(http.MethodPost, "/test-pair", nil, startBody(deviceNonce), http.StatusConflict, post)
}

func TestTestSignInIgnoresPairOutsideCodeSignIn(t *testing.T) {
	// a staging sign-in link carrying a pair field signs in as it always did; only a nonce-sign-in link approves
	f, vector, preview := previewFixture(t)
	result := f.callHeaders(http.MethodGet, pairLink(t, vector, "staging", deviceNonce, "s1"), nil, "", http.StatusFound, onPreview(preview, nil))
	responseCookie(t, result, sessionCookie)
	payload := toJSON(t, map[string]any{"email": mintTestEmail, "env": "staging", "exp": vector.Iat + 60, "nonce": "s3", "pair": map[string]bool{"any": true}})
	mac := hmac.New(sha256.New, []byte(vector.Key))
	mac.Write(payload)
	f.callHeaders(http.MethodGet, "/test-signin?t="+b64(payload)+"."+b64(mac.Sum(nil)), nil, "", http.StatusFound, onPreview(preview, nil))
	result = f.call(http.MethodGet, pairLink(t, vector, "staging", deviceNonce, "s2"), firstIP, nil, "", http.StatusFound)
	if result.Header().Get("Location") != "/auth/passkey" {
		t.Fatalf("staging.factory test sign-in with a pair field went to %q", result.Header().Get("Location"))
	}
}

func TestPreviewCodeSignInRefusals(t *testing.T) {
	f, vector, preview := previewFixture(t)
	// not on staging.factory, not without the preview's origin, not without a long nonce
	f.callHeaders(http.MethodPost, "/test-pair", nil, startBody(deviceNonce), http.StatusNotFound, map[string]string{"X-Real-IP": firstIP, "Origin": testOrigin})
	f.callHeaders(http.MethodPost, "/test-pair", nil, startBody(deviceNonce), http.StatusForbidden, onPreview(preview, nil))
	post := onPreview(preview, map[string]string{"Origin": testPreviewOrigin})
	for _, short := range []string{"{}", startBody("ABCD-EFGH"), startBody(deviceNonce[:31]), startBody(deviceNonce + "!")} {
		f.callHeaders(http.MethodPost, "/test-pair", nil, short, http.StatusBadRequest, post)
	}
	// a new request replaces the waiting one, and the replaced nonce is spent
	var first, second struct{ Flow string }
	json.Unmarshal(f.callHeaders(http.MethodPost, "/test-pair", nil, startBody(deviceNonce), http.StatusOK, post).Body.Bytes(), &first)
	json.Unmarshal(f.callHeaders(http.MethodPost, "/test-pair", nil, startBody(deviceNonce2), http.StatusOK, post).Body.Bytes(), &second)
	f.callHeaders(http.MethodPost, "/test-pair", nil, `{"flow":"`+first.Flow+`"}`, http.StatusGone, post)
	f.callHeaders(http.MethodGet, pairLink(t, vector, testPairEnv, deviceNonce, "r1"), nil, "", http.StatusUnauthorized, onPreview(preview, nil))
	f.callHeaders(http.MethodPost, "/test-pair", nil, startBody(deviceNonce), http.StatusConflict, post)
	// it lapses, and its approval then fails; the lapsed nonce stays spent for a day
	f.now = f.now.Add(testPairLifetime)
	f.callHeaders(http.MethodPost, "/test-pair", nil, `{"flow":"`+second.Flow+`"}`, http.StatusGone, post)
	f.callHeaders(http.MethodGet, pairLink(t, vector, testPairEnv, deviceNonce2, "r2"), nil, "", http.StatusUnauthorized, onPreview(preview, nil))
	f.callHeaders(http.MethodPost, "/test-pair", nil, startBody(deviceNonce2), http.StatusConflict, post)
}

func TestV1TestSignInRefusesCodeSignInLink(t *testing.T) {
	// a code-sign-in link approves only on a preview, where the app test sign-in does not exist
	f, _, _ := v1Fixture(t)
	vector := setupTestMint(f)
	seedMintStaff(f)
	link := strings.TrimPrefix(pairLink(t, vector, testPairEnv, deviceNonce, "v1"), "/test-signin?t=")
	f.call(http.MethodPost, "/v1/test-signin", firstIP, nil, `{"token":"`+link+`","name":"Automation","access":"read"}`, http.StatusUnauthorized)
}
