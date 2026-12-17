package frontdesk

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/slack"
)

// An install with its own Slack app names a token file in factory.config; every call then carries it.
func TestOwnSlackAppCarriesItsToken(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "factory")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "slack-token"), []byte("xoxb-own\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "factory.config"), []byte(`{"slack": {"token_file": "~/.config/factory/slack-token"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_CONFIG", "")
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auths = append(auths, r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"ok":true,"url":"https://acme.slack.com/","team_id":"T1","user_id":"UBOT","bot_id":"BBOT"}`))
	}))
	defer srv.Close()
	defer func(api string) { slackAPI = api }(slackAPI)
	slackAPI = srv.URL + "/api/"
	defer func(team string) { ourSlackTeam = team }(ourSlackTeam)
	ourSlackTeam = ""

	var cfg slack.Config
	if err := useOwnSlackApp(&cfg, home); err != nil {
		t.Fatal(err)
	}
	if cfg.BotAPI != slackAPI || cfg.ReadAPI != slackAPI {
		t.Fatalf("APIs %q %q, want Slack's own", cfg.BotAPI, cfg.ReadAPI)
	}
	if cfg.BotUser != "UBOT" || cfg.BotID != "BBOT" || cfg.Workspace != "acme" || ourSlackTeam != "T1" {
		t.Errorf("identity %q %q %q %q", cfg.BotUser, cfg.BotID, cfg.Workspace, ourSlackTeam)
	}
	if _, err := cfg.NewReader().Call(context.Background(), "auth.test", nil); err != nil {
		t.Fatal(err)
	}
	if len(auths) != 2 || auths[0] != "Bearer xoxb-own" || auths[1] != "Bearer xoxb-own" {
		t.Errorf("Authorization headers %q, want the token from the file on each call", auths)
	}
	// a second start reads the identity from its cache
	var again slack.Config
	if err := useOwnSlackApp(&again, home); err != nil || len(auths) != 2 || again.BotUser != "UBOT" || again.BotID != "BBOT" || again.Workspace != "acme" {
		t.Errorf("second start: %+v %v, %d calls", again, err, len(auths))
	}
}

func TestNoSlackSectionLeavesSlackOff(t *testing.T) {
	t.Setenv("FACTORY_CONFIG", filepath.Join(t.TempDir(), "none"))
	var cfg slack.Config
	if err := useOwnSlackApp(&cfg, t.TempDir()); err != nil || cfg.BotAPI != "" {
		t.Errorf("no config: %q %v", cfg.BotAPI, err)
	}
}

// A cache others could have written is not trusted, and a cache that cannot be written still yields the identity.
func TestOwnSlackIdentityCache(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"ok":true,"url":"https://acme.slack.com/","team_id":"T1","user_id":"UBOT","bot_id":"BBOT"}`))
	}))
	defer srv.Close()
	defer func(api string) { slackAPI = api }(slackAPI)
	slackAPI = srv.URL + "/api/"
	slack.UseToken(slackAPI, "xoxb-cache")

	path := filepath.Join(t.TempDir(), "own-app.json")
	if _, err := ownSlackIdentity(context.Background(), path, "xoxb-cache"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
	if id, err := ownSlackIdentity(context.Background(), path, "xoxb-cache"); err != nil || id.User != "UBOT" || calls != 2 {
		t.Errorf("a shared cache was trusted: %+v %v, %d calls", id, err, calls)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("cache left at %v", info.Mode().Perm())
	}
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := ownSlackIdentity(context.Background(), filepath.Join(blocked, "own-app.json"), "xoxb-cache")
	if err == nil || id.User != "UBOT" {
		t.Errorf("an unwritable cache lost the identity: %+v %v", id, err)
	}
}
