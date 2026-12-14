package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"
)

const mintTestEmail = "factory-test@example.com"

type mintVector struct {
	Key, Nonce, Token string
	Iat               int64
}

func testMintFixture(testContext *testing.T) (*fixture, mintVector) {
	testContext.Helper()
	f := newForwardFixture(testContext)
	return f, setupTestMint(f)
}

func setupTestMint(f *fixture) mintVector {
	f.Helper()
	data, err := os.ReadFile("testdata/gate-test-mint.json")
	if err != nil {
		f.Fatal(err)
	}
	var vector mintVector
	if err := json.Unmarshal(data, &vector); err != nil {
		f.Fatal(err)
	}
	f.now = time.Unix(vector.Iat, 0).UTC()
	f.gate.cfg.deadline = f.now.Add(time.Hour)
	f.gate.cfg.testMintKey = vector.Key
	return vector
}

func seedMintStaff(f *fixture) {
	f.Helper()
	update, err := write(accountKey(mintTestEmail), makeAccount(mintTestEmail, "Factory test", "seed", f.now), time.Time{})
	if err != nil {
		f.Fatal(err)
	}
	if err := f.gate.db.apply(f.Context(), update); err != nil {
		f.Fatal(err)
	}
}

func TestPromiseTestSignIn(testContext *testing.T) {
	testContext.Log(promiseTestSignIn)
	f, vector := testMintFixture(testContext)
	seedMintStaff(f)
	path := "/test-signin?t=" + vector.Token
	f.callHeaders(http.MethodGet, path, nil, "", http.StatusForbidden, map[string]string{vercelTokenHeader: ""})
	result := f.call(http.MethodGet, path, firstIP, nil, "", http.StatusFound)
	if result.Header().Get("Location") != "/auth/passkey" || result.Header().Get("Referrer-Policy") != "no-referrer" ||
		result.Header().Get("Cache-Control") != "no-store" || strings.Contains(result.Body.String(), vector.Token) {
		testContext.Fatal("test sign-in did not redirect safely to the passkey step")
	}
	cookie := responseCookie(testContext, result, sessionCookie)
	expires := f.now.Add(2 * time.Hour)
	if !cookie.Expires.Equal(expires) || cookie.MaxAge != 7200 {
		testContext.Fatalf("unexpected test session cookie: %v", cookie)
	}
	id := digest(cookie.Value)
	item, err := load[session](testContext.Context(), f.gate.db, sessionKey(mintTestEmail, id))
	if err != nil || item.value.Kind != "test" || item.value.Email != mintTestEmail || !item.value.PasskeyAt.IsZero() ||
		!item.value.Expires.Equal(expires) {
		testContext.Fatalf("expected pending test session: %+v, %v", item.value, err)
	}
	audits, err := f.gate.db.list(testContext.Context(), "audit", "", "", 0)
	if err != nil || len(audits) != 1 {
		testContext.Fatalf("expected one sign-in audit entry: %d, %v", len(audits), err)
	}
	var event audit
	if err := json.Unmarshal(audits[0].data, &event); err != nil || event.Event != "test_sign_in" || event.Actor != mintTestEmail || event.SessionID != id {
		testContext.Fatalf("unexpected sign-in audit: %+v, %v", event, err)
	}
	nonce, err := f.gate.db.get(testContext.Context(), key{"test-mint-nonce", digest(vector.Nonce)})
	if err != nil || nonce.version == "" || nonce.expires != vector.Iat+120 {
		testContext.Fatalf("nonce must be stored until token expiration: %+v, %v", nonce, err)
	}
	f.call(http.MethodGet, path, firstIP, nil, "", http.StatusUnauthorized)
	f.state(cookie, firstIP, "passkey_needed")
	f.call(http.MethodGet, "/fd/whoami", firstIP, cookie, "", http.StatusUnauthorized)
	auth := newAuthenticator(testContext)
	f.passkey("register", firstIP, cookie, auth)
	f.call(http.MethodGet, "/fd/whoami", firstIP, cookie, "", http.StatusUnauthorized)
	f.now = f.now.Add(time.Minute)
	f.passkey("login", firstIP, cookie, auth)
	result = f.call(http.MethodGet, "/session", firstIP, cookie, "", http.StatusOK)
	var view struct {
		State   string
		Expires time.Time
	}
	if err := json.Unmarshal(result.Body.Bytes(), &view); err != nil || view.State != "ok" || !view.Expires.Equal(expires) {
		testContext.Fatalf("expected verified test session expiring at %v: %s, %v", expires, result.Body, err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		_, envelope, _ := strings.Cut(req.Header.Get("X-Factory-Gate"), ".")
		encoded, _, _ := strings.Cut(envelope, ".")
		data, decodeErr := base64.RawURLEncoding.DecodeString(encoded)
		var claims forwardClaims
		if err := json.Unmarshal(data, &claims); decodeErr != nil || err != nil || !claims.Test || claims.Email != mintTestEmail || claims.Env != "staging" {
			testContext.Errorf("wrong forwarded identity: %+v, %v, %v", claims, decodeErr, err)
		}
		writer.WriteHeader(http.StatusNoContent)
	}))
	testContext.Cleanup(upstream.Close)
	forwardTo(f, upstream)
	f.call(http.MethodGet, "/fd/whoami", firstIP, cookie, "", http.StatusNoContent)
	f.call(http.MethodGet, "/fd/whoami", otherIP, cookie, "", http.StatusUnauthorized)
	f.passkey("login", otherIP, cookie, auth)
	f.call(http.MethodGet, "/fd/whoami", otherIP, cookie, "", http.StatusNoContent)
	f.gate.cfg.environment = "production"
	f.call(http.MethodGet, "/test-signin?t="+vector.Token, firstIP, nil, "", http.StatusNotFound)
	f.call(http.MethodGet, "/fd/whoami", otherIP, cookie, "", http.StatusUnauthorized)
	f.gate.cfg.environment = "staging"
	f.now = expires
	f.call(http.MethodGet, "/session", otherIP, cookie, "", http.StatusUnauthorized)
}

