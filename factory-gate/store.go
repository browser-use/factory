package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
)

type staff struct {
	Email, Name, AddedBy string
	AddedAt              time.Time
	Active               bool
}

type credential struct {
	Key               webauthn.Credential
	Name              string
	Created, LastUsed time.Time
	Short             bool `json:"short"`
}

type account struct {
	Staff       staff
	Generation  string
	Credentials []credential
}

func (person account) credentialIndex(id []byte) int {
	return slices.IndexFunc(person.Credentials, func(item credential) bool { return bytes.Equal(item.Key.ID, id) })
}

func (person account) useCredential(result webauthn.Credential, at time.Time) int {
	index := person.credentialIndex(result.ID)
	if index >= 0 {
		person.Credentials[index].Key, person.Credentials[index].LastUsed = result, at
	}
	return index
}

type session struct {
	ID, Email, Generation         string
	Created, Expires, PasskeyAt   time.Time
	LastUsed                      time.Time `json:",omitzero"`
	SignInAddress, Address, Agent string
	Country, City                 string
	Kind                          string
	Device                        string `json:",omitempty"` // a device key's name, as the Mac or phone gave it
	Phone                         bool   `json:",omitempty"` // a phone key (phone.go)
	App                           string `json:"app,omitempty"`
	AnswerKey                     string `json:",omitempty"` // a phone key's answer key (phone.go)
	LifetimeFixed                 bool   `json:",omitempty"`
	Test                          bool   `json:",omitempty"`
	Preview                       bool   `json:",omitempty"` // a factory-test session signed in on a branch preview (preview.go)
}

type window struct {
	Email, OpenedBy string
	Expires         time.Time
	Lost            bool
}

type audit struct {
	ID             string    `json:"id"`
	At             time.Time `json:"at"`
	Event          string    `json:"event"`
	Actor          string    `json:"actor,omitempty"`
	Subject        string    `json:"subject,omitempty"`
	SessionID      string    `json:"session_id,omitempty"`
	Address        string    `json:"address,omitempty"`
	Reason         string    `json:"reason,omitempty"`
	GoogleAuthTime int64     `json:"google_auth_time,omitempty"`
	Count          int       `json:"count,omitempty"`
	CredentialID   string    `json:"credential_id,omitempty"`
	Short          *bool     `json:"short,omitempty"`
}

type key struct{ pk, sk string }

func accountKey(email string) key { return key{"staff", email} }
func ownerKey(id string) key      { return key{"session#" + id, "owner"} }
func sessionKey(email, id string) key {
	return key{"staff#" + email, "session#" + id}
}
func windowKey(email string) key { return key{"staff#" + email, "window"} }

type row struct {
	key
	version string
	expires int64
	data    []byte
}

type change struct {
	key
	expect *string
	put    *row
	remove bool
}

var errConflict = errors.New("store state changed")

type store interface {
	get(context.Context, key) (row, error)
	list(ctx context.Context, partition, prefix, before string, limit int) ([]row, error)
	apply(context.Context, ...change) error
}

type record[T any] struct {
	row
	value T
}

func load[T any](ctx context.Context, db store, id key) (record[T], error) {
	item, err := db.get(ctx, id)
	result := record[T]{row: item}
	if err == nil && item.version != "" {
		err = json.Unmarshal(item.data, &result.value)
	}
	return result, err
}

func (item row) check() change { return change{key: item.key, expect: &item.version} }

func (item row) delete() change {
	return change{key: item.key, expect: &item.version, remove: true}
}

func write(id key, value any, expires time.Time) (change, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return change{}, err
	}
	item := row{key: id, version: token(), data: data}
	if !expires.IsZero() {
		item.expires = expires.Unix()
		if expires.Nanosecond() != 0 {
			item.expires++
		}
	}
	return change{key: id, put: &item}, nil
}

func replace(item row, value any, expires time.Time) (change, error) {
	update, err := write(item.key, value, expires)
	update.expect = &item.version
	return update, err
}

type memory struct {
	mu   sync.RWMutex
	rows map[key]row
	path string   // the file every change is saved to (localstate.go); empty keeps the rows in memory only
	lock *os.File // holds the state directory's lock while the store is in use
}

func newMemory() *memory { return &memory{rows: make(map[key]row)} }

func (db *memory) get(_ context.Context, id key) (row, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	item := db.rows[id]
	item.key = id
	return item, nil
}

func (db *memory) list(_ context.Context, partition, prefix, before string, limit int) ([]row, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	var items []row
	for _, item := range db.rows {
		if item.pk == partition && strings.HasPrefix(item.sk, prefix) && (before == "" || item.sk < before) {
			items = append(items, item)
		}
	}
	slices.SortFunc(items, func(left, right row) int { return cmp.Compare(right.sk, left.sk) })
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func (db *memory) apply(_ context.Context, changes ...change) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	for _, update := range changes {
		if update.expect != nil && db.rows[update.key].version != *update.expect {
			return errConflict
		}
	}
	rows := db.next(changes)
	if db.path != "" {
		if err := db.save(rows, time.Now()); err != nil {
			return err
		}
	}
	db.rows = rows
	return nil
}
