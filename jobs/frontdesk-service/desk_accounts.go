package frontdesk

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/usage"
)

// Which AI account runs each desk (Settings › AI subscriptions › Desks). A desk that was never restarted from there runs on
// the shared order through the account router's own key, as every session does. Restart now gives the desk its own router
// key, tells the router which Claude account that key prefers (POST /admin/keys), and stops the desk; the watchdog
// starts it again with launch settings that carry the key (launchArgs), as a fork of its conversation (chat-check resume).
// The router sends the desk's new chats to the preferred account while it has limit left, and the usual order otherwise.

// deskAccount is one desk's entry in desk-accounts.json (mode 600: Key is a secret).
type deskAccount struct {
	Key     string `json:"key,omitempty"`     // the desk's router key, hex, once the router holds it; it sees only its sha256
	Pending string `json:"pending,omitempty"` // a new key sent to the router and not yet confirmed; no launch carries it
	Chosen  string `json:"chosen,omitempty"`  // the account picked in Settings, empty for the top of the list
	Applied string `json:"applied,omitempty"` // what the router prefers for the desk, as of its last Restart now
}

var deskAccountsMu sync.Mutex

func deskAccountsPath(home string) string {
	return filepath.Join(home, ".local", "state", "frontdesk-service", "desk-accounts.json")
}

func readDeskAccounts(home string) (map[string]deskAccount, error) {
	raw, err := os.ReadFile(deskAccountsPath(home))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]deskAccount{}, nil
	}
	if err != nil {
		return nil, err
	}
	all := map[string]deskAccount{}
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, fmt.Errorf("%s: %w", deskAccountsPath(home), err)
	}
	return all, nil
}

