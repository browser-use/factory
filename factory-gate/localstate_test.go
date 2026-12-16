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
	if _, _, err := openLocal(ctx, dir, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, signingKeyFile), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openLocal(ctx, dir, nil); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("a readable signing key was accepted: %v", err)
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
}

func TestMemoryOnlyGateKeepsNothing(t *testing.T) {
	signer, db, err := openLocal(context.Background(), "", map[string]bool{"alice@example.com": true})
	if err != nil || signer == nil || db.(*memory).path != "" {
		t.Fatalf("without -state the gate must stay in memory: %v", err)
	}
}
