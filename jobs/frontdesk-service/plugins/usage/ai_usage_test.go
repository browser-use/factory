package usage

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testRouterKey = "router-key-must-not-leak"

// fakeRouter answers like the account router's /admin/usage, with its key check, and counts reads.
func fakeRouter(t *testing.T, body string, reads *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testRouterKey {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		reads.Add(1)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func usageServer(url string, key func(context.Context) (string, error)) *Accounts {
	var router AccountRouter
	if key != nil {
		router.Read = (RouterSource{URL: url, Key: key}).Reader(fixtureCalendar)
	}
	return NewAccounts(router, testAccountHTTP())
}

func getUsage(t *testing.T, s *Accounts) (*httptest.ResponseRecorder, AIUsage) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.GetUsage(rec, httptest.NewRequest(http.MethodGet, "/ai-usage?as=owner", nil))
	var got AIUsage
	if rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("answer %s: %v", rec.Body, err)
		}
	}
	return rec, got
}

func TestAIUsageKeepsOnlyTheUsageAndUnknownStaysUnknown(t *testing.T) {
	// the router's answer carries more than the page needs, including a credential-looking field; none of it may pass
	body := `{"generated_at":1794225063,"running":true,"accounts":[
	 {"id":"acc_1","name":"account-a","provider":"claude","priority":1,"disabled":false,"token":"secret-token","details":{"plan":"max"},
	  "windows":[{"label":"Weekly","remaining_percent":54,"reset_at":1794300000,"stale":false,"observed_at":1},
	             {"label":"Fable weekly","remaining_percent":null,"reset_at":0,"stale":false}]},
	 {"name":"account-b","provider":"codex","windows":[]},
	 {"name":"account-c","provider":"codex","windows":[{"label":"Weekly","remaining_percent":null,"reset_at":0,"stale":false}]},
	 {"name":"account-d","provider":"codex","windows":[{"label":"Weekly","remaining_percent":12,"reset_at":1794300000,"stale":true}]}]}`
	var reads atomic.Int32
	router := fakeRouter(t, body, &reads)
	s := usageServer(router.URL, func(context.Context) (string, error) { return testRouterKey, nil })
	rec, got := getUsage(t, s)
	if rec.Code != 200 {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}
	raw := rec.Body.String()
	for _, leak := range []string{testRouterKey, "secret-token", "plan", "observed_at", "running"} {
		if strings.Contains(raw, leak) {
			t.Errorf("the answer carries %q: %s", leak, raw)
		}
	}
	if len(got.Accounts) != 4 || got.Accounts[0].Name != "account-a" || got.Accounts[0].Provider != "claude" {
		t.Fatalf("accounts %+v", got.Accounts)
	}
	w := got.Accounts[0].Windows
	// only the weekly limit passes; the per-model one stays off
	if len(w) != 1 || w[0].Remaining == nil || *w[0].Remaining != 54 || w[0].ResetAt == nil || *w[0].ResetAt != 1794300000 {
		t.Fatalf("known window %+v", w)
	}
	if u := got.Accounts[2].Windows; len(u) != 1 || u[0].Remaining != nil || u[0].ResetAt != nil {
		t.Errorf("an unknown window became known: %+v", u)
	}
	if st := got.Accounts[3].Windows; len(st) != 1 || !st[0].Stale {
		t.Errorf("a stale window lost its flag: %+v", st)
	}
	if got.Accounts[1].Windows == nil {
		t.Errorf("an account without windows must list none, not null")
	}
	if got.AsOf.Unix() != 1794225063 {
		t.Errorf("as_of %v", got.AsOf)
	}

	// a second ask within aiUsageFresh is the same read
	getUsage(t, s)
	if n := reads.Load(); n != 1 {
		t.Errorf("router read %d times within %v", n, aiUsageFresh)
	}
}

