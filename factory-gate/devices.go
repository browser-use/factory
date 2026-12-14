package main

import (
	"encoding/base64"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A device key is a session of its own kind, issued at passkey sign-in for a Mac, phone, or app. It is never bound to an address
// (a device moves between networks), it lives while it is used (deviceIdle after its last use), it shows and ends in the owner's session
// list like any session, and a new account generation (lost passkeys, staff removed) ends it. Mac and phone keys make the Front
// desk reads in deviceReads, plus macReads for a Mac's key or the phone lists (phone.go) for a phone's: every gate route
// that reads a session refuses it (public routes read none), and Front desk checks the same lists from the envelope's
// device claim.
const (
	deviceKind    = "device"
	deviceIdle    = 30 * 24 * time.Hour
	deviceNameMax = 64
)

// deviceReads are the Front desk paths a device key may GET, exactly, without a query: what waits on its owner.
var deviceReads = map[string]bool{
	forwardPrefix + "approvals":     true,
	forwardPrefix + "notifications": true,
	forwardPrefix + "whoami":        true,
}

// macReads are the Front desk paths a Mac's key may also GET, never a phone's: the helper's own release, which it
// updates itself to.
var macReads = map[string]bool{forwardPrefix + "helper/latest": true, forwardPrefix + "helper/download": true}

func (req *request) device() bool { return req.session.value.Kind == deviceKind }

// deviceExpiry is when a device key used now lapses; a staging test key keeps its two-hour lifetime from issuance. Last use
// is recorded at most every lastUseEvery, so the key gets that much more, never lapsing before deviceIdle without use.
func deviceExpiry(value session, at time.Time) time.Time {
	if value.Test {
		return value.Created.Add(testLifetime)
	}
	return at.Add(deviceIdle + lastUseEvery)
}

type appKeyResponse struct {
	Key   string `json:"key"`
	Email string `json:"email,omitempty"`
}

type deviceKeyResponse struct {
	appKeyResponse
	Expires time.Time `json:"expires"`
}

// mintKey writes a device key for email with updates, which must hold the check (or the update) of that person's account
// row, and returns the key.
func (req *request) mintKey(updates []change, email, generation, name string, test bool, until time.Time, phone bool, answer, app string) (deviceKeyResponse, error) {
	ctx := req.Context()
	req.actor = email
	secret := token()
	agent := req.UserAgent()
	if len(agent) > 512 {
		agent = agent[:512]
	}
	value := session{ID: digest(secret), Email: email, Generation: generation, Created: req.at,
		LastUsed: req.at, SignInAddress: req.address, Address: req.address, Agent: agent, Device: name, Kind: deviceKind,
		Phone: phone, AnswerKey: answer, App: app,
		Country: req.country, City: req.city, Test: test, LifetimeFixed: true}
	value.Expires = deviceExpiry(value, req.at)
	owner, err := write(ownerKey(value.ID), value.Email, value.Expires)
	if err != nil {
		return deviceKeyResponse{}, err
	}
	item, err := write(sessionKey(value.Email, value.ID), value, value.Expires)
	if err != nil {
		return deviceKeyResponse{}, err
	}
	if !req.now().Before(until) {
		return deviceKeyResponse{}, rejection{http.StatusNotFound, "sign-in expired"}
	}
	if err := req.commit(ctx, append(updates, owner, item),
		audit{Event: "device_paired", Subject: value.Email, SessionID: value.ID, Reason: name}); err != nil {
		return deviceKeyResponse{}, err
	}
	return deviceKeyResponse{appKeyResponse{secret, value.Email}, value.Expires}, nil
}

// isKey reports whether encoded is a 32-byte value in canonical base64url without padding: exactly 43 characters
// (the decoder skips CR and LF, so the length keeps them out) that decode strictly.
func isKey(encoded string) bool {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	return len(encoded) == 43 && err == nil && len(raw) == 32
}

// deviceName is the name the Mac gives itself, trimmed, printable and at most deviceNameMax characters; empty is "Mac".
func deviceName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "Mac", true
	}
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > deviceNameMax {
		return "", false
	}
	for _, r := range name {
		if !unicode.IsPrint(r) {
			return "", false
		}
	}
	return name, true
}
