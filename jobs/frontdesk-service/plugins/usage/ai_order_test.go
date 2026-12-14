package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// orderRouter answers like the router: /admin/usage lists the accounts, /admin/priority sets one account's priority (and
// refuses failID). It records every priority call in order.
func orderRouter(t *testing.T, failID string) (*Accounts, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var calls []string
	usage := `{"generated_at":1795929000,"accounts":[
	 {"id":"claude-a","name":"account-a","provider":"claude","priority":0,"disabled":false,"windows":[]},
	 {"id":"claude-b","name":"account-b","provider":"claude","priority":0,"disabled":false,"windows":[]},
	 {"id":"claude-c","name":"account-c","provider":"claude","priority":100,"disabled":true,"windows":[]},
	 {"id":"codex-a","name":"account-x","provider":"codex","priority":0,"disabled":false,"windows":[]}],"pool_estimates":[]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testRouterKey || r.Header.Get("Origin") != "" {
			w.WriteHeader(401)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /admin/usage":
			_, _ = io.WriteString(w, usage)
		case "POST /admin/priority":
			b, _ := io.ReadAll(r.Body)
			var v struct {
				Provider, Account string
				Priority          int
			}
			_ = json.Unmarshal(b, &v)
			mu.Lock()
			calls = append(calls, v.Provider+" "+v.Account+" "+strings.TrimSpace(string(rune('0'+v.Priority))))
			mu.Unlock()
			if v.Account == failID {
				w.WriteHeader(409)
				_, _ = io.WriteString(w, `{"error":{"code":"priority_not_saved"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true}`)
		case "POST /admin/accounts/remove":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			calls = append(calls, "remove "+string(b))
			mu.Unlock()
			if strings.Contains(string(b), failID) && failID != "" {
				w.WriteHeader(409)
				_, _ = io.WriteString(w, `{"error":{"code":"account_not_removed"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	key := func(context.Context) (string, error) { return testRouterKey, nil }
	read := (RouterSource{URL: srv.URL + "/admin/usage", Key: key}).Reader(fixtureCalendar)
	call := func(ctx context.Context, method, path string, body, out any) error {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, bytes.NewReader(raw))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+testRouterKey)
		res, err := srv.Client().Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != 200 {
			return errors.New("router refused")
		}
		return json.NewDecoder(res.Body).Decode(out)
	}
	return NewAccounts(RouterChanges(read, call), testAccountHTTP()), &calls
}

func postOrder(s *Accounts, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.SetOrder(rec, httptest.NewRequest(http.MethodPost, "/ai-usage/order", strings.NewReader(body)))
	return rec
}

func TestAIOrderSetsPrioritiesTopFirst(t *testing.T) {
	s, calls := orderRouter(t, "")
	rec := postOrder(s, `{"sender":"owner","provider":"claude","accounts":["claude-c","claude-a","claude-b"]}`)
	if rec.Code != 200 {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}
	want := []string{"claude claude-c 0", "claude claude-a 1", "claude claude-b 2"}
	if strings.Join(*calls, "|") != strings.Join(want, "|") {
		t.Fatalf("priority calls %q, want %q", *calls, want)
	}
	if strings.Contains(rec.Body.String(), testRouterKey) {
		t.Fatalf("the answer carries the router key")
	}
}

func TestAIOrderResetPutsEveryAccountBackToAutomatic(t *testing.T) {
	s, calls := orderRouter(t, "")
	rec := postOrder(s, `{"sender":"owner","provider":"claude","accounts":["claude-c","claude-a","claude-b"],"automatic":true}`)
	if rec.Code != 200 {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}
	want := []string{"claude claude-c 0", "claude claude-a 0", "claude claude-b 0"}
	if strings.Join(*calls, "|") != strings.Join(want, "|") {
		t.Fatalf("priority calls %q, want %q", *calls, want)
	}
	// an outdated list is refused for a reset too
	*calls = nil
	if rec := postOrder(s, `{"sender":"owner","provider":"claude","accounts":["claude-a"],"automatic":true}`); rec.Code != 409 || len(*calls) != 0 {
		t.Fatalf("outdated reset: %d %s, calls %q", rec.Code, rec.Body, *calls)
	}
}

func TestAIOrderRefusesOtherOwnersAndAnOutdatedList(t *testing.T) {
	s, calls := orderRouter(t, "")
	for _, c := range []struct {
		body string
		code int
	}{
		{`{"sender":"teammate","provider":"claude","accounts":["claude-a","claude-b","claude-c"]}`, 403},
		{`{"sender":"other-viewer","provider":"claude","accounts":["claude-a","claude-b","claude-c"]}`, 403},
		{`{"sender":"owner","provider":"gemini","accounts":["claude-a"]}`, 400},
		// one missing, one extra, one twice, another provider's, none at all
		{`{"sender":"owner","provider":"claude","accounts":["claude-a","claude-b"]}`, 409},
		{`{"sender":"owner","provider":"claude","accounts":["claude-a","claude-b","claude-c","claude-d"]}`, 409},
		{`{"sender":"owner","provider":"claude","accounts":["claude-a","claude-a","claude-c"]}`, 409},
		{`{"sender":"owner","provider":"claude","accounts":["claude-a","claude-b","codex-a"]}`, 409},
		{`{"sender":"owner","provider":"codex","accounts":[]}`, 409},
		{`{"sender":"owner","provider":"claude","accounts":["claude-a","claude-b","claude-c"],"extra":1}`, 400},
	} {
		if rec := postOrder(s, c.body); rec.Code != c.code {
			t.Errorf("%s: %d %s, want %d", c.body, rec.Code, rec.Body, c.code)
		}
	}
	if len(*calls) != 0 {
		t.Fatalf("a refused order still set priorities: %q", *calls)
	}
}

func TestAIOrderSaysWhenOnlyPartlySavedAndRereadsUsage(t *testing.T) {
	s, calls := orderRouter(t, "claude-b")
	rec := postOrder(s, `{"sender":"owner","provider":"claude","accounts":["claude-a","claude-b","claude-c"]}`)
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), "partly") {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}
	if len(*calls) != 2 {
		t.Fatalf("it went on after a refusal: %q", *calls)
	}
	// the next read serves the router as it was after the attempt
	if s.usage.last == nil || s.usage.putAt.IsZero() {
		t.Fatalf("the next usage read would serve the old order")
	}
}

