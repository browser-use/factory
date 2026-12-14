package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

const windowLifetime = 15 * time.Minute

type staffInput struct {
	Email string `json:"email"`
	Name  string `json:"name"`
	Lost  bool   `json:"lost"`
}

func (req *request) staffTarget() (staffInput, record[account], error) {
	var input staffInput
	if err := req.decode(&input); err != nil {
		return input, record[account]{}, err
	}
	input.Email, input.Name = emailAddress(input.Email), strings.TrimSpace(input.Name)
	if input.Email == "" || len(input.Name) > 200 {
		return input, record[account]{}, rejection{http.StatusBadRequest, "invalid staff email or name"}
	}
	target, err := req.loadStaffTarget(input.Email)
	return input, target, err
}

func (req *request) loadStaffTarget(email string) (record[account], error) {
	if email == req.actor {
		return req.account, nil
	}
	return load[account](req.Context(), req.db, accountKey(email))
}

func (req *request) setPasskeyShort() error {
	var input struct {
		Email        string `json:"email"`
		CredentialID string `json:"credential_id"`
		Short        *bool  `json:"short"`
	}
	if err := req.decode(&input); err != nil {
		return err
	}
	email := emailAddress(input.Email)
	id, err := base64.RawURLEncoding.Strict().DecodeString(input.CredentialID)
	if err != nil || len(id) == 0 || email == "" || input.Short == nil {
		return rejection{http.StatusBadRequest, "email, credential_id and short are required"}
	}
	target, err := req.loadStaffTarget(email)
	if err != nil {
		return err
	}
	person := target.value
	if !person.Staff.Active {
		return rejection{http.StatusNotFound, "active staff not found"}
	}
	index := person.credentialIndex(id)
	if index < 0 {
		return rejection{http.StatusNotFound, "passkey not found"}
	}
	person.Credentials[index].Short = *input.Short
	update, err := replace(target.row, person, time.Time{})
	if err != nil {
		return err
	}
	return req.adminCommit(target, []change{update}, audit{Event: "passkey_short_changed", Subject: email,
		CredentialID: base64.RawURLEncoding.EncodeToString(id), Short: input.Short})
}

func (req *request) adminCommit(target record[account], updates []change, events ...audit) error {
	updates = append(updates, req.session.check())
	if target.key != req.account.key {
		updates = append(updates, req.account.check())
	}
	if err := req.commit(req.Context(), updates, events...); err != nil {
		return err
	}
	req.WriteHeader(http.StatusNoContent)
	return nil
}

// adminRevoke commits a change that ends every session of the person, then drops their notification devices.
func (req *request) adminRevoke(email string, target record[account], updates []change, events ...audit) error {
	if err := req.adminCommit(target, updates, events...); err != nil {
		return err
	}
	req.pushEnded(email, "", false, true)
	return nil
}

func makeAccount(email, name, addedBy string, at time.Time) account {
	if name == "" {
		name = email
	}
	return account{Staff: staff{email, name, addedBy, at, true}, Generation: token()}
}

func (req *request) addStaff() error {
	input, target, err := req.staffTarget()
	if err != nil {
		return err
	}
	if target.value.Staff.Active {
		return rejection{http.StatusConflict, "staff already active"}
	}
	update, err := replace(target.row, makeAccount(input.Email, input.Name, req.actor, req.at), time.Time{})
	if err != nil {
		return err
	}
	return req.adminCommit(target, []change{update}, audit{Event: "staff_added", Subject: input.Email})
}

func (req *request) removeStaff() error {
	input, target, err := req.staffTarget()
	if err != nil {
		return err
	}
	if !target.value.Staff.Active {
		return rejection{http.StatusNotFound, "active staff not found"}
	}
	person := target.value
	person.Staff.Active = false
	person.Credentials, person.Generation = nil, token()
	update, err := replace(target.row, person, time.Time{})
	if err != nil {
		return err
	}
	return req.adminRevoke(input.Email, target, []change{update, {key: windowKey(input.Email), remove: true}},
		append(revocationEvents(target, "staff removed"), audit{Event: "staff_removed", Subject: input.Email})...)
}

func (req *request) openWindow() error {
	input, target, err := req.staffTarget()
	if err != nil {
		return err
	}
	if input.Email == req.actor {
		return rejection{http.StatusForbidden, "cannot approve own enrolment"}
	}
	if !target.value.Staff.Active {
		return rejection{http.StatusNotFound, "active staff not found"}
	}
	value := window{input.Email, req.actor, req.at.Add(windowLifetime), input.Lost}
	update, err := write(windowKey(input.Email), value, value.Expires)
	if err != nil {
		return err
	}
	updates := []change{update}
	events := []audit{{Event: "enrolment_opened", Subject: input.Email}}
	if input.Lost {
		person := target.value
		person.Credentials, person.Generation = nil, token()
		revoked, err := replace(target.row, person, time.Time{})
		if err != nil {
			return err
		}
		updates = append(updates, revoked)
		events = append(events, revocationEvents(target, "lost passkeys")...)
		return req.adminRevoke(input.Email, target, updates, events...)
	}
	updates = append(updates, target.check())
	return req.adminCommit(target, updates, events...)
}

func revocationEvents(target record[account], reason string) []audit {
	events := []audit{{Event: "sessions_ended", Subject: target.value.Staff.Email, Reason: reason}}
	if count := len(target.value.Credentials); count > 0 {
		events = append(events, audit{Event: "passkeys_removed", Subject: target.value.Staff.Email, Reason: reason, Count: count})
	}
	return events
}

func (req *request) staffList() error {
	items, err := req.db.list(req.Context(), "staff", "", "", 0)
	if err != nil {
		return err
	}
	type passkey struct {
		ID    string `json:"credential_id"`
		Name  string `json:"name"`
		Short bool   `json:"short"`
	}
	type entry struct {
		Email    string    `json:"email"`
		Name     string    `json:"name"`
		Active   bool      `json:"active"`
		Admin    bool      `json:"admin"`
		Passkeys []passkey `json:"passkeys"`
	}
	result := []entry{}
	for _, item := range items {
		var person account
		if err := json.Unmarshal(item.data, &person); err != nil {
			return err
		}
		keys := make([]passkey, 0, len(person.Credentials))
		for _, credential := range person.Credentials {
			keys = append(keys, passkey{base64.RawURLEncoding.EncodeToString(credential.Key.ID), credential.Name, credential.Short})
		}
		staff := person.Staff
		result = append(result, entry{staff.Email, staff.Name, staff.Active, req.cfg.admins[staff.Email], keys})
	}
	return req.respond(result)
}

func (req *request) auditList() error {
	before := req.URL.Query().Get("before")
	if len(before) > 100 {
		return rejection{http.StatusBadRequest, "invalid audit cursor"}
	}
	items, err := req.db.list(req.Context(), "audit", "", before, 100)
	if err != nil {
		return err
	}
	result := []audit{}
	for _, item := range items {
		var entry audit
		if err := json.Unmarshal(item.data, &entry); err != nil {
			return err
		}
		result = append(result, entry)
	}
	return req.respond(result)
}
