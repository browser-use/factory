package factoryconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetBuildsTheFileAndKeepsItValid(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FACTORY_CONFIG", "")
	release := []string{"release.repo=acme/shop", "release.branch=main", "release.deploy.command=./deploy.sh --tag=a:=b", "release.rollback.command=./rollback.sh", "release.auto_rollback:=false"}
	if err := Set(home, release); err != nil {
		t.Fatal(err)
	}
	if err := Set(home, []string{"health.url=https://shop.example/health", "health.watch_minutes:=20"}); err != nil {
		t.Fatal(err)
	}
	path := Path(home)
	first, _ := os.ReadFile(path)
	if err := Set(home, release); err != nil { // the same again changes nothing
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(path); string(again) != string(first) {
		t.Errorf("running the same step again changed the file:\n%s\n%s", first, again)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", info.Mode().Perm())
	}
	c, err := Load(home)
	if err != nil || c.Release.Deploy.Command != "./deploy.sh --tag=a:=b" || c.Release.AutoRollbackOn() || c.Health.WatchMinutes != 20 {
		t.Fatalf("%+v %v", c, err)
	}

	// a change that would leave the file invalid is refused and leaves it as it was
	for _, bad := range [][]string{{"release.deploy.command="}, {"health.watch_minutes:=5"}, {"release.typo=x"}, {"slack.token_file=/t", "slack.channels.releases=releases"}, {"release.repo"}, {"release..x=1"}, {"health.url:={"}} {
		if err := Set(home, bad); err == nil {
			t.Errorf("%v: accepted", bad)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != string(first) {
		t.Errorf("a refused change was written")
	}

	if err := Unset(home, []string{"release.rollback", "release.auto_rollback"}); err != nil {
		t.Fatal(err)
	}
	if err := Unset(home, []string{"health", "slack.channels"}); err != nil { // slack was never set: nothing to remove
		t.Fatal(err)
	}
	if c, err := Load(home); err != nil || c.Release.Rollback != nil || c.Health != nil {
		t.Errorf("after unset: %+v %v", c, err)
	}
}

func TestSetRefusesAFileThatIsNotJSON(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FACTORY_CONFIG", filepath.Join(home, "factory.config"))
	if err := os.WriteFile(Path(home), []byte("release = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Set(home, []string{"health.url=https://a.example"}); err == nil || !strings.Contains(err.Error(), "fix or remove") {
		t.Errorf("got %v", err)
	}
}

func TestWriteSecret(t *testing.T) {
	home := t.TempDir()
	path, err := WriteSecret(home, "slack-bot", strings.NewReader("  xoxb-1  \n"))
	if err != nil {
		t.Fatal(err)
	}
	if s, err := Secret(path); err != nil || s != "xoxb-1" {
		t.Errorf("%q %v", s, err)
	}
	for _, name := range []string{"../x", "Slack", "", "-x"} {
		if _, err := WriteSecret(home, name, strings.NewReader("v")); err == nil {
			t.Errorf("name %q accepted", name)
		}
	}
	if _, err := WriteSecret(home, "empty", strings.NewReader(" \n")); err == nil {
		t.Error("an empty secret was stored")
	}
}