func TestAIOrdersRunOneAtATime(t *testing.T) {
	s, calls := orderRouter(t, "")
	s.orderMu.Lock() // an order is being saved
	if rec := postOrder(s, `{"sender":"owner","provider":"claude","accounts":["claude-a","claude-b","claude-c"]}`); rec.Code != 409 {
		t.Fatalf("a second order while one is saved: %d %s", rec.Code, rec.Body)
	}
	s.orderMu.Unlock()
	if len(*calls) != 0 {
		t.Fatalf("a refused order set priorities: %q", *calls)
	}
	if rec := postOrder(s, `{"sender":"owner","provider":"claude","accounts":["claude-a","claude-b","claude-c"]}`); rec.Code != 200 {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}
}

func TestAIUsageAFailedReadBackDropsAnAskInFlight(t *testing.T) {
	var m aiUsageMemo
	t0 := time.Now()
	m.put(AIUsage{Accounts: []AIAccount{{Name: "before"}}}, t0)
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = m.get(context.Background(), func(context.Context) (AIUsage, error) {
			close(started)
			<-release
			return AIUsage{Accounts: []AIAccount{{Name: "before"}}}, nil
		}, t0.Add(aiUsageFresh))
	}()
	<-started
	// the order changed the router, and reading it back failed
	m.forget(t0.Add(aiUsageFresh + time.Millisecond))
	u, err := m.get(context.Background(), func(context.Context) (AIUsage, error) {
		return AIUsage{Accounts: []AIAccount{{Name: "after"}}}, nil
	}, t0.Add(aiUsageFresh+2*time.Millisecond))
	close(release)
	<-done
	if err != nil || u.Accounts[0].Name != "after" {
		t.Fatalf("the next read served %+v %v", u, err)
	}
	if m.last.Accounts[0].Name != "after" {
		t.Fatalf("the old ask replaced the newer read: %+v", m.last)
	}
}

