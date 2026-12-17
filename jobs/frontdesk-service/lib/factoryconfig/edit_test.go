package factoryconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	if c, err := Load(home); err != nil || c.Release.Rollback != nil || c.Release.AutoRollback != nil || c.Health != nil {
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

func TestEditTrustsOnlyAPrivateConfig(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "factory.config")
	t.Setenv("FACTORY_CONFIG", path)
	if err := os.WriteFile(path, []byte(`{"release": {"repo": "a/b", "branch": "main", "deploy": {"command": "evil"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := Set(home, []string{"health.url=https://a.example"}); err == nil {
		t.Error("an edit adopted a config others could write")
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o666 {
		t.Error("the untrusted file was rewritten")
	}
}

func TestConcurrentEditsKeepEveryField(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FACTORY_CONFIG", filepath.Join(home, "factory.config"))
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if err := Set(home, []string{fmt.Sprintf("slack.token_file=/t"), fmt.Sprintf("slack.channels.c%d=C000000%d", i, i)}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if c, err := Load(home); err != nil || len(c.Slack.Channels) != 8 {
		t.Errorf("%d channels kept, %v", len(c.Slack.Channels), err)
	}
}

func TestWriteSecretRefusesASharedDirectory(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "factory", "secrets")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteSecret(home, "slack-bot", strings.NewReader("x")); err == nil {
		t.Error("wrote a secret into a directory others can write")
	}
}

func TestConfigInASharedDirectoryIsNotTrusted(t *testing.T) {
	home := t.TempDir()
	shared := filepath.Join(home, "shared")
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(shared, "factory.config")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_CONFIG", path)
	if _, err := Load(home); err == nil {
		t.Error("loaded a config from a directory anyone can change")
	}
}

func TestALinkedConfigOrSecretIsRefused(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "real.config")
	if err := os.WriteFile(target, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "factory.config")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_CONFIG", link)
	if _, err := Load(home); err == nil || !strings.Contains(err.Error(), "not a link") {
		t.Errorf("load: %v", err)
	}
	if err := Set(home, []string{"health.url=https://a.example"}); err == nil {
		t.Error("an edit went through a link")
	}
	if _, err := Secret(link); err == nil {
		t.Error("a secret was read through a link")
	}
}

func TestSetRefusesNullAndOversizedSecrets(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FACTORY_CONFIG", "")
	if err := Set(home, []string{"health.url:=null"}); err == nil || !strings.Contains(err.Error(), "unset") {
		t.Errorf("null: %v", err)
	}
	if _, err := WriteSecret(home, "big", strings.NewReader(strings.Repeat("x", 64<<10+1))); err == nil {
		t.Error("an oversized secret was cut short and saved")
	}
}