func writeDeskAccounts(home string, all map[string]deskAccount) error {
	path := deskAccountsPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	raw, _ := json.Marshal(all) //nolint:errchkjson // A map of plain strings.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// deskKeyLabel is the router's name for a desk's key.
func deskKeyLabel(id string) string { return "desk-" + id }

// deskOfSession is the desk id of a desk session name ("Front desk" is Admin's), or false for any other session.
func deskOfSession(name string) (string, bool) {
	if name == frontDesk {
		return primaryAdminLogin, true
	}
	id, ok := strings.CutPrefix(name, frontDesk+" – ")
	return id, ok && id != ""
}

// deskProxyEnv is the Claude environment that sends a desk's calls through the router's CONNECT adapter with its own key:
// the user settings' proxy, certificate and exceptions, with key:<desk key> as the proxy's credentials. Nil when the desk
// has no key yet (it keeps the shared settings) or the user settings have no proxy.
func deskProxyEnv(home, id string) (map[string]any, error) {
	all, err := readDeskAccounts(home)
	if err != nil {
		return nil, err
	}
	key := all[id].Key
	if key == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json")) //nolint:gosec // The user settings under the operator home.
	if err != nil {
		return nil, err
	}
	var user struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(raw, &user); err != nil {
		return nil, err
	}
	proxy, err := url.Parse(user.Env["HTTPS_PROXY"])
	if err != nil || proxy.Host == "" {
		return nil, errors.New("the user settings have no HTTPS_PROXY for the account router")
	}
	proxy.User = url.UserPassword("key", key)
	env := map[string]any{"HTTPS_PROXY": proxy.String()}
	for _, k := range []string{"NODE_EXTRA_CA_CERTS", "NO_PROXY"} {
		if v := user.Env[k]; v != "" {
			env[k] = v
		}
	}
	return env, nil
}

// DeskAccountView is one desk's row in Settings.
type DeskAccountView struct {
	Desk    string `json:"desk"`
	Name    string `json:"name"`
	Owner   string `json:"owner"`
	Chosen  string `json:"chosen"`
	Applied string `json:"applied"`
	// Own is true once the desk runs on its own key, so Applied is what it runs on; before that it runs on the shared order.
	Own bool `json:"own"`
}

func (s *server) deskAccountViews() ([]DeskAccountView, error) {
	deskAccountsMu.Lock()
	all, err := readDeskAccounts(s.cfg.home)
	deskAccountsMu.Unlock()
	if err != nil {
		return nil, err
	}
	var out []DeskAccountView
	for _, d := range s.desks.all() {
		a := all[d.id]
		owner := s.desks.ownerOf(d.id)
		out = append(out, DeskAccountView{Desk: d.id, Name: d.session, Owner: owner, Chosen: a.Chosen, Applied: a.Applied, Own: a.Key != ""})
	}
	return out, nil
}

// getDeskAccounts is GET /desk-accounts: every desk with its chosen and applied account. Admin's, like AI usage.
func (s *server) getDeskAccounts(w http.ResponseWriter, r *http.Request) {
	if who, ok := viewer(r); !ok || who != primaryAdminLogin {
		fail(w, 403, "AI usage is Admin's only")
		return
	}
	views, err := s.deskAccountViews()
	if err != nil {
		fail(w, 503, "desk accounts unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, 200, map[string]any{"desks": views})
}

// claudeAccount reports whether id is a Claude account the router lists now.
func (s *server) claudeAccount(ctx context.Context, id string) (bool, error) {
	if s.cfg.aiUsage.Key == nil {
		return false, errors.New("account router unavailable")
	}
	u, err := s.cfg.aiUsage.Reader(usageConfig())(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(u.Accounts, func(a usage.AIAccount) bool { return a.Provider == "claude" && a.ID == id }), nil
}

// setDeskAccount is POST /desk-accounts {"sender", "desk", "account"}: saves the account picked for a desk ("" is the top
// of the list). Nothing changes for the running desk until Restart now.
func (s *server) setDeskAccount(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sender  string `json:"sender"`
		Desk    string `json:"desk"`
		Account string `json:"account"`
	}
	if !loginBody(w, r, &body) {
		return
	}
	if body.Sender != primaryAdminLogin {
		fail(w, 403, "desk accounts are Admin's to change")
		return
	}
	if _, ok := s.desks.lookup(body.Desk); !ok {
		fail(w, 404, "no such desk")
		return
	}
	if body.Account != "" {
		ok, err := s.claudeAccount(context.WithoutCancel(r.Context()), body.Account)
		if err != nil {
			fail(w, 503, "account router unavailable")
			return
		}
		if !ok {
			fail(w, 409, "the accounts changed; reload and try again")
			return
		}
	}
	deskAccountsMu.Lock()
	defer deskAccountsMu.Unlock()
	all, err := readDeskAccounts(s.cfg.home)
	if err != nil {
		fail(w, 503, "desk accounts unavailable")
		return
	}
	a := all[body.Desk]
	a.Chosen = body.Account
	all[body.Desk] = a
	if err := writeDeskAccounts(s.cfg.home, all); err != nil {
		fail(w, 503, "desk accounts unavailable")
		return
	}
	respond(w, 200, map[string]any{"ok": true})
}

// restartDesk is POST /desk-accounts/restart {"sender", "desk"}: Admin's press is the approval line a desk restart needs
// (AGENTS.md, Restarting a desk; he is an admin, so it counts for any desk), recorded before anything changes. Then the
// desk gets its own router key if it has none, the router prefers the chosen account for that key, and the desk is
// stopped by its exact process (chat-check stop); the watchdog starts it again within a minute with the key, keeping its
// conversation. A desk that isn't running, or an idle teammate's desk the watchdog doesn't keep running, is left alone
// and takes the key at its next start.
func (s *server) restartDesk(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sender string `json:"sender"`
		Desk   string `json:"desk"`
	}
	if !loginBody(w, r, &body) {
		return
	}
	if body.Sender != primaryAdminLogin {
		fail(w, 403, "only Admin can restart a desk from Settings")
		return
	}
	d, ok := s.desks.lookup(body.Desk)
	if !ok {
		fail(w, 404, "no such desk")
		return
	}
	if s.cfg.store == nil || s.cfg.routerAdmin.key == nil {
		fail(w, 503, "account router unavailable")
		return
	}
	ctx := context.WithoutCancel(r.Context())
	if !deskAccountsMu.TryLock() {
		fail(w, 409, "another desk change is being saved; try again")
		return
	}
	defer deskAccountsMu.Unlock()
	all, err := readDeskAccounts(s.cfg.home)
	if err != nil {
		fail(w, 503, "desk accounts unavailable")
		return
	}
	a := all[body.Desk]
	account := a.Chosen
	if account == "" {
		account = "the top of the list"
	}
	entry, err := s.cfg.store.ledgerAdd(ctx, "Restart now: "+d.session+" on "+account, body.Sender,
		map[string]any{"kind": "desk_restart", "desk": body.Desk, "account": a.Chosen}, "watchdog", "", "")
	if err != nil {
		fail(w, 503, "the approval wasn't recorded; nothing changed")
		return
	}
	// A new key waits in Pending until the router holds it, so a launch never carries a key the router would refuse;
	// a retry after a lost answer sends the same one again.
	key := a.Key
	if key == "" {
		if a.Pending == "" {
			b := make([]byte, 32)
			_, _ = rand.Read(b)
			a.Pending = hex.EncodeToString(b)
			all[body.Desk] = a
			if err := writeDeskAccounts(s.cfg.home, all); err != nil {
				fail(w, 503, "desk accounts unavailable")
				return
			}
		}
		key = a.Pending
	}
	sum := sha256.Sum256([]byte(key))
	var prefer any
	if a.Chosen != "" {
		prefer = a.Chosen
	}
	var routed struct {
		OK bool `json:"ok"`
	}
	if err := s.cfg.routerAdmin.call(ctx, http.MethodPost, "/admin/keys",
		map[string]any{"label": deskKeyLabel(body.Desk), "key_hash": hex.EncodeToString(sum[:]), "prefer": prefer}, &routed); err != nil || !routed.OK {
		fail(w, 409, "the account router refused the change; nothing restarted")
		return
	}
	a.Key, a.Pending = key, ""
	all[body.Desk] = a
	if err := writeDeskAccounts(s.cfg.home, all); err != nil {
		fail(w, 503, "desk accounts unavailable")
		return
	}
	restarted, err := stopDesk(ctx, s.cfg.home, d.session)
	if errors.Is(err, errDeskStarting) {
		fail(w, 409, "the desk is starting; try again in a minute")
		return
	}
	if err != nil {
		fail(w, 503, "the desk didn't stop; try Restart now again")
		return
	}
	if restarted {
		s.wake(s.desks.layout(body.Desk, true), false, time.Now()) // a full hour of activity, so a skipped watchdog tick still starts it
	}
	// applied only once the desk was stopped (or will start on it), so a failed stop keeps Restart now on the page
	a.Applied = a.Chosen
	all[body.Desk] = a
	if err := writeDeskAccounts(s.cfg.home, all); err != nil {
		fail(w, 503, "desk accounts unavailable")
		return
	}
	respond(w, 200, map[string]any{"ok": true, "approval": entry.ID, "restarted": restarted})
}

var errDeskStarting = errors.New("the desk is starting")

// stopDesk stops a desk's session through chat-check under the watchdog's lock, as a planned stop, and says whether it
// stopped one: a desk that isn't running, or an idle teammate's desk the watchdog wouldn't start again, is left alone
// and takes the new settings at its next start. A desk still starting would come up on its old settings, so it is
// errDeskStarting.
func stopDesk(ctx context.Context, home, session string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(home, "factory-live", "jobs", "watchdog", "chat-check"), "stop", session) //nolint:gosec // A desk's own session name.
	err := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return err == nil, err
	}
	switch exit.ExitCode() {
	case 4, 5:
		return false, nil
	case 6:
		return false, errDeskStarting
	}
	return false, err
}