func TestTestSignInRefusals(testContext *testing.T) {
	f, vector := testMintFixture(testContext)
	path := "/test-signin?t=" + vector.Token
	f.call(http.MethodGet, path, firstIP, nil, "", http.StatusForbidden)
	seedMintStaff(f)
	for _, test := range []struct {
		name, email, env string
		exp              int64
	}{
		{"wrong email", staffEmail, "staging", vector.Iat + 1},
		{"non-exact email", strings.ToUpper(mintTestEmail), "staging", vector.Iat + 1},
		{"wrong env", mintTestEmail, "production", vector.Iat + 1},
		{"expired", mintTestEmail, "staging", vector.Iat},
		{"too far", mintTestEmail, "staging", vector.Iat + 121},
	} {
		testContext.Run(test.name, func(testContext *testing.T) {
			scoped := *f
			scoped.T = testContext
			payload := toJSON(testContext, map[string]any{"email": test.email, "env": test.env, "exp": test.exp, "nonce": vector.Nonce})
			mac := hmac.New(sha256.New, []byte(vector.Key))
			mac.Write(payload)
			scoped.call(http.MethodGet, "/test-signin?t="+b64(payload)+"."+b64(mac.Sum(nil)), firstIP, nil, "", http.StatusUnauthorized)
		})
	}
	f.gate.cfg.testMintKey = "wrong-key"
	f.call(http.MethodGet, path, firstIP, nil, "", http.StatusUnauthorized)
	f.gate.cfg.testMintKey = ""
	f.call(http.MethodGet, path, firstIP, nil, "", http.StatusNotFound)
	f.gate.cfg.testMintKey = vector.Key
	f.gate.cfg.environment = "production"
	f.call(http.MethodGet, path, firstIP, nil, "", http.StatusNotFound)
	f.gate.cfg.environment = "preview"
	f.call(http.MethodGet, path, firstIP, nil, "", http.StatusNotFound)
	f.gate.cfg.environment = "staging"
	f.call(http.MethodGet, path, firstIP, nil, "", http.StatusFound)
}

