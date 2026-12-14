package frontdesk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/usage"
)

func TestDeskOfSession(t *testing.T) {
	for name, want := range map[string]string{"Front desk": primaryAdminLogin, "Front desk – bob": "bob"} {
		if got, ok := deskOfSession(name); !ok || got != want {
			t.Errorf("%q: %q %v", name, got, ok)
		}
	}
	for _, name := range []string{"Factory main", "Front desk – ", "Front desk-bob", ""} {
		if got, ok := deskOfSession(name); ok {
			t.Errorf("%q is a desk: %q", name, got)
		}
	}
}

// deskHome is a home with a front-desk skill, the user settings that route Claude through the router's adapter, and
// desk-accounts.json as given.
func deskHome(t *testing.T, accounts map[string]deskAccount) string {
	t.Helper()
	home := t.TempDir()
	skill := filepath.Join(home, "factory-live", "skills", "front-desk")
	if err := os.MkdirAll(skill, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: front-desk\nmodel: opus\nconnectors: [github]\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o750); err != nil {
		t.Fatal(err)
	}
	user := `{"env":{"HTTPS_PROXY":"http://router:adapter-token@127.0.0.1:2458","NODE_EXTRA_CA_CERTS":"/b/cert.pem","NO_PROXY":"localhost,127.0.0.1"}}`
	if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(user), 0o600); err != nil {
		t.Fatal(err)
	}
	if accounts != nil {
		if err := writeDeskAccounts(home, accounts); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func settingsOf(t *testing.T, args []string) (string, map[string]any) {
	t.Helper()
	if len(args) < 2 || args[len(args)-2] != "--settings" {
		t.Fatalf("args = %q", args)
	}
	path := args[len(args)-1]
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return filepath.Base(path), s
}

// A desk with its own key starts with the router's adapter as its proxy, its key as the credentials, in a file of its own;
// every other desk keeps the shared file and the user settings' proxy.
func TestLaunchArgsGiveADeskItsOwnKey(t *testing.T) {
	home := deskHome(t, map[string]deskAccount{"bob": {Key: "k1", Applied: "claude-b"}, "alice": {Chosen: "claude-a"}})
	args, err := launchArgs(home, "front-desk", "", "bob")
	if err != nil {
		t.Fatal(err)
	}
	name, s := settingsOf(t, args)
	env, _ := s["env"].(map[string]any)
	if name != "front-desk+desk-bob.json" || env["HTTPS_PROXY"] != "http://key:k1@127.0.0.1:2458" ||
		env["NODE_EXTRA_CA_CERTS"] != "/b/cert.pem" || env["NO_PROXY"] != "localhost,127.0.0.1" || s["deniedMcpServers"] == nil {
		t.Fatalf("%s: %v", name, s)
	}
	// no key yet (picked but never restarted), no desk, or a broken accounts file: the shared settings
	for _, desk := range []string{"alice", primaryAdminLogin, ""} {
		args, err := launchArgs(home, "front-desk", "", desk)
		if err != nil {
			t.Fatal(err)
		}
		if name, s := settingsOf(t, args); name != "front-desk.json" || s["env"] != nil {
			t.Errorf("%q: %s %v", desk, name, s)
		}
	}
	if err := os.WriteFile(deskAccountsPath(home), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	args, err = launchArgs(home, "front-desk", "", "bob")
	if err != nil {
		t.Fatal(err)
	}
	if name, _ := settingsOf(t, args); name != "front-desk.json" {
		t.Errorf("a broken file: %s", name)
	}
	// the command takes the desk's session name
	var out strings.Builder
	if err := runLaunchArgsCommand(deskHome(t, map[string]deskAccount{"bob": {Key: "k2"}}), []string{"--desk", "Front desk – bob", "front-desk"}, &out); err != nil ||
		!strings.Contains(out.String(), "front-desk+desk-bob.json") {
		t.Fatalf("%v: %s", err, out.String())
	}
	if err := runLaunchArgsCommand(home, []string{"--desk", "Factory main", "front-desk"}, &out); err == nil {
		t.Error("a session that isn't a desk was given desk settings")
	}
}

// deskServer is a server with Admin's desk and bob's, a fake account router listing two Claude accounts and taking
// keys, and a chat-check that records its arguments and exits with code.
func deskServer(t *testing.T, code int) (*server, *[]string, string) {
	t.Helper()
	home := deskHome(t, nil)
	state := filepath.Join(home, "state")
	if err := os.MkdirAll(state, 0o750); err != nil {
		t.Fatal(err)
	}
	reg := `[{"id":"bob","name":"Bob","email":"bob@staff.example.com","port":8500,"last_message":"2026-12-04T00:00:00Z"}]`
	if err := os.WriteFile(filepath.Join(state, "desks.json"), []byte(reg), 0o600); err != nil {
		t.Fatal(err)
	}
	watchdog := filepath.Join(home, "factory-live", "jobs", "watchdog")
	if err := os.MkdirAll(watchdog, 0o750); err != nil {
		t.Fatal(err)
	}
	ran := filepath.Join(home, "ran")
	script := "#!/bin/sh\nprintf '%s|' \"$@\" >> " + ran + "\nexit " + string(rune('0'+code)) + "\n"
	if err := os.WriteFile(filepath.Join(watchdog, "chat-check"), []byte(script), 0o700); err != nil { //nolint:gosec // A test script.
		t.Fatal(err)
	}
	var got []string
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+fakeRouterKey {
			w.WriteHeader(401)
			return
		}
		b, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/admin/usage":
			_, _ = io.WriteString(w, `{"generated_at":1,"accounts":[{"id":"claude-a","name":"a@x","provider":"claude"},{"id":"claude-b","name":"b@x","provider":"claude"},{"id":"codex-c","name":"c@x","provider":"codex"}]}`)
		case "/admin/keys":
			got = append(got, string(b))
			if strings.Contains(string(b), `"prefer":"claude-a"`) { // the fake refuses any key preferring claude-a
				w.WriteHeader(409)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(router.Close)
	key := func(context.Context) (string, error) { return fakeRouterKey, nil }
	s := newServer(config{home: home, desksDir: state, store: testStore(t),
		aiUsage: usage.RouterSource{URL: router.URL + "/admin/usage", Key: key}, routerAdmin: accountLogins{base: router.URL, key: key}})
	return s, &got, ran
}

func deskCall(s *server, handler func(http.ResponseWriter, *http.Request), target, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	method := http.MethodPost
	if body == "" {
		method = http.MethodGet
	}
	handler(rec, httptest.NewRequest(method, target, strings.NewReader(body)))
	return rec
}

func TestPickAndRestartADeskAccount(t *testing.T) {
	s, keys, ran := deskServer(t, 0)
	// only Admin picks, only a desk that exists, only a Claude account the router lists now
	for body, want := range map[string]int{
		`{"sender":"bob","desk":"bob","account":"claude-b"}`:      403,
		`{"sender":"admin","desk":"nobody","account":"claude-b"}`: 404,
		`{"sender":"admin","desk":"bob","account":"codex-c"}`:     409,
		`{"sender":"admin","desk":"bob","account":"claude-z"}`:    409,
		`{"sender":"admin","desk":"bob","account":"claude-b"}`:    200,
	} {
		if rec := deskCall(s, s.setDeskAccount, "/desk-accounts", body); rec.Code != want {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	// picked, not applied: nothing reached the router or the desk
	if len(*keys) != 0 {
		t.Fatalf("the router heard of a pick: %q", *keys)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("a pick restarted the desk")
	}
	rec := deskCall(s, s.getDeskAccounts, "/desk-accounts?as=admin", "")
	var list struct {
		Desks []DeskAccountView `json:"desks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Desks) != 2 ||
		list.Desks[0] != (DeskAccountView{Desk: primaryAdminLogin, Name: frontDesk, Owner: primaryAdminLogin}) ||
		list.Desks[1] != (DeskAccountView{Desk: "bob", Name: "Front desk – bob", Owner: "bob", Chosen: "claude-b"}) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec := deskCall(s, s.getDeskAccounts, "/desk-accounts?as=bob", ""); rec.Code != 403 {
		t.Errorf("bob read desk accounts: %d", rec.Code)
	}

	// Restart now: Admin's, records his approval, gives the desk a key the router prefers claude-b for, and stops it
	if rec := deskCall(s, s.restartDesk, "/desk-accounts/restart", `{"sender":"bob","desk":"bob"}`); rec.Code != 403 {
		t.Fatalf("bob restarted: %d", rec.Code)
	}
	watchdog := make(chan struct{}, 1)
	s.desks.runner = &runner{gap: time.Minute, run: func() { watchdog <- struct{}{} }}
	rec = deskCall(s, s.restartDesk, "/desk-accounts/restart", `{"sender":"admin","desk":"bob"}`)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	select {
	case <-watchdog:
	case <-time.After(5 * time.Second):
		t.Fatal("the restart did not run the watchdog to start the desk again")
	}
	if s.desks.idle("bob", time.Now()) {
		t.Fatal("the restarted desk is idle, so the watchdog would leave it stopped")
	}
	all, err := readDeskAccounts(s.cfg.home)
	if err != nil {
		t.Fatal(err)
	}
	a := all["bob"]
	sum := sha256.Sum256([]byte(a.Key))
	want := `{"key_hash":"` + hex.EncodeToString(sum[:]) + `","label":"desk-bob","prefer":"claude-b"}`
	if len(a.Key) != 64 || a.Applied != "claude-b" || len(*keys) != 1 || (*keys)[0] != want {
		t.Fatalf("%+v %q", a, *keys)
	}
	if info, err := os.Stat(deskAccountsPath(s.cfg.home)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("desk-accounts.json: %v %v", info, err)
	}
	if raw, _ := os.ReadFile(ran); string(raw) != "stop|Front desk – bob|" {
		t.Fatalf("chat-check got %q", raw)
	}
	lines, err := s.cfg.store.ledgerRead(context.Background())
	if err != nil || len(lines) != 1 || lines[0]["sender"] != primaryAdminLogin {
		t.Fatalf("ledger %v %v", lines, err)
	}
	if scope, _ := lines[0]["scope"].(map[string]any); scope["kind"] != "desk_restart" || scope["desk"] != "bob" || scope["account"] != "claude-b" {
		t.Fatalf("ledger scope %v", lines[0])
	}

	// back to the top of the list: the same key, no preference
	deskCall(s, s.setDeskAccount, "/desk-accounts", `{"sender":"admin","desk":"bob","account":""}`)
	if rec := deskCall(s, s.restartDesk, "/desk-accounts/restart", `{"sender":"admin","desk":"bob"}`); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	again, _ := readDeskAccounts(s.cfg.home)
	if again["bob"].Key != a.Key || again["bob"].Applied != "" || (*keys)[1] != `{"key_hash":"`+hex.EncodeToString(sum[:])+`","label":"desk-bob","prefer":null}` {
		t.Fatalf("%+v %q", again["bob"], *keys)
	}
}

// A desk that isn't running, or an idle teammate's desk the watchdog leaves stopped, is left alone and takes the key at its
// next start; one still starting is asked again later; one that won't stop is an error the page shows.
func TestRestartADeskThatIsntRunningOrWontStop(t *testing.T) {
	for code, want := range map[int]string{4: `200 "restarted":false`, 5: `200 "restarted":false`, 0: `200 "restarted":true`,
		6: "409 ", 1: "503 ", 3: "503 ", 7: "503 "} {
		s, _, _ := deskServer(t, code)
		if err := writeDeskAccounts(s.cfg.home, map[string]deskAccount{primaryAdminLogin: {Chosen: "claude-b"}}); err != nil {
			t.Fatal(err)
		}
		rec := deskCall(s, s.restartDesk, "/desk-accounts/restart", `{"sender":"admin","desk":"admin"}`)
		status, part, _ := strings.Cut(want, " ")
		if fmt.Sprint(rec.Code) != status || !strings.Contains(rec.Body.String(), part) {
			t.Errorf("chat-check exit %d: %d %s", code, rec.Code, rec.Body)
		}
		// applied only once the desk stopped or will start on it; otherwise Restart now stays on the page
		got, _ := readDeskAccounts(s.cfg.home)
		if applied := got[primaryAdminLogin].Applied == "claude-b"; applied != (status == "200") || len(got[primaryAdminLogin].Key) != 64 {
			t.Errorf("chat-check exit %d: %+v", code, got[primaryAdminLogin])
		}
	}
}

// The approval is recorded before anything changes, and a key the router refused is never given to a launch: it waits as
// pending, and the same key goes again on the next press.
func TestARefusedKeyIsNeverLaunched(t *testing.T) {
	s, keys, ran := deskServer(t, 0)
	if err := writeDeskAccounts(s.cfg.home, map[string]deskAccount{"bob": {Chosen: "claude-a"}}); err != nil {
		t.Fatal(err)
	}
	rec := deskCall(s, s.restartDesk, "/desk-accounts/restart", `{"sender":"admin","desk":"bob"}`)
	lines, _ := s.cfg.store.ledgerRead(context.Background())
	got, _ := readDeskAccounts(s.cfg.home)
	pending := got["bob"].Pending
	if rec.Code != 409 || len(lines) != 1 || len(*keys) != 1 || got["bob"].Key != "" || len(pending) != 64 || got["bob"].Applied != "" {
		t.Fatalf("%d %s, ledger %d, router %q, %+v", rec.Code, rec.Body, len(lines), *keys, got["bob"])
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("a refused change stopped the desk")
	}
	args, err := launchArgs(s.cfg.home, "front-desk", "", "bob")
	if err != nil {
		t.Fatal(err)
	}
	if name, set := settingsOf(t, args); name != "front-desk.json" || set["env"] != nil {
		t.Fatalf("a launch carried the refused key: %s %v", name, set)
	}
	got["bob"] = deskAccount{Pending: pending, Chosen: "claude-b"}
	if err := writeDeskAccounts(s.cfg.home, got); err != nil {
		t.Fatal(err)
	}
	if rec := deskCall(s, s.restartDesk, "/desk-accounts/restart", `{"sender":"admin","desk":"bob"}`); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	got, _ = readDeskAccounts(s.cfg.home)
	if got["bob"].Key != pending || got["bob"].Pending != "" || got["bob"].Applied != "claude-b" {
		t.Fatalf("%+v", got["bob"])
	}
}
