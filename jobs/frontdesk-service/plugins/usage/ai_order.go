package usage

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"time"
)

// AccountRouter supplies local account-router operations, not factory effects.
type AccountRouter struct {
	Read        func(context.Context) (AIUsage, error)
	SetPriority func(ctx context.Context, provider, account string, priority int) bool
	Remove      func(ctx context.Context, provider, account string) bool
}

// RouterChanges adapts the local router protocol. It does not cross the factory boundary.
func RouterChanges(read func(context.Context) (AIUsage, error), call func(context.Context, string, string, any, any) error) AccountRouter {
	router := AccountRouter{Read: read}
	if call != nil {
		router.SetPriority = func(ctx context.Context, provider, account string, priority int) bool {
			var result struct {
				OK bool `json:"ok"`
			}
			return call(ctx, http.MethodPost, "/admin/priority", map[string]any{"provider": provider, "account": account, "priority": priority}, &result) == nil && result.OK
		}
		router.Remove = func(ctx context.Context, provider, account string) bool {
			var result struct {
				OK bool `json:"ok"`
			}
			return call(ctx, http.MethodPost, "/admin/accounts/remove", map[string]string{"provider": provider, "account": account}, &result) == nil && result.OK
		}
	}
	return router
}

// AccountHTTP is the local route adapter; the service owns decoding, authorization and responses.
type AccountHTTP struct {
	AuthorizeView func(http.ResponseWriter, *http.Request) bool
	AuthorizeEdit func(http.ResponseWriter, string, string) bool
	ProviderOK    func(string) bool
	Decode        func(http.ResponseWriter, *http.Request, any) bool
	Fail          func(http.ResponseWriter, int, string)
	Respond       func(http.ResponseWriter, int, any)
}

// Accounts shares a cache and serializes mutations of the router's accounts.
type Accounts struct {
	router  AccountRouter
	http    AccountHTTP
	usage   aiUsageMemo
	orderMu sync.Mutex
}

func NewAccounts(router AccountRouter, routes AccountHTTP) *Accounts {
	return &Accounts{router: router, http: routes}
}

// SetOrder takes {"sender", "provider", "accounts": [ids, first used first], "automatic"}. The list must name every
// account of that provider exactly once, as the router lists them now, so an order drawn from an old list can't drop or
// invent one. The list becomes priorities 0, 1, 2, and so on: a set order, which the router follows. With automatic
// (Reset) every priority goes back to 0, where the router takes the account whose weekly limit resets soonest first.
func (a *Accounts) SetOrder(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sender    string   `json:"sender"`
		Provider  string   `json:"provider"`
		Accounts  []string `json:"accounts"`
		Automatic bool     `json:"automatic"`
	}
	if !a.http.Decode(w, r, &body) {
		return
	}
	if !a.http.AuthorizeEdit(w, body.Sender, "order") {
		return
	}
	if !a.http.ProviderOK(body.Provider) {
		a.http.Fail(w, 400, "provider must be claude, codex or google")
		return
	}
	if a.router.Read == nil || a.router.SetPriority == nil {
		a.http.Fail(w, 503, "account router unavailable")
		return
	}
	ctx := context.WithoutCancel(r.Context())
	if !a.changeAccounts(w) {
		return
	}
	defer a.orderMu.Unlock()
	defer a.rereadUsage(ctx)
	usage, err := a.router.Read(ctx)
	if err != nil {
		a.http.Fail(w, 503, "account router unavailable")
		return
	}
	var now []string
	for _, a := range usage.Accounts {
		if a.Provider == body.Provider {
			now = append(now, a.ID)
		}
	}
	sent := slices.Clone(body.Accounts)
	slices.Sort(now)
	slices.Sort(sent)
	if len(sent) == 0 || !slices.Equal(now, sent) || slices.Contains(sent, "") {
		a.http.Fail(w, 409, "the accounts changed; reload and order them again")
		return
	}
	for i, id := range body.Accounts {
		priority := i
		if body.Automatic {
			priority = 0
		}
		if !a.router.SetPriority(ctx, body.Provider, id, priority) {
			a.http.Fail(w, 503, "the order was only partly saved; reload and try again")
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	a.http.Respond(w, 200, map[string]any{"ok": true, "saved_at": time.Now().Unix()})
}

// changeAccounts takes the one change at a time to the router's accounts (an order or a removal): two interleaved would
// leave a state neither asked for, and a queued one could run after its page gave up on it, so a second is refused.
// The caller unlocks orderMu.
func (a *Accounts) changeAccounts(w http.ResponseWriter) bool {
	if !a.orderMu.TryLock() {
		a.http.Fail(w, 409, "another change to the accounts is being saved; reload and try again")
		return false
	}
	return true
}

// rereadUsage makes the next usage read show the router as it is after a change attempt, whatever its outcome.
func (a *Accounts) rereadUsage(ctx context.Context) {
	if u, err := a.router.Read(ctx); err == nil {
		a.usage.put(u, time.Now())
	} else {
		a.usage.forget(time.Now())
	}
}

// RemoveAccount takes {"sender", "provider", "account"}: the router stops using the account at once and deletes its
// saved sign-in. The host authorizes changes. The account must be one the
// router lists for that provider now.
func (a *Accounts) RemoveAccount(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sender   string `json:"sender"`
		Provider string `json:"provider"`
		Account  string `json:"account"`
	}
	if !a.http.Decode(w, r, &body) {
		return
	}
	if !a.http.AuthorizeEdit(w, body.Sender, "remove") {
		return
	}
	if !a.http.ProviderOK(body.Provider) {
		a.http.Fail(w, 400, "provider must be claude, codex or google")
		return
	}
	if a.router.Read == nil || a.router.Remove == nil {
		a.http.Fail(w, 503, "account router unavailable")
		return
	}
	ctx := context.WithoutCancel(r.Context())
	if !a.changeAccounts(w) {
		return
	}
	defer a.orderMu.Unlock()
	defer a.rereadUsage(ctx)
	usage, err := a.router.Read(ctx)
	if err != nil {
		a.http.Fail(w, 503, "account router unavailable")
		return
	}
	if body.Account == "" || !slices.ContainsFunc(usage.Accounts, func(a AIAccount) bool {
		return a.Provider == body.Provider && a.ID == body.Account
	}) {
		a.http.Fail(w, 409, "the accounts changed; reload and try again")
		return
	}
	if !a.router.Remove(ctx, body.Provider, body.Account) {
		a.http.Fail(w, 503, "the account wasn't removed; reload and try again")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	a.http.Respond(w, 200, map[string]any{"ok": true, "saved_at": time.Now().Unix()})
}