func TestV1TestSignIn(t *testing.T) {
	answer := newPhoneSigner(t).public(t)
	for _, test := range []struct {
		name, fields, deviceName, app, answerKey string
		phone                                    bool
		status                                   int
	}{
		{"default app", `"name":"Automation","access":"read"`, "Automation", "read", "", false, 200},
		{"empty device", `"device":"","name":"Automation","access":"act"`, "Automation", "act", "", false, 200},
		{"explicit app", `"device":"app","name":"Automation","access":"act"`, "Automation", "act", "", false, 200},
		{"phone", `"device":"phone","answer_key":"` + answer + `"`, "iPhone", "", answer, true, 200},
		{"Mac without answer key", `"device":"mac"`, "Mac", "", "", false, 200},
		{"Mac with answer key", `"device":"mac","name":" Studio ","answer_key":"` + answer + `"`, "Studio", "", answer, false, 200},
		{name: "phone without answer key", fields: `"device":"phone"`, status: 400},
		{name: "phone with invalid answer key", fields: `"device":"phone","answer_key":"AAAA"`, status: 400},
		{name: "Mac with invalid answer key", fields: `"device":"mac","answer_key":"AAAA"`, status: 400},
		{name: "phone with access", fields: `"device":"phone","access":"read","answer_key":"` + answer + `"`, status: 400},
		{name: "Mac with access", fields: `"device":"mac","access":"act"`, status: 400},
		{name: "app with answer key", fields: `"name":"Automation","access":"read","answer_key":"` + answer + `"`, status: 400},
		{name: "app without access", fields: `"name":"Automation"`, status: 400},
		{name: "app without name", fields: `"access":"read"`, status: 400},
		{name: "unknown device", fields: `"device":"watch"`, status: 400},
	} {
		t.Run(test.name, func(t *testing.T) {
			f, _, public := v1Fixture(t)
			vector := setupTestMint(f)
			seedMintStaff(f)
			body := `{"token":"` + vector.Token + `",` + test.fields + `}`
			result := f.call("POST", "/v1/test-signin", firstIP, nil, body, test.status)
			if test.status != http.StatusOK {
				return
			}
			expires := f.now.Add(2 * time.Hour)
			var key string
			if test.app != "" {
				key = signedInAppKey(t, result, mintTestEmail)
			} else {
				var fields map[string]string
				if err := json.Unmarshal(result.Body.Bytes(), &fields); err != nil || len(fields) != 3 ||
					!isKey(fields["key"]) || fields["email"] != mintTestEmail || fields["expires"] != expires.Format(time.RFC3339) ||
					result.Header().Get("Set-Cookie") != "" {
					t.Fatalf("bad device sign-in response: %s (%v)", result.Body, err)
				}
				key = fields["key"]
			}
			item, err := load[session](t.Context(), f.gate.db, sessionKey(mintTestEmail, digest(key)))
			value := item.value
			if err != nil || value.Kind != deviceKind || value.App != test.app || !value.Test || value.Phone != test.phone ||
				value.Device != test.deviceName || value.AnswerKey != test.answerKey || !value.Expires.Equal(expires) {
				t.Fatalf("wrong test device session: %+v (%v)", value, err)
			}
			if test.phone {
				original := frontdeskClient
				t.Cleanup(func() { frontdeskClient = original })
				frontdeskClient = &http.Client{Transport: v1Transport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					claims := captureForward(t, r, public).claims
					if !claims.Test || !claims.Device || !claims.Phone || !claims.Voice || claims.Path != "/factory/voice/settings" {
						t.Fatalf("wrong phone read claims: %+v", claims)
					}
					w.WriteHeader(http.StatusOK)
				})}}
				f.call("GET", "/fd/voice/settings", otherIP, &http.Cookie{Name: sessionCookie, Value: key}, "", 200)
			}
			f.call("POST", "/v1/test-signin", firstIP, nil, body, 401)
			f.call("GET", "/test-signin?t="+vector.Token, firstIP, nil, "", 401)
		})
	}
}

