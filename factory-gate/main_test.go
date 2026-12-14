package main

import (
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
)

func TestPromiseLambdaURL(t *testing.T) {
	t.Log(promiseLambdaURL)
	const path = "/api/gate/example"
	const body = `{"request":true}`
	calls := 0
	invoke := lambdaURL(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		calls++
		data, err := io.ReadAll(req.Body)
		if err != nil || string(data) != body || req.URL.Path != path || req.URL.Query().Get("value") != "a&b" || req.Method != http.MethodPost {
			t.Fatalf("bad Lambda request: %v, %q, %v", req.URL, data, err)
		}
		cookie, err := req.Cookie(sessionCookie)
		if err != nil || cookie.Value != "token" || req.Header.Get("X-Real-IP") != firstIP {
			t.Fatalf("bad Lambda cookies or headers: %v, %v", req.Header, err)
		}
		setSessionCookie(writer, "new-token", time.Time{}, 0)
		http.SetCookie(writer, &http.Cookie{Name: "test-cookie", MaxAge: -1})
		writer.Header().Set("Location", "/work")
		writer.WriteHeader(http.StatusFound)
	}))
	event := events.LambdaFunctionURLRequest{Version: "2.0", RawPath: path, RawQueryString: "value=a%26b",
		Body: base64.StdEncoding.EncodeToString([]byte(body)), IsBase64Encoded: true,
		Cookies: []string{sessionCookie + "=token", "another=cookie"}, Headers: map[string]string{"x-real-ip": firstIP},
		RequestContext: events.LambdaFunctionURLRequestContext{
			DomainName: "example.lambda-url.example", HTTP: events.LambdaFunctionURLRequestContextHTTPDescription{Method: http.MethodPost, SourceIP: otherIP},
		},
	}
	result, err := invoke(t.Context(), &event)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, result.Body); err != nil {
		t.Fatal(err)
	}
	if result.StatusCode != 302 || len(result.Cookies) != 2 || result.Headers["Location"] != "/work" || result.Headers["Set-Cookie"] != "" {
		t.Fatalf("bad Lambda response: %+v", result)
	}
	event.Body = "!"
	if result, err := invoke(t.Context(), &event); err != nil || result.StatusCode != 400 || calls != 1 {
		t.Fatalf("malformed event reached the handler: %+v (%v)", result, err)
	}
}

func TestPromiseOrigins(t *testing.T) {
	t.Log(promiseOrigins)
	setConfigEnv(t)
	for _, test := range []struct {
		name, primary, extra string
		wantHost             string
	}{
		{"factory", testOrigin, testExtra, defaultFactoryHost},
		{"same host extra origin", testOrigin, testOrigin + ":8443", defaultFactoryHost},
		{"canonical origins", "https://Factory.Example.com:443", "https://Login.Factory.Example.com:443", defaultFactoryHost},
		{"subdomain RP", "https://login." + defaultFactoryHost, "", "login." + defaultFactoryHost},
		{"shared parent", "https://example.com", "", ""},
		{"dashboard RP", "https://dashboard.example.com", "", ""},
		{"unrelated RP", "https://unrelated.example", "", ""},
		{"dashboard extra origin", testOrigin, "https://dashboard.example.com", ""},
		{"extra origin above RP", "https://login." + defaultFactoryHost, testOrigin, ""},
		{"extra origin without label boundary", testOrigin, "https://not" + defaultFactoryHost, ""},
		{"insecure extra origin", testOrigin, "http://login." + defaultFactoryHost, ""},
		{"extra origin with a path", testOrigin, testOrigin + "/login", ""},
		{"malformed extra host", testOrigin, "https://[" + defaultFactoryHost + "]", ""},
		{"insecure origin", "http://factory.example.com", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("GATE_ORIGIN", test.primary)
			t.Setenv("GATE_EXTRA_ORIGINS", test.extra)
			cfg, err := readConfig(false)
			if (err == nil) != (test.wantHost != "") || (err == nil && cfg.rpID != test.wantHost) {
				t.Fatalf("RP ID = %q, error = %v", cfg.rpID, err)
			}
			if test.name == "canonical origins" && (cfg.origin != testOrigin || len(cfg.extraOrigins) != 1 || cfg.extraOrigins[0] != "https://login."+defaultFactoryHost) {
				t.Fatalf("primary origin = %q, extra origins = %q", cfg.origin, cfg.extraOrigins)
			}
		})
	}
}

