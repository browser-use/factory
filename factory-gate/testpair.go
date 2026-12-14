package main

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"regexp"
	"time"
)

// Nonce sign-in on factory-ui branch previews, for a device that may be handed no
// secret and can't read its own screen, such as iPhone Simulator Safari driven by an agent: the device makes a long
// random nonce, opens the preview's /auth/pair?nonce=N and reports N; the page starts a request here carrying N; the
// holder of the test mint key approves exactly that nonce with a one-time test link whose env is testPairEnv and whose
// pair claim is N (testsignin.go); the page's next poll then gets factory-test's preview session, bound to the page's
// own address, as the test link would have given it. The session reaches the device only as the gate's Set-Cookie.
// A nonce starts one request only, ever within testPairNonceMemory; one request waits at a time (a new one replaces
// it) and lapses after testPairLifetime. Previews only (preview.go).
const (
	testPairPath        = basePath + "/test-pair"
	testPairLifetime    = 5 * time.Minute
	testPairNonceMemory = 24 * time.Hour
	testPairEnv         = "staging-pair"
)

// testPairNonce is a device's nonce: 32 to 128 base64url characters, at least 192 random bits.
var testPairNonce = regexp.MustCompile(`^[A-Za-z0-9_-]{32,128}$`)

// testPair is the waiting request: ID is the digest of the page's flow handle, Nonce the digest of the device's nonce.
type testPair struct {
	ID, Nonce, Address string
	Expires            time.Time
	Approved           bool `json:",omitempty"`
}

func testPairKey() key { return key{"test-pair", "request"} }

// testPairStep starts a nonce sign-in (its nonce, no flow) or polls one (its flow): waiting until the nonce is
// approved, then the session, once.
func (req *request) testPairStep() error {
	var body struct {
		Flow  string `json:"flow"`
		Nonce string `json:"nonce"`
	}
	if err := req.decode(&body); err != nil {
		return err
	}
	if req.address == "" {
		return rejection{http.StatusForbidden, "client address missing"}
	}
	ctx := req.Context()
	pending, err := load[testPair](ctx, req.db, testPairKey())
	if err != nil {
		return err
	}
	if body.Flow == "" {
		if !testPairNonce.MatchString(body.Nonce) {
			return rejection{http.StatusBadRequest, "a nonce of 32 to 128 base64url characters is required"}
		}
		flow := token()
		value := testPair{ID: digest(flow), Nonce: digest(body.Nonce), Address: req.address, Expires: req.at.Add(testPairLifetime)}
		claim, err := replace(pending.row, value, value.Expires)
		if err != nil {
			return err
		}
		spent, err := write(key{"test-pair-nonce", value.Nonce}, true, req.at.Add(testPairNonceMemory))
		if err != nil {
			return err
		}
		unused := ""
		spent.expect = &unused
		if err := req.commit(ctx, []change{spent, claim}, audit{Event: "test_pair_requested"}); err != nil {
			if errors.Is(err, errConflict) {
				return rejection{http.StatusConflict, "nonce already used or request replaced; make a new nonce"}
			}
			return err
		}
		return req.respond(struct {
			Flow string `json:"flow"`
		}{flow})
	}
	value := pending.value
	if pending.version == "" || !req.at.Before(value.Expires) || value.Address != req.address ||
		subtle.ConstantTimeCompare([]byte(digest(body.Flow)), []byte(value.ID)) != 1 {
		return rejection{http.StatusGone, "nonce sign-in ended; start again with a new nonce"}
	}
	if !value.Approved {
		return req.respond(struct {
			State string `json:"state"`
		}{"waiting"})
	}
	req.actor = req.cfg.testSignInEmail
	person, err := load[account](ctx, req.db, accountKey(req.actor))
	if err != nil {
		return err
	}
	if !person.value.Staff.Active {
		return rejection{http.StatusForbidden, "active staff required"}
	}
	signedIn := req.newSession(person, previewKind, testLifetime)
	signedIn.Test, signedIn.LifetimeFixed, signedIn.Preview = true, true, true
	err = req.saveSession(signedIn, []change{pending.delete(), person.check()}, audit{Event: "test_sign_in", Subject: req.actor, Reason: "code"})
	if err != nil {
		return err
	}
	return req.respond(struct {
		State string `json:"state"`
	}{"signed_in"})
}

// approveTestPair marks the waiting request carrying this device nonce approved, spending the link's nonce with it.
func (req *request) approveTestPair(pair string, nonce change) error {
	failed := rejection{http.StatusUnauthorized, "test sign-in failed"}
	pending, err := load[testPair](req.Context(), req.db, testPairKey())
	if err != nil {
		return err
	}
	value := pending.value
	if pending.version == "" || value.Approved || !req.at.Before(value.Expires) ||
		subtle.ConstantTimeCompare([]byte(digest(pair)), []byte(value.Nonce)) != 1 {
		return failed
	}
	value.Approved = true
	update, err := replace(pending.row, value, value.Expires)
	if err != nil {
		return err
	}
	if err := req.commit(req.Context(), []change{nonce, update}, audit{Event: "test_pair_approved", Subject: req.cfg.testSignInEmail}); err != nil {
		if errors.Is(err, errConflict) {
			return failed
		}
		return err
	}
	return req.respond(struct {
		Approved bool `json:"approved"`
	}{true})
}
