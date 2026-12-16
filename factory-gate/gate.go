package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

const (
	basePath      = "/api/gate"
	publicKeyPath = basePath + "/public-key"
	sessionCookie = "__Host-factory-session"
	httpBodyLimit = 64 << 10
	googleOnly    = "google"
	withPasskey   = "passkey"
	touchLifetime = 5 * time.Minute
)

type gate struct {
	cfg      config
	db       store
	google   *google
	passkeys *webauthn.WebAuthn
	signer   forwardSigner
	vercel   *vercelOIDC
	now      func() time.Time
	previews previewState
}

func newGate(cfg config, db store, provider *google) (*gate, error) {
	passkeys, err := webauthn.New(&webauthn.Config{
		RPID: cfg.rpID, RPDisplayName: "Factory", RPOrigins: append([]string{cfg.origin}, cfg.extraOrigins...),
		// a passkey must be discoverable, so one touch can sign in with no Google step first (signin.go)
		AuthenticatorSelection: protocol.AuthenticatorSelection{UserVerification: protocol.VerificationRequired,
			ResidentKey: protocol.ResidentKeyRequirementRequired, RequireResidentKey: protocol.ResidentKeyRequired()},
	})
	if err != nil {
		return nil, err
	}
	gate := &gate{cfg: cfg, db: db, google: provider, passkeys: passkeys, now: time.Now}
	if !cfg.localOIDCOff && cfg.vercel.team != "" {
		gate.vercel = newVercelOIDC(cfg.vercel, newVercelKeys(cfg.vercel.issuer()+"/.well-known/jwks"))
		gate.vercel.previews = cfg.previews
	}
	return gate, nil
}

type request struct {
	*gate
	http.ResponseWriter
	*http.Request
	at             time.Time
	address, actor string
	origin         string
	routedOrigin   string
	country, city  string
	forwarding     bool
	preview        bool // the request came through a factory-ui branch preview (preview.go)
	session        record[session]
	account        record[account]
}

type rejection struct {
	status int
	reason string
}

func (failure rejection) Error() string { return failure.reason }

type access uint8

const (
	public access = iota
	pending
	verified
	admin
)

type route struct {
	method string
	access access
	handle func(*request) error
}

var routes = map[string]route{
	basePath + "/signin/google":           {http.MethodGet, public, (*request).startGoogle},
	basePath + "/callback/google":         {http.MethodGet, public, (*request).finishGoogle},
	linkSignInPath:                        {http.MethodGet, public, (*request).linkSignIn},
	testSignInPath:                        {http.MethodGet, public, (*request).testSignIn},
	testPairPath:                          {http.MethodPost, public, (*request).testPairStep},
	publicKeyPath:                         {http.MethodGet, public, (*request).publicKey},
	basePath + "/session":                 {http.MethodGet, pending, (*request).sessionInfo},
	basePath + "/passkey/signin/begin":    {http.MethodPost, public, (*request).beginSignin},
	basePath + "/passkey/signin/finish":   {http.MethodPost, public, (*request).finishSignin},
	v1Prefix + "signin/begin":             {http.MethodPost, public, (*request).beginSignin},
	v1Prefix + "signin/finish":            {http.MethodPost, public, (*request).finishSignin},
	v1TestSignInPath:                      {http.MethodPost, public, (*request).testAppSignIn},
	basePath + "/passkey/login/begin":     {http.MethodPost, pending, (*request).beginLogin},
	basePath + "/passkey/login/finish":    {http.MethodPost, pending, (*request).finishLogin},
	basePath + "/passkey/register/begin":  {http.MethodPost, pending, (*request).beginRegistration},
	basePath + "/passkey/register/finish": {http.MethodPost, pending, (*request).finishRegistration},
	basePath + "/sessions":                {http.MethodGet, verified, (*request).sessions},
	basePath + "/sessions/end":            {http.MethodPost, verified, (*request).endSession},
	basePath + "/signout":                 {http.MethodPost, verified, (*request).signout},
	basePath + "/admin/staff":             {http.MethodGet, admin, (*request).staffList},
	basePath + "/admin/sessions":          {http.MethodGet, admin, (*request).adminSessions},
	basePath + "/admin/staff/add":         {http.MethodPost, admin, (*request).addStaff},
	basePath + "/admin/staff/remove":      {http.MethodPost, admin, (*request).removeStaff},
	basePath + "/admin/passkeys/short":    {http.MethodPost, admin, (*request).setPasskeyShort},
	basePath + "/admin/enrolment/open":    {http.MethodPost, admin, (*request).openWindow},
	basePath + "/admin/audit":             {http.MethodGet, admin, (*request).auditList},
}