func TestV1TestSignInRefusals(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(*fixture)
		want int
	}{
		{"production", func(f *fixture) { f.gate.cfg.environment = "production" }, 404},
		{"no mint key", func(f *fixture) { f.gate.cfg.testMintKey = "" }, 404},
		{"expired", func(f *fixture) { f.now = f.now.Add(121 * time.Second) }, 401},
		{"forged", func(f *fixture) { f.gate.cfg.testMintKey = "wrong-key" }, 401},
	} {
		t.Run(test.name, func(t *testing.T) {
			f, _, _ := v1Fixture(t)
			vector := setupTestMint(f)
			seedMintStaff(f)
			test.edit(f)
			body := `{"token":"` + vector.Token + `","name":"Automation","access":"read"}`
			result := f.call("POST", "/v1/test-signin", firstIP, nil, body, test.want)
			if test.want == 404 && result.Body.String() != "route not found\n" {
				t.Fatal(result.Body)
			}
		})
	}
	t.Run("preview", func(t *testing.T) {
		f, _, _ := v1Fixture(t)
		vector := setupTestMint(f)
		seedMintStaff(f)
		preview := f.vercelToken
		key, err := testVercelKey()
		if err != nil {
			t.Fatal(err)
		}
		vercel := &vercelFixture{T: t, key: key}
		claims := vercel.claims()
		claims["sub"] = "owner:test-team:project:factory-ui:environment:staging"
		f.vercelToken = vercel.sign(key, "RS256", claims)
		f.gate.vercel.settings.environment = "staging"
		f.gate.vercel.previews, f.gate.cfg.previews = true, true
		f.gate.cfg.previewOrigins = []string{testPreviewOrigin}
		body := `{"token":"` + vector.Token + `","name":"Automation","access":"read"}`
		result := f.callHeaders("POST", "/v1/test-signin", nil, body, 404, onPreview(preview, map[string]string{"Origin": testPreviewOrigin}))
		if result.Body.String() != "route not found\n" {
			t.Fatal(result.Body)
		}
		f.callHeaders("POST", "/v1/test-signin", nil, body, 403, map[string]string{"Origin": testPreviewOrigin})
		f.callHeaders("POST", "/v1/test-signin", nil, body, 403, map[string]string{"X-Real-IP": firstIP})
		f.call("GET", "/test-signin?t="+vector.Token, firstIP, nil, "", 302)
		f.call("POST", "/v1/test-signin", firstIP, nil, body, 401)
	})
}

type mintParameterFunc func(*ssm.GetParameterInput) *ssm.GetParameterOutput

func (get mintParameterFunc) GetParameter(_ context.Context, input *ssm.GetParameterInput, _ ...func(*ssm.Options)) (*ssm.GetParameterOutput, error) {
	return get(input), nil
}

func TestTestMintKeyStartup(testContext *testing.T) {
	setConfigEnv(testContext)
	const parameterName = "/factory/staging/test-mint"
	testContext.Setenv("GATE_TEST_MINT_KEY_PARAM", parameterName)
	cfg, err := readConfig(false)
	if err != nil || cfg.testMintKeyParam != "" {
		testContext.Fatalf("production read GATE_TEST_MINT_KEY_PARAM or failed configuration: %v", err)
	}
	cfg.testMintKeyParam = parameterName
	if err := readTestMintKey(testContext.Context(), &cfg, nil); err != nil || cfg.testMintKey != "" {
		testContext.Fatalf("production tried to configure a mint key: %v", err)
	}
	testContext.Setenv("GATE_ENV", "staging")
	testContext.Setenv("GATE_VERCEL_ENVIRONMENT", "preview")
	cfg, err = readConfig(false)
	if err != nil || cfg.testMintKeyParam != parameterName {
		testContext.Fatalf("staging did not configure its mint key parameter: %v", err)
	}
	parameter := &types.Parameter{Type: types.ParameterTypeString, Value: aws.String("mint-key")}
	reader := mintParameterFunc(func(input *ssm.GetParameterInput) *ssm.GetParameterOutput {
		if aws.ToString(input.Name) != parameterName || !aws.ToBool(input.WithDecryption) {
			testContext.Fatalf("wrong mint key request: %+v", input)
		}
		return &ssm.GetParameterOutput{Parameter: parameter}
	})
	if err := readTestMintKey(testContext.Context(), &cfg, reader); err == nil || cfg.testMintKey != "" {
		testContext.Fatal("staging accepted a plaintext parameter")
	}
	parameter.Type = types.ParameterTypeSecureString
	if err := readTestMintKey(testContext.Context(), &cfg, reader); err != nil || cfg.testMintKey != "mint-key" {
		testContext.Fatalf("staging did not load its SecureString: %v", err)
	}
}
