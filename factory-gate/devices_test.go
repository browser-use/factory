package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func (f *fixture) existingDevice(email string, value session) *http.Cookie {
	f.Helper()
	ctx := f.Context()
	person, err := load[account](ctx, f.gate.db, accountKey(email))
	if err != nil || !person.value.Staff.Active {
		f.Fatalf("no active account for %s: %v", email, err)
	}
	secret := token()
	value.ID, value.Email, value.Generation = digest(secret), email, person.value.Generation
	value.Created, value.LastUsed = f.now, f.now
	value.Kind, value.LifetimeFixed = deviceKind, true
	value.Expires = deviceExpiry(value, f.now)
	owner, err := write(ownerKey(value.ID), email, value.Expires)
	if err != nil {
		f.Fatal(err)
	}
	item, err := write(sessionKey(email, value.ID), value, value.Expires)
	if err != nil {
		f.Fatal(err)
	}
	if err := f.gate.db.apply(ctx, owner, item); err != nil {
		f.Fatal(err)
	}
	return &http.Cookie{Name: sessionCookie, Value: secret}
}

func TestRemovedPairingRoutes(t *testing.T) {
	f, _, _ := v1Fixture(t)
	for _, path := range []string{"/devices/pair/begin", "/devices/pair/finish", "/devices/pair/request", "/devices/pair/poll"} {
		f.call("POST", path, firstIP, nil, `{}`, http.StatusNotFound)
	}
	// v1 paths the gate doesn't serve itself go to Front desk, which needs an app key: the old pairing ones are no exception
	for _, path := range []string{"/v1/pair", "/v1/pair/poll"} {
		f.call("POST", path, firstIP, nil, `{}`, http.StatusUnauthorized)
	}
}

func TestExistingDeviceAndPhoneReads(t *testing.T) {
	f, _, public := v1Fixture(t)
	mac := f.existingDevice(approvalTestEmail, session{Device: "Mac"})
	phone := f.existingDevice(approvalTestEmail, session{Device: "iPhone", Phone: true, AnswerKey: newPhoneSigner(t).public(t)})
	original := frontdeskClient
	t.Cleanup(func() { frontdeskClient = original })
	var claims forwardClaims
	frontdeskClient = &http.Client{Transport: v1Transport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims = captureForward(t, r, public).claims
		w.WriteHeader(http.StatusOK)
	})}}
	for _, path := range []string{"/fd/approvals", "/fd/notifications", "/fd/whoami", "/fd/helper/latest"} {
		f.call("GET", path, otherIP, mac, "", http.StatusOK)
		if !claims.Device || claims.Phone || claims.Name != "Mac" {
			t.Fatalf("Mac read %s: %+v", path, claims)
		}
	}
	for _, path := range []string{"/fd/approvals", "/fd/notifications", "/fd/whoami", "/fd/voice/pending"} {
		f.call("GET", path, otherIP, phone, "", http.StatusOK)
		if !claims.Device || !claims.Phone || claims.Name != "iPhone" {
			t.Fatalf("phone read %s: %+v", path, claims)
		}
	}
}

func TestPromiseDevices(t *testing.T) {
	t.Log(promiseDevices)
	f := newForwardFixture(t)
	var claims []map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		parts := strings.Split(incoming.Header.Get("X-Factory-Gate"), ".")
		payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var got map[string]any
		_ = json.Unmarshal(payload, &got)
		claims = append(claims, got)
		writer.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)
	forwardTo(f, upstream)
	owner, _ := f.ready(staffEmail)
	device := f.existingDevice(staffEmail, session{Device: "Approver's Mac"})

	// It reads only the listed Front desk paths, from any address, and says so in the envelope.
	f.call("GET", "/fd/approvals", otherIP, device, "", 200)
	f.call("GET", "/fd/notifications", "198.51.100.9", device, "", 200)
	f.call("GET", "/fd/helper/latest", otherIP, device, "", 200)
	f.call("GET", "/fd/helper/download", otherIP, device, "", 200)
	if len(claims) != 4 || claims[0]["device"] != true || claims[0]["email"] != staffEmail || claims[0]["admin"] != false {
		t.Fatalf("device claims = %v", claims)
	}
	for _, refused := range []struct{ method, path string }{
		{"GET", "/fd/approvals?as=admin@example.com"}, {"GET", "/fd/tasks"}, {"POST", "/fd/helper/latest"}, {"GET", "/fd/helper/download?v=1"}, {"GET", "/fd/approvals/1.2/page"},
		{"POST", "/fd/approvals/1.2/answer"}, {"POST", "/fd/messages"}, {"POST", "/fd/crosstalk/off"},
		{"GET", "/session"}, {"GET", "/sessions"}, {"POST", "/signout"}, {"POST", "/sessions/end"},
		{"POST", "/passkey/login/begin"}, {"GET", "/admin/sessions"},
	} {
		f.call(refused.method, refused.path, firstIP, device, "{}", http.StatusForbidden)
	}
	if len(claims) != 4 {
		t.Fatalf("a refused device request reached Front desk: %v", claims)
	}
	if browser := f.call("GET", "/fd/tasks", firstIP, owner, "", 200); browser.Code != 200 || claims[4]["device"] != nil {
		t.Fatalf("browser session envelope = %v", claims[4])
	}

	// It shows in the owner's list, and ending it there stops it.
	list := f.call("GET", "/sessions", firstIP, owner, "", 200).Body.String()
	if !strings.Contains(list, `"kind":"device"`) || !strings.Contains(list, `"device":"Approver's Mac"`) || strings.Contains(list, device.Value) {
		t.Fatal(list)
	}
	f.call("POST", "/sessions/end", firstIP, owner, `{"id":"`+digest(device.Value)+`"}`, 204)
	f.call("GET", "/fd/approvals", otherIP, device, "", 401)

	// A key lapses after 30 days without use; each use moves that out.
	second := f.existingDevice(staffEmail, session{Device: "Mac"})
	start := f.now
	f.now = start.Add(20 * 24 * time.Hour)
	f.call("GET", "/fd/approvals", otherIP, second, "", 200)
	f.now = start.Add(45 * 24 * time.Hour)
	f.call("GET", "/fd/approvals", otherIP, second, "", 200)
	f.now = f.now.Add(4 * time.Minute) // a use not recorded (within five minutes of the last) still counts
	f.call("GET", "/fd/approvals", otherIP, second, "", 200)
	f.now = f.now.Add(deviceIdle - time.Second)
	f.call("GET", "/fd/approvals", otherIP, second, "", 200)
	f.now = f.now.Add(deviceIdle + lastUseEvery)
	f.call("GET", "/fd/approvals", otherIP, second, "", 401)
}

