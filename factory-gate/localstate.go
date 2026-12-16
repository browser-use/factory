package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"time"
)

// A local gate started with -state keeps what the Lambda keeps in DynamoDB and KMS in one directory only its user can
// read, so a restart keeps every passkey, session and staff row, and the signing key Front desk pinned:
// signing-key holds the Ed25519 seed and store.json the rows, rewritten whole (to a temporary file, then renamed) on
// every change. Rows past their expiry are dropped, as DynamoDB's TTL would drop them.
const (
	signingKeyFile = "signing-key"
	storeFile      = "store.json"
)

// storedRow is a row as store.json holds it.
type storedRow struct {
	PK, SK, Version string
	Expires         int64 `json:",omitempty"`
	Data            []byte
}

func openStateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("state directory %s must be a directory private to its user (chmod 700)", dir)
	}
	return nil
}

// loadSigningKey reads the seed in dir, making one the first time.
func loadSigningKey(dir string) (ed25519.PrivateKey, error) {
	path := filepath.Join(dir, signingKeyFile)
	if info, err := os.Lstat(path); err == nil && (!info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0) {
		return nil, fmt.Errorf("%s must be a regular file private to its user (chmod 600)", path)
	}
	seed, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		seed = make([]byte, ed25519.SeedSize)
		if _, err := rand.Read(seed); err != nil {
			return nil, err
		}
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		if _, err := file.Write(seed); err != nil {
			file.Close()
			return nil, err
		}
		if err := file.Close(); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s must hold a %d-byte Ed25519 seed", path, ed25519.SeedSize)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// loadMemory reads store.json in dir into a store that saves every change back to it.
func loadMemory(dir string, now time.Time) (*memory, error) {
	db := newMemory()
	db.path = filepath.Join(dir, storeFile)
	raw, err := os.ReadFile(db.path)
	if errors.Is(err, fs.ErrNotExist) {
		return db, nil
	}
	if err != nil {
		return nil, err
	}
	var rows []storedRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("reading %s: %w", db.path, err)
	}
	for _, item := range rows {
		if item.Expires == 0 || item.Expires > now.Unix() {
			id := key{item.PK, item.SK}
			db.rows[id] = row{key: id, version: item.Version, expires: item.Expires, data: item.Data}
		}
	}
	return db, nil
}

// save writes rows to the store's file, replacing it only once the whole file is written.
func (db *memory) save(rows map[key]row, now time.Time) error {
	stored := make([]storedRow, 0, len(rows))
	for _, item := range rows {
		if item.expires == 0 || item.expires > now.Unix() {
			stored = append(stored, storedRow{PK: item.pk, SK: item.sk, Version: item.version, Expires: item.expires, Data: item.data})
		}
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(db.path), storeFile+".*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name()) // fails harmlessly once renamed
	if _, err := file.Write(raw); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), db.path)
}

// next is the rows after changes, as a copy when the store saves to a file, so a failed save leaves the store unchanged.
func (db *memory) next(changes []change) map[key]row {
	rows := db.rows
	if db.path != "" {
		rows = maps.Clone(db.rows)
	}
	for _, update := range changes {
		if update.remove {
			delete(rows, update.key)
		}
		if update.put != nil {
			rows[update.key] = *update.put
		}
	}
	return rows
}
