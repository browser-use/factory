package factoryconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const example = `{
  "release": {
    "repo": "acme/shop", "branch": "main",
    "deploy":   {"command": "./deploy.sh \"$SHA\""},
    "rollback": {"command": "./deploy.sh \"$PREVIOUS_SHA\""}
  },
  "health": {"url": "https://shop.example.com/healthz", "watch_minutes": 30},
  "slack": {"token_file": "~/.config/factory/slack-token", "channels": {"releases": "C0RELEASES", "incidents": "C0INCIDENTS"}}
}`

func TestParseExample(t *testing.T) {
	c, err := Parse([]byte(example), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	if !c.Release.AutoRollbackOn() {
		t.Error("a rollback hook rolls back automatically unless turned off")
	}
	if c.Slack.TokenFile != "/home/me/.config/factory/slack-token" {
		t.Errorf("token file %q: ~ not expanded", c.Slack.TokenFile)
	}
	if c.Health.WatchMinutes != 30 || c.Slack.Channels["incidents"] != "C0INCIDENTS" {
		t.Errorf("parsed %+v %+v", c.Health, c.Slack)
	}
}

func TestParseRefuses(t *testing.T) {
	for name, raw := range map[string]string{
		"typo":                  `{"relase": {}}`,
		"no deploy":             `{"release": {"repo": "a/b", "branch": "main"}}`,
		"no repo":               `{"release": {"branch": "main", "deploy": {"command": "x"}}}`,
		"empty rollback":        `{"release": {"repo": "a/b", "branch": "main", "deploy": {"command": "x"}, "rollback": {"command": " "}}}`,
		"auto without rollback": `{"release": {"repo": "a/b", "branch": "main", "deploy": {"command": "x"}, "auto_rollback": true}}`,
		"null":                  `null`,
		"bad url":               `{"health": {"url": "ftp://x"}}`,
		"too short a watch":     `{"health": {"url": "https://x", "watch_minutes": 10}}`,
		"inline token":          `{"slack": {"token": "xoxb-1"}}`,
		"two values":            `{} {}`,
		"channel name":          `{"slack": {"token_file": "t", "channels": {"releases": "#releases"}}}`,
	} {
		if _, err := Parse([]byte(raw), "/h"); err == nil {
			t.Errorf("%s: accepted %s", name, raw)
		}
	}
	off, err := Parse([]byte(`{"release": {"repo": "a/b", "branch": "main", "deploy": {"command": "x"}, "rollback": {"command": "y"}, "auto_rollback": false}}`), "/h")
	if err != nil || off.Release.AutoRollbackOn() {
		t.Errorf("auto_rollback false: %v %v", off.Release.AutoRollbackOn(), err)
	}
}

func TestLoadMissingIsEmpty(t *testing.T) {
	t.Setenv("FACTORY_CONFIG", filepath.Join(t.TempDir(), "none"))
	c, err := Load("/h")
	if err != nil || c.Release != nil || c.Health != nil || c.Slack != nil {
		t.Errorf("missing file: %+v %v", c, err)
	}
}

func TestToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("xoxb-test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil { // explicit: WriteFile is subject to the umask
		t.Fatal(err)
	}
	s := Slack{TokenFile: path}
	if _, err := s.Token(); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("a world-readable token was read: %v", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if token, err := s.Token(); err != nil || token != "xoxb-test" {
		t.Errorf("token %q %v", token, err)
	}
}

func TestParseWorkflowAndDatadog(t *testing.T) {
	c, err := Parse([]byte(`{
  "release": {"repo": "acme/shop", "branch": "main",
    "deploy": {"workflow": "deploy.yml", "inputs": {"ref": "$SHA"}},
    "rollback": {"workflow": "deploy.yml", "inputs": {"ref": "$PREVIOUS_SHA"}}},
  "health": {"datadog": {"site": "us5.datadoghq.com", "api_key_file": "~/dd-api", "app_key_file": "~/dd-app",
    "requests": "sum:trace.http.request.hits{service:shop}.as_count()", "errors": "sum:trace.http.request.errors{service:shop}.as_count()"}}
}`), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	if c.Health.Datadog.APIKeyFile != "/home/me/dd-api" || c.Release.Deploy.Inputs["ref"] != "$SHA" {
		t.Errorf("parsed %+v %+v", c.Health.Datadog, c.Release.Deploy)
	}
	for name, raw := range map[string]string{
		"command and workflow": `{"release": {"repo": "a/b", "branch": "main", "deploy": {"command": "x", "workflow": "d.yml"}}}`,
		"workflow, no repo":    `{"release": {"branch": "main", "deploy": {"workflow": "d.yml"}}}`,
		"workflow, no branch":  `{"release": {"repo": "a/b", "deploy": {"workflow": "d.yml"}}}`,
		"branch with ..":       `{"release": {"repo": "a/b", "branch": "release..prod", "deploy": {"command": "x"}}}`,
		"branch ending .lock":  `{"release": {"repo": "a/b", "branch": "main.lock", "deploy": {"command": "x"}}}`,
		"hidden component":     `{"release": {"repo": "a/b", "branch": "_release/.hidden", "deploy": {"command": "x"}}}`,
		"inner .lock":          `{"release": {"repo": "a/b", "branch": "_release/foo.lock/bar", "deploy": {"command": "x"}}}`,
		"workflow path":        `{"release": {"repo": "a/b", "branch": "main", "deploy": {"workflow": "../d.yml"}}}`,
		"workflow dot-dot":     `{"release": {"repo": "a/b", "branch": "main", "deploy": {"workflow": ".."}}}`,
		"workflow blank":       `{"release": {"repo": "a/b", "branch": "main", "deploy": {"workflow": " "}}}`,
		"blank branch":         `{"release": {"repo": "a/b", "branch": " ", "deploy": {"command": "x"}}}`,
		"branch with a CR":     "{\"release\": {\"repo\": \"a/b\", \"branch\": \"main\\rx\", \"deploy\": {\"command\": \"x\"}}}",
		"inputs on a command":  `{"release": {"deploy": {"command": "x", "inputs": {"a": "b"}}}}`,
		"url and datadog":      `{"health": {"url": "https://x", "datadog": {"site": "datadoghq.com", "api_key_file": "a", "app_key_file": "b", "requests": "r", "errors": "e"}}}`,
		"neither":              `{"health": {"watch_minutes": 5}}`,
		"not a datadog site":   `{"health": {"datadog": {"site": "evil.example.com", "api_key_file": "a", "app_key_file": "b", "requests": "r", "errors": "e"}}}`,
		"no errors query":      `{"health": {"datadog": {"site": "datadoghq.eu", "api_key_file": "a", "app_key_file": "b", "requests": "r"}}}`,
	} {
		if _, err := Parse([]byte(raw), "/h"); err == nil {
			t.Errorf("%s: accepted %s", name, raw)
		}
	}
}

func TestLoadRefusesAConfigOthersCanWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "factory.config")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_CONFIG", path)
	if _, err := Load("/h"); err != nil {
		t.Fatalf("a private config: %v", err)
	}
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := Load("/h"); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("a world-writable config was loaded: %v", err)
	}
}
