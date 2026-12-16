package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	flowPrefix   = "google."
	flowLifetime = 10 * time.Minute
)

type google struct {
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
	client   *http.Client
}

func newGoogle(ctx context.Context, cfg config, client *http.Client) *google {
	return &google{
		client: client,
		oauth: oauth2.Config{
			ClientID: cfg.googleClient, ClientSecret: cfg.googleSecret,
			Scopes: []string{"openid", "email", "profile"}, Endpoint: oauth2.Endpoint{
				AuthURL: "https://accounts.google.com/o/oauth2/v2/auth", TokenURL: "https://oauth2.googleapis.com/token",
				AuthStyle: oauth2.AuthStyleInParams,
			},
		},
		verifier: oidc.NewVerifier("https://accounts.google.com", oidc.NewRemoteKeySet(oidc.ClientContext(ctx, client), "https://www.googleapis.com/oauth2/v3/certs"),
			&oidc.Config{ClientID: cfg.googleClient}),
	}
}

func (google *google) oauthForOrigin(origin string) oauth2.Config {
	oauth := google.oauth
	oauth.RedirectURL = origin + basePath + "/callback/google"
	return oauth
}

type flow struct {
	State, Verifier, Nonce, Back, Origin string
	Expires                              time.Time
}

func safeCallback(raw, origin string) string {
	if strings.ContainsAny(raw, "\\\x00\r\n\t") {
		return "/"
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.IsAbs() && parsed.Scheme+"://"+parsed.Host != origin) ||
		(!parsed.IsAbs() && !strings.HasPrefix(raw, "/")) || parsed.User != nil || parsed.Opaque != "" ||
		(!parsed.IsAbs() && parsed.Host != "") || strings.Contains(parsed.Path, "//") ||
		strings.ContainsAny(parsed.Path, "\\\x00\r\n\t") {
		return "/"
	}
	base, err := url.Parse(origin)
	if err != nil {
		return "/"
	}
	parsed.RawPath = ""
	resolved := base.ResolveReference(parsed)
	if !strings.HasPrefix(resolved.Path, "/") || strings.HasPrefix(resolved.Path, "//") ||
		strings.HasPrefix(resolved.Path, basePath+"/") || strings.HasPrefix(resolved.Path, "/auth/") {
		return "/"
	}
	return resolved.RequestURI()
}

func (req *request) startGoogle() error {
	if site := req.Request.Header.Get("Sec-Fetch-Site"); site == "cross-site" || site == "same-site" {
		return rejection{http.StatusForbidden, "start sign-in from the Factory"}
	}
	if req.google == nil && req.cfg.linkKey != nil {
		back := url.Values{"callbackUrl": {req.URL.Query().Get("callbackUrl")}}
		http.Redirect(req.ResponseWriter, req.Request, linkPage+"&"+back.Encode(), http.StatusFound)
		return nil
	}
	if req.google == nil {
		return rejection{http.StatusServiceUnavailable, "Google sign-in unavailable"}
	}
	id := token()
	params := req.URL.Query()
	value := flow{State: token(), Verifier: token(), Nonce: token(), Origin: req.routedOrigin,
		Back: safeCallback(params.Get("callbackUrl"), req.routedOrigin), Expires: req.at.Add(flowLifetime)}
	update, err := write(key{"flow", digest(id)}, value, value.Expires)
	if err != nil {
		return err
	}
	if err := req.db.apply(req.Context(), update); err != nil {
		return err
	}
	challenge := sha256.Sum256([]byte(value.Verifier))
	options := []oauth2.AuthCodeOption{
		oauth2.SetAuthURLParam("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:])),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"), oauth2.SetAuthURLParam("nonce", value.Nonce),
		oauth2.SetAuthURLParam("claims", `{"id_token":{"auth_time":{"essential":true}}}`),
	}
	if params.Get("reauth") != "" {
		options = append(options, oauth2.SetAuthURLParam("prompt", "select_account"))
	}
	setSessionCookie(req.ResponseWriter, flowPrefix+id, value.Expires, int(flowLifetime.Seconds()))
	oauth := req.google.oauthForOrigin(value.Origin)
	http.Redirect(req.ResponseWriter, req.Request, oauth.AuthCodeURL(value.State, options...), http.StatusFound)
	return nil
}

