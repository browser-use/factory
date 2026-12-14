package frontdesk

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	factoryPrefix        = "/factory/"
	factoryPreviewPrefix = factoryPrefix + "link-preview/"
	gateBodyLimit        = 25 << 20
	gateClockSkew        = 60
	gateNonceTTL         = 120
	gateNonceCap         = 65536
)

type gateUser struct {
	Email, SID  string
	Admin, Test bool
	Approval    string
	App         string
	// Key is set for a device key (the Mac helper's or the iPhone app's), Voice for one that may talk and answer (the
	// iPhone app's, or a Mac's with an answer key), Device to its name and DeviceKind to "iPhone" or "Mac".
	Key        bool
	Voice      bool
	Talk       bool // may run calls: every voice key, and a staging test Mac without an answer key
	Device     string
	DeviceKind string
	// Ended marks the gate's own call saying the session ended (pushEnded); Issued is when the gate signed the request,
	// Began when it took it (before authenticating; Issued when an older gate didn't say).
	Ended         bool
	Issued, Began int64
	// Staging is set on a request the staging gate signed: one service answers both gates, so its own
	// FRONTDESK_GATE_ENV says nothing about where a given request came from.
	Staging bool
}

type gateUserKey struct{}

// deviceReads are the only requests a Mac helper's device key may make (factory-gate devices.go keeps the same list):
// reads of the viewer's open cards, bell items and identity.
var deviceReads = map[string]bool{
	factoryPrefix + "approvals":     true,
	factoryPrefix + "notifications": true,
	factoryPrefix + "whoami":        true,
}

// macReads are the reads a Mac helper's key may also make, never a phone's (factory-gate devices.go keeps the same list):
// the helper's own release, which it updates itself to (helper_release.go).
var macReads = map[string]bool{factoryPrefix + "helper/latest": true, factoryPrefix + "helper/download": true}

// phoneReads are the reads a phone key may also make (factory-gate phone.go keeps the same list): its call's read-back.
var phoneReads = map[string]bool{factoryPrefix + "voice/pending": true, factoryPrefix + "voice/catchup": true, factoryPrefix + "voice/settings": true}

// phoneCalls are the voice-call requests a phone key may also make (factory-gate phone.go keeps the same list), and
// phoneAnswer a card answer, which the gate has checked was signed after Face ID.
var (
	phoneCalls = map[string]bool{
		factoryPrefix + "voice/settings": true,
		factoryPrefix + "voice/session":  true, factoryPrefix + "voice/call": true, factoryPrefix + "voice/turn": true,
		factoryPrefix + "voice/end":            true,
		factoryPrefix + "voice/pending/cancel": true, factoryPrefix + "voice/pending/arm": true,
		factoryPrefix + "voice/pending/confirm": true,
	}
	phoneAnswer = regexp.MustCompile(`^/factory/approvals/[^/]+/answer$`)
)

// phoneQueries are the requests a phone key may make with a query, and the keys it may send (factory-gate phone.go
// keeps the same list): a key with a value must have it and be present. A call's words go to the owner's own desk,
// marked spoken; a spoken "confirm" names the armed read-back it was said over (shown, shown_ms), and voice_cards.go
// checks the card and the timing. It reads the replies from the conversation.
var phoneQueries = map[string]map[string]string{
	http.MethodPost + " " + factoryPrefix + "messages":    {"spoken": "1", "shown": "", "shown_ms": ""},
	http.MethodGet + " " + factoryPrefix + "conversation": {"offset": "", "page_size": "", "live": "", "view": ""},
	// the same chat as it changes, so Post shows a reply's words as they are written (chat_stream.go)
	http.MethodGet + " " + factoryPrefix + "conversation/stream": {"page_size": "", "view": "", "tab": ""},
}

