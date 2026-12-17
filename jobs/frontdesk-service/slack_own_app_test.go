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
	if err := useOwnSlackApp(&slack.Config{}, home); err != nil || len(auths) != 2 {
		t.Errorf("identity asked again: %v, %d calls", err, len(auths))
	}
}

func TestNoSlackSectionLeavesSlackOff(t *testing.T) {
	t.Setenv("FACTORY_CONFIG", filepath.Join(t.TempDir(), "none"))
	var cfg slack.Config
	if err := useOwnSlackApp(&cfg, t.TempDir()); err != nil || cfg.BotAPI != "" {
		t.Errorf("no config: %q %v", cfg.BotAPI, err)
	}
}