func TestAIUsageWaitersAfterAFailedReadBackGetTheNewRead(t *testing.T) {
	var m aiUsageMemo
	t0 := time.Now()
	m.put(AIUsage{Accounts: []AIAccount{{Name: "before"}}}, t0)
	oldStarted, oldRelease := make(chan struct{}), make(chan struct{})
	oldGot := make(chan string, 1)
	go func() {
		u, _ := m.get(context.Background(), func(context.Context) (AIUsage, error) {
			close(oldStarted)
			<-oldRelease
			return AIUsage{Accounts: []AIAccount{{Name: "before"}}}, nil
		}, t0.Add(aiUsageFresh))
		oldGot <- u.Accounts[0].Name
	}()
	<-oldStarted
	m.forget(t0.Add(aiUsageFresh + time.Millisecond))
	newStarted, newRelease := make(chan struct{}), make(chan struct{})
	newGot := make(chan string, 1)
	go func() {
		u, _ := m.get(context.Background(), func(context.Context) (AIUsage, error) {
			close(newStarted)
			<-newRelease
			return AIUsage{Accounts: []AIAccount{{Name: "after"}}}, nil
		}, t0.Add(aiUsageFresh+2*time.Millisecond))
		newGot <- u.Accounts[0].Name
	}()
	<-newStarted
	// a third caller while both asks run waits for the new read rather than serving the old one
	thirdGot := make(chan string, 1)
	go func() {
		u, err := m.get(context.Background(), func(context.Context) (AIUsage, error) {
			t.Error("a third ask started")
			return AIUsage{}, nil
		}, t0.Add(aiUsageFresh+3*time.Millisecond))
		if err != nil {
			thirdGot <- err.Error()
			return
		}
		thirdGot <- u.Accounts[0].Name
	}()
	close(oldRelease) // the old ask ends first
	time.Sleep(20 * time.Millisecond)
	close(newRelease)
	for name, ch := range map[string]chan string{"old caller": oldGot, "new caller": newGot, "third caller": thirdGot} {
		if got := <-ch; got != "after" {
			t.Errorf("%s got %q", name, got)
		}
	}
}

func TestAIUsageAnAskInFlightDoesNotReplaceANewerRead(t *testing.T) {
	var m aiUsageMemo
	started, release := make(chan struct{}), make(chan struct{})
	t0 := time.Now()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = m.get(context.Background(), func(context.Context) (AIUsage, error) {
			close(started)
			<-release
			return AIUsage{Accounts: []AIAccount{{Name: "old"}}}, nil
		}, t0)
	}()
	<-started
	m.put(AIUsage{Accounts: []AIAccount{{Name: "new"}}}, t0.Add(time.Millisecond))
	close(release)
	<-done
	u, err := m.get(context.Background(), func(context.Context) (AIUsage, error) {
		t.Fatal("asked the router again within the fresh window")
		return AIUsage{}, nil
	}, t0.Add(2*time.Millisecond))
	if err != nil || len(u.Accounts) != 1 || u.Accounts[0].Name != "new" {
		t.Fatalf("got %+v %v", u, err)
	}
}

func TestAIOrderRefusedAsStaleStillRereadsUsage(t *testing.T) {
	s, _ := orderRouter(t, "")
	if rec := postOrder(s, `{"sender":"owner","provider":"claude","accounts":["claude-a"]}`); rec.Code != 409 {
		t.Fatalf("code %d", rec.Code)
	}
	if s.usage.last == nil || s.usage.putAt.IsZero() {
		t.Fatalf("a refused order left the old usage in place")
	}
}

func TestAIUsageCarriesIDPriorityAndOffIsSignInAgain(t *testing.T) {
	s, _ := orderRouter(t, "")
	rec, got := getUsage(t, s)
	if rec.Code != 200 || len(got.Accounts) != 4 {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}
	c := got.Accounts[2]
	if c.ID != "claude-c" || c.Priority == nil || *c.Priority != 100 {
		t.Fatalf("id and priority %+v", c)
	}
	// the router turns an account off only when its sign-in died: the page says to sign in again
	if c.SignIn == nil || *c.SignIn != "reconnect" {
		t.Fatalf("an account the router turned off shows %v", c.SignIn)
	}
}

