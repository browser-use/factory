package main

import (
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

type v1Transport struct{ http.Handler }

func (transport v1Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	if r.Body == nil {
		r.Body = http.NoBody
	}
	transport.ServeHTTP(w, r)
	return w.Result(), nil
}

func v1Fixture(t *testing.T) (*fixture, *http.Cookie, ed25519.PublicKey) {
	t.Helper()
	return v1FixtureFor(t, approvalTestEmail)
}

func v1FixtureFor(t *testing.T, email string) (*fixture, *http.Cookie, ed25519.PublicKey) {
	t.Helper()
	f := &fixture{T: t, now: time.Now().UTC().Truncate(time.Second)}
	cfg := config{origin: testOrigin, rpID: "factory.example.com", environment: "staging",
		approverEmail: approvalTestEmail, approverLogin: approvalTestLogin, testSignInEmail: mintTestEmail,
		frontdeskURL: &url.URL{Scheme: "https", Host: "desk.example"}}
	var err error
	f.gate, err = newGate(cfg, newMemory(), nil)
	if err != nil {
		t.Fatal(err)
	}
	f.gate.now = func() time.Time { return f.now }
	vercelKey, err := testVercelKey()
	if err != nil {
		t.Fatal(err)
	}
	vercel := &vercelFixture{T: t, key: vercelKey}
	keys := &vercelKeys{now: time.Now, expires: time.Now().Add(time.Hour),
		keys: []jose.JSONWebKey{{KeyID: "test", Key: &vercelKey.PublicKey}}}
	f.gate.vercel, f.vercelToken = newVercelOIDC(testVercel, keys), vercel.validToken()
	signer, err := newLocalSigner(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.gate.signer = signer
	browser := &http.Cookie{Name: sessionCookie, Value: token()}
	id := digest(browser.Value)
	owner := makeAccount(email, "Owner", "seed", f.now)
	value := session{ID: id, Email: email, Address: firstIP, Generation: owner.Generation, Kind: withPasskey,
		Test: true, Created: f.now, PasskeyAt: f.now, LastUsed: f.now, Expires: f.now.Add(time.Hour)}
	for _, item := range []struct {
		key   key
		value any
	}{
		{accountKey(email), owner},
		{ownerKey(id), email},
		{sessionKey(email, id), value},
	} {
		update, err := write(item.key, item.value, value.Expires)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.gate.db.apply(t.Context(), update); err != nil {
			t.Fatal(err)
		}
	}
	return f, browser, signer.key.Public().(ed25519.PublicKey)
}

func TestExistingV1AppKeys(t *testing.T) {
	for _, access := range []string{"read", "act"} {
		t.Run(access, func(t *testing.T) {
			f, browser, public := v1Fixture(t)
			app := f.existingDevice(approvalTestEmail, session{Device: "Reader", App: access, Test: true})
			var forwarded []forwardClaims
			original := frontdeskClient
			t.Cleanup(func() { frontdeskClient = original })
			frontdeskClient = &http.Client{Transport: v1Transport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				claims := captureForward(t, r, public).claims
				if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					t.Error("ambient or bearer credential forwarded upstream")
				}
				forwarded = append(forwarded, claims)
				w.WriteHeader(http.StatusOK)
			})}}
			call := func(path string, cookie *http.Cookie, key string, want int) *httptest.ResponseRecorder {
				t.Helper()
				headers := map[string]string{"X-Real-IP": firstIP}
				if key != "" {
					headers["Authorization"] = "Bearer " + key
				}
				return f.callHeaders("GET", path, cookie, "", want, headers)
			}
			call("/v1/messages", app, "", 401)
			call("/v1/messages", browser, token(), 401)
			call("/v1/messages", app, browser.Value, 403)
			call("/fd/approvals", nil, app.Value, 401)
			call("/fd/approvals", app, "", 403)
			f.callHeaders("GET", "/v1/messages", browser, "", 200, map[string]string{
				"X-Real-IP": otherIP, "Authorization": "Bearer " + app.Value,
			})
			if len(forwarded) != 1 {
				t.Fatalf("forwarded requests: %+v", forwarded)
			}
			claims := forwarded[0]
			if claims.App != access || claims.Name != "Reader" || !claims.Device || !claims.Test || claims.Phone || claims.Voice || claims.Talk || claims.Approval != "" || claims.Path != "/factory/v1/messages" {
				t.Fatalf("signed claims: %+v", claims)
			}
			if access == "read" {
				for _, step := range []string{"begin", "finish"} {
					refused := f.callHeaders("POST", "/v1/passkey/"+step, nil, "", 403, map[string]string{
						"Authorization": "Bearer " + app.Value, "Origin": testOrigin, "X-Real-IP": firstIP,
					})
					if !strings.Contains(refused.Body.String(), "an act app key is required") {
						t.Fatal(refused.Body)
					}
				}
			}
			listed := f.call("GET", "/sessions", firstIP, browser, "", 200)
			if !strings.Contains(listed.Body.String(), `"app":"`+access+`"`) {
				t.Fatal(listed.Body)
			}
			f.call("POST", "/sessions/end", firstIP, browser, `{"id":"`+digest(app.Value)+`"}`, 204)
			call("/v1/messages", nil, app.Value, 401)
		})
	}
}

