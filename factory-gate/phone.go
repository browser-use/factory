package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A phone key is a device key made for the Post iPhone app (device "phone" at sign-in). It and a Mac key with an answer
// key (a voice key, voice()) may run their owner's voice calls (phoneCalls), and answer a card, but only with a signature
// from the device's answer key: a Secure Enclave P-256 key that the device releases only after Face ID or Touch ID, whose
// public half it gave at sign-in. A Mac without one stays read-only, except on the staging gate, where a test
// account's Mac may also run calls (talk) without answering anything. Each
// answer signs the card, the exact request body and a fresh nonce (phoneAnswerMessage), so a stolen phone key alone
// answers nothing and a signed answer can't be replayed or changed. Front desk then lets it answer only the cards voice
// may answer (voice_cards.go voiceTapOnly: never a passkey card), and writes the phone on the ledger line.
const (
	phoneKind          = "phone"
	answerHeader       = "X-Factory-Answer"
	phoneAnswerWindow  = time.Minute
	phoneAnswerVersion = "factory-phone-answer/v1"
)

// phoneCalls are the Front desk paths a phone key may POST to run a voice call (no query).
var phoneCalls = map[string]bool{
	forwardPrefix + "voice/settings":        true,
	forwardPrefix + "voice/session":         true,
	forwardPrefix + "voice/call":            true,
	forwardPrefix + "voice/end":             true,
	forwardPrefix + "voice/turn":            true,
	forwardPrefix + "voice/pending/cancel":  true,
	forwardPrefix + "voice/pending/arm":     true,
	forwardPrefix + "voice/pending/confirm": true,
}

// phoneReads are the Front desk paths a phone key may also GET, without a query: the read-back its call shows.
var phoneReads = map[string]bool{forwardPrefix + "voice/pending": true, forwardPrefix + "voice/catchup": true, forwardPrefix + "voice/settings": true}

var phoneMedia = regexp.MustCompile(`^` + forwardPrefix + `(?:media/[A-Za-z0-9_-]{1,100}/[0-9]+(?:/preview)?|chat-pictures/[0-9a-f]{64}|chat-files/[\w-][\w.-]{0,63})$`)

// phoneQueries are the paths a phone key may use with a query, and the keys it may send there; a key with a value must
// have exactly that value, and every key with a value must be present. A call's spoken words go to its owner's own desk
// (no desk key), marked spoken (spoken=1), as JSON text only (checkPhoneMessage); the call reads the replies from the
// conversation. With shown and shown_ms it names the read-back it had on screen, armed, as the web call does, so a spoken
// "confirm" may carry out a read-back of a card voice may answer; Front desk checks the
// card, the timing and the rest (voice_cards.go).
var phoneQueries = map[string]map[string]string{
	http.MethodPost + " " + forwardPrefix + "messages":    {"spoken": "1", "shown": "", "shown_ms": ""},
	http.MethodGet + " " + forwardPrefix + "conversation": {"offset": "", "page_size": "", "live": "", "view": ""},
	// the same chat as it changes, so Post shows a reply's words as they are written (Front desk chat_stream.go)
	http.MethodGet + " " + forwardPrefix + "conversation/stream": {"page_size": "", "view": "", "tab": ""},
}

// phoneQuery is whether query fits the keys allowed for method and path.
func phoneQuery(method, path, raw string) bool {
	allowed, ok := phoneQueries[method+" "+path]
	if !ok {
		return false
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return false
	}
	for name, got := range values {
		want, known := allowed[name]
		if !known || len(got) != 1 || (want != "" && got[0] != want) {
			return false
		}
	}
	for name, want := range allowed {
		if want != "" && values.Get(name) != want {
			return false
		}
	}
	return true
}

// checkPhoneMessage refuses a phone's message that is anything but JSON text: no card reference, no files.
func (req *request) checkPhoneMessage(body []byte) error {
	var message map[string]json.RawMessage
	var text string
	media, _, _ := mime.ParseMediaType(req.Request.Header.Get("Content-Type"))
	if media != "application/json" || json.Unmarshal(body, &message) != nil || len(message) != 1 ||
		json.Unmarshal(message["text"], &text) != nil || strings.TrimSpace(text) == "" {
		return rejection{http.StatusForbidden, "a phone sends only spoken words"}
	}
	return nil
}

// phoneConfirmCard is what a phone signs, in place of a card, to tap Confirm on a call's read-back; the body names the
// read-back.
const phoneConfirmCard = "voice-confirm"

// phoneAnswerKinds are the answers a phone may send: never close, backlog or done.
var phoneAnswerKinds = map[string]bool{"approve": true, "choose": true, "changes": true}

func (req *request) phone() bool { return req.device() && req.session.value.Phone }

// voice is whether this device key may talk and answer: it has an answer key (every phone's, and a Mac's
// that sent one).
func (req *request) voice() bool { return req.device() && req.session.value.AnswerKey != "" }

