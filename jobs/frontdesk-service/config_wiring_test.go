package frontdesk

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestConfigWizardSetsAndChecks(t *testing.T) {
	var revoked atomic.Bool
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer health.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/auth.test") && revoked.Load():
			_, _ = w.Write([]byte(`{"ok":false,"error":"token_revoked"}`))
		case strings.HasSuffix(r.URL.Path, "/auth.test"):
			_, _ = w.Write([]byte(`{"ok":true,"url":"https://acme.slack.com/","team_id":"T1","user_id":"UBOT","bot_id":"BBOT"}`))
		case r.FormValue("channel") == "C0RELEASE":
			_, _ = w.Write([]byte(`{"ok":true,"channel":{"name":"releases","is_member":true}}`))
		case r.FormValue("channel") == "C0OUTSIDE":
			_, _ = w.Write([]byte(`{"ok":true,"channel":{"name":"general","is_member":false}}`))
		default:
			_, _ = w.Write([]byte(`{"ok":false,"error":"channel_not_found"}`))
		}
	}))
	defer api.Close()
	defer func(was string) { slackAPI = was }(slackAPI)
	slackAPI = api.URL + "/api/"

	home := t.TempDir()
	t.Setenv("FACTORY_CONFIG", "")
	run := func(stdin string, args ...string) (int, string) {
		var out, errs bytes.Buffer
		code := configCommand(home, args, strings.NewReader(stdin), &out, &errs)
		return code, out.String() + errs.String()
	}
	if code, out := run("", "check"); code != 0 || !strings.Contains(out, "Nothing configured") {
		t.Fatalf("empty: %d %s", code, out)
	}
	if code, out := run("", "set", "health.url="+health.URL); code != 0 {
		t.Fatal(out)
	}
	if code, out := run("", "check"); code != 0 || !strings.Contains(out, "ok    health now:") {
		t.Errorf("health alone was not checked: %d\n%s", code, out)
	}
	if code, out := run("", "set", "release.repo=acme/shop", "release.branch=main", "release.deploy.command=./deploy.sh",
		"health.url="+health.URL, "health.watch_minutes:=15"); code != 0 {
		t.Fatalf("set: %s", out)
	}
	if code, out := run("", "set", "release.deploy.command="); code == 0 || !strings.Contains(out, "deploy") {
		t.Errorf("an invalid step was accepted: %s", out)
	}
	code, token := run("xoxb-test\n", "secret", "slack-bot")
	if code != 0 {
		t.Fatalf("secret: %s", token)
	}
	if code, out := run("", "set", "slack.token_file="+strings.TrimSpace(token),
		"slack.channels.releases=C0RELEASE", "slack.channels.general=C0OUTSIDE", "slack.channels.gone=C0MISSING"); code != 0 {
		t.Fatalf("set slack: %s", out)
	}
	code, out := run("", "check")
	if code != 1 {
		t.Errorf("check passed with two channel problems:\n%s", out)
	}
	for _, want := range []string{"ok    deploy: ./deploy.sh (a command: check shows it but does not run it)", "ok    health now:", "ok    Slack bot UBOT in acme.slack.com",
		"ok    channel releases: #releases", "FIX   channel general (C0OUTSIDE): the bot is not in it", "/invite @UBOT",
		"FIX   channel gone (C0MISSING)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if code, out := run("", "unset", "slack.channels.general", "slack.channels.gone"); code != 0 {
		t.Fatal(out)
	}
	if code, out := run("", "check"); code != 0 || !strings.Contains(out, "All set.") {
		t.Errorf("after fixing: %d\n%s", code, out)
	}
	revoked.Store(true) // check asks Slack each time, so a revoked token shows
	if code, out := run("", "check"); code != 1 || !strings.Contains(out, "FIX   Slack: auth.test") {
		t.Errorf("a revoked token passed: %d\n%s", code, out)
	}
	if info, _ := os.Stat(filepath.Join(home, ".config", "factory", "secrets", "slack-bot")); info.Mode().Perm() != 0o600 {
		t.Errorf("secret mode %v", info.Mode().Perm())
	}
}
