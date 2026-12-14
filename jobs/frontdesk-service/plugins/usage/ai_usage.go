package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// aiUsageFresh is how long one read of the account router's usage is served before the next read.
const aiUsageFresh = 30 * time.Second

// AIUsage lists accounts and any limits the account router last saw, for the Settings dialog.
// It carries no credentials and nothing else from the router.
type AIUsage struct {
	AsOf     time.Time   `json:"as_of"`
	Accounts []AIAccount `json:"accounts"`
	Pools    []AIPool    `json:"pools"`
}

// weekly is the one limit the answer carries: Claude and Codex dropped the 5-hour limit, and per-model limits (Fable)
// stay off the dashboard.
const weekly = "weekly"

// AIPool is one provider's accounts taken together: the average % left of the weekly limit and the earliest weekly reset
// of its enabled accounts. Each is null when the router doesn't know it.
type AIPool struct {
	Provider    string         `json:"provider"`
	Accounts    *int           `json:"accounts"`
	Windows     []AIPoolWindow `json:"windows"`
	NextResetAt *int64         `json:"next_reset_at"` // Unix seconds
}

type AIPoolWindow struct {
	Label     string   `json:"label"`
	Remaining *float64 `json:"remaining_percent"`
}

type AIAccount struct {
	// ID is the router's id for the account, which ordering names; Name is its email or label.
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Provider string     `json:"provider"`
	Windows  []AIWindow `json:"windows"`
	// Priority is the router's order for the provider's accounts: the lowest with limit left takes each new chat. Null
	// when the router doesn't say.
	Priority *int `json:"priority"`
	// SignIn is "signed_in" or "reconnect" (sign in again); null when the router doesn't say. The router turns an account
	// off only when its sign-in can no longer be refreshed (pool.rs credentials), so off is "reconnect" too.
	SignIn *string `json:"sign_in"`
	// CheckedAt is when the router last read the account's usage (Unix seconds), null when it never has.
	CheckedAt *int64 `json:"checked_at"`
	// ResetsLeft is how many banked limit resets the account has (Codex), null when the router doesn't know;
	// ResetsExpireAt is when the first of them expires.
	ResetsLeft     *int   `json:"resets_left"`
	ResetsExpireAt *int64 `json:"resets_expire_at"`
}

// AIWindow is one limit. Remaining and ResetAt are null when the router doesn't know them; a stale window is unknown too.
type AIWindow struct {
	Label     string   `json:"label"`
	Remaining *float64 `json:"remaining_percent"`
	ResetAt   *int64   `json:"reset_at"` // Unix seconds
	Stale     bool     `json:"stale"`
}

// RouterSource reads the router's usage: URL is its admin usage route, and Key gives the router's key for one read.
type RouterSource struct {
	URL    string
	Key    func(context.Context) (string, error)
	Client *http.Client
}

// RouterKey runs the configured router's key command for one read.
func RouterKey(path string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		out, err := exec.CommandContext(ctx, path, "key").Output()
		key := strings.TrimSpace(string(out))
		if err != nil || key == "" {
			return "", errors.New("account router key unavailable")
		}
		return key, nil
	}
}

func (u RouterSource) Reader(cfg Config) func(context.Context) (AIUsage, error) {
	return func(ctx context.Context) (AIUsage, error) { return u.read(ctx, cfg.location()) }
}

