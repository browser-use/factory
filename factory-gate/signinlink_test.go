package main

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (f *fixture) enableLinks() []byte {
	f.Helper()
	key := []byte(strings.Repeat("k", linkKeySize))
	f.gate.cfg.linkKey = key
	return key
}

func (f *fixture) linkPath(key []byte, email string, at time.Time) string {
	f.Helper()
	link, err := mintLink(key, testOrigin, email, at)
	if err != nil {
		f.Fatal(err)
	}
	parsed, err := url.Parse(link)
	if err != nil || !strings.HasPrefix(link, testOrigin+linkSignInPath+"?t=") {
		f.Fatalf("link %q", link)
	}
	return strings.TrimPrefix(parsed.Path, basePath) + "?" + parsed.RawQuery
}

func TestSignInLinkWorksLikeGoogleOnce(t *testing.T) {
	f := newFixture(t)
	key := f.enableLinks()
	path := f.linkPath(key, staffEmail, f.now)
	result := f.callHeaders("GET", path, nil, "", 302, map[string]string{"X-Real-IP": firstIP, "Sec-Fetch-Site": "none"})
	if result.Header().Get("Location") != "/auth/gate" {
		t.Fatalf("redirect %q", result.Header().Get("Location"))
	}
	cookie := responseCookie(t, result, sessionCookie)
	f.state(cookie, firstIP, "passkey_needed") // a Google-kind session: a passkey is still required
	f.call("GET", "/sessions", firstIP, cookie, "", 403)
	auth := newAuthenticator(t)
	f.passkey("register", firstIP, cookie, auth)
	f.passkey("login", firstIP, cookie, auth)
	f.state(cookie, firstIP, "ok")
	// the same link again: spent
	f.callHeaders("GET", path, nil, "", 401, map[string]string{"X-Real-IP": firstIP})
}

func TestSignInLinkRefusals(t *testing.T) {
	f := newFixture(t)
	key := f.enableLinks()
	headers := func() map[string]string { return map[string]string{"X-Real-IP": firstIP} }
	// another key
	f.callHeaders("GET", f.linkPath([]byte(strings.Repeat("x", linkKeySize)), staffEmail, f.now), nil, "", 401, headers())
	// expired, and minted too far ahead
	f.callHeaders("GET", f.linkPath(key, staffEmail, f.now.Add(-linkLifetime)), nil, "", 401, headers())
	f.callHeaders("GET", f.linkPath(key, staffEmail, f.now.Add(time.Minute)), nil, "", 401, headers())
	// not staff, and a removed staff member
	f.callHeaders("GET", f.linkPath(key, "stranger@example.com", f.now), nil, "", 403, headers())
	person, _ := load[account](t.Context(), f.gate.db, accountKey(staffEmail))
	person.value.Staff.Active = false
	update, _ := replace(person.row, person.value, time.Time{})
	if err := f.gate.db.apply(t.Context(), update); err != nil {
		t.Fatal(err)
	}
	f.callHeaders("GET", f.linkPath(key, staffEmail, f.now), nil, "", 403, headers())
	// a tampered payload: the admin's address with the member's signature
	good := f.linkPath(key, adminEmail, f.now)
	other := f.linkPath(key, staffEmail, f.now)
	f.callHeaders("GET", good[:strings.Index(good, ".")]+other[strings.Index(other, "."):], nil, "", 401, headers())
	// started by another site
	cross := headers()
	cross["Sec-Fetch-Site"] = "cross-site"
	f.callHeaders("GET", good, nil, "", 403, cross)
	// two tokens, none, junk
	f.callHeaders("GET", good+"&t=x", nil, "", 401, headers())
	f.callHeaders("GET", "/signin/link", nil, "", 401, headers())
	f.callHeaders("GET", "/signin/link?t=a.b", nil, "", 401, headers())
	// the admin's link still works after all that
	f.callHeaders("GET", good, nil, "", 302, headers())
}

func TestSignInLinkOffWithoutKey(t *testing.T) {
	f := newFixture(t)
	path := f.linkPath([]byte(strings.Repeat("k", linkKeySize)), staffEmail, f.now)
	f.callHeaders("GET", path, nil, "", 404, map[string]string{"X-Real-IP": firstIP})
}

func TestGoogleOffSendsPeopleToTheLinkPage(t *testing.T) {
	f := newFixture(t)
	f.enableLinks()
	f.gate.google = nil
	result := f.callHeaders("GET", "/signin/google?callbackUrl=%2Ffactory", nil, "", 302, map[string]string{"X-Real-IP": firstIP})
	if got := result.Header().Get("Location"); got != linkPage+"&callbackUrl=%2Ffactory" {
		t.Fatalf("redirect %q", got)
	}
}

func TestMintLinkChecksItsInput(t *testing.T) {
	key := []byte(strings.Repeat("k", linkKeySize))
	if _, err := mintLink(key, "http://factory.example.com", staffEmail, time.Now()); err == nil {
		t.Fatal("an HTTP origin was accepted")
	}
	if _, err := mintLink(key, testOrigin, "Member@Example.com", time.Now()); err == nil {
		t.Fatal("a mixed-case address was accepted")
	}
}

func TestLinkKeyFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	lock, err := openStateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := loadLinkKey(dir, false); err == nil {
		t.Fatal("minting without a key made one; only the gate makes it")
	}
	first, err := loadLinkKey(dir, true)
	if err != nil || len(first) != linkKeySize {
		t.Fatal(err)
	}
	again, err := loadLinkKey(dir, false)
	if err != nil || string(again) != string(first) {
		t.Fatal("the key changed")
	}
	if info, _ := os.Stat(filepath.Join(dir, linkKeyFile)); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	if _, err := mintFromState(dir, staffEmail); err == nil {
		t.Fatal("minted without the origin a running gate writes")
	}
	if err := writePrivate(filepath.Join(dir, originFile), []byte(testOrigin)); err != nil {
		t.Fatal(err)
	}
	link, err := mintFromState(dir, staffEmail)
	if err != nil || !strings.HasPrefix(link, testOrigin+linkSignInPath+"?t=") {
		t.Fatalf("link %q: %v", link, err)
	}
}

// slowStore moves the clock on when an account is read, as a slow store would.
type slowStore struct {
	store
	f    *fixture
	step time.Duration
}

func (db slowStore) get(ctx context.Context, id key) (row, error) {
	if id.pk == accountKey(staffEmail).pk {
		db.f.now = db.f.now.Add(db.step)
	}
	return db.store.get(ctx, id)
}

func TestSignInLinkExpiringDuringTheRequestFails(t *testing.T) {
	f := newFixture(t)
	key := f.enableLinks()
	path := f.linkPath(key, staffEmail, f.now.Add(-linkLifetime+time.Second)) // one second left
	f.gate.db = slowStore{f.gate.db, f, 2 * time.Second}
	f.callHeaders("GET", path, nil, "", 401, map[string]string{"X-Real-IP": firstIP})
}

func TestSpentLinkNonceOutlivesTheLink(t *testing.T) {
	f := newFixture(t)
	key := f.enableLinks()
	f.callHeaders("GET", f.linkPath(key, staffEmail, f.now), nil, "", 302, map[string]string{"X-Real-IP": firstIP})
	rows, err := f.gate.db.list(t.Context(), "link-nonce", "", "", 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("nonce rows %v: %v", rows, err)
	}
	if left := time.Unix(rows[0].expires, 0).Sub(f.now); left < 2*linkLifetime-time.Second {
		t.Fatalf("the spent nonce lasts only %v after the link was made", left)
	}
}
