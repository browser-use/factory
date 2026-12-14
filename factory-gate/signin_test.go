package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// signinBegin starts a passkey-first sign-in from address and returns its flow and challenge.
func (f *fixture) signinBegin(address string) (string, string) {
	f.Helper()
	return f.beginSigninAt("/passkey/signin/begin", address, "")
}

func (f *fixture) beginSigninAt(path, address, body string) (string, string) {
	f.Helper()
	result := f.call("POST", path, address, nil, body, 200)
	var begun struct {
		Flow      string `json:"flow"`
		PublicKey struct {
			Challenge string `json:"challenge"`
			RPID      string `json:"rpId"`
			UV        string `json:"userVerification"`
			Allow     []any  `json:"allowCredentials"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(result.Body.Bytes(), &begun); err != nil {
		f.Fatal(err)
	}
	key := begun.PublicKey
	if begun.Flow == "" || key.Challenge == "" || key.RPID != f.gate.cfg.rpID || key.UV != "required" || len(key.Allow) != 0 {
		f.Fatalf("invalid sign-in options: %s", result.Body)
	}
	return begun.Flow, key.Challenge
}

func TestAppPasskeySignIn(t *testing.T) {
	f, browser, public := v1Fixture(t)
	email := approvalTestEmail
	auth := f.enrolAppPasskey(email, browser)
	original := frontdeskClient
	t.Cleanup(func() { frontdeskClient = original })
	frontdeskClient = &http.Client{Transport: v1Transport{http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		claims := captureForward(t, incoming, public).claims
		if claims.Path != "/factory/v1/cards" || claims.App != "act" || !claims.Device || claims.Phone || claims.Name != "Reader" {
			t.Errorf("wrong forwarded claims: %+v", claims)
		}
		_, _ = writer.Write([]byte(`{"approvals":[]}`))
	})}}
	for _, path := range []string{"/passkey/signin", "/v1/signin"} {
		t.Run(path, func(t *testing.T) {
			scoped := *f
			scoped.T = t
			var begin string
			if path == "/v1/signin" {
				begin = `{"device":"app"}`
			}
			flow, challenge := scoped.beginSigninAt(path+"/begin", firstIP, begin)
			body := scoped.signinBody(auth, flow, challenge, scoped.userHandle(email), true,
				map[string]any{"device": "app", "access": "act", "name": " Reader "})
			result := scoped.call("POST", path+"/finish", firstIP, nil, body, 200)
			key := signedInAppKey(t, result, email)
			item, err := load[session](t.Context(), scoped.gate.db, sessionKey(email, digest(key)))
			value := item.value
			if err != nil || value.App != "act" || value.Device != "Reader" || value.Kind != deviceKind || value.Phone || value.AnswerKey != "" ||
				!value.Expires.Equal(scoped.now.Add(deviceIdle+lastUseEvery)) {
				t.Fatalf("wrong app session: %+v (%v)", value, err)
			}
			headers := map[string]string{"X-Real-IP": firstIP, "Authorization": "Bearer " + key}
			scoped.callHeaders("GET", "/v1/cards", nil, "", 200, headers)
			scoped.callHeaders("GET", "/fd/approvals", nil, "", 401, headers)
			scoped.call("GET", "/fd/approvals", firstIP, &http.Cookie{Name: sessionCookie, Value: key}, "", 403)
			listed := scoped.call("GET", "/sessions", firstIP, browser, "", 200)
			if !strings.Contains(listed.Body.String(), `"app":"act"`) {
				t.Fatal(listed.Body)
			}
		})
	}
}

func (f *fixture) enrolAppPasskey(email string, browser *http.Cookie) *authenticator {
	f.Helper()
	expires := f.now.Add(time.Minute)
	enrolment, err := write(windowKey(email), window{Email: email, Expires: expires}, expires)
	if err != nil {
		f.Fatal(err)
	}
	if err := f.gate.db.apply(f.Context(), enrolment); err != nil {
		f.Fatal(err)
	}
	auth := newAuthenticator(f.T)
	f.passkey("register", firstIP, browser, auth)
	return auth
}

func signedInAppKey(t *testing.T, result *httptest.ResponseRecorder, email string) string {
	t.Helper()
	var fields map[string]string
	if err := json.Unmarshal(result.Body.Bytes(), &fields); err != nil || len(fields) != 2 ||
		!isKey(fields["key"]) || fields["email"] != email || result.Header().Get("Set-Cookie") != "" {
		t.Fatalf("bad app sign-in response: %s (%v)", result.Body, err)
	}
	return fields["key"]
}

func TestAppPasskeySignInRefusals(t *testing.T) {
	f, _, _ := v1Fixture(t)
	for _, test := range []struct {
		name, path, fields string
	}{
		{"missing access", "/passkey/signin/finish", `"device":"app","name":"Reader"`},
		{"invalid access", "/passkey/signin/finish", `"device":"app","name":"Reader","access":"admin"`},
		{"missing name", "/passkey/signin/finish", `"device":"app","access":"read"`},
		{"invalid name", "/passkey/signin/finish", `"device":"app","name":"control\tcharacter","access":"read"`},
		{"app answer key", "/passkey/signin/finish", `"device":"app","name":"Reader","access":"read","answer_key":"key"`},
		{"phone access", "/passkey/signin/finish", `"device":"phone","access":"act","answer_key":"` + newPhoneSigner(t).public(t) + `"`},
		{"mac access", "/passkey/signin/finish", `"device":"mac","access":"read"`},
		{"web access", "/passkey/signin/finish", `"access":"read"`},
		{"v1 phone", "/v1/signin/finish", `"device":"phone","answer_key":"` + newPhoneSigner(t).public(t) + `"`},
		{"v1 mac", "/v1/signin/finish", `"device":"mac"`},
		{"v1 web", "/v1/signin/finish", `"device":""`},
	} {
		t.Run(test.name, func(t *testing.T) {
			scoped := *f
			scoped.T = t
			scoped.call("POST", test.path, firstIP, nil, `{"flow":"unused",`+test.fields+`}`, 400)
		})
	}
	for _, step := range []string{"begin", "finish"} {
		f.callHeaders("POST", "/v1/signin/"+step, nil, `{"device":"app"}`, 403, map[string]string{"X-Real-IP": firstIP})
	}
}

// signinBody is the finish body: the passkey's answer with userHandle (the account's WebAuthn user ID), plus extra fields.
func (f *fixture) signinBody(auth *authenticator, flow, challenge string, userHandle []byte, uv bool, extra map[string]any) string {
	f.Helper()
	var credential map[string]any
	if err := json.Unmarshal([]byte(auth.response(f.T, challenge, testOrigin, f.gate.cfg.rpID, false, uv)), &credential); err != nil {
		f.Fatal(err)
	}
	credential["response"].(map[string]any)["userHandle"] = b64(userHandle)
	body := map[string]any{"flow": flow, "credential": credential}
	for name, value := range extra {
		body[name] = value
	}
	return string(toJSON(f.T, body))
}

func (f *fixture) userHandle(email string) []byte {
	f.Helper()
	person, err := load[account](f.Context(), f.gate.db, accountKey(email))
	if err != nil {
		f.Fatal(err)
	}
	return passkeyUser{person.value}.WebAuthnID()
}

// One passkey touch signs a person in with no session before it: the web gets a passkey-verified session, an app a device
// key; the challenge is used once and only from where it was asked; an unknown passkey, another user handle, no user
// verification or a removed person signs nobody in.
func TestPromisePasskeySignIn(t *testing.T) {
	f := newFixture(t)
	_, auth := f.ready(staffEmail)
	handle := f.userHandle(staffEmail)
	// many former staff listed ahead of the member never hide their passkey
	for n := range 250 {
		email := fmt.Sprintf("zz-former-%03d@example.com", n)
		former, err := write(accountKey(email), account{Staff: staff{Email: email}, Generation: "g"}, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.gate.db.apply(f.Context(), former); err != nil {
			t.Fatal(err)
		}
	}

	flow, challenge := f.signinBegin(firstIP)
	f.call("POST", "/passkey/signin/finish", otherIP, nil, f.signinBody(auth, flow, challenge, handle, true, nil), 403) // another address
	result := f.call("POST", "/passkey/signin/finish", firstIP, nil, f.signinBody(auth, flow, challenge, handle, true, nil), 204)
	cookie := responseCookie(t, result, sessionCookie)
	f.call("POST", "/passkey/signin/finish", firstIP, nil, f.signinBody(auth, flow, challenge, handle, true, nil), 403) // the flow is spent
	f.state(cookie, firstIP, "ok")
	f.call("GET", "/sessions", firstIP, cookie, "", 200)

	flow, challenge = f.signinBegin(firstIP)
	f.call("POST", "/passkey/signin/finish", firstIP, nil, f.signinBody(auth, flow, challenge, handle, false, nil), 403) // no user verification
	flow, challenge = f.signinBegin(firstIP)
	f.call("POST", "/passkey/signin/finish", firstIP, nil, f.signinBody(auth, flow, challenge, f.userHandle(adminEmail), true, nil), 403) // another user handle
	flow, challenge = f.signinBegin(firstIP)
	f.call("POST", "/passkey/signin/finish", firstIP, nil, f.signinBody(newAuthenticator(t), flow, challenge, handle, true, nil), 403) // an unknown passkey

	// an app: a phone needs its answer key, then gets a device key that reads what waits on its owner
	flow, challenge = f.signinBegin(firstIP)
	f.call("POST", "/passkey/signin/finish", firstIP, nil, f.signinBody(auth, flow, challenge, handle, true, map[string]any{"device": "phone"}), 400)
	signer := newPhoneSigner(t)
	flow, challenge = f.signinBegin(firstIP)
	result = f.call("POST", "/passkey/signin/finish", firstIP, nil, f.signinBody(auth, flow, challenge, handle, true,
		map[string]any{"device": "phone", "answer_key": signer.public(t)}), 200)
	var paired struct {
		Key   string `json:"key"`
		Email string `json:"email"`
	}
	if err := json.Unmarshal(result.Body.Bytes(), &paired); err != nil || paired.Key == "" || paired.Email != staffEmail {
		t.Fatalf("device sign-in = %s", result.Body)
	}
	device := &http.Cookie{Name: sessionCookie, Value: paired.Key}
	f.call("GET", "/sessions", otherIP, device, "", 403) // a device key reads only what waits on its owner
	// a Mac may sign in without an answer key
	flow, challenge = f.signinBegin(firstIP)
	f.call("POST", "/passkey/signin/finish", firstIP, nil, f.signinBody(auth, flow, challenge, handle, true, map[string]any{"device": "mac", "name": "Studio"}), 200)

	// removed from staff: the passkey signs nobody in
	admin, _ := f.ready(adminEmail)
	f.call("POST", "/admin/staff/remove", firstIP, admin, `{"email":"`+staffEmail+`"}`, 204)
	flow, challenge = f.signinBegin(firstIP)
	f.call("POST", "/passkey/signin/finish", firstIP, nil, f.signinBody(auth, flow, challenge, handle, true, nil), 403)
}