func TestV1AppPasskeyApproval(t *testing.T) {
	for _, email := range []string{approvalTestEmail, staffEmail} {
		t.Run(email, func(t *testing.T) {
			f, browser, public := v1FixtureFor(t, email)
			auth := f.enrolAppPasskey(email, browser)
			flow, challenge := f.beginSigninAt("/v1/signin/begin", firstIP, `{"device":"app"}`)
			body := f.signinBody(auth, flow, challenge, f.userHandle(email), true,
				map[string]any{"device": "app", "access": "act", "name": "Pocket"})
			key := signedInAppKey(t, f.call("POST", "/v1/signin/finish", firstIP, nil, body, 200), email)
			const answer = `{"kind":"approve"}`
			const answerPath = "/v1/cards/" + approvalTestCard + "/answer"
			var forwarded []capturedForward
			original := frontdeskClient
			t.Cleanup(func() { frontdeskClient = original })
			frontdeskClient = &http.Client{Transport: v1Transport{http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
				captured := captureForward(t, incoming, public)
				switch incoming.URL.Path {
				case "/factory/v1/cards":
					_, _ = io.WriteString(writer, `{"approvals":[{"id":"`+approvalTestCard+`","feature":"crosstalk-audit","passkey":true}]}`)
				case "/factory" + answerPath:
					forwarded = append(forwarded, captured)
				default:
					t.Errorf("unexpected forwarded route: %s", incoming.URL)
					writer.WriteHeader(http.StatusNotFound)
				}
			})}}
			headers := map[string]string{"Authorization": "Bearer " + key, "Origin": testOrigin, "X-Real-IP": firstIP}
			call := func(path, body string, status int) *httptest.ResponseRecorder {
				t.Helper()
				return f.callHeaders("POST", path, nil, body, status, headers)
			}
			needPasskey := func() {
				t.Helper()
				result := call(answerPath, answer, 403)
				var problem map[string]string
				if result.Header().Get("Content-Type") != "application/json" || json.Unmarshal(result.Body.Bytes(), &problem) != nil || problem["detail"] != stepUpNeeded {
					t.Fatalf("expected passkey_needed: %s", result.Body)
				}
			}
			if email == approvalTestEmail {
				needPasskey()
			}
			readSession := func() session {
				t.Helper()
				item, err := load[session](t.Context(), f.gate.db, sessionKey(email, digest(key)))
				if err != nil {
					t.Fatal(err)
				}
				return item.value
			}
			before := readSession()
			f.now = f.now.Add(lastUseEvery + time.Second)
			headers["X-Real-IP"] = otherIP
			headers["X-Vercel-IP-Country"], headers["X-Vercel-IP-City"] = "US", "New%20York"
			begin := func() string {
				t.Helper()
				result := call("/v1/passkey/begin", "", 200)
				var options struct {
					PublicKey struct {
						Challenge string `json:"challenge"`
						RPID      string `json:"rpId"`
						UV        string `json:"userVerification"`
					} `json:"publicKey"`
				}
				if err := json.Unmarshal(result.Body.Bytes(), &options); err != nil || options.PublicKey.Challenge == "" ||
					options.PublicKey.RPID != f.gate.cfg.rpID || options.PublicKey.UV != "required" {
					t.Fatalf("wrong step-up options: %s (%v)", result.Body, err)
				}
				return options.PublicKey.Challenge
			}
			call("/v1/passkey/finish", auth.response(t, begin(), testOrigin, f.gate.cfg.rpID, false, false), 403)
			assertion := auth.response(t, begin(), testOrigin, f.gate.cfg.rpID, false, true)
			result := call("/v1/passkey/finish", assertion, 200)
			var reply struct {
				PasskeyAt time.Time `json:"passkey_at"`
			}
			if err := json.Unmarshal(result.Body.Bytes(), &reply); err != nil || !reply.PasskeyAt.Equal(f.now) || result.Header().Get("Set-Cookie") != "" {
				t.Fatalf("wrong step-up response: %s (%v), cookie %q", result.Body, err, result.Header().Get("Set-Cookie"))
			}
			before.PasskeyAt, before.Address, before.Country, before.City = f.now, otherIP, "US", "New York"
			if after := readSession(); after != before {
				t.Fatalf("step-up session: %+v; want %+v", after, before)
			}
			call("/v1/passkey/finish", assertion, 403)
			if email != approvalTestEmail {
				if refusal := call(answerPath, answer, 403); !strings.Contains(refusal.Body.String(), "only the configured approver") || len(forwarded) != 0 {
					t.Fatalf("non-approver approval was not refused: %s", refusal.Body)
				}
				return
			}
			headers["X-Real-IP"] = firstIP
			needPasskey()
			headers["X-Real-IP"] = otherIP
			call(answerPath, answer, 200)
			f.now = f.now.Add(touchLifetime + time.Second)
			needPasskey()
			if len(forwarded) != 1 || forwarded[0].claims.App != "act" || forwarded[0].body != answer {
				t.Fatalf("wrong forwarded answers: %+v", forwarded)
			}
			checkForwardedApproval(t, forwarded[0].claims.Approval, "1", f.gate.signer.publicKey().ID, public, reply.PasskeyAt, reply.PasskeyAt, nil)
		})
	}
}
