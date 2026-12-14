package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	approvalTestEmail = "approver@example.com"
	approvalTestLogin = "approver"
	approvalTestCard  = "946735380.000002"
)

func approvalFixture(t *testing.T) (*fixture, forwardPublicKey, ed25519.PublicKey) {
	t.Helper()
	fixture := newForwardFixture(t)
	fixture.gate.cfg.approverEmail, fixture.gate.cfg.approverLogin = approvalTestEmail, approvalTestLogin
	put, err := write(accountKey(approvalTestEmail), makeAccount(approvalTestEmail, "Approver", "seed", fixture.now), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.gate.db.apply(t.Context(), put); err != nil {
		t.Fatal(err)
	}
	result := fixture.call(http.MethodGet, "/public-key", firstIP, nil, "", http.StatusOK)
	var published forwardPublicKey
	if err := json.Unmarshal(result.Body.Bytes(), &published); err != nil {
		t.Fatal(err)
	}
	der, err := base64.StdEncoding.DecodeString(published.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		t.Fatal(err)
	}
	return fixture, published, public.(ed25519.PublicKey)
}

type capturedForward struct {
	claims forwardClaims
	body   string
}

func captureForward(t *testing.T, incoming *http.Request, public ed25519.PublicKey) capturedForward {
	t.Helper()
	var captured capturedForward
	parts := strings.Split(incoming.Header.Get("X-Factory-Gate"), ".")
	if len(parts) != 3 || parts[0] != "v1" {
		t.Error("missing signed envelope")
		return captured
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(parts[2])
	if err != nil || !ed25519.Verify(public, []byte(parts[0]+"."+parts[1]), sig) {
		t.Error("invalid envelope signature")
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(parts[1])
	if err != nil || json.Unmarshal(payload, &captured.claims) != nil {
		t.Error("invalid envelope claims")
	}
	body, err := io.ReadAll(incoming.Body)
	if err != nil {
		t.Error(err)
	}
	captured.body = string(body)
	hash := sha256.Sum256(body)
	if captured.claims.Method != incoming.Method || captured.claims.Path != incoming.URL.Path+strings.TrimSuffix("?"+incoming.URL.Query().Encode(), "?") || captured.claims.Body != hex.EncodeToString(hash[:]) {
		t.Errorf("envelope does not bind the request: %+v", captured.claims)
	}
	return captured
}

func TestPromiseApprovalVector(t *testing.T) {
	t.Log(promiseApprovalVector)
	signer := localSigner{key: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x01}, ed25519.SeedSize))}
	statement := approvalStatement{
		Version: 2, Approval: "0123456789abcdef0123456789abcdef", Card: approvalTestCard, Choice: "1",
		Feature: "crosstalk-audit", Sender: "approver", At: "2000-01-01T14:05:09Z", StepUpAt: "2000-01-01T14:03:00Z",
	}
	signature, err := signer.sign(t.Context(), statement.signedBytes())
	if err != nil {
		t.Fatal(err)
	}
	const expected = "w0HaS02XrAEVbsvBSqnQSBek-4jiRaH_nj7yESvnMU_6mdlnCRzl24jYW8CPUjAUZu81lpg-lWfmPS9hGsdBAA"
	if actual := base64.RawURLEncoding.EncodeToString(signature); actual != expected {
		t.Fatalf("signature = %q, want %q", actual, expected)
	}
	statement.Version, statement.Shas = 3, []string{strings.Repeat("1", 64), strings.Repeat("a", 64)}
	signature, err = signer.sign(t.Context(), statement.signedBytes())
	if err != nil {
		t.Fatal(err)
	}
	const expectedV3 = "_oBZhB3TjGpOJCup6sIjGWTeaFtJgWF_BWDkm825PMB8_5ToFD7AgtTvLhEYepz6xQCJBcM3q8vIDUfUOc00DQ"
	if actual := base64.RawURLEncoding.EncodeToString(signature); actual != expectedV3 {
		t.Fatalf("v3 signature = %q, want %q", actual, expectedV3)
	}
}

