package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

// A sign-in link stands in for Google on a local gate started with -state: whoever can run
// `factory-gate -state <dir> -mint-link <email>` on the gate's machine as the gate's user (it reads signin-key in the
// state directory, which only that user can) gets a link that signs that staff member in once, exactly as a Google sign-in does: a session
// of the same kind, so adding a first passkey and every later rule stay the same. The token is
// base64url(JSON {email, exp, nonce}) + "." + base64url(HMAC-SHA256(key, JSON)); it lasts linkLifetime and its nonce
// is spent on use.
const (
	linkSignInPath = basePath + "/signin/link"
	linkKeyFile    = "signin-key"
	originFile     = "origin" // GATE_ORIGIN, written by the gate for -mint-link
	linkKeySize    = 32
	linkLifetime   = 15 * time.Minute
	linkPage       = "/auth/gate?signin=link" // where the Factory tells people to ask for a link when Google is off
)

var linkFailed = rejection{http.StatusUnauthorized, "sign-in link used, expired or not valid; for a new one run ~/software-factory/quickstart.sh link <your email> on your Factory VM"}

type linkClaims struct {
	Email string `json:"email"`
	Exp   int64  `json:"exp"`
	Nonce string `json:"nonce"`
}

func loadLinkKey(dir string, create bool) ([]byte, error) {
	return loadSecret(filepath.Join(dir, linkKeyFile), linkKeySize, create)
}

func linkMAC(key, payload []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(payload)
	return mac.Sum(nil)
}

// mintLink is the link that signs email in at origin once, until now+linkLifetime.
func mintLink(key []byte, origin, email string, now time.Time) (string, error) {
	canonical, _, err := normalizeOrigin(origin)
	if err != nil {
		return "", errors.New("GATE_ORIGIN must be the HTTPS origin people open")
	}
	if emailAddress(email) != email {
		return "", errors.New("give the staff member's email address, in lower case")
	}
	payload, err := json.Marshal(linkClaims{Email: email, Exp: now.Add(linkLifetime).Unix(), Nonce: token()})
	if err != nil {
		return "", err
	}
	encode := base64.RawURLEncoding.EncodeToString
	return canonical + linkSignInPath + "?" + url.Values{"t": {encode(payload) + "." + encode(linkMAC(key, payload))}}.Encode(), nil
}

func (req *request) linkSignIn() error {
	// opened from a terminal or the address bar ("none"), never by another site
	if site := req.Request.Header.Get("Sec-Fetch-Site"); site == "cross-site" || site == "same-site" {
		return rejection{http.StatusForbidden, "open the sign-in link directly"}
	}
	tokens := req.URL.Query()["t"]
	if len(tokens) != 1 || len(tokens[0]) > 1024 {
		return linkFailed
	}
	encoded, signature, ok := strings.Cut(tokens[0], ".")
	if !ok {
		return linkFailed
	}
	decode := base64.RawURLEncoding.Strict().DecodeString
	payload, err := decode(encoded)
	if err != nil {
		return linkFailed
	}
	provided, err := decode(signature)
	if err != nil || !hmac.Equal(provided, linkMAC(req.cfg.linkKey, payload)) {
		return linkFailed
	}
	var claims linkClaims
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Email == "" || emailAddress(claims.Email) != claims.Email ||
		claims.Nonce == "" || len(claims.Nonce) > 128 {
		return linkFailed
	}
	expires := time.Unix(claims.Exp, 0)
	if !expires.After(req.at) || expires.After(req.at.Add(linkLifetime)) {
		return linkFailed
	}
	req.actor = claims.Email
	person, err := load[account](req.Context(), req.db, accountKey(req.actor))
	if err != nil {
		return err
	}
	if !person.value.Staff.Active {
		return rejection{http.StatusForbidden, "active staff required"}
	}
	// the spent nonce outlives the link by a full lifetime, so a store that drops expired rows (localstate.go) can't drop
	// it while a request that passed the expiry check is still on its way to spending it again
	nonce, err := write(key{"link-nonce", digest(claims.Nonce)}, true, expires.Add(linkLifetime))
	if err != nil {
		return err
	}
	unused := ""
	nonce.expect = &unused
	req.at = req.now().UTC()
	if !expires.After(req.at) { // expired while the account loaded
		return linkFailed
	}
	err = req.createSession(person, googleOnly, "link_sign_in", "/auth/gate", 0, nonce)
	if errors.Is(err, errConflict) {
		return linkFailed // already used
	}
	return err
}
