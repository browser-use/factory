package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalStateSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "state")
	admins := map[string]bool{"alice@example.com": true}
	signer, db, err := openLocal(ctx, dir, admins)
	if err != nil {
		t.Fatal(err)
	}
	// alice adds a passkey; a session row expires soon and one already has
	person, err := load[account](ctx, db, accountKey("alice@example.com"))
	if err != nil || !person.value.Staff.Active {
		t.Fatalf("alice not seeded: %v %+v", err, person.value)
	}
	person.value.Credentials = append(person.value.Credentials, credential{Name: "laptop"})
	update, err := replace(person.row, person.value, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	live, _ := write(key{"session#live", "owner"}, "alice@example.com", time.Now().Add(time.Hour))
	gone, _ := write(key{"session#gone", "owner"}, "alice@example.com", time.Now().Add(-time.Minute))
	if err := db.apply(ctx, update, live, gone); err != nil {
		t.Fatal(err)
	}

	db.(*memory).lock.Close() // the first gate exits
	again, db2, err := openLocal(ctx, dir, admins)
	if err != nil {
		t.Fatal(err)
	}
	if again.publicKey() != signer.publicKey() {
		t.Fatal("the signing key changed across a restart, so Front desk's pin would break")
	}
	person, err = load[account](ctx, db2, accountKey("alice@example.com"))
	if err != nil || len(person.value.Credentials) != 1 {
		t.Fatalf("restart lost alice's passkey or reseeded her account: %v %+v", err, person.value)
	}
	if item, _ := db2.get(ctx, key{"session#live", "owner"}); item.version == "" {
		t.Fatal("restart lost a live row")
	}
	if item, _ := db2.get(ctx, key{"session#gone", "owner"}); item.version != "" {
		t.Fatal("an expired row came back")
	}
	for _, name := range []string{signingKeyFile, storeFile} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v, want mode 600", name, err, info.Mode())
		}
	}
	if info, _ := os.Stat(dir); info.Mode().Perm() != 0o700 {
		t.Fatalf("state directory mode %v, want 700", info.Mode())
	}
}

func TestLocalStateRefusesReadableFiles(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSigningKey(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, signingKeyFile), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openLocal(ctx, dir, nil); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("a readable signing key was accepted: %v", err)
	}
	if err := os.Chmod(filepath.Join(dir, signingKeyFile), 0o600); err != nil {
		t.Fatal(err)
	}
	// a second link to the key (or the store), or a symlink in place of either, is refused
	if err := os.Link(filepath.Join(dir, signingKeyFile), filepath.Join(t.TempDir(), "copy")); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSigningKey(dir); err == nil {
		t.Fatal("a hard-linked signing key was accepted")
	}
	other := filepath.Join(t.TempDir(), "store.json")
	if err := os.WriteFile(other, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(dir, storeFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := loadMemory(dir, time.Now()); err == nil {
		t.Fatal("a symlinked store was accepted")
	}
	open := filepath.Join(t.TempDir(), "open")
	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openLocal(ctx, open, nil); err == nil || !strings.Contains(err.Error(), "chmod 700") {
		t.Fatalf("a readable state directory was accepted: %v", err)
	}
}

func TestLocalStateFailedSaveChangesNothing(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "state")
	_, db, err := openLocal(ctx, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := write(key{"x", "saved"}, "z", time.Time{})
	if err := db.apply(ctx, saved); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil { // the temporary file can't be made
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if os.Geteuid() == 0 {
		t.Skip("root ignores the directory mode")
	}
	put, _ := write(key{"x", "y"}, "z", time.Time{})
	if err := db.apply(ctx, put); err == nil {
		t.Fatal("a change was accepted though it couldn't be saved")
	}
	if item, _ := db.get(ctx, key{"x", "y"}); item.version != "" {
		t.Fatal("an unsaved change is visible")
	}
	// and on disk: a restart sees the earlier change and not the failed one
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	reloaded, err := loadMemory(dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if item, _ := reloaded.get(ctx, key{"x", "saved"}); item.version == "" {
		t.Fatal("the saved change was lost")
	}
	if item, _ := reloaded.get(ctx, key{"x", "y"}); item.version != "" {
		t.Fatal("the failed change reached the file")
	}
}

func TestSaveDropsExpiredRows(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db := &memory{path: filepath.Join(dir, storeFile)}
	now := time.Now()
	live, old := key{"a", "live"}, key{"a", "old"}
	rows := map[key]row{
		live: {key: live, version: "1", expires: now.Add(time.Hour).Unix()},
		old:  {key: old, version: "1", expires: now.Add(-time.Second).Unix()},
	}
	if err := db.save(rows, now); err != nil {
		t.Fatal(err)
	}
	if _, kept := rows[old]; kept || len(rows) != 1 {
		t.Fatalf("rows after save: %v", rows)
	}
}

func TestOneGatePerStateDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	lock, err := openStateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	// flock is per open file description, so a second open in this process stands in for a second gate
	if _, err := openStateDir(dir); err == nil || !strings.Contains(err.Error(), "another factory-gate") {
		t.Fatalf("a second gate got the state directory: %v", err)
	}
	lock.Close()
	again, err := openStateDir(dir)
	if err != nil {
		t.Fatalf("the directory stayed locked after the first gate exited: %v", err)
	}
	again.Close()
	// a lock file another user could reach through a second link is refused
	if err := os.Link(filepath.Join(dir, lockFile), filepath.Join(t.TempDir(), "lock")); err != nil {
		t.Fatal(err)
	}
	if _, err := openStateDir(dir); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("a hard-linked lock file was accepted: %v", err)
	}
}

func TestMemoryOnlyGateKeepsNothing(t *testing.T) {
	signer, db, err := openLocal(context.Background(), "", map[string]bool{"alice@example.com": true})
	if err != nil || signer == nil || db.(*memory).path != "" {
		t.Fatalf("without -state the gate must stay in memory: %v", err)
	}
}

func TestOpenLocalReleasesTheLockWhenSeedingFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	dir := filepath.Join(t.TempDir(), "state")
	_, db, err := openLocal(t.Context(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.(*memory).lock.Close()
	if err := os.Chmod(dir, 0o500); err != nil { // seeding an admin can no longer save
		t.Fatal(err)
	}
	if _, _, err := openLocal(t.Context(), dir, map[string]bool{"alice@example.com": true}); err == nil {
		t.Fatal("seeding into a read-only directory succeeded")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := openStateDir(dir)
	if err != nil {
		t.Fatalf("the failed start kept the lock: %v", err)
	}
	_ = lock.Close()
}