func (gate *gate) ServeHTTP(writer http.ResponseWriter, incoming *http.Request) {
	req := request{gate: gate, ResponseWriter: writer, Request: incoming, at: gate.now().UTC(), routedOrigin: gate.cfg.origin}
	writer.Header().Set("Cache-Control", "no-store")
	if incoming.Method != http.MethodGet || incoming.URL.EscapedPath() != publicKeyPath {
		if !req.checkVercel(incoming.Context()) {
			writer.Header().Set("Referrer-Policy", "no-referrer")
			slog.Warn("gate request rejected", "reason", vercelOIDCRequired)
			http.Error(writer, vercelOIDCRequired, http.StatusForbidden)
			return
		}
	}
	if suffix, ok := strings.CutPrefix(incoming.URL.EscapedPath(), forwardPrefix); ok {
		req.forwarding = true
		req.forward(incoming.Context(), suffix)
		return
	}
	if suffix, ok := strings.CutPrefix(incoming.URL.EscapedPath(), v1Prefix); ok {
		_, local := routes[incoming.URL.EscapedPath()]
		if req.v1Local() == nil && !local {
			req.forwarding = true
			req.forward(incoming.Context(), "v1/"+suffix)
			return
		}
	}
	if id, ok := strings.CutPrefix(incoming.URL.EscapedPath(), previewPrefix); ok && !req.preview {
		req.servePreview(incoming.Context(), id)
		return
	}
	writer.Header().Set("Referrer-Policy", "no-referrer")
	incoming.Body = http.MaxBytesReader(writer, incoming.Body, httpBodyLimit)
	if err := req.dispatch(incoming.Context()); err != nil {
		var failure rejection
		switch {
		case errors.As(err, &failure):
		case errors.Is(err, errConflict):
			failure = rejection{http.StatusConflict, "state changed; retry"}
		default:
			failure = rejection{http.StatusServiceUnavailable, "gate unavailable"}
			slog.Error("gate request failed", "error", err)
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(incoming.Context()), 2*time.Second)
		defer cancel()
		event, auditErr := req.event(audit{Event: "failure", Reason: failure.reason, Subject: req.actor})
		if auditErr == nil {
			auditErr = gate.db.apply(ctx, event)
		}
		if auditErr != nil {
			slog.Error("gate failure audit unavailable", "reason", failure.reason, "error", auditErr)
		}
		http.Error(writer, failure.reason, failure.status)
	}
}

func (req *request) dispatch(ctx context.Context) error {
	if handle := req.v1Local(); handle != nil {
		return req.dispatchV1Local(ctx, handle)
	}
	path := req.URL.Path
	selected, ok := routes[path]
	if !ok || (req.preview && !previewRoutes[path]) || (path == testPairPath && !req.preview) ||
		((path == testSignInPath || path == v1TestSignInPath) && !req.testMintEnabled()) || (path == linkSignInPath && req.cfg.linkKey == nil) {
		return rejection{http.StatusNotFound, "route not found"}
	}
	if req.Method != selected.method {
		req.ResponseWriter.Header().Set("Allow", selected.method)
		return rejection{http.StatusMethodNotAllowed, "method not allowed"}
	}
	if req.Method == http.MethodPost {
		if err := req.checkOrigin(); err != nil {
			return err
		}
	}
	if selected.access != public {
		if err := req.authenticate(ctx); err != nil {
			return err
		}
		if req.device() {
			return rejection{http.StatusForbidden, "a device key can't do this"}
		}
		if selected.access >= verified && !req.verified() {
			return rejection{http.StatusForbidden, "passkey needed"}
		}
		if selected.access == admin && (!req.cfg.admins[req.actor] || !req.freshTouch()) {
			return rejection{http.StatusForbidden, "admin and fresh passkey touch required"}
		}
	}
	return selected.handle(req)
}