func (req *request) finishGoogle() (result error) {
	failed := rejection{http.StatusUnauthorized, "Google sign-in failed"}
	cookie, err := req.Cookie(sessionCookie)
	if err != nil || !strings.HasPrefix(cookie.Value, flowPrefix) || req.google == nil {
		return failed
	}
	defer func() {
		if result != nil {
			setSessionCookie(req.ResponseWriter, "", time.Time{}, -1)
		}
	}()
	item, err := load[flow](req.Context(), req.db, key{"flow", digest(strings.TrimPrefix(cookie.Value, flowPrefix))})
	if err != nil {
		return err
	}
	params := req.URL.Query()
	code := params.Get("code")
	if item.value.Origin != req.routedOrigin || !req.at.Before(item.value.Expires) || code == "" ||
		subtle.ConstantTimeCompare([]byte(params.Get("state")), []byte(item.value.State)) != 1 {
		return failed
	}
	if err := req.db.apply(req.Context(), item.delete()); err != nil {
		return err
	}
	ctx := oidc.ClientContext(req.Context(), req.google.client)
	oauth := req.google.oauthForOrigin(item.value.Origin)
	tokens, err := oauth.Exchange(ctx, code, oauth2.VerifierOption(item.value.Verifier))
	if err != nil {
		return failed
	}
	raw, _ := tokens.Extra("id_token").(string)
	identity, err := req.google.verifier.Verify(req.Context(), raw)
	if err != nil || identity.Nonce != item.value.Nonce {
		return failed
	}
	var claims struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		AuthTime      int64  `json:"auth_time"`
	}
	if err := identity.Claims(&claims); err != nil || !claims.EmailVerified {
		return failed
	}
	email := emailAddress(claims.Email)
	if email == "" {
		return failed
	}
	req.actor = email
	person, err := load[account](req.Context(), req.db, accountKey(email))
	if err != nil {
		return err
	}
	if !person.value.Staff.Active {
		return rejection{http.StatusForbidden, "active staff required"}
	}
	req.at = req.now().UTC()
	return req.createSession(person, googleOnly, "sign_in", item.value.Back, claims.AuthTime)
}

func (req *request) createSession(person record[account], kind, event, back string, authTime int64, updates ...change) error {
	isTest := kind == testOnly || kind == previewKind
	lifetime := staffLifetime
	if isTest {
		lifetime = testLifetime
	}
	value := req.newSession(person, kind, lifetime)
	value.Test, value.LifetimeFixed, value.Preview = isTest, isTest, kind == previewKind
	if err := req.saveSession(value, append(updates, person.check()), audit{Event: event, Subject: req.actor, GoogleAuthTime: authTime}); err != nil {
		return err
	}
	http.Redirect(req.ResponseWriter, req.Request, back, http.StatusFound)
	return nil
}

// newSession is a browser session for req.actor starting now, bound to this request's address; saveSession gives it its
// ID.
func (req *request) newSession(person record[account], kind string, lifetime time.Duration) session {
	agent := req.UserAgent()
	if len(agent) > 512 {
		agent = agent[:512]
	}
	return session{Email: req.actor, Generation: person.value.Generation, Created: req.at,
		Expires: req.at.Add(lifetime), SignInAddress: req.address, Address: req.address, Agent: agent, Kind: kind,
		Country: req.country, City: req.city}
}

// saveSession writes value, with its ID made here, together with updates (which hold the check or the update of the
// person's account row) and the audit event, and sets the browser's cookie.
func (req *request) saveSession(value session, updates []change, event audit) error {
	secret := token()
	value.ID = digest(secret)
	event.SessionID = value.ID
	owner, err := write(ownerKey(value.ID), value.Email, value.Expires)
	if err != nil {
		return err
	}
	item, err := write(sessionKey(value.Email, value.ID), value, value.Expires)
	if err != nil {
		return err
	}
	if err := req.commit(req.Context(), append(updates, owner, item), event); err != nil {
		return err
	}
	setSessionCookie(req.ResponseWriter, secret, value.Expires, int(value.Expires.Sub(req.at)/time.Second))
	return nil
}