func phoneQuery(r *http.Request) bool {
	allowed, ok := phoneQueries[r.Method+" "+r.URL.Path]
	if !ok {
		return false
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return false
	}
	for name, got := range values {
		if want, known := allowed[name]; !known || len(got) != 1 || want != "" && got[0] != want {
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

// phoneMedia matches the conversation file routes a calling device may read.
var phoneMedia = regexp.MustCompile(`^` + factoryPrefix + `(?:media/[A-Za-z0-9_-]{1,100}/[0-9]+(?:/preview)?|chat-files/[\w-][\w.-]{0,63})$`)

// deviceMay is whether a device key's request is one it may make.
func deviceMay(claims gateClaims, r *http.Request) bool {
	if claims.App != "" {
		return v1Access(r, claims.App) == http.StatusOK
	}
	if phonePush(claims, r) {
		return true
	}
	voice, talk := claims.voice(), claims.talk()
	if talk && phoneQuery(r) {
		return true
	}
	switch {
	case r.URL.RawQuery != "":
		return false
	case r.Method == http.MethodGet:
		return deviceReads[r.URL.Path] || (!claims.Phone && macReads[r.URL.Path]) ||
			(talk && (phoneReads[r.URL.Path] || (!r.URL.ForceQuery && phoneMedia.MatchString(r.URL.Path))))
	case r.Method == http.MethodPost && (r.URL.Path == factoryPrefix+"voice/pending/confirm" || phoneAnswer.MatchString(r.URL.Path)):
		return voice // an answer: only a key with an answer key, whose signature the gate checked
	case r.Method == http.MethodPost && talk:
		return phoneCalls[r.URL.Path]
	}
	return false
}

// phonePush is a phone key's only v1 use: adding or removing its own device for Post's card notifications; v1PushDevice keeps it to Post's topic.
func phonePush(claims gateClaims, r *http.Request) bool {
	return claims.Device && claims.Phone && claims.App == "" && r.Method == http.MethodPost && r.URL.RawQuery == "" &&
		!r.URL.ForceQuery && (r.URL.Path == factoryV1+"push/devices" || r.URL.Path == factoryV1+"push/devices/remove")
}

// voice is whether a device key may talk and answer: every phone's, and a Mac's with an answer key.
func (claims gateClaims) voice() bool { return claims.Device && (claims.Phone || claims.Voice) }

// talk is whether a device key may run calls: every voice key, and a staging test Mac the gate marked talk-only (no
// answer key, so it never answers).
func (claims gateClaims) talk() bool { return claims.voice() || (claims.Device && claims.Talk) }

func gateUserFrom(r *http.Request) (gateUser, bool) {
	user, ok := r.Context().Value(gateUserKey{}).(gateUser)
	return user, ok
}

type gateClaims struct {
	Email    string `json:"email"`
	SID      string `json:"sid"`
	Admin    bool   `json:"admin"`
	Test     bool   `json:"test"`
	Preview  bool   `json:"preview"`
	Device   bool   `json:"device"`
	App      string `json:"app"`
	Phone    bool   `json:"phone"`
	Voice    bool   `json:"voice"` // a key with an answer key: a phone's, or a Mac's whose helper sent one
	Talk     bool   `json:"talk"`  // a key that may run calls but not answer: a staging test Mac without an answer key
	Name     string `json:"device_name"`
	Approval string `json:"approval,omitempty"`
	Ended    bool   `json:"ended"` // the gate's own call saying this session ended (push/ended)
	Began    int64  `json:"began"` // when the gate took the request, before authenticating it
	Method   string `json:"method"`
	Path     string `json:"path"`
	Body     string `json:"body"`
	Issued   int64  `json:"iat"`
	Nonce    string `json:"nonce"`
	Env      string `json:"env"`
}

type gateVerifier struct {
	keys     map[string]ed25519.PublicKey
	now      func() time.Time
	mu       sync.Mutex
	nonces   map[[16]byte]int64
	nextTrim int64
}

func loadGateVerifier(path, environment, stagingPath string) (*gateVerifier, error) {
	if path == "" && stagingPath == "" {
		return nil, nil
	}
	keys := make(map[string]ed25519.PublicKey)
	if path != "" {
		if environment != "production" && environment != "staging" {
			return nil, errors.New("FRONTDESK_GATE_ENV must be production or staging when a gate key is pinned")
		}
		key, err := readGatePublicKey(path)
		if err != nil {
			return nil, err
		}
		keys[environment] = key
	}
	if stagingPath != "" {
		key, err := readGatePublicKey(stagingPath)
		if err != nil {
			return nil, fmt.Errorf("FRONTDESK_GATE_STAGING_PUBLIC_KEY_FILE: %w", err)
		}
		if existing := keys["staging"]; existing != nil && !key.Equal(existing) {
			return nil, errors.New("conflicting pinned gate keys for staging")
		}
		if key.Equal(keys["production"]) {
			return nil, errors.New("production and staging gate keys must differ")
		}
		keys["staging"] = key
	}
	return &gateVerifier{keys: keys, now: time.Now, nonces: make(map[[16]byte]int64)}, nil
}

func readGatePublicKey(path string) (ed25519.PublicKey, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("reading pinned gate public key: %w", err)
	}
	encoded := strings.TrimSuffix(string(data), "\n")
	encoded = strings.TrimSuffix(encoded, "\r")
	if strings.ContainsAny(encoded, "\r\n") {
		return nil, errors.New("pinned gate key must be one line of standard-base64 DER SPKI")
	}
	der, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("decoding pinned gate public key: %w", err)
	}
	parsed, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("parsing pinned gate public key: %w", err)
	}
	key, ok := parsed.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("pinned gate key must be an Ed25519 public key")
	}
	return key, nil
}

