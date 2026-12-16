package main

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"
)

const (
	staffLifetime = 7 * 24 * time.Hour
	lastUseEvery  = 5 * time.Minute
	shortLifetime = 12 * time.Hour
	testLifetime  = 2 * time.Hour
)

func (req *request) authenticate(ctx context.Context) error {
	if err := req.loadSession(ctx); err != nil {
		return err
	}
	current := req.session.value
	if current.Kind == withPasskey && (req.address == "" || current.Address != req.address) {
		current.Kind, current.PasskeyAt = googleOnly, time.Time{}
		if current.Test {
			current.Kind = testOnly
		}
		current.LifetimeFixed = true
		update, err := replace(req.session.row, current, current.Expires)
		if err != nil {
			return err
		}
		var events []audit
		if !req.forwarding {
			events = append(events, audit{Event: "session_passkey_required", SessionID: current.ID, Reason: "address changed"})
		}
		if err := req.commit(ctx, []change{req.account.check(), update}, events...); err != nil {
			return err
		}
		req.session = record[session]{row: *update.put, value: current}
	}
	return req.touchLastUsed(ctx)
}

func (req *request) loadSession(ctx context.Context) error {
	unauthorized := rejection{http.StatusUnauthorized, "no active session"}
	token := req.sessionToken()
	value, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(value) != 32 {
		return unauthorized
	}
	id := digest(token)
	owner, err := load[string](ctx, req.db, ownerKey(id))
	if err != nil {
		return err
	}
	if owner.value == "" {
		return unauthorized
	}
	if req.session, err = load[session](ctx, req.db, sessionKey(owner.value, id)); err != nil {
		return err
	}
	if !req.at.Before(req.session.value.Expires) || (req.session.value.Test && req.cfg.environment != "staging") {
		return unauthorized
	}
	if !req.previewSessionFits() {
		return unauthorized
	}
	if req.account, err = load[account](ctx, req.db, accountKey(owner.value)); err != nil {
		return err
	}
	if !req.account.value.Staff.Active || req.account.value.Generation != req.session.value.Generation {
		return unauthorized
	}
	req.actor = owner.value
	return nil
}

// touchLastUsed records a use at most every lastUseEvery. For a browser session it is best effort; a device key's use
// also renews its expiry, so a request whose renewal can't be written fails rather than leave the key to lapse early.
// A device renewal that conflicts with a racing request reloads the key: a recent use recorded there is enough, and
// otherwise it tries again on the newer row, a few times.
func (req *request) touchLastUsed(ctx context.Context) error {
	for attempt := 1; ; attempt++ {
		err := req.writeLastUse(ctx)
		if err == nil || req.session.value.Kind != deviceKind {
			return nil
		}
		if !errors.Is(err, errConflict) {
			return err
		}
		latest, loadErr := load[session](ctx, req.db, req.session.key)
		if loadErr != nil {
			return loadErr
		}
		if latest.version == "" || latest.value.ID != req.session.value.ID || !req.at.Before(latest.value.Expires) {
			return rejection{http.StatusUnauthorized, "no active session"}
		}
		req.session = latest
		if req.at.Sub(latest.value.LastUsed) < lastUseEvery {
			return nil
		}
		if attempt == renewalAttempts {
			return err
		}
		time.Sleep(time.Duration(attempt) * 50 * time.Millisecond)
	}
}

const renewalAttempts = 3

func (req *request) writeLastUse(ctx context.Context) error {
	current := req.session.value
	if !current.LastUsed.IsZero() && req.at.Sub(current.LastUsed) < lastUseEvery {
		return nil
	}
	current.LastUsed = req.at
	updates := []change{}
	if current.Kind == deviceKind {
		current.Expires = deviceExpiry(current, req.at)
		owner, err := write(ownerKey(current.ID), current.Email, current.Expires)
		if err != nil {
			return err
		}
		updates = append(updates, owner)
	}
	update, err := replace(req.session.row, current, current.Expires)
	if err == nil {
		err = req.db.apply(ctx, append(updates, update)...)
	}
	if err == nil {
		req.session = record[session]{row: *update.put, value: current}
	}
	return err
}

func (req *request) verified() bool {
	return req.session.value.Kind == withPasskey || (req.preview && req.session.value.Kind == previewKind)
}

func (req *request) freshTouch() bool {
	return req.verified() && !req.at.Before(req.session.value.PasskeyAt) && req.at.Sub(req.session.value.PasskeyAt) < touchLifetime
}

func (req *request) sessionInfo() error {
	state := "passkey_needed"
	if req.verified() {
		state = "ok"
	}
	hasPasskey := len(req.account.value.Credentials) != 0
	canRegister := false
	if !hasPasskey {
		_, err := req.registrationPermission()
		if err != nil {
			var denied rejection
			if !errors.As(err, &denied) {
				return err
			}
		} else {
			canRegister = true
		}
	}
	return req.respond(struct {
		Email           string    `json:"email"`
		Name            string    `json:"name"`
		Admin           bool      `json:"admin"`
		State           string    `json:"state"`
		Expires         time.Time `json:"expires"`
		HasPasskey      bool      `json:"has_passkey"`
		CanRegister     bool      `json:"can_register"`
		EnrolmentClosed bool      `json:"enrolment_closed"`
		Google          bool      `json:"google"` // false: a first sign-in uses a one-time link (signinlink.go)
	}{req.actor, req.account.value.Staff.Name, req.cfg.admins[req.actor], state, req.session.value.Expires, hasPasskey, canRegister,
		!req.at.Before(req.cfg.deadline), req.google != nil})
}

