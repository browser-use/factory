package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// A local gate started with -state keeps what the Lambda keeps in DynamoDB and KMS in one directory only its user can
// read, so a restart keeps every passkey, session and staff row, and the signing key Front desk pinned:
// signing-key holds the Ed25519 seed and store.json the rows, rewritten whole (to a temporary file, synced, then renamed)
// on every change. Rows past their expiry are dropped when the file is read or written, as DynamoDB's TTL drops them.
// One gate at a time: it holds an exclusive lock on the directory's lock file while it runs, since a second process
// with its own copy of the rows would undo the first one's changes and spend its one-time values again.
// The directory and every file in it must be owned by the gate's user, with no group or other permissions, and the
// files must be plain files with one link; files are checked on the open descriptor, so a swap after the check is read
// as the checked file or not at all.
const (
	signingKeyFile = "signing-key"
	storeFile      = "store.json"
	lockFile       = "lock"
)

// storedRow is a row as store.json holds it.
type storedRow struct {
	PK, SK, Version string
	Expires         int64 `json:",omitempty"`
	Data            []byte
}

// openStateDir makes dir if needed, checks it is private to this user, and locks it: the lock lasts until the returned
// file is closed, which a gate leaves to its exit.
func openStateDir(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || !privateTo(info) {
		return nil, fmt.Errorf("state directory %s must be a directory owned by this user with no group or other access (chmod 700)", dir)
	}
	path := filepath.Join(dir, lockFile)
	lock, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600) //nolint:gosec // In the operator's -state directory.
	if err != nil {
		return nil, err
	}
	if err := checkPrivate(lock, path); err != nil {
		_ = lock.Close()
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("another factory-gate is using %s: %w", dir, err)
	}
	return lock, nil
}

func privateTo(info fs.FileInfo) bool {
	owner, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(owner.Uid) == os.Geteuid() && info.Mode().Perm()&0o077 == 0
}

// readPrivate reads path, which must be a plain file with one link, owned by this user with no group or other access.
func readPrivate(path string) ([]byte, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0) //nolint:gosec // A file in the operator's -state directory.
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	if err := checkPrivate(file, path); err != nil {
		return nil, err
	}
	return io.ReadAll(file)
}

// checkPrivate checks the open file is a plain file with one link, owned by this user with no group or other access.
func checkPrivate(file *os.File, path string) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	links, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || !privateTo(info) || !ok || links.Nlink != 1 {
		return fmt.Errorf("%s must be a plain file owned by this user with no group or other access (chmod 600)", path)
	}
	return nil
}

// writePrivate replaces path with data: a temporary file is written and synced, renamed over path, and the directory
// synced, so a crash leaves the old file or the new one, never part of one. Once the rename is done the new file is in
// place, so a failure to sync the directory after it is logged, not returned: returning it would report as failed a
// change a restart would load.
func writePrivate(path string, data []byte) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, filepath.Base(path)+".*") // mode 600
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }() // fails harmlessly once renamed
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	handle, err := os.Open(dir) //nolint:gosec // The operator's -state directory.
	if err == nil {
		err = handle.Sync()
		_ = handle.Close()
	}
	if err != nil {
		slog.Warn("state directory not synced after a write", "path", path, "error", err)
	}
	return nil
}

// loadSigningKey reads the seed in dir, making one the first time.
func loadSigningKey(dir string) (ed25519.PrivateKey, error) {
	seed, err := loadSecret(filepath.Join(dir, signingKeyFile), ed25519.SeedSize, true)
	if err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// loadSecret reads the size random bytes at path, making them first if create.
func loadSecret(path string, size int, create bool) ([]byte, error) {
	secret, err := readPrivate(path)
	if errors.Is(err, fs.ErrNotExist) && create {
		secret = make([]byte, size)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
		if err := writePrivate(path, secret); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if len(secret) != size {
		return nil, fmt.Errorf("%s must hold %d bytes", path, size)
	}
	return secret, nil
}

// loadMemory reads store.json in dir into a store that saves every change back to it.
func loadMemory(dir string, now time.Time) (*memory, error) {
	db := newMemory()
	db.path = filepath.Join(dir, storeFile)
	raw, err := readPrivate(db.path)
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

// save writes rows to the store's file, dropping expired ones from rows too, so a long-running gate doesn't keep them.
func (db *memory) save(rows map[key]row, now time.Time) error {
	stored := make([]storedRow, 0, len(rows))
	for id, item := range rows {
		if item.expires != 0 && item.expires <= now.Unix() {
			delete(rows, id)
			continue
		}
		stored = append(stored, storedRow{PK: item.pk, SK: item.sk, Version: item.version, Expires: item.expires, Data: item.data})
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	return writePrivate(db.path, raw)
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
