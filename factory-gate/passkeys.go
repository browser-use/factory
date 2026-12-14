package main

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

const (
	ceremonyLifetime  = 5 * time.Minute
	bootstrapLifetime = 10 * time.Minute
	maxPasskeys       = 16
	maxCredentialSize = 16 << 10
)

type ceremony struct {
	Data            webauthn.SessionData
	Name            string `json:",omitempty"`
	Address, Origin string
	Expires         time.Time
}

type passkeyUser struct{ account }

func (user passkeyUser) WebAuthnID() []byte {
	id := sha256.Sum256([]byte(user.Staff.Email + "\x00" + user.Generation))
	return id[:]
}

func (user passkeyUser) WebAuthnName() string        { return user.Staff.Email }
func (user passkeyUser) WebAuthnDisplayName() string { return user.Staff.Name }
func (user passkeyUser) WebAuthnCredentials() []webauthn.Credential {
	keys := make([]webauthn.Credential, 0, len(user.Credentials))
	for _, item := range user.Credentials {
		keys = append(keys, item.Key)
	}
	return keys
}

func (req *request) ceremonyKey(kind string) key {
	return key{"ceremony#" + req.session.value.ID, kind}
}

func (req *request) beginCeremony(kind, name string, data *webauthn.SessionData, options any, checks ...change) error {
	value := ceremony{*data, name, req.address, req.origin, req.at.Add(ceremonyLifetime)}
	update, err := write(req.ceremonyKey(kind), value, value.Expires)
	if err != nil {
		return err
	}
	if err := req.db.apply(req.Context(), append(checks, req.account.check(), req.session.check(), update)...); err != nil {
		return err
	}
	return req.respond(options)
}

func (req *request) loadCeremony(id key) (record[ceremony], error) {
	item, err := load[ceremony](req.Context(), req.db, id)
	if err == nil && (item.version == "" || !req.at.Before(item.value.Expires) ||
		item.value.Address != req.address || item.value.Origin != req.origin) {
		return item, rejection{http.StatusForbidden, "no matching passkey challenge"}
	}
	return item, err
}

func (req *request) takeCeremony(kind string) (ceremony, error) {
	item, err := req.loadCeremony(req.ceremonyKey(kind))
	if err != nil {
		return ceremony{}, err
	}
	return item.value, req.db.apply(req.Context(), req.account.check(), req.session.check(), item.delete())
}

func (req *request) beginLogin() error {
	if req.address == "" || len(req.account.value.Credentials) == 0 {
		return rejection{http.StatusForbidden, "passkey or client address missing"}
	}
	options, data, err := req.passkeys.BeginLogin(passkeyUser{req.account.value}, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return err
	}
	return req.beginCeremony("login", "", data, options)
}

func (req *request) finishLogin() error {
	challenge, err := req.takeCeremony("login")
	if err != nil {
		return err
	}
	person, current := req.account.value, req.session.value
	result, err := req.passkeys.FinishLogin(passkeyUser{person}, challenge.Data, req.Request)
	if err != nil || result.Authenticator.CloneWarning {
		return rejection{http.StatusForbidden, "passkey assertion rejected"}
	}
	index := person.useCredential(*result, req.at)
	if index < 0 {
		return rejection{http.StatusForbidden, "passkey assertion rejected"}
	}
	appStepUp := req.v1()
	if !appStepUp && !current.LifetimeFixed && current.Kind != withPasskey {
		lifetime := staffLifetime
		if person.Credentials[index].Short {
			lifetime = shortLifetime
		}
		current.Expires = current.Created.Add(lifetime)
		if !req.at.Before(current.Expires) {
			return rejection{http.StatusUnauthorized, "short session expired; sign in again"}
		}
	}
	if !appStepUp {
		current.LifetimeFixed = true
		current.Kind = withPasskey
	}
	current.Address, current.PasskeyAt = req.address, req.at
	current.Country, current.City = req.country, req.city
	accountUpdate, err := replace(req.account.row, person, time.Time{})
	if err != nil {
		return err
	}
	sessionUpdate, err := replace(req.session.row, current, current.Expires)
	if err != nil {
		return err
	}
	updates := []change{accountUpdate, sessionUpdate}
	var cookie *http.Cookie
	if !current.Expires.Equal(req.session.value.Expires) {
		cookie, err = req.Cookie(sessionCookie)
		if err != nil {
			return err
		}
		owner, err := write(ownerKey(current.ID), current.Email, current.Expires)
		if err != nil {
			return err
		}
		updates = append(updates, owner)
	}
	if err := req.commit(req.Context(), updates, audit{Event: "passkey_verified", SessionID: current.ID}); err != nil {
		return err
	}
	if appStepUp {
		return req.respond(map[string]time.Time{"passkey_at": current.PasskeyAt})
	}
	if cookie != nil {
		setSessionCookie(req.ResponseWriter, cookie.Value, current.Expires, int(current.Expires.Sub(req.at)/time.Second))
	}
	req.WriteHeader(http.StatusNoContent)
	return nil
}