func TestAIUsageRefusesWithoutLeakingTheKey(t *testing.T) {
	var reads atomic.Int32
	router := fakeRouter(t, `{}`, &reads)
	for name, key := range map[string]func(context.Context) (string, error){
		"wrong key":  func(context.Context) (string, error) { return "wrong-" + testRouterKey, nil },
		"no key":     func(context.Context) (string, error) { return "", errors.New("router key unavailable") },
		"no service": nil,
	} {
		rec, _ := getUsage(t, usageServer(router.URL, key))
		if rec.Code != 503 || strings.Contains(rec.Body.String(), testRouterKey) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestRouterKeyNeverPutsItsOutputInTheError(t *testing.T) {
	// a router key command that prints a key and then fails: the error must not carry what it printed
	cmd := filepath.Join(t.TempDir(), "router-key")
	if err := os.WriteFile(cmd, []byte("#!/bin/sh\necho "+testRouterKey+"\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := RouterKey(cmd)(context.Background())
	if err == nil || key != "" || strings.Contains(err.Error(), testRouterKey) {
		t.Fatalf("key %q err %v", key, err)
	}
}

// One ask at a time and at most one per aiUsageFresh, failures included; a failed or incomplete answer keeps the last
// good read and its as_of.
func TestAIUsageAsksAtMostOncePerWindow(t *testing.T) {
	answer := `{"generated_at":1794225063,"accounts":[{"name":"real","provider":"claude","windows":[]}]}`
	var reads atomic.Int32
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads.Add(1)
		time.Sleep(20 * time.Millisecond)
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(router.Close)
	src := RouterSource{URL: router.URL, Key: func(context.Context) (string, error) { return testRouterKey, nil }}
	read := src.Reader(fixtureCalendar)
	var m aiUsageMemo
	now := time.Unix(1794225063, 0)

	// many first asks at once: one read
	done := make(chan error, 8)
	for range 8 {
		go func() { _, err := m.get(context.Background(), read, now); done <- err }()
	}
	for range 8 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if n := reads.Load(); n != 1 {
		t.Fatalf("%d reads for 8 first asks", n)
	}

	// an incomplete answer is not a read: the last good one and its time stay, and no new ask within the window
	answer = `{}`
	u, err := m.get(context.Background(), read, now.Add(aiUsageFresh))
	if err != nil || len(u.Accounts) != 1 || u.Accounts[0].Name != "real" || u.AsOf.Unix() != 1794225063 {
		t.Fatalf("after an incomplete answer: %+v %v", u, err)
	}
	m.get(context.Background(), read, now.Add(aiUsageFresh+time.Second))
	if n := reads.Load(); n != 2 {
		t.Fatalf("%d reads after a failed ask within the window", n)
	}

	// while a refresh is slow, a reader still gets the last good read at once
	slow := make(chan struct{})
	go m.get(context.Background(), func(context.Context) (AIUsage, error) { <-slow; return AIUsage{}, errAIUsage }, now.Add(3*aiUsageFresh))
	time.Sleep(20 * time.Millisecond)
	got := make(chan AIUsage, 1)
	go func() { u, _ := m.get(context.Background(), read, now.Add(3*aiUsageFresh)); got <- u }()
	select {
	case u := <-got:
		if len(u.Accounts) != 1 {
			t.Fatalf("reader during a slow refresh got %+v", u)
		}
	case <-time.After(time.Second):
		t.Fatal("a reader waited for a slow refresh although a good read was kept")
	}
	close(slow)

	// with nothing good yet, a failure is an error, and it is not asked again within the window
	var empty aiUsageMemo
	if _, err := empty.get(context.Background(), read, now); err == nil {
		t.Fatal("no good read yet, but no error")
	}
	empty.get(context.Background(), read, now.Add(time.Second))
	if n := reads.Load(); n != 3 {
		t.Fatalf("%d reads: a failed first ask was retried within the window", n)
	}
}

func TestAIUsagePoolsCarryOnlyTheWeeklyAverageResetAndCount(t *testing.T) {
	body := `{"generated_at":1794225063,"accounts":[
	 {"name":"c1","provider":"claude","disabled":false,"windows":[
	  {"label":"5-hour","remaining_percent":2,"reset_at":1794230000,"stale":false},
	  {"label":"Weekly","remaining_percent":40,"reset_at":1794618000,"stale":false}]},
	 {"name":"c2","provider":"claude","disabled":false,"windows":[{"label":"Weekly","remaining_percent":50,"reset_at":1794700000,"stale":false}]},
	 {"name":"c3","provider":"claude","disabled":false,"windows":[{"label":"Weekly","remaining_percent":null,"reset_at":1794300000,"stale":true}]}],
	 "pool_estimates":[
	 {"provider":"claude","accounts_included":2,"accounts_excluded":1,"status":"estimated","detail":"x","includes_reserve":true,
	  "next_reset_at":1794230000,"estimated_seconds_remaining":15000,"estimated_exhaustion_at":1794240063,
	  "pooled_remaining_percent":[{"label":"Weekly","remaining_percent":45},{"label":"5-hour","remaining_percent":null}]},
	 {"provider":"codex","accounts_included":null,"status":"insufficient_history","next_reset_at":null,"estimated_seconds_remaining":null}]}`
	var reads atomic.Int32
	s := usageServer(fakeRouter(t, body, &reads).URL, func(context.Context) (string, error) { return testRouterKey, nil })
	rec, got := getUsage(t, s)
	if rec.Code != 200 {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}
	for _, extra := range []string{"accounts_excluded", "includes_reserve", "detail", "status", "estimated", "runway", "5-hour"} {
		if strings.Contains(rec.Body.String(), extra) {
			t.Errorf("the answer carries %q: %s", extra, rec.Body)
		}
	}
	if len(got.Pools) != 2 {
		t.Fatalf("pools %+v", got.Pools)
	}
	c, x := got.Pools[0], got.Pools[1]
	// the reset is the earliest fresh weekly one of the accounts, never the router's estimate's
	if c.Provider != "claude" || c.Accounts == nil || *c.Accounts != 2 || c.NextResetAt == nil || *c.NextResetAt != 1794618000 {
		t.Fatalf("claude pool %+v", c)
	}
	if len(c.Windows) != 1 || c.Windows[0].Remaining == nil || *c.Windows[0].Remaining != 45 {
		t.Fatalf("claude windows %+v", c.Windows)
	}
	// no accounts and no pooled windows yet: no reset, and an unknown count stays unknown
	if x.Provider != "codex" || x.Accounts != nil || x.NextResetAt != nil || len(x.Windows) != 0 {
		t.Fatalf("codex pool %+v", x)
	}
}

func TestAIUsageCarriesSignInLastCheckAndResets(t *testing.T) {
	body := `{"generated_at":1795673299,"accounts":[
	 {"name":"codex-a","provider":"codex","disabled":false,"refresh_disabled":false,"details":{"observed_at":1795673297,"plan":"pro"},
	  "resets":{"automatic_redemption":true,"available":3,"next_expiry_at":1796069626,"observed_at":1795673298},
	  "windows":[{"label":"Weekly","remaining_percent":59,"reset_at":1796000000,"stale":false,"observed_at":1795673290}]},
	 {"name":"codex-b","provider":"codex","disabled":true,"details":null,
	  "resets":{"available":null,"next_expiry_at":null},
	  "windows":[{"label":"Weekly","remaining_percent":null,"reset_at":0,"stale":true,"observed_at":1794287393}]},
	 {"name":"claude-a","provider":"claude","disabled":false,"refresh_disabled":true,"windows":[]},
	 {"name":"claude-old","provider":"claude","windows":[]}]}`
	var reads atomic.Int32
	router := fakeRouter(t, body, &reads)
	rec, got := getUsage(t, usageServer(router.URL, func(context.Context) (string, error) { return testRouterKey, nil }))
	if rec.Code != 200 || len(got.Accounts) != 4 {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}
	a, b, c, old := got.Accounts[0], got.Accounts[1], got.Accounts[2], got.Accounts[3]
	state := func(s *string) string {
		if s == nil {
			return "null"
		}
		return *s
	}
	// a router answer without the disabled flag says nothing about the sign-in: unknown, not signed in
	if state(a.SignIn) != "signed_in" || state(b.SignIn) != "reconnect" || state(c.SignIn) != "reconnect" || old.SignIn != nil {
		t.Errorf("sign-in %s %s %s %s", state(a.SignIn), state(b.SignIn), state(c.SignIn), state(old.SignIn))
	}
	if a.ResetsLeft == nil || *a.ResetsLeft != 3 || a.ResetsExpireAt == nil || *a.ResetsExpireAt != 1796069626 {
		t.Errorf("resets %+v", a)
	}
	if b.ResetsLeft != nil || b.ResetsExpireAt != nil || c.ResetsLeft != nil {
		t.Errorf("unknown resets became known: %+v %+v", b, c)
	}
	// the newest read of the account: its details here, its window when it has no details, none when it has neither
	if a.CheckedAt == nil || *a.CheckedAt != 1795673297 || b.CheckedAt == nil || *b.CheckedAt != 1794287393 || c.CheckedAt != nil {
		t.Errorf("checked_at %v %v %v", a.CheckedAt, b.CheckedAt, c.CheckedAt)
	}
	if strings.Contains(rec.Body.String(), "automatic_redemption") {
		t.Errorf("the answer carries router fields it doesn't need: %s", rec.Body)
	}
}
