package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

const appKind = "app"

// Passkey-first sign-in: one passkey touch signs a person in, with no Google
// step and no session before it. The browser asks for any of its passkeys for this site (a discoverable credential, user
// verification required), and the gate finds whose it is among active staff by its credential ID and user handle.
// The web gets a passkey-verified session (the same lifetime rules as finishLogin), and the Post iPhone app and the Mac's
// Factory helper, which sign in with the system passkey sheet, get a device key directly (mintKey): no code or link
// leaves the device. Google stays only to add a first passkey (registrationPermission) or after losing them all.
func signinKey(flow string) key { return key{"signin#" + digest(flow), "signin"} }

// beginSignin starts a sign-in: its options, and the flow handle the finish names.
func (req *request) beginSignin() error {
	if req.address == "" {
		return rejection{http.StatusForbidden, "client address missing"}
	}
	options, data, err := req.passkeys.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return err
	}
	flow := token()
	value := ceremony{*data, "", req.address, req.origin, req.at.Add(ceremonyLifetime)}
	item, err := write(signinKey(flow), value, value.Expires)
	if err != nil {
		return err
	}
	if err := req.db.apply(req.Context(), item); err != nil {
		return err
	}
	return req.respond(struct {
		Flow      string                                     `json:"flow"`
		PublicKey protocol.PublicKeyCredentialRequestOptions `json:"publicKey"`
	}{flow, options.Response})
}

type signinBody struct {
	Flow       string          `json:"flow"`
	Credential json.RawMessage `json:"credential"`
	Device     string          `json:"device"`
	Name       string          `json:"name"`
	AnswerKey  string          `json:"answer_key"`
	Access     string          `json:"access"` // an app's access, read or act; only with device app
}

// finishSignin checks the passkey's answer, then makes a browser session or, for an app, a device key.
func (req *request) finishSignin() error {
	var body signinBody
	if err := req.decode(&body); err != nil {
		return err
	}
	if req.v1() && body.Device != appKind {
		return rejection{http.StatusBadRequest, "device must be app"}
	}
	if !validSigninDevice(body.Device) {
		return rejection{http.StatusBadRequest, "device must be phone, mac, app or empty"}
	}
	if body.Flow == "" || len(body.Flow) > 64 {
		return rejection{http.StatusBadRequest, "invalid sign-in request"}
	}
	name, err := signinDeviceName(body.Device, body.Name, body.Access, body.AnswerKey)
	if err != nil {
		return err
	}
	rejected := rejection{http.StatusForbidden, "passkey sign-in rejected"}
	ceremony, err := req.loadCeremony(signinKey(body.Flow))
	if err != nil {
		return err
	}
	// the challenge is used once, whatever the answer
	if err := req.db.apply(req.Context(), ceremony.delete()); err != nil {
		return err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(body.Credential)
	if err != nil {
		return rejected
	}
	var owner record[account]
	var lookup error
	find := func(rawID, userHandle []byte) (webauthn.User, error) {
		owner, lookup = req.passkeyOwner(rawID, userHandle)
		if lookup != nil {
			return nil, lookup
		}
		return passkeyUser{owner.value}, nil
	}
	result, err := req.passkeys.ValidateDiscoverableLogin(find, ceremony.value.Data, parsed)
	if unknown := (rejection{}); lookup != nil && !errors.As(lookup, &unknown) {
		return lookup // the store failed: not the passkey's fault
	}
	if err != nil || owner.version == "" || result.Authenticator.CloneWarning {
		return rejected
	}
	email := owner.value.Staff.Email
	if email == req.cfg.testSignInEmail && req.cfg.environment != "staging" {
		return rejected
	}
	req.actor = email
	person := owner.value
	index := person.useCredential(*result, req.at)
	if index < 0 {
		return rejected
	}
	short := person.Credentials[index].Short
	accountUpdate, err := replace(owner.row, person, time.Time{})
	if err != nil {
		return err
	}
	test := email == req.cfg.testSignInEmail
	if body.Device != "" {
		minted, err := req.mintKey([]change{accountUpdate}, email, person.Generation, name, test, ceremony.value.Expires,
			body.Device == phoneKind, body.AnswerKey, body.Access)
		if err != nil {
			return err
		}
		return req.respondSigninKey(body.Device, minted)
	}
	lifetime := staffLifetime
	switch {
	case test:
		lifetime = testLifetime
	case short:
		lifetime = shortLifetime
	}
	value := req.newSession(owner, withPasskey, lifetime)
	value.PasskeyAt, value.LifetimeFixed, value.Test = req.at, true, test
	// the account update expects the row as read, so it stands in for the account check (one change per row)
	if err := req.saveSession(value, []change{accountUpdate},
		audit{Event: "passkey_sign_in", Subject: email}); err != nil {
		return err
	}
	req.WriteHeader(http.StatusNoContent)
	return nil
}

func validSigninDevice(device string) bool {
	return device == "" || device == phoneKind || device == "mac" || device == appKind
}

func signinDeviceName(device, rawName, access, answer string) (string, error) {
	name, ok := deviceName(rawName)
	if !ok {
		return "", rejection{http.StatusBadRequest, "invalid sign-in request"}
	}
	if device == appKind {
		if !validAppAccess(access) || strings.TrimSpace(rawName) == "" || answer != "" {
			return "", rejection{http.StatusBadRequest, "invalid app name, access or answer key"}
		}
	} else if access != "" {
		return "", rejection{http.StatusBadRequest, "only an app sends access"}
	}
	if device == "" && answer != "" {
		return "", rejection{http.StatusBadRequest, "only a device sends an answer key"}
	}
	if device == phoneKind || answer != "" {
		if _, ok := answerKey(answer); !ok {
			return "", rejection{http.StatusBadRequest, "a phone signs in with its answer key, a Mac with a valid one or none"}
		}
	}
	if device == phoneKind && strings.TrimSpace(rawName) == "" {
		name = "iPhone"
	}
	return name, nil
}

func (req *request) respondSigninKey(device string, minted deviceKeyResponse) error {
	if device == appKind {
		return req.respond(minted.appKeyResponse)
	}
	return req.respond(minted)
}

func validAppAccess(access string) bool { return access == "read" || access == "act" }

// passkeyOwner is the active staff account holding this credential, whose WebAuthn user handle is userHandle. It reads
// the whole staff list (a few dozen rows, removed members included), so no number of former staff hides a member.
func (req *request) passkeyOwner(rawID, userHandle []byte) (record[account], error) {
	items, err := req.db.list(req.Context(), "staff", "", "", 0)
	if err != nil {
		return record[account]{}, err
	}
	for _, item := range items {
		var person account
		if err := json.Unmarshal(item.data, &person); err != nil {
			return record[account]{}, err
		}
		if !person.Staff.Active || !bytes.Equal(passkeyUser{person}.WebAuthnID(), userHandle) {
			continue
		}
		if person.credentialIndex(rawID) >= 0 {
			return record[account]{row: item, value: person}, nil
		}
	}
	return record[account]{}, rejection{http.StatusForbidden, "passkey sign-in rejected"}
}
