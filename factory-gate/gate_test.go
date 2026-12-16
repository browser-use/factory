package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPromiseRequestBoundary(t *testing.T) {
	t.Log(promiseRequestBoundary)
	signer, err := newLocalSigner(nil)
	if err != nil {
		t.Fatal(err)
	}
	vercel := newVercelFixture(t)
	valid := vercel.validToken()
	for _, test := range []struct {
		name, method, path, token, origin string
		want                              int
	}{
		{"public key without OIDC", http.MethodGet, "/public-key", "", "", http.StatusOK},
		{"public key POST without OIDC", http.MethodPost, "/public-key", "", "", http.StatusForbidden},
		{"public key HEAD without OIDC", http.MethodHead, "/public-key", "", "", http.StatusForbidden},
		{"public key trailing slash", http.MethodGet, "/public-key/", "", "", http.StatusForbidden},
		{"public key encoded path", http.MethodGet, "/public%2Dkey", "", "", http.StatusForbidden},
		{"public key double slash", http.MethodGet, "//public-key", "", "", http.StatusForbidden},
		{"Google sign-in without OIDC", http.MethodGet, "/signin/google", "", "", http.StatusForbidden},
		{"missing token", "GET", "/session", "", "", 403},
		{"malformed token", "GET", "/session", "invalid", "", 403},
		{"no cookie", "GET", "/session", valid, "", 401},
		{"canonical primary origin", "POST", "/signout", valid, "https://Factory.Example:443", 401},
		{"canonical extra origin", "POST", "/signout", valid, "https://Login.Factory.Example:8443", 401},
		{"wrong port", "POST", "/signout", valid, "https://login.factory.example", 403},
		{"cross origin", "POST", "/signout", valid, "https://admin.example", 403},
		{"missing origin", "POST", "/signout", valid, "", 403},
		{"wrong method", "GET", "/signout", valid, "", 405},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := newMemory()
			gate, err := newGate(config{origin: "https://factory.example", rpID: "factory.example",
				extraOrigins: []string{"https://login.factory.example:8443"}}, db, nil)
			if err != nil {
				t.Fatal(err)
			}
			gate.signer = signer
			gate.vercel = newVercelOIDC(testVercel, vercel.keys)
			request := httptest.NewRequest(test.method, "/api/gate"+test.path, nil)
			if test.token != "" {
				request.Header.Set(vercelTokenHeader, test.token)
			}
			request.Header.Set("Origin", test.origin)
			recorder := httptest.NewRecorder()
			gate.ServeHTTP(recorder, request)
			if recorder.Code != test.want {
				t.Fatalf("status %d, want %d: %s", recorder.Code, test.want, recorder.Body)
			}
			if test.want == http.StatusForbidden && test.token != valid && recorder.Body.String() != "vercel oidc required\n" {
				t.Errorf("unexpected rejection: %q", recorder.Body.String())
			}
			if test.want == http.StatusOK {
				var key forwardPublicKey
				if err := json.NewDecoder(recorder.Body).Decode(&key); err != nil {
					t.Fatal(err)
				}
				if key != signer.publicKey() {
					t.Errorf("public key response = %+v, want %+v", key, signer.publicKey())
				}
			}
			wantWrites := 0
			if test.token == valid {
				wantWrites = 1
			}
			if len(db.rows) != wantWrites {
				t.Errorf("stored %d rows, want %d", len(db.rows), wantWrites)
			}
			for id := range db.rows {
				if id.pk != "audit" {
					t.Errorf("unexpected write to %q", id.pk)
				}
			}
		})
	}
}