func (req *request) checkVercel(ctx context.Context) bool {
	tokens := req.Request.Header.Values(vercelTokenHeader)
	if len(tokens) == 0 && req.cfg.localOIDCOff {
		// A local gate has no Vercel edge, so the client address is the connection peer, never a header.
		if peer, err := netip.ParseAddrPort(req.RemoteAddr); err == nil {
			req.address = realAddress([]string{peer.Addr().String()})
		}
		return true
	}
	if len(tokens) != 1 {
		return false
	}
	ok, preview := req.vercel.valid(ctx, tokens[0])
	if !ok {
		return false
	}
	req.preview = preview && req.cfg.previews && req.cfg.environment == "staging"
	if preview && !req.preview {
		return false
	}
	if origin := req.allowedOrigin(req.Request.Header.Values("X-Factory-Origin")); origin != "" {
		req.routedOrigin = origin
	} else if req.preview {
		return false // a preview request always names its factory-ui-git origin (preview.go)
	}
	req.address = realAddress(req.Request.Header.Values("X-Real-IP"))
	req.country = placeHeader(req.Request.Header.Get("X-Vercel-IP-Country"))
	req.city = placeHeader(req.Request.Header.Get("X-Vercel-IP-City"))
	return true
}

func placeHeader(raw string) string {
	const maxChars = 64
	value, err := url.PathUnescape(raw)
	if err != nil || !utf8.ValidString(value) {
		return ""
	}
	count := 0
	for index := range value {
		if count == maxChars {
			return value[:index]
		}
		count++
	}
	return value
}

func (req *request) checkOrigin() error {
	origin := req.allowedOrigin(req.Request.Header.Values("Origin"))
	if origin == "" {
		return rejection{http.StatusForbidden, "origin not allowed"}
	}
	req.origin = origin
	return nil
}

func (req *request) allowedOrigin(origins []string) string {
	if len(origins) != 1 {
		return ""
	}
	origin, _, err := normalizeOrigin(origins[0])
	if req.preview {
		if err != nil || !slices.Contains(req.cfg.previewOrigins, origin) {
			return ""
		}
		return origin
	}
	if err != nil || (origin != req.cfg.origin && !slices.Contains(req.cfg.extraOrigins, origin)) {
		return ""
	}
	return origin
}

func (req *request) event(entry audit) (change, error) {
	entry.At, entry.Actor, entry.Address = req.at, req.actor, req.address
	entry.ID = req.at.Format("2006-01-02T15:04:05.000000000Z") + "#" + token()
	return write(key{"audit", entry.ID}, entry, time.Time{})
}

func (req *request) commit(ctx context.Context, updates []change, events ...audit) error {
	for _, entry := range events {
		update, err := req.event(entry)
		if err != nil {
			return err
		}
		updates = append(updates, update)
	}
	return req.db.apply(ctx, updates...)
}

func token() string { return base64.RawURLEncoding.EncodeToString(randBytes()) }

func randBytes() []byte {
	value := make([]byte, 32)
	rand.Read(value)
	return value
}

func digest(value string) string {
	hash := sha256.Sum256([]byte(value))
	return hex.EncodeToString(hash[:])
}

func realAddress(values []string) string {
	if len(values) != 1 {
		return ""
	}
	address, err := netip.ParseAddr(values[0])
	if err != nil || address.Zone() != "" {
		return ""
	}
	return address.Unmap().String()
}

func emailAddress(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	parsed, err := mail.ParseAddress(value)
	if err != nil || parsed.Address != value || len(value) > 254 {
		return ""
	}
	return value
}

func setSessionCookie(writer http.ResponseWriter, value string, expires time.Time, maxAge int) {
	http.SetCookie(writer, &http.Cookie{Name: sessionCookie, Value: value, Path: "/", Secure: true,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Expires: expires, MaxAge: maxAge})
}

func (req *request) respond(value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	req.ResponseWriter.Header().Set("Content-Type", "application/json")
	if _, err := req.ResponseWriter.Write(data); err != nil {
		slog.Debug("gate response interrupted", "error", err)
	}
	return nil
}

func (req *request) decode(value any) error {
	decoder := json.NewDecoder(req.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return rejection{http.StatusBadRequest, "invalid JSON body"}
	}
	return nil
}