func (u RouterSource) read(ctx context.Context, zone *time.Location) (AIUsage, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	key, err := u.Key(ctx)
	if err != nil {
		return AIUsage{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.URL, nil)
	if err != nil {
		return AIUsage{}, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	client := u.Client
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		return AIUsage{}, errors.New("account router unreachable")
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return AIUsage{}, fmt.Errorf("account router answered %d", res.StatusCode)
	}
	var raw struct {
		GeneratedAt int64 `json:"generated_at"`
		Accounts    []struct {
			ID         string `json:"id"`
			Name       string `json:"name"`
			Provider   string `json:"provider"`
			Priority   *int   `json:"priority"`
			Disabled   *bool  `json:"disabled"`
			RefreshOff bool   `json:"refresh_disabled"`
			Details    *struct {
				ObservedAt int64 `json:"observed_at"`
			} `json:"details"`
			Resets struct {
				Available    *int   `json:"available"`
				NextExpiryAt *int64 `json:"next_expiry_at"`
			} `json:"resets"`
			Windows []struct {
				Label      string   `json:"label"`
				Remaining  *float64 `json:"remaining_percent"`
				ResetAt    int64    `json:"reset_at"`
				Stale      bool     `json:"stale"`
				ObservedAt int64    `json:"observed_at"`
			} `json:"windows"`
		} `json:"accounts"`
		Pools []struct {
			Provider string `json:"provider"`
			Accounts *int   `json:"accounts_included"`
			Pooled   []struct {
				Label     string   `json:"label"`
				Remaining *float64 `json:"remaining_percent"`
			} `json:"pooled_remaining_percent"`
		} `json:"pool_estimates"`
	}
	// an answer without its time or its account list is not a read: the last good one stays
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&raw); err != nil || raw.GeneratedAt <= 0 || raw.Accounts == nil {
		return AIUsage{}, errors.New("account router answer unreadable")
	}
	usage := AIUsage{AsOf: time.Unix(raw.GeneratedAt, 0).In(zone), Accounts: []AIAccount{}, Pools: []AIPool{}}
	// the router's own next reset is left out whenever it can't estimate a runway (always with extra usage on), so the
	// pool's is the earliest fresh weekly reset of its enabled accounts
	nextReset := map[string]*int64{}
	for _, a := range raw.Accounts {
		acc := AIAccount{ID: a.ID, Name: a.Name, Provider: a.Provider, Priority: a.Priority, Windows: []AIWindow{},
			ResetsLeft: a.Resets.Available, ResetsExpireAt: a.Resets.NextExpiryAt}
		// an answer without the disabled flag doesn't say how the account is held: unknown, never assumed fine
		if a.Disabled != nil {
			state := "signed_in"
			if *a.Disabled || a.RefreshOff {
				state = "reconnect"
			}
			acc.SignIn = &state
		}
		// the last read: the newest of the account details' time and its windows' times
		var checked int64
		if a.Details != nil {
			checked = a.Details.ObservedAt
		}
		for _, w := range a.Windows {
			checked = max(checked, w.ObservedAt)
		}
		if checked > 0 {
			acc.CheckedAt = &checked
		}
		for _, w := range a.Windows {
			if !strings.EqualFold(w.Label, weekly) {
				continue
			}
			win := AIWindow{Label: w.Label, Remaining: w.Remaining, Stale: w.Stale}
			if w.ResetAt > 0 {
				win.ResetAt = &w.ResetAt
				if a.Disabled != nil && !*a.Disabled && !w.Stale && w.ResetAt > raw.GeneratedAt {
					if r := nextReset[a.Provider]; r == nil || w.ResetAt < *r {
						nextReset[a.Provider] = &w.ResetAt
					}
				}
			}
			acc.Windows = append(acc.Windows, win)
		}
		usage.Accounts = append(usage.Accounts, acc)
	}
	for _, p := range raw.Pools {
		pool := AIPool{Provider: p.Provider, Accounts: p.Accounts, NextResetAt: nextReset[p.Provider], Windows: []AIPoolWindow{}}
		for _, w := range p.Pooled {
			if strings.EqualFold(w.Label, weekly) {
				pool.Windows = append(pool.Windows, AIPoolWindow{Label: w.Label, Remaining: w.Remaining})
			}
		}
		usage.Pools = append(usage.Pools, pool)
	}
	return usage, nil
}

// aiUsageMemo is the last good read and when the router was last asked: at most one ask per aiUsageFresh, failed asks
// included. Only the request that asks waits for the router; others get the last good read at once, or, before the first
// good read, wait for the ask in flight. A failed ask keeps the last good read, whose as_of says how old it is.
type aiUsageMemo struct {
	mu     sync.Mutex
	asked  time.Time
	last   *AIUsage
	asking chan struct{} // closed when the ask in flight ends; nil when none is
	from   time.Time     // when the ask in flight started
	putAt  time.Time     // when the router last changed (put, forget): an ask that started before it is stale
}

var errAIUsage = errors.New("usage unavailable")

func (m *aiUsageMemo) get(ctx context.Context, read func(context.Context) (AIUsage, error), now time.Time) (AIUsage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	asked := false
	for {
		// an ask in flight that started before a change reads the router as it was, so a new one starts beside it
		stale := m.asking != nil && m.from.Before(m.putAt)
		if !asked && (m.asking == nil || stale) && (m.asked.IsZero() || now.Sub(m.asked) >= aiUsageFresh) {
			asked = true
			// an ask that starts after a change (a caller that waited through it) reads the router as changed
			if now.Before(m.putAt) {
				now = m.putAt
			}
			m.asked, m.from = now, now
			done := make(chan struct{})
			m.asking = done
			m.mu.Unlock()
			u, err := read(ctx)
			m.mu.Lock()
			if err == nil && !m.putAt.After(now) {
				m.last = &u
			}
			if m.asking == done {
				m.asking = nil
			}
			close(done)
			continue
		}
		// with nothing to serve, wait for the ask in flight, whichever it is by then
		if m.last != nil || m.asking == nil {
			break
		}
		wait := m.asking
		m.mu.Unlock()
		<-wait
		m.mu.Lock()
	}
	if m.last == nil {
		return AIUsage{}, errAIUsage
	}
	return *m.last, nil
}

// forget drops the usage after a change at `at` whose result couldn't be read: the next get asks the router and waits
// for it, and an ask already in flight, which may have read the router before the change, neither serves nor stores.
func (m *aiUsageMemo) forget(at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asked, m.putAt, m.last = time.Time{}, at, nil
}

// put stores a read taken after a change, such as a new order, read at `at`: the next get serves it, and an ask that was
// already in flight, which may have read the router before the change, doesn't replace it.
func (m *aiUsageMemo) put(u AIUsage, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last, m.asked, m.putAt = &u, at, at
}

// GetUsage serves the accounts' latest known usage.
func (a *Accounts) GetUsage(w http.ResponseWriter, r *http.Request) {
	if !a.http.AuthorizeView(w, r) {
		return
	}
	if a.router.Read == nil {
		a.http.Fail(w, 503, "usage unavailable")
		return
	}
	usage, err := a.usage.get(context.WithoutCancel(r.Context()), a.router.Read, time.Now())
	if err != nil {
		a.http.Fail(w, 503, "usage unavailable")
		return
	}
	a.http.Respond(w, 200, usage)
}