func TestPromiseApproval(t *testing.T) {
	t.Log(promiseApproval)
	const (
		ordinaryID  = "946735380.000001"
		ordinary    = `{"id":"` + ordinaryID + `","kind":"approval","feature":"ordinary","text":"Build it?","at":"2000-01-01T14:03:00Z","images":null}`
		protected   = `{"id":"` + approvalTestCard + `","passkey":true,"kind":"approval","feature":"crosstalk-audit","text":"Build it?","at":"2000-01-01T14:03:00Z","images":null}`
		passkeyCard = `{"approvals":[` + protected + `]}`
		mixedCards  = `{"approvals":[` + ordinary + `,` + protected + `],"as_of":"2000-01-01T14:05:00Z"}`
		answer      = `{ "kind":"choose", "choice":"2" }`
	)
	sha1, shaA := strings.Repeat("1", 64), strings.Repeat("a", 64)
	withSHAs := func(card, list string) string {
		return `{"approvals":[` + strings.TrimSuffix(card, "}") + `,"shas":` + list + `}]}`
	}
	valid := `["` + sha1 + `","` + shaA + `"]`
	var many []string
	for index := range 51 {
		many = append(many, fmt.Sprintf(`"%064x"`, index))
	}
	for _, test := range []struct {
		name, email, cards, body, choice, card string
		age                                    time.Duration
		status                                 int
		pending                                bool
		shas                                   []string
	}{
		{name: "fresh", email: approvalTestEmail, cards: mixedCards, body: answer, choice: "2", status: http.StatusAccepted},
		{name: "v3", email: approvalTestEmail, cards: withSHAs(protected, valid), body: answer, choice: "2", status: http.StatusAccepted, shas: []string{sha1, shaA}},
		{name: "ordinary with shas", email: approvalTestEmail, cards: withSHAs(ordinary, valid), body: answer, status: http.StatusBadGateway},
		{name: "empty shas", email: approvalTestEmail, cards: withSHAs(protected, `[]`), body: answer, status: http.StatusBadGateway},
		{name: "null shas", email: approvalTestEmail, cards: withSHAs(protected, `null`), body: answer, status: http.StatusBadGateway},
		{name: "uppercase sha", email: approvalTestEmail, cards: withSHAs(protected, strings.ToUpper(valid)), body: answer, status: http.StatusBadGateway},
		{name: "unordered shas", email: approvalTestEmail, cards: withSHAs(protected, `["`+shaA+`","`+sha1+`"]`), body: answer, status: http.StatusBadGateway},
		{name: "duplicate shas", email: approvalTestEmail, cards: withSHAs(protected, `["`+sha1+`","`+sha1+`"]`), body: answer, status: http.StatusBadGateway},
		{name: "too many shas", email: approvalTestEmail, cards: withSHAs(protected, `[`+strings.Join(many, ",")+`]`), body: answer, status: http.StatusBadGateway},
		{name: "five minutes and default choice", email: approvalTestEmail, cards: passkeyCard, body: `{"kind":"approve"}`, choice: "1", age: 5 * time.Minute, status: http.StatusAccepted},
		{name: "approve ignores choice", email: approvalTestEmail, cards: passkeyCard, body: `{"kind":"approve","choice":"3"}`, choice: "1", status: http.StatusAccepted},
		{name: "choose letter", email: approvalTestEmail, cards: passkeyCard, body: `{"kind":"choose","choice":"A"}`, choice: "A", status: http.StatusAccepted},
		{name: "changes without fresh touch", email: approvalTestEmail, cards: passkeyCard, body: `{"kind":"changes","text":"Try again"}`, age: 6 * time.Minute, status: http.StatusAccepted},
		{name: "missing kind", email: approvalTestEmail, cards: passkeyCard, body: `{"choice":"3"}`, status: http.StatusAccepted},
		{name: "stale", email: approvalTestEmail, cards: passkeyCard, body: answer, age: 5*time.Minute + time.Nanosecond, status: http.StatusForbidden},
		{name: "pending passkey card", email: approvalTestEmail, cards: mixedCards, body: answer, status: http.StatusUnauthorized, pending: true},
		{name: "pending ordinary card", email: approvalTestEmail, cards: mixedCards, card: ordinaryID, body: answer, status: http.StatusUnauthorized, pending: true},
		{name: "pending missing card", email: approvalTestEmail, cards: mixedCards, card: "missing", body: answer, status: http.StatusUnauthorized, pending: true},
		{name: "other admin", email: adminEmail, cards: passkeyCard, body: answer, status: http.StatusForbidden},
		{name: "ordinary card", email: adminEmail, cards: mixedCards, card: ordinaryID, body: answer, age: 6 * time.Minute, status: http.StatusAccepted},
		{name: "missing card", email: adminEmail, cards: `{"approvals":[{"id":"other","passkey":true,"feature":"other-feature"}]}`, body: `{}`, status: http.StatusAccepted},
		{name: "malformed lookup", email: approvalTestEmail, cards: `{`, body: answer, status: http.StatusBadGateway},
		{name: "null passkey", email: approvalTestEmail, cards: `{"approvals":[` + protected + `,{"id":"other","passkey":null}]}`, body: answer, status: http.StatusBadGateway},
		{name: "string passkey", email: approvalTestEmail, cards: `{"approvals":[` + protected + `,{"id":"other","passkey":"yes"}]}`, body: answer, status: http.StatusBadGateway},
		{name: "missing feature", email: approvalTestEmail, cards: `{"approvals":[{"id":"` + approvalTestCard + `","passkey":true}]}`, body: answer, status: http.StatusBadGateway},
		{name: "missing id", email: approvalTestEmail, cards: `{"approvals":[` + protected + `,{}]}`, body: answer, status: http.StatusBadGateway},
		{name: "malformed answer", email: approvalTestEmail, cards: passkeyCard, body: `{`, status: http.StatusBadRequest},
		{name: "numeric choice", email: approvalTestEmail, cards: passkeyCard, body: `{"kind":"choose","choice":2}`, status: http.StatusBadRequest},
		{name: "null choice", email: approvalTestEmail, cards: passkeyCard, body: `{"kind":"choose","choice":null}`, status: http.StatusBadRequest},
		{name: "zero choice", email: approvalTestEmail, cards: passkeyCard, body: `{"kind":"choose","choice":"0"}`, choice: "0", status: http.StatusAccepted},
		{name: "negative choice", email: approvalTestEmail, cards: passkeyCard, body: `{"kind":"choose","choice":"-2"}`, status: http.StatusBadRequest},
		{name: "empty choice", email: approvalTestEmail, cards: passkeyCard, body: `{"kind":"choose","choice":""}`, status: http.StatusBadRequest},
		{name: "nondecimal choice", email: approvalTestEmail, cards: passkeyCard, body: `{"kind":"choose","choice":"1.5"}`, status: http.StatusBadRequest},
		{name: "choice with semicolon", email: approvalTestEmail, cards: passkeyCard, body: `{"kind":"choose","choice":"A;"}`, status: http.StatusBadRequest},
		{name: "choice too long", email: approvalTestEmail, cards: passkeyCard, body: `{"kind":"choose","choice":"1234"}`, status: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture, published, public := approvalFixture(t)
			card := test.card
			if card == "" {
				card = approvalTestCard
			}
			var cookie *http.Cookie
			if test.pending {
				cookie = fixture.signIn(test.email)
			} else {
				cookie, _ = fixture.ready(test.email)
			}
			touched := fixture.now
			fixture.now = fixture.now.Add(test.age)
			lookups, answers := make(chan capturedForward, 2), make(chan capturedForward, 2)
			upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
				captured := captureForward(t, incoming, public)
				if incoming.Header.Get("X-Exedev-Authorization") != "Bearer machine-token" || captured.claims.Email != test.email {
					t.Error("request did not use the caller's identity and upstream credential")
				}
				switch {
				case incoming.Method == http.MethodGet && incoming.URL.RequestURI() == "/factory/approvals?all":
					lookups <- captured
					_, _ = io.WriteString(writer, test.cards)
				case incoming.Method == http.MethodPost && incoming.URL.Path == "/factory/approvals/"+card+"/answer":
					answers <- captured
					writer.WriteHeader(http.StatusAccepted)
				default:
					t.Errorf("unexpected upstream request: %s %s", incoming.Method, incoming.URL)
					writer.WriteHeader(http.StatusNotFound)
				}
			}))
			defer upstream.Close()
			forwardTo(fixture, upstream)
			fixture.gate.cfg.frontdeskToken = "machine-token"
			result := fixture.call(http.MethodPost, "/fd/approvals/"+card+"/answer", firstIP, cookie, test.body, test.status)
			if test.pending {
				if len(lookups) != 0 || len(answers) != 0 {
					t.Fatalf("pending answer reached upstream: %d lookups, %d answers", len(lookups), len(answers))
				}
				if result.Body.String() != "passkey needed\n" {
					t.Fatalf("unexpected unauthorized response: %q", result.Body)
				}
				return
			}
			if len(lookups) != 1 {
				t.Fatalf("got %d lookups, want one", len(lookups))
			}
			lookup := <-lookups
			if lookup.claims.Approval != "" || lookup.body != "" {
				t.Fatal("lookup has an approval or body")
			}
			if test.status != http.StatusAccepted {
				if len(answers) != 0 {
					t.Fatal("rejected answer reached upstream")
				}
				if test.email == approvalTestEmail && test.status == http.StatusForbidden && result.Body.String() != "passkey_needed" {
					t.Fatalf("unexpected step-up response: %q", result.Body)
				}
				if test.status == http.StatusBadRequest && result.Body.String() != "invalid approval choice\n" {
					t.Fatalf("unexpected bad-request response: %q", result.Body)
				}
				if test.status == http.StatusBadGateway && result.Body.String() != "front desk unavailable\n" {
					t.Fatalf("unexpected bad-gateway response: %q", result.Body)
				}
				return
			}
			if len(answers) != 1 {
				t.Fatalf("got %d answers, want one", len(answers))
			}
			forwarded := <-answers
			if forwarded.body != test.body || forwarded.claims.SID != lookup.claims.SID || forwarded.claims.Nonce == lookup.claims.Nonce {
				t.Fatal("answer body or caller changed, or envelope nonce was reused")
			}
			if test.choice == "" {
				if forwarded.claims.Approval != "" {
					t.Fatal("ordinary answer has an approval statement")
				}
				return
			}
			checkForwardedApproval(t, forwarded.claims.Approval, test.choice, published.ID, public, fixture.now, touched, test.shas)
		})
	}
}