func (s *server) gate(h http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		writer.Header().Set("Cache-Control", "no-store")
		id, previewPath := strings.CutPrefix(incoming.URL.Path, factoryPreviewPrefix)
		preview := previewPath && incoming.Method == http.MethodGet && incoming.URL.RawQuery == "" &&
			strings.HasPrefix(incoming.URL.EscapedPath(), factoryPreviewPrefix) && id != "" && id != "." && id != ".." && !strings.Contains(id, "/")
		user, status, reason, env := s.cfg.gateVerifier.verify(writer, incoming, preview)
		if status != http.StatusOK {
			attrs := []any{"reason", reason, "route", gateLogRoute(incoming.URL.Path)}
			if env != "" {
				attrs = append(attrs, "env", env)
			}
			slog.Warn("gate envelope refused", attrs...)
			writer.Header().Set("Connection", "close")
			fail(writer, status, http.StatusText(status))
			return
		}
		if preview {
			incoming.SetPathValue("id", id)
			s.artifactPreview(writer, incoming)
			return
		}
		h.ServeHTTP(writer, incoming.WithContext(context.WithValue(incoming.Context(), gateUserKey{}, user)))
	})
}

func canonicalTarget(path, rawQuery string) (string, error) {
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", err
	}
	if query := values.Encode(); query != "" {
		return path + "?" + query, nil
	}
	return path, nil
}

func (verifier *gateVerifier) verify(writer http.ResponseWriter, incoming *http.Request, preview bool) (gateUser, int, string, string) {
	if verifier == nil {
		return gateUser{}, http.StatusUnauthorized, "no verifier", ""
	}
	claims, reason := verifier.claims(incoming.Header.Values("X-Factory-Gate"))
	if reason != "" {
		return gateUser{}, http.StatusUnauthorized, reason, ""
	}
	env := claims.Env
	if claims.Test {
		return gateUser{}, http.StatusUnauthorized, "test sign-in unsupported", env
	}
	if !withinGateSkew(claims.Issued, verifier.now().Unix()) {
		return gateUser{}, http.StatusUnauthorized, "skew", env
	}
	if claims.Method != incoming.Method {
		return gateUser{}, http.StatusUnauthorized, "method", env
	}
	target, err := canonicalTarget(incoming.URL.Path, incoming.URL.RawQuery)
	if err != nil || claims.Path != target {
		return gateUser{}, http.StatusUnauthorized, "path", env
	}
	if claims.Preview != preview {
		return gateUser{}, http.StatusUnauthorized, "preview", env
	}
	if strings.HasPrefix(incoming.URL.Path, factoryV1) && claims.App == "" && !phonePush(claims, incoming) {
		return gateUser{}, http.StatusForbidden, "app key required", env
	}
	if claims.Ended != (incoming.Method == http.MethodPost && incoming.URL.Path == factoryPrefix+"push/ended") ||
		claims.Ended && (claims.Device || claims.App != "" || claims.Approval != "") {
		return gateUser{}, http.StatusForbidden, "ended claim", env
	}
	if claims.App != "" {
		if !claims.Device || claims.Phone || claims.Voice || claims.Talk ||
			(claims.Approval != "" && (claims.App != "act" || !v1ApprovalAnswer(incoming))) {
			return gateUser{}, http.StatusForbidden, "invalid app claims", env
		}
	}
	if claims.Device && !deviceMay(claims, incoming) {
		if claims.App != "" {
			return gateUser{}, v1Access(incoming, claims.App), "app route", env
		}
		return gateUser{}, http.StatusForbidden, "device route", env
	}
	sid, err := hex.DecodeString(claims.SID)
	if (preview && (claims.Email != "" || claims.SID != "")) || (!preview && (claims.Email == "" || err != nil || len(sid) != 16)) {
		return gateUser{}, http.StatusUnauthorized, "identity", env
	}
	nonce, err := base64.RawURLEncoding.Strict().DecodeString(claims.Nonce)
	if err != nil || len(nonce) != 16 {
		return gateUser{}, http.StatusUnauthorized, "nonce format", env
	}
	if incoming.ContentLength > gateBodyLimit {
		return gateUser{}, http.StatusRequestEntityTooLarge, "body too large", env
	}
	limited := http.MaxBytesReader(writer, incoming.Body, gateBodyLimit)
	body, err := io.ReadAll(limited)
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			return gateUser{}, http.StatusRequestEntityTooLarge, "body too large", env
		}
		return gateUser{}, http.StatusBadRequest, "body read", env
	}
	_ = limited.Close()
	hash := sha256.Sum256(body)
	now := verifier.now().Unix()
	if claims.Body != hex.EncodeToString(hash[:]) {
		return gateUser{}, http.StatusUnauthorized, "body hash", env
	}
	if !withinGateSkew(claims.Issued, now) {
		return gateUser{}, http.StatusUnauthorized, "skew", env
	}
	if !verifier.useNonce([16]byte(nonce), now) {
		return gateUser{}, http.StatusUnauthorized, "replay", env
	}
	incoming.Body = io.NopCloser(bytes.NewReader(body))
	user := gateUser{Email: claims.Email, SID: claims.SID, Admin: claims.Admin, Test: claims.Test, Approval: claims.Approval, App: claims.App, Ended: claims.Ended, Issued: claims.Issued, Began: cmp.Or(claims.Began, claims.Issued), Staging: env == "staging"}
	if claims.Device {
		user.Key, user.Voice, user.Talk, user.Device = true, claims.voice(), claims.talk(), claims.Name
		user.DeviceKind = "Mac"
		if claims.Phone {
			user.DeviceKind = "iPhone"
		}
	}
	return user, http.StatusOK, "", env
}