func setConfigEnv(testContext *testing.T) {
	testContext.Helper()
	testContext.Setenv("GATE_ENV", "production")
	testContext.Setenv("GATE_ORIGIN", testOrigin)
	testContext.Setenv("GATE_RP_BASE_DOMAIN", "")
	testContext.Setenv("GATE_EXTRA_ORIGINS", "")
	testContext.Setenv("GATE_GOOGLE_CLIENT_ID", "client")
	testContext.Setenv("GATE_GOOGLE_SECRET_PARAM", "/factory/google")
	testContext.Setenv("GATE_VERCEL_TEAM", "test-team")
	testContext.Setenv("GATE_VERCEL_PROJECT", "factory-ui")
	testContext.Setenv("GATE_VERCEL_ENVIRONMENT", "production")
	testContext.Setenv("GATE_LOCAL_OIDC", "")
	testContext.Setenv("GATE_ADMINS", adminEmail)
	testContext.Setenv("GATE_TABLE", "test-table")
	testContext.Setenv("GATE_PASSKEY_DEADLINE", time.Now().Format(time.RFC3339))
	testContext.Setenv("GATE_FRONTDESK_URL", "https://vm.example")
	testContext.Setenv("GATE_LOCAL_GOOGLE_SECRET", "local-secret")
}

func TestDeploymentConfig(t *testing.T) {
	setConfigEnv(t)
	t.Setenv("GATE_RP_BASE_DOMAIN", "factory.example.org")
	t.Setenv("GATE_ORIGIN", "https://gate.factory.example.org")
	t.Setenv("GATE_TEST_SIGNIN_EMAIL", "staging-user@example.org")
	t.Setenv("GATE_APPROVER_EMAIL", "Approver@example.org")
	t.Setenv("GATE_APPROVER_LOGIN", "release-approver")
	t.Setenv("GATE_POST_PUSH_TOPIC", "org.example.post")
	cfg, err := readConfig(false)
	if err != nil || cfg.rpID != "gate.factory.example.org" || cfg.testSignInEmail != "staging-user@example.org" ||
		cfg.approverEmail != "approver@example.org" || cfg.approverLogin != "release-approver" || cfg.postPushTopic != "org.example.post" {
		t.Fatal("deployment settings were not loaded", err)
	}
	for _, test := range []struct{ key, value, want string }{
		{"GATE_TEST_SIGNIN_EMAIL", "invalid", "GATE_TEST_SIGNIN_EMAIL"},
		{"GATE_RP_BASE_DOMAIN", "https://example.org", "GATE_RP_BASE_DOMAIN"},
		{"GATE_ORIGIN", "https://example.org", "GATE_ORIGIN"},
		{"GATE_APPROVER_EMAIL", "staging-user@example.org", "GATE_APPROVER_EMAIL"},
		{"GATE_APPROVER_LOGIN", "", "GATE_APPROVER_LOGIN"},
	} {
		t.Run(test.key, func(t *testing.T) {
			t.Setenv(test.key, test.value)
			if _, err := readConfig(false); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("expected an error naming %s, got %v", test.want, err)
			}
		})
	}
}

func TestStandaloneConfigWithoutVercel(t *testing.T) {
	setConfigEnv(t)
	for _, name := range []string{"GATE_ENV", "GATE_VERCEL_TEAM", "GATE_VERCEL_PROJECT", "GATE_VERCEL_ENVIRONMENT", "GATE_VERCEL_TEAM_ID", "GATE_VERCEL_PROJECT_ID"} {
		t.Setenv(name, "")
	}
	cfg, err := readConfig(true)
	if err != nil || !cfg.localOIDCOff || cfg.environment != "production" {
		t.Fatalf("standalone config: environment=%q oidcOff=%v err=%v", cfg.environment, cfg.localOIDCOff, err)
	}
	t.Setenv("GATE_VERCEL_TEAM", "test-team")
	if _, err := readConfig(true); err == nil {
		t.Fatal("incomplete explicit Vercel configuration was accepted")
	}
}