// talk is whether this device key may run calls (the call paths, spoken words, its reads): every voice key, and on the
// staging gate only, a test account's Mac key without an answer key (the release gate's Mac has no Touch ID). It never
// answers: a card answer and a read-back's Confirm still need voice, the answer key and its signature.
func (req *request) talk() bool {
	return req.voice() || (req.device() && !req.session.value.Phone && req.session.value.App == "" && req.session.value.Test && req.cfg.environment == "staging")
}

// deviceMay is whether a device key may make this request at all; a phone's answer also needs its signature
// (verifyPhoneAnswer).
func (req *request) deviceMay() bool {
	if req.talk() && phoneQuery(req.Method, req.URL.Path, req.URL.RawQuery) {
		return true
	}
	if req.URL.RawQuery != "" {
		return false
	}
	switch req.Method {
	case http.MethodGet:
		return deviceReads[req.URL.Path] || (!req.phone() && macReads[req.URL.Path]) ||
			(req.talk() && (phoneReads[req.URL.Path] || (!req.URL.ForceQuery && phoneMedia.MatchString(req.URL.Path))))
	case http.MethodPost:
		if req.URL.Path == forwardPrefix+"voice/pending/confirm" || req.approvalAnswerCard() != "" {
			return req.voice() // an answer, which only an answer key's signature makes
		}
		return req.talk() && phoneCalls[req.URL.Path]
	}
	return false
}

// answerKey parses a phone's answer key: an uncompressed P-256 point (65 bytes, as CryptoKit's x963Representation),
// base64url without padding.
func answerKey(encoded string) (*ecdsa.PublicKey, bool) {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(raw) != 65 {
		return nil, false
	}
	public, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), raw) // checks the point is on the curve
	return public, err == nil
}

type phoneAnswerProof struct {
	Issued int64  `json:"iat"`
	Nonce  string `json:"nonce"`
	Sig    string `json:"sig"` // r||s, 64 bytes, base64url (CryptoKit's rawRepresentation)
}

func phoneAnswerMessage(card string, body []byte, issued int64, nonce string) []byte {
	sum := sha256.Sum256(body)
	return []byte(strings.Join([]string{phoneAnswerVersion, card, hex.EncodeToString(sum[:]), strconv.FormatInt(issued, 10), nonce}, "\n"))
}

func answerNonceKey(nonce string) key { return key{"answer-nonce#" + nonce, "nonce"} }

// verifyPhoneAnswer checks a phone's answer to card: an allowed kind, with verifyPhoneSignature.
func (req *request) verifyPhoneAnswer(ctx context.Context, card string, body []byte) error {
	var answer struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(body, &answer) != nil || !phoneAnswerKinds[answer.Kind] {
		return rejection{http.StatusForbidden, "a phone can only approve, choose or ask for changes"}
	}
	return req.verifyPhoneSignature(ctx, card, body)
}

// verifyPhoneSignature checks the phone's answer key signed card and body within the last minute, with a nonce never
// used before (stored until the window has passed). The nonce and signature must be in their one canonical encoding, so
// the same 16 bytes can't pass twice as different strings.
func (req *request) verifyPhoneSignature(ctx context.Context, card string, body []byte) error {
	refused := rejection{http.StatusForbidden, "this answer needs Face ID on the phone"}
	public, ok := answerKey(req.session.value.AnswerKey)
	raw, err := base64.RawURLEncoding.Strict().DecodeString(req.Request.Header.Get(answerHeader))
	var proof phoneAnswerProof
	if !ok || err != nil || json.Unmarshal(raw, &proof) != nil {
		return refused
	}
	nonce, errNonce := base64.RawURLEncoding.Strict().DecodeString(proof.Nonce)
	sig, errSig := base64.RawURLEncoding.Strict().DecodeString(proof.Sig)
	age := req.now().Sub(time.Unix(proof.Issued, 0))
	if errNonce != nil || len(nonce) != 16 || base64.RawURLEncoding.EncodeToString(nonce) != proof.Nonce ||
		errSig != nil || len(sig) != 64 || base64.RawURLEncoding.EncodeToString(sig) != proof.Sig ||
		age > phoneAnswerWindow || age < -phoneAnswerWindow {
		return refused
	}
	digest := sha256.Sum256(phoneAnswerMessage(card, body, proof.Issued, proof.Nonce))
	if !ecdsa.Verify(public, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return refused
	}
	used, err := write(answerNonceKey(proof.Nonce), req.session.value.ID, req.now().Add(2*phoneAnswerWindow))
	if err != nil {
		return err
	}
	used.expect = new(string) // the nonce must be new
	if err := req.db.apply(ctx, used); err != nil {
		if errors.Is(err, errConflict) {
			return refused
		}
		return err
	}
	return nil
}

// deviceLabel is a device key's name for Front desk, "" for a browser session.
func (req *request) deviceLabel() string {
	if !req.device() {
		return ""
	}
	return req.session.value.Device
}