func checkForwardedApproval(t *testing.T, encoded, choice, key string, public ed25519.PublicKey, now, touched time.Time, shas []string) {
	t.Helper()
	data, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	version := 2
	if len(shas) > 0 {
		version = 3
		got, _ := fields["shas"].([]any)
		if len(got) != len(shas) {
			t.Fatalf("statement shas = %v, want %v", got, shas)
		}
		for index, sha := range shas {
			if got[index] != sha {
				t.Fatalf("statement shas = %v, want %v", got, shas)
			}
		}
	} else if _, present := fields["shas"]; present {
		t.Fatal("v2 statement carries shas")
	}
	for name, want := range map[string]any{
		"v": float64(version), "card": approvalTestCard, "choice": choice, "feature": "crosstalk-audit", "sender": "approver",
		"at": now.UTC().Format(time.RFC3339), "step_up_at": touched.UTC().Format(time.RFC3339), "key": key,
	} {
		if fields[name] != want {
			t.Errorf("statement %s = %v, want %v", name, fields[name], want)
		}
	}
	nonce, _ := fields["approval"].(string)
	if decoded, err := hex.DecodeString(nonce); err != nil || len(decoded) != 16 || nonce != strings.ToLower(nonce) {
		t.Fatalf("invalid approval nonce: %q", nonce)
	}
	sig, _ := fields["sig"].(string)
	signature, err := base64.RawURLEncoding.Strict().DecodeString(sig)
	messageFields := []string{fmt.Sprintf("crosstalk-approval/v%d", version), nonce, approvalTestCard, choice, "crosstalk-audit", "approver",
		now.UTC().Format(time.RFC3339), touched.UTC().Format(time.RFC3339)}
	if version == 3 {
		messageFields = append(messageFields, strings.Join(shas, ","))
	}
	message := strings.Join(messageFields, "\n")
	if err != nil || !ed25519.Verify(public, []byte(message), signature) {
		t.Fatal("statement signature did not verify with the published key")
	}
}