type sessionSummary struct {
	ID              string    `json:"id"`
	Created         time.Time `json:"created"`
	Expires         time.Time `json:"expires"`
	LifetimeSeconds int64     `json:"lifetime_seconds"`
	PasskeyAt       time.Time `json:"passkey_at"`
	LastUsed        time.Time `json:"last_used"`
	Address         string    `json:"address"`
	Country         string    `json:"country"`
	City            string    `json:"city"`
	UserAgent       string    `json:"user_agent"`
	Kind            string    `json:"kind"`
	Device          string    `json:"device,omitempty"`
	Phone           bool      `json:"phone,omitempty"` // a phone key (phone.go)
	App             string    `json:"app,omitempty"`
}

func (req *request) liveSessions(email, generation string, limit int) ([]sessionSummary, error) {
	items, err := req.db.list(req.Context(), "staff#"+email, "session#", "", limit)
	if err != nil {
		return nil, err
	}
	result := []sessionSummary{}
	for _, item := range items {
		var value session
		if err := json.Unmarshal(item.data, &value); err != nil {
			return nil, err
		}
		if value.Generation == generation && req.at.Before(value.Expires) {
			result = append(result, sessionSummary{
				ID: value.ID, Created: value.Created, Expires: value.Expires,
				LifetimeSeconds: int64(value.Expires.Sub(value.Created) / time.Second),
				PasskeyAt:       value.PasskeyAt, LastUsed: value.LastUsed, Address: value.Address,
				Country: value.Country, City: value.City, UserAgent: value.Agent, Kind: value.Kind,
				Device: value.Device, Phone: value.Phone, App: value.App,
			})
		}
	}
	return result, nil
}

func (req *request) sessions() error {
	items, err := req.liveSessions(req.actor, req.account.value.Generation, 0)
	if err != nil {
		return err
	}
	type ownSummary struct {
		sessionSummary
		PasskeyAt time.Time `json:"passkey_at,omitzero"`
		Current   bool      `json:"current"`
	}
	result := make([]ownSummary, 0, len(items))
	for _, item := range items {
		result = append(result, ownSummary{item, item.PasskeyAt, req.session.value.ID == item.ID})
	}
	return req.respond(result)
}

func (req *request) adminSessions() error {
	// Bound the read to 200 staff rows and 50 session rows per active staff member, before filtering.
	const staffLimit, sessionLimit = 200, 50
	items, err := req.db.list(req.Context(), "staff", "", "", staffLimit)
	if err != nil {
		return err
	}
	type entry struct {
		Email    string           `json:"email"`
		Name     string           `json:"name"`
		Sessions []sessionSummary `json:"sessions"`
	}
	result := []entry{}
	for _, item := range items {
		var person account
		if err := json.Unmarshal(item.data, &person); err != nil {
			return err
		}
		if !person.Staff.Active {
			continue
		}
		sessions, err := req.liveSessions(person.Staff.Email, person.Generation, sessionLimit)
		if err != nil {
			return err
		}
		result = append(result, entry{person.Staff.Email, person.Staff.Name, sessions})
	}
	slices.SortFunc(result, func(left, right entry) int { return cmp.Compare(left.Email, right.Email) })
	return req.respond(result)
}

func (req *request) endSession() error {
	var body struct {
		ID string `json:"id"`
	}
	if err := req.decode(&body); err != nil {
		return err
	}
	if _, err := hex.DecodeString(body.ID); err != nil || len(body.ID) != 64 {
		return rejection{http.StatusBadRequest, "invalid session id"}
	}
	if body.ID == req.session.value.ID {
		return req.signout()
	}
	item, err := load[session](req.Context(), req.db, sessionKey(req.actor, body.ID))
	if err != nil {
		return err
	}
	if item.value.Generation != req.account.value.Generation || !req.at.Before(item.value.Expires) {
		return rejection{http.StatusNotFound, "session not found"}
	}
	return req.revokeSession(item, req.session.check())
}

func (req *request) signout() error {
	return req.revokeSession(req.session)
}

func (req *request) revokeSession(item record[session], checks ...change) error {
	checks = append(checks, req.account.check(), item.delete(), change{key: ownerKey(item.value.ID), remove: true})
	if err := req.commit(req.Context(), checks, audit{Event: "session_ended", Subject: req.actor, SessionID: item.value.ID}); err != nil {
		return err
	}
	req.pushEnded(item.value.Email, item.value.ID, item.value.Test, false)
	if item.value.ID == req.session.value.ID {
		setSessionCookie(req.ResponseWriter, "", time.Time{}, -1)
	}
	req.WriteHeader(http.StatusNoContent)
	return nil
}
