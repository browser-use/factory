package frontdesk

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Every skill says how its session starts (skills/*/SKILL.md: model: and connectors:).
func TestEverySkillHasLaunchHeader(t *testing.T) {
	dirs, err := filepath.Glob("../../skills/*/SKILL.md")
	if err != nil || len(dirs) == 0 {
		t.Fatalf("no skills found: %v", err)
	}
	for _, p := range dirs {
		if _, err := readSkillHeader(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestLaunchArgs(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "factory-live", "skills", "slack")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: slack\nmodel: sonnet\nconnectors: [slack-bot, datadog]\n---\nbody\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(home, "base.json")
	if err := os.WriteFile(base, []byte(`{"autoCompactWindow":300000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	args, err := launchArgs(home, "slack", base, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != 4 || args[0] != "--model" || args[1] != "claude-sonnet-5-5" || args[2] != "--settings" {
		t.Fatalf("args = %q", args)
	}
	raw, err := os.ReadFile(args[3])
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, want := range []string{`"autoCompactWindow":300000`, `"grafana"`, `"work-access"`, `"product-api"`} {
		if !strings.Contains(s, want) {
			t.Errorf("settings %s lacks %s", s, want)
		}
	}
	if strings.Contains(s, "Datadog") {
		t.Errorf("settings %s denies Datadog, which the skill lists", s)
	}
}

func TestReadSkillHeaderRejects(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"missing":   "---\nname: x\nmodel: opus\n---\n",
		"model":     "---\nmodel: haiku\nconnectors: []\n---\n",
		"connector": "---\nmodel: opus\nconnectors: [jira]\n---\n",
		"block":     "---\nmodel: opus\nconnectors: datadog\n---\n",
		"unclosed":  "---\nmodel: opus\nconnectors: [datadog]\n",
		"empty":     "---\nmodel: opus\nconnectors: [datadog,,]\n---\n",
	} {
		p := filepath.Join(dir, name+".md")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readSkillHeader(p); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	p := filepath.Join(dir, "ok.md")
	_ = os.WriteFile(p, []byte("---\nmodel: inherit\nconnectors: []\n---\n"), 0o600)
	h, err := readSkillHeader(p)
	if err != nil || len(h.connectors) != 0 || !slices.Equal(h.deniedServers(), []string{"datadog", "grafana", "product-api", "product-api-production", "work-access"}) {
		t.Fatalf("ok header: %+v %v %v", h, h.deniedServers(), err)
	}
}
