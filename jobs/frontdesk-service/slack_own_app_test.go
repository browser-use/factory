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
	var cfg slack.Config
	if err := useOwnSlackApp(&cfg, home); err != nil {
		t.Fatal(err)
	}
	if cfg.BotAPI != slackAPI || cfg.ReadAPI != slackAPI {
		t.Fatalf("APIs %q %q, want Slack's own", cfg.BotAPI, cfg.ReadAPI)
	}

	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	slack.UseToken(srv.URL+"/api/", "xoxb-own")
	if _, err := (slack.Config{ReadAPI: srv.URL + "/api/"}).NewReader().Call(context.Background(), "auth.test", nil); err != nil {
		t.Fatal(err)
	}
	if got != "Bearer xoxb-own" {
		t.Errorf("Authorization = %q", got)
	}
}

func TestNoSlackSectionLeavesSlackOff(t *testing.T) {
	t.Setenv("FACTORY_CONFIG", filepath.Join(t.TempDir(), "none"))
	var cfg slack.Config
	if err := useOwnSlackApp(&cfg, t.TempDir()); err != nil || cfg.BotAPI != "" {
		t.Errorf("no config: %q %v", cfg.BotAPI, err)
	}
}