func (req *request) registrationPermission() (record[window], error) {
	denied := rejection{http.StatusForbidden, "passkey enrolment not allowed"}
	if count := len(req.account.value.Credentials); count > 0 {
		if count >= maxPasskeys || !req.freshTouch() {
			return record[window]{}, denied
		}
		return record[window]{}, nil
	}
	item, err := load[window](req.Context(), req.db, windowKey(req.actor))
	if err != nil {
		return item, err
	}
	if req.at.Before(item.value.Expires) {
		return item, nil
	}
	current := req.session.value
	if req.at.Before(req.cfg.deadline) && !req.at.Before(current.Created) && req.at.Sub(current.Created) < bootstrapLifetime &&
		req.address != "" && req.address == current.SignInAddress {
		return record[window]{}, nil
	}
	return record[window]{}, denied
}

func (req *request) beginRegistration() error {
	item, err := req.registrationPermission()
	if err != nil {
		return err
	}
	name := strings.TrimSpace(req.URL.Query().Get("name"))
	if name == "" {
		name = "Passkey"
	}
	if len(name) > 100 {
		return rejection{http.StatusBadRequest, "passkey name too long"}
	}
	user := passkeyUser{req.account.value}
	var excluded []protocol.CredentialDescriptor
	for _, existing := range user.WebAuthnCredentials() {
		excluded = append(excluded, existing.Descriptor())
	}
	options, data, err := req.passkeys.BeginRegistration(user, webauthn.WithExclusions(excluded))
	if err != nil {
		return err
	}
	var checks []change
	if item.version != "" {
		checks = append(checks, item.check())
	}
	return req.beginCeremony("register", name, data, options, checks...)
}

func (req *request) finishRegistration() error {
	item, err := req.registrationPermission()
	if err != nil {
		return err
	}
	challenge, err := req.takeCeremony("register")
	if err != nil {
		return err
	}
	person := req.account.value
	result, err := req.passkeys.FinishRegistration(passkeyUser{person}, challenge.Data, req.Request)
	if err != nil || person.credentialIndex(result.ID) >= 0 {
		return rejection{http.StatusForbidden, "passkey registration rejected"}
	}
	stored := credential{Key: *result, Name: challenge.Name, Created: req.at}
	data, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	if len(data) > maxCredentialSize {
		return rejection{http.StatusBadRequest, "passkey data too large"}
	}
	person.Credentials = append(person.Credentials, stored)
	update, err := replace(req.account.row, person, time.Time{})
	if err != nil {
		return err
	}
	updates := []change{req.session.check(), update}
	if item.version != "" {
		updates = append(updates, item.delete())
	}
	if err := req.commit(req.Context(), updates, audit{Event: "passkey_added", Subject: req.actor, SessionID: req.session.value.ID}); err != nil {
		return err
	}
	req.WriteHeader(http.StatusNoContent)
	return nil
}