func TestPromiseCrosstalkOff(t *testing.T) {
	t.Log(promiseCrosstalkOff)
	fixture, _, public := approvalFixture(t)
	pending := fixture.signIn(approvalTestEmail)
	approver, _ := fixture.ready(approvalTestEmail)
	other, _ := fixture.ready(adminEmail)
	calls := make(chan capturedForward, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		if incoming.Method != http.MethodPost || incoming.URL.Path != "/factory/crosstalk/off" {
			t.Errorf("unexpected upstream request: %s %s", incoming.Method, incoming.URL)
		}
		calls <- captureForward(t, incoming, public)
		writer.WriteHeader(http.StatusAccepted)
	}))
	defer upstream.Close()
	forwardTo(fixture, upstream)
	const off = "/fd/crosstalk/off"
	fixture.call(http.MethodPost, off, firstIP, other, "{}", http.StatusForbidden)
	fixture.now = fixture.now.Add(5 * time.Minute)
	fixture.call(http.MethodPost, off, firstIP, approver, "{}", http.StatusAccepted)
	fixture.now = fixture.now.Add(time.Nanosecond)
	for _, cookie := range []*http.Cookie{pending, approver} {
		result := fixture.call(http.MethodPost, off, firstIP, cookie, "{}", http.StatusForbidden)
		if result.Body.String() != "passkey_needed" {
			t.Fatalf("unexpected step-up response: %q", result.Body)
		}
	}
	if len(calls) != 1 {
		t.Fatalf("got %d forwarded requests, want one", len(calls))
	}
	if forwarded := <-calls; forwarded.claims.Email != approvalTestEmail || forwarded.claims.Approval != "" || forwarded.body != "{}" {
		t.Fatalf("unexpected forwarded off request: %+v", forwarded)
	}
}

