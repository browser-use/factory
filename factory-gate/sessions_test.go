package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

type sessionWriteFailure struct {
	store
	err     error
	writes  int
	changes []change
}

func (db *sessionWriteFailure) apply(_ context.Context, changes ...change) error {
	db.writes++
	db.changes = changes
	return db.err
}

func checkSessionLastUseWriteFailure(t *testing.T) {
	f := newFixture(t)
	cookie := f.signIn(staffEmail)
	stored, err := f.gate.db.get(t.Context(), sessionKey(staffEmail, digest(cookie.Value)))
	if err != nil {
		t.Fatal(err)
	}
	for _, failure := range []error{errConflict, errors.New("store unavailable")} {
		db := &sessionWriteFailure{store: f.gate.db, err: failure}
		f.gate.db = db
		f.call(http.MethodGet, "/session", firstIP, cookie, "", http.StatusOK)
		if db.writes != 1 || len(db.changes) != 1 {
			t.Fatalf("%v: got %d write calls and %d changes in last call, want one write with one change", failure, db.writes, len(db.changes))
		}
		update := db.changes[0]
		if update.key != stored.key || update.put == nil || update.expect == nil || *update.expect != stored.version {
			t.Fatalf("%v: last use was not a conditional update of the loaded session", failure)
		}
		f.gate.db = db.store
	}
}

func checkSessionLastUse(t *testing.T) {
	f := newFixture(t)
	cookie := f.signIn(staffEmail)
	id := digest(cookie.Value)
	loadSession := func() record[session] {
		t.Helper()
		item, err := load[session](t.Context(), f.gate.db, sessionKey(staffEmail, id))
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	loadOwner := func() record[string] {
		t.Helper()
		item, err := load[string](t.Context(), f.gate.db, ownerKey(id))
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	initial, owner := loadSession(), loadOwner()
	f.now = f.now.Add(time.Minute)
	firstUse := f.now
	f.call(http.MethodGet, "/session", firstIP, cookie, "", http.StatusOK)
	first := loadSession()
	if first.version == initial.version {
		t.Fatal("first use did not write the session")
	}
	f.now = firstUse.Add(5*time.Minute - time.Second)
	f.call(http.MethodGet, "/session", firstIP, cookie, "", http.StatusOK)
	if got := loadSession(); !reflect.DeepEqual(got, first) {
		t.Fatal("session was written again inside the five-minute window")
	}
	f.now = firstUse.Add(5 * time.Minute)
	f.call(http.MethodGet, "/session", firstIP, cookie, "", http.StatusOK)
	later := loadSession()
	if later.version == first.version {
		t.Fatal("session was not written after five minutes")
	}
	for _, item := range []struct {
		stored record[session]
		used   time.Time
	}{{first, firstUse}, {later, f.now}} {
		var data map[string]json.RawMessage
		if err := json.Unmarshal(item.stored.data, &data); err != nil {
			t.Fatal(err)
		}
		if string(data["LastUsed"]) != string(toJSON(t, item.used)) {
			t.Fatalf("LastUsed = %s, want %s", data["LastUsed"], item.used)
		}
		var original map[string]json.RawMessage
		if err := json.Unmarshal(initial.data, &original); err != nil {
			t.Fatal(err)
		}
		delete(data, "LastUsed")
		delete(original, "LastUsed")
		if !reflect.DeepEqual(data, original) || item.stored.expires != initial.expires || !reflect.DeepEqual(loadOwner(), owner) {
			t.Fatal("last-use update changed other session data or its owner row")
		}
	}
	auth := newAuthenticator(t)
	f.passkey("register", firstIP, cookie, auth)
	f.passkey("login", firstIP, cookie, auth)
	result := f.call(http.MethodGet, "/sessions", firstIP, cookie, "", http.StatusOK)
	if !strings.Contains(result.Body.String(), `"last_used":`+string(toJSON(t, f.now))) {
		t.Fatalf("last use missing from own sessions: %s", result.Body)
	}
}

func checkAdminSessions(t *testing.T) {
	f := newFixture(t)
	member, _ := f.ready(staffEmail)
	admin, _ := f.ready(adminEmail)
	for _, state := range []string{"expired", "old-generation", "inactive"} {
		email := staffEmail
		if state == "inactive" {
			email = "inactive@example.com"
			person := makeAccount(email, "Inactive", adminEmail, f.now)
			person.Staff.Active = false
			seed, err := write(accountKey(email), person, time.Time{})
			if err != nil {
				t.Fatal(err)
			}
			if err := f.gate.db.apply(t.Context(), seed); err != nil {
				t.Fatal(err)
			}
		}
		person, err := load[account](t.Context(), f.gate.db, accountKey(email))
		if err != nil {
			t.Fatal(err)
		}
		value := session{ID: digest(state), Email: email, Generation: person.value.Generation, Expires: f.now.Add(time.Hour)}
		if state == "expired" {
			value.Expires = f.now
		}
		if state == "old-generation" {
			value.Generation = "old"
		}
		seed, err := write(sessionKey(email, value.ID), value, value.Expires)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.gate.db.apply(t.Context(), seed); err != nil {
			t.Fatal(err)
		}
	}
	const path = "/admin/sessions"
	before, err := f.gate.db.list(t.Context(), "audit", "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	result := f.call(http.MethodGet, path, firstIP, admin, "", http.StatusOK)
	var groups []struct {
		Email    string                       `json:"email"`
		Name     string                       `json:"name"`
		Sessions []map[string]json.RawMessage `json:"sessions"`
	}
	if err := json.Unmarshal(result.Body.Bytes(), &groups); err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 {
		t.Fatalf("want two staff groups: %s", result.Body)
	}
	for index, email := range []string{adminEmail, staffEmail} {
		group := groups[index]
		cookie := []*http.Cookie{admin, member}[index]
		if group.Email != email || group.Name != "Name of "+email || len(group.Sessions) != 1 {
			t.Fatalf("unexpected staff group: %+v", group)
		}
		session := group.Sessions[0]
		if len(session) != 11 || string(session["id"]) != string(toJSON(t, digest(cookie.Value))) ||
			string(session["last_used"]) != string(toJSON(t, f.now)) || strings.Contains(result.Body.String(), cookie.Value) {
			t.Fatalf("unexpected session summary: %s", result.Body)
		}
	}
	after, err := f.gate.db.list(t.Context(), "audit", "", "", 0)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("admin session read changed audit rows: %v", err)
	}
	checkForbidden := func(cookie *http.Cookie, reason string) {
		t.Helper()
		result := f.call(http.MethodGet, path, firstIP, cookie, "", http.StatusForbidden)
		if strings.TrimSpace(result.Body.String()) != reason {
			t.Fatalf("got %q, want %q", result.Body, reason)
		}
	}
	checkForbidden(member, "admin and fresh passkey touch required")
	checkForbidden(f.signIn(adminEmail), "passkey needed")
	f.now = f.now.Add(5 * time.Minute)
	checkForbidden(admin, "admin and fresh passkey touch required")
}