func (verifier *gateVerifier) claims(values []string) (gateClaims, string) {
	var claims gateClaims
	if len(values) != 1 {
		return claims, "header"
	}
	payload, encodedSignature, ok := strings.Cut(values[0], ".")
	if !ok || payload != "v1" {
		return claims, "header"
	}
	encodedClaims, encodedSignature, ok := strings.Cut(encodedSignature, ".")
	if !ok {
		return claims, "header"
	}
	if len(encodedSignature) != base64.RawURLEncoding.EncodedLen(ed25519.SignatureSize) {
		return claims, "signature"
	}
	signature, err := base64.RawURLEncoding.Strict().DecodeString(encodedSignature)
	if err != nil {
		return claims, "signature"
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(encodedClaims)
	if err != nil || json.Unmarshal(data, &claims) != nil {
		return gateClaims{}, "header"
	}
	key := verifier.keys[claims.Env]
	if key == nil {
		return gateClaims{}, "unknown env"
	}
	if !ed25519.Verify(key, []byte("v1."+encodedClaims), signature) {
		return gateClaims{}, "signature"
	}
	return claims, ""
}

func withinGateSkew(issued, now int64) bool {
	return issued >= now-gateClockSkew && issued <= now+gateClockSkew
}

func (verifier *gateVerifier) useNonce(nonce [16]byte, now int64) bool {
	verifier.mu.Lock()
	defer verifier.mu.Unlock()
	if now >= verifier.nextTrim {
		for seen, until := range verifier.nonces {
			if until < now {
				delete(verifier.nonces, seen)
			}
		}
		verifier.nextTrim = now + 1
	}
	if until, seen := verifier.nonces[nonce]; seen && until >= now {
		return false
	}
	if len(verifier.nonces) >= gateNonceCap {
		return false
	}
	verifier.nonces[nonce] = now + gateNonceTTL
	return true
}

func factoryWhoami(writer http.ResponseWriter, incoming *http.Request) {
	user, ok := gateUserFrom(incoming)
	if !ok {
		fail(writer, http.StatusUnauthorized, "unauthorized")
		return
	}
	respond(writer, http.StatusOK, struct {
		Email    string `json:"email"`
		SID      string `json:"sid"`
		Admin    bool   `json:"admin"`
		Test     bool   `json:"test"`
		Approval bool   `json:"approval"`
	}{user.Email, user.SID, user.Admin, user.Test, user.Approval != ""})
}

// gateLogRoute names a refused request's route by its first segment under /factory/, only when it looks like a route
// name, so a log line never carries an email, id or anything else a client puts in the path.
func gateLogRoute(path string) string {
	rest, ok := strings.CutPrefix(path, "/factory/")
	if !ok {
		return "(other)"
	}
	route, _, _ := strings.Cut(rest, "/")
	if !gateRouteName.MatchString(route) {
		return "(other)"
	}
	return route
}

// gateRouteName matches route names (lowercase words joined by hyphens), never an email, id or token.
var gateRouteName = regexp.MustCompile(`^[a-z]{1,20}(-[a-z]{1,20}){0,3}$`)