func TestVercelEnvironment(testContext *testing.T) {
	setConfigEnv(testContext)
	testContext.Setenv("GATE_ENV", "staging")
	if _, err := readConfig(false); err == nil || !strings.Contains(err.Error(), "GATE_VERCEL_ENVIRONMENT") {
		testContext.Fatalf("staging must reject production OIDC settings: %v", err)
	}
	for _, environment := range []string{"preview", "staging"} {
		testContext.Setenv("GATE_VERCEL_ENVIRONMENT", environment)
		if _, err := readConfig(false); err != nil {
			testContext.Fatalf("staging must accept %s: %v", environment, err)
		}
	}
	testContext.Setenv("GATE_ENV", "production")
	for _, environment := range []string{"preview", "staging", "", "Staging", "a:b"} {
		testContext.Setenv("GATE_VERCEL_ENVIRONMENT", environment)
		if _, err := readConfig(false); err == nil {
			testContext.Fatalf("production must reject %q", environment)
		}
	}
	testContext.Setenv("GATE_ENV", "staging")
	testContext.Setenv("GATE_VERCEL_ENVIRONMENT", "a:b")
	if _, err := readConfig(false); err == nil {
		testContext.Fatal("staging must reject a malformed environment")
	}
}

func TestFrontdeskURL(testContext *testing.T) {
	setConfigEnv(testContext)
	const origin = "https://frontdesk.example.com"
	for _, test := range []struct {
		name, raw, want string
		local, invalid  bool
	}{
		{name: "missing", invalid: true},
		{name: "local missing", local: true},
		{name: "origin", raw: origin, want: origin},
		{name: "root slash", raw: origin + "/", want: origin},
		{name: "proxy prefix", raw: origin + "/frontdesk/", want: origin + "/frontdesk"},
		{name: "nested prefix", raw: origin + "/frontdesk/v1", want: origin + "/frontdesk/v1"},
		{name: "literal sub-delimiter", raw: origin + "/frontdesk/v1!/", want: origin + "/frontdesk/v1!"},
		{name: "HTTP", raw: "http://vm.example/frontdesk", invalid: true},
		{name: "local HTTP", raw: "http://localhost:8420/frontdesk/", want: "http://localhost:8420/frontdesk", local: true},
		{name: "query", raw: origin + "/frontdesk?x=1", invalid: true},
		{name: "empty query", raw: origin + "/frontdesk?", invalid: true},
		{name: "fragment", raw: origin + "/frontdesk#x", invalid: true},
		{name: "empty fragment", raw: origin + "/frontdesk#", invalid: true},
		{name: "user", raw: "https://user@vm.example/frontdesk", invalid: true},
		{name: "dot", raw: origin + "/frontdesk/.", invalid: true},
		{name: "dot dot", raw: origin + "/frontdesk/../service", invalid: true},
		{name: "duplicate slash", raw: origin + "/frontdesk//v1", invalid: true},
		{name: "double root slash", raw: origin + "//", invalid: true},
		{name: "escape", raw: origin + "/%66rontdesk", invalid: true},
		{name: "escaped slash", raw: origin + "/frontdesk%2F", invalid: true},
	} {
		testContext.Run(test.name, func(testContext *testing.T) {
			testContext.Setenv("GATE_FRONTDESK_URL", test.raw)
			cfg, err := readConfig(test.local)
			if test.invalid {
				if err == nil || !strings.Contains(err.Error(), "GATE_FRONTDESK_URL") {
					testContext.Fatalf("expected a GATE_FRONTDESK_URL error, got %v", err)
				}
				return
			}
			if err != nil {
				testContext.Fatal(err)
			}
			var got string
			if cfg.frontdeskURL != nil {
				got = cfg.frontdeskURL.String()
			}
			if got != test.want {
				testContext.Fatalf("front desk URL = %q, want %q", got, test.want)
			}
		})
	}
}