func TestApprovalTouchAfterArrival(t *testing.T) {
	fixture, published, public := approvalFixture(t)
	cookie, auth := fixture.ready(approvalTestEmail)
	arrival := fixture.now
	touched := arrival.Add(time.Second)
	signed := touched.Add(time.Second)
	clock := fixture.gate.now
	fixture.gate.now = func() time.Time {
		fixture.gate.now = clock
		fixture.now = touched
		fixture.passkey("login", firstIP, cookie, auth)
		fixture.now = signed
		return arrival
	}
	answers := make(chan capturedForward, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		switch {
		case incoming.Method == http.MethodGet && incoming.URL.RequestURI() == "/factory/approvals?all":
			_, _ = io.WriteString(writer, `{"approvals":[{"id":"`+approvalTestCard+`","passkey":true,"feature":"crosstalk-audit"}]}`)
		case incoming.Method == http.MethodPost && incoming.URL.Path == "/factory/approvals/"+approvalTestCard+"/answer":
			answers <- captureForward(t, incoming, public)
			writer.WriteHeader(http.StatusAccepted)
		default:
			t.Errorf("unexpected upstream request: %s %s", incoming.Method, incoming.URL)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	forwardTo(fixture, upstream)
	fixture.call(http.MethodPost, "/fd/approvals/"+approvalTestCard+"/answer", firstIP, cookie, `{"kind":"approve"}`, http.StatusAccepted)
	if len(answers) != 1 {
		t.Fatalf("got %d forwarded answers, want one", len(answers))
	}
	checkForwardedApproval(t, (<-answers).claims.Approval, "1", published.ID, public, signed, touched, nil)
}

func TestApprovalTouchExpiresDuringLookup(t *testing.T) {
	fixture, _, _ := approvalFixture(t)
	cookie, _ := fixture.ready(approvalTestEmail)
	fixture.now = fixture.now.Add(touchLifetime)
	var listingReturned atomic.Bool
	fixture.gate.now = func() time.Time {
		if listingReturned.Load() {
			return fixture.now.Add(time.Nanosecond)
		}
		return fixture.now
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		if incoming.Method != http.MethodGet || incoming.URL.Path != "/factory/approvals" {
			t.Errorf("unexpected forwarded request: %s %s", incoming.Method, incoming.URL)
			writer.WriteHeader(http.StatusAccepted)
			return
		}
		listingReturned.Store(true)
		_, _ = io.WriteString(writer, `{"approvals":[{"id":"`+approvalTestCard+`","passkey":true,"feature":"crosstalk-audit"}]}`)
	}))
	defer upstream.Close()
	forwardTo(fixture, upstream)
	result := fixture.call(http.MethodPost, "/fd/approvals/"+approvalTestCard+"/answer", firstIP, cookie, `{"kind":"approve"}`, http.StatusForbidden)
	if !listingReturned.Load() || result.Body.String() != stepUpNeeded {
		t.Fatalf("expected step-up rejection after listing, got %q", result.Body)
	}
}

type readerFunc func([]byte) (int, error)

func (read readerFunc) Read(buffer []byte) (int, error) { return read(buffer) }

func TestCrosstalkOffTouchExpiresDuringBodyRead(t *testing.T) {
	fixture, _, _ := approvalFixture(t)
	cookie, _ := fixture.ready(approvalTestEmail)
	fixture.now = fixture.now.Add(touchLifetime)
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		t.Errorf("unexpected forwarded request: %s %s", incoming.Method, incoming.URL)
		writer.WriteHeader(http.StatusAccepted)
	}))
	defer upstream.Close()
	forwardTo(fixture, upstream)
	body := strings.NewReader("{}")
	readBody := false
	req := httptest.NewRequest(http.MethodPost, testOrigin+forwardPrefix+"crosstalk/off", readerFunc(func(buffer []byte) (int, error) {
		if !readBody {
			readBody = true
			fixture.now = fixture.now.Add(time.Nanosecond)
		}
		return body.Read(buffer)
	}))
	req.Header.Set(vercelTokenHeader, fixture.vercelToken)
	req.Header.Set("X-Real-IP", firstIP)
	req.Header.Set("Origin", testOrigin)
	req.Header.Set("User-Agent", "factory-gate test")
	req.AddCookie(cookie)
	result := httptest.NewRecorder()
	fixture.gate.ServeHTTP(result, req)
	if !readBody || result.Code != http.StatusForbidden || result.Body.String() != stepUpNeeded {
		t.Fatalf("expected 403 %s after body read, got %d %q", stepUpNeeded, result.Code, result.Body)
	}
}