func TestDeviceKeyEndsWithAccountGeneration(t *testing.T) {
	f := newForwardFixture(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { writer.WriteHeader(200) }))
	t.Cleanup(upstream.Close)
	forwardTo(f, upstream)
	f.ready(staffEmail)
	device := f.existingDevice(staffEmail, session{Device: "Mac"})
	admin, _ := f.ready(adminEmail)
	f.call("POST", "/admin/enrolment/open", firstIP, admin, `{"email":"`+staffEmail+`","lost":true}`, 204)
	f.call("GET", "/fd/approvals", otherIP, device, "", 401)
}

func TestDeviceRenewalMustBeWritten(t *testing.T) {
	f := newForwardFixture(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { writer.WriteHeader(200) }))
	t.Cleanup(upstream.Close)
	forwardTo(f, upstream)
	owner, _ := f.ready(staffEmail)
	device := f.existingDevice(staffEmail, session{Device: "Mac"})
	f.now = f.now.Add(time.Hour)
	failing := &sessionWriteFailure{store: f.gate.db, err: errors.New("store unavailable")}
	f.gate.db = failing
	f.call("GET", "/fd/approvals", otherIP, device, "", http.StatusBadGateway)
	// a conflict because a racing request just renewed the key is fine, and so is one whose rival hadn't landed yet
	f.gate.db = &racingRenewal{failing.store}
	f.call("GET", "/fd/approvals", otherIP, device, "", 200)
	f.now = f.now.Add(10 * time.Minute)
	inFlight := &conflictOnce{store: failing.store}
	f.gate.db = inFlight
	f.call("GET", "/fd/approvals", otherIP, device, "", 200)
	if inFlight.calls != 2 {
		t.Fatalf("renewal writes = %d, want a retry after the conflict", inFlight.calls)
	}
	// every attempt conflicts, but the rival lands during the last one: its renewal is enough
	f.now = f.now.Add(10 * time.Minute)
	f.gate.db = &conflictThenLand{store: failing.store, land: renewalAttempts}
	f.call("GET", "/fd/approvals", otherIP, device, "", 200)
	// every attempt conflicts and nothing lands: the request fails
	f.now = f.now.Add(10 * time.Minute)
	f.gate.db = &conflictThenLand{store: failing.store, land: renewalAttempts + 1}
	f.call("GET", "/fd/approvals", otherIP, device, "", http.StatusBadGateway)
	// a browser session's last use stays best effort
	f.now = f.now.Add(time.Hour)
	f.gate.db = &sessionWriteFailure{store: failing.store, err: errors.New("store unavailable")}
	f.call("GET", "/fd/approvals", firstIP, owner, "", 200)
}

// racingRenewal writes the renewal as if a concurrent request had, then reports the conflict that request causes.
type racingRenewal struct{ store }

func (db *racingRenewal) apply(ctx context.Context, changes ...change) error {
	if err := db.store.apply(ctx, changes...); err != nil {
		return err
	}
	return errConflict
}

// conflictOnce fails the first write with a conflict, as a transaction racing one still in flight does, and then writes.
type conflictOnce struct {
	store
	calls int
}

func (db *conflictOnce) apply(ctx context.Context, changes ...change) error {
	db.calls++
	if db.calls == 1 {
		return errConflict
	}
	return db.store.apply(ctx, changes...)
}

// conflictThenLand reports a conflict on every write; on write number land it also stores that write, as a rival
// transaction landing at that moment would.
type conflictThenLand struct {
	store
	calls, land int
}

func (db *conflictThenLand) apply(ctx context.Context, changes ...change) error {
	db.calls++
	if db.calls == db.land {
		if err := db.store.apply(ctx, changes...); err != nil {
			return err
		}
	}
	return errConflict
}