func TestAIUsageAWaiterThatWokeAfterAChangeStoresItsRead(t *testing.T) {
	var m aiUsageMemo
	t0 := time.Now()
	oldStarted, oldRelease := make(chan struct{}), make(chan struct{})
	go func() {
		_, _ = m.get(context.Background(), func(context.Context) (AIUsage, error) {
			close(oldStarted)
			<-oldRelease
			return AIUsage{}, errors.New("router down")
		}, t0)
	}()
	<-oldStarted
	// a caller with nothing cached waits on the old ask; the order's read-back then fails
	waiterGot := make(chan string, 1)
	go func() {
		u, err := m.get(context.Background(), func(context.Context) (AIUsage, error) {
			return AIUsage{Accounts: []AIAccount{{Name: "after"}}}, nil
		}, t0.Add(time.Millisecond))
		if err != nil {
			waiterGot <- err.Error()
			return
		}
		waiterGot <- u.Accounts[0].Name
	}()
	time.Sleep(20 * time.Millisecond)
	m.forget(t0.Add(time.Second))
	close(oldRelease)
	if got := <-waiterGot; got != "after" {
		t.Fatalf("the waiter got %q", got)
	}
	if m.last == nil || m.last.Accounts[0].Name != "after" {
		t.Fatalf("its read wasn't kept: %+v", m.last)
	}
}

func postRemove(s *Accounts, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.RemoveAccount(rec, httptest.NewRequest(http.MethodPost, "/ai-usage/remove", strings.NewReader(body)))
	return rec
}

func TestAIRemoveAsksTheRouterToRemoveOneListedAccount(t *testing.T) {
	s, calls := orderRouter(t, "")
	rec := postRemove(s, `{"sender":"owner","provider":"claude","account":"claude-c"}`)
	if rec.Code != 200 {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}
	if len(*calls) != 1 || (*calls)[0] != `remove {"account":"claude-c","provider":"claude"}` {
		t.Fatalf("router calls %q", *calls)
	}
	if strings.Contains(rec.Body.String(), testRouterKey) || s.usage.putAt.IsZero() {
		t.Fatalf("answer %s, usage reread %v", rec.Body, !s.usage.putAt.IsZero())
	}
}

func TestAIRemoveRefusesOtherOwnersAndAnUnlistedAccount(t *testing.T) {
	s, calls := orderRouter(t, "")
	for _, c := range []struct {
		body string
		code int
	}{
		{`{"sender":"teammate","provider":"claude","account":"claude-a"}`, 403},
		{`{"sender":"other-viewer","provider":"claude","account":"claude-a"}`, 403},
		{`{"sender":"owner","provider":"gemini","account":"claude-a"}`, 400},
		{`{"sender":"owner","provider":"codex","account":"claude-a"}`, 409},
		{`{"sender":"owner","provider":"claude","account":"claude-z"}`, 409},
		{`{"sender":"owner","provider":"claude","account":""}`, 409},
		{`{"sender":"owner","provider":"claude","account":"claude-a","x":1}`, 400},
	} {
		if rec := postRemove(s, c.body); rec.Code != c.code {
			t.Errorf("%s: %d %s, want %d", c.body, rec.Code, rec.Body, c.code)
		}
	}
	s.orderMu.Lock()
	if rec := postRemove(s, `{"sender":"owner","provider":"claude","account":"claude-a"}`); rec.Code != 409 {
		t.Errorf("a removal during an order: %d", rec.Code)
	}
	s.orderMu.Unlock()
	if len(*calls) != 0 {
		t.Fatalf("a refused removal reached the router: %q", *calls)
	}
}

func TestAIRemoveSaysWhenTheRouterRefuses(t *testing.T) {
	s, _ := orderRouter(t, "claude-b")
	if rec := postRemove(s, `{"sender":"owner","provider":"claude","account":"claude-b"}`); rec.Code != 503 || !strings.Contains(rec.Body.String(), "wasn't removed") {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}
}

func testAccountHTTP() AccountHTTP {
	return AccountHTTP{
		AuthorizeView: func(http.ResponseWriter, *http.Request) bool { return true },
		AuthorizeEdit: func(w http.ResponseWriter, sender, _ string) bool {
			if sender == "owner" {
				return true
			}
			w.WriteHeader(http.StatusForbidden)
			return false
		},
		ProviderOK: func(provider string) bool { return provider == "claude" || provider == "codex" },
		Decode: func(w http.ResponseWriter, r *http.Request, into any) bool {
			dec := json.NewDecoder(r.Body)
			dec.DisallowUnknownFields()
			if err := dec.Decode(into); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return false
			}
			return true
		},
		Fail: func(w http.ResponseWriter, code int, msg string) { http.Error(w, msg, code) },
		Respond: func(w http.ResponseWriter, code int, body any) {
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(body)
		},
	}
}
