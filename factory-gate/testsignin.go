package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

const (
	testSignInPath   = basePath + "/test-signin"
	v1TestSignInPath = v1Prefix + "test-signin"

	testOnly         = "test"
	testMintLifetime = 120 * time.Second
)

var testSignInFailed = rejection{http.StatusUnauthorized, "test sign-in failed"}

func (req *request) testMintEnabled() bool {
	return req.cfg.environment == "staging" && req.cfg.testMintKey != ""
}

func (req *request) testSignIn() error {
	tokens := req.URL.Query()["t"]
	if len(tokens) != 1 {
		return testSignInFailed
	}
	mint, err := req.verifyTestMint(tokens[0])
	if err != nil {
		return err
	}
	if mint.pair != "" {
		return req.approveTestPair(mint.pair, mint.nonce)
	}
	kind, back := testOnly, "/auth/passkey"
	if req.preview {
		kind, back = previewKind, "/factory" // preview.go: no passkey step, which a preview's origin can't run
	}
	err = req.createSession(mint.person, kind, "test_sign_in", back, 0, mint.nonce)
	if errors.Is(err, errConflict) {
		return testSignInFailed
	}
	return err
}

func (req *request) testAppSignIn() error {
	var body struct {
		Token     string `json:"token"`
		Device    string `json:"device"`
		Name      string `json:"name"`
		Access    string `json:"access"`
		AnswerKey string `json:"answer_key"`
	}
	if err := req.decode(&body); err != nil {
		return err
	}
	if body.Device == "" {
		body.Device = appKind
	}
	if !validSigninDevice(body.Device) {
		return rejection{http.StatusBadRequest, "device must be phone, mac, app or empty"}
	}
	name, err := signinDeviceName(body.Device, body.Name, body.Access, body.AnswerKey)
	if err != nil {
		return err
	}
	mint, err := req.verifyTestMint(body.Token)
	if err != nil {
		return err
	}
	minted, err := req.mintKey([]change{mint.nonce, mint.person.check()}, req.cfg.testSignInEmail, mint.person.value.Generation,
		name, true, mint.expires, body.Device == phoneKind, body.AnswerKey, body.Access)
	var refused rejection
	if errors.Is(err, errConflict) || (errors.As(err, &refused) && refused.status == http.StatusNotFound) {
		return testSignInFailed
	}
	if err != nil {
		return err
	}
	return req.respondSigninKey(body.Device, minted)
}

type testMint struct {
	person  record[account]
	nonce   change
	expires time.Time
	pair    string // the device nonce of the preview nonce sign-in this link approves (testpair.go); empty for a plain test link
}

func (req *request) verifyTestMint(token string) (testMint, error) {
	if len(token) > 2048 || strings.ContainsAny(token, "\r\n") {
		return testMint{}, testSignInFailed
	}
	encoded, signature, ok := strings.Cut(token, ".")
	if !ok {
		return testMint{}, testSignInFailed
	}
	decode := base64.RawURLEncoding.Strict().DecodeString
	payload, err := decode(encoded)
	if err != nil {
		return testMint{}, testSignInFailed
	}
	mac := hmac.New(sha256.New, []byte(req.cfg.testMintKey))
	mac.Write(payload)
	provided, err := decode(signature)
	if err != nil || !hmac.Equal(provided, mac.Sum(nil)) {
		return testMint{}, testSignInFailed
	}
	var claims struct {
		Email string          `json:"email"`
		Env   string          `json:"env"`
		Exp   int64           `json:"exp"`
		Nonce string          `json:"nonce"`
		Pair  json.RawMessage `json:"pair"` // read with env testPairEnv only: the device nonce whose sign-in to approve (testpair.go)
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Email != req.cfg.testSignInEmail || claims.Nonce == "" ||
		(claims.Env != "staging" && claims.Env != testPairEnv) {
		return testMint{}, testSignInFailed
	}
	var code string
	if claims.Env == testPairEnv && (!req.preview || json.Unmarshal(claims.Pair, &code) != nil || code == "") {
		return testMint{}, testSignInFailed
	}
	expires := time.Unix(claims.Exp, 0)
	if !expires.After(req.at) || expires.After(req.at.Add(testMintLifetime)) {
		return testMint{}, testSignInFailed
	}
	req.actor = req.cfg.testSignInEmail
	person, err := load[account](req.Context(), req.db, accountKey(req.actor))
	if err != nil {
		return testMint{}, err
	}
	if !person.value.Staff.Active {
		return testMint{}, rejection{http.StatusForbidden, "active staff required"}
	}
	if !req.now().Before(expires) {
		return testMint{}, testSignInFailed
	}
	nonce, err := write(key{"test-mint-nonce", digest(claims.Nonce)}, true, expires)
	if err != nil {
		return testMint{}, err
	}
	unused := ""
	nonce.expect = &unused
	return testMint{person, nonce, expires, code}, nil
}
