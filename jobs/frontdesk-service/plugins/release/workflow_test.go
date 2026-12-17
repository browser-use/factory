package release

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/factoryconfig"
)

// fakeGH writes a gh stand-in that logs its arguments. Run 7, an unrelated run created a moment
// ago, is listed all along; run 42 appears once the workflow is dispatched.
func fakeGH(t *testing.T, watchExit int) (string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	created := time.Now().UTC().Format(time.RFC3339)
	unrelated := `{"databaseId":7,"createdAt":"` + created + `"}`
	ours := `{"databaseId":42,"createdAt":"` + created + `"}`
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\n" +
		"case \"$1 $2\" in\n" +
		"'workflow run') touch " + dir + "/dispatched ;;\n" +
		"'run list') if [ -e " + dir + "/dispatched ]; then echo '[" + unrelated + "," + ours + "]'; else echo '[" + unrelated + "]'; fi ;;\n" +
		"'run watch') exit " + map[bool]string{true: "0", false: "1"}[watchExit == 0] + " ;;\n" +
		"esac\n"
	path := filepath.Join(dir, "gh")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path, log
}

func TestWorkflowHook(t *testing.T) {
	gh, log := fakeGH(t, 0)
	out := &bytes.Buffer{}
	r := &Runner{Config: factoryconfig.Config{Release: &factoryconfig.Release{Repo: "acme/shop", Branch: "main"}}, GH: gh, Out: out, Now: time.Now}
	hook := factoryconfig.Hook{Workflow: "deploy.yml", Inputs: map[string]string{"ref": "$SHA", "back": "$PREVIOUS_SHA", "note": "${HOME} $$ $9; rm -rf /"}}
	if err := r.run(context.Background(), hook, "abc1234", "def5678"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	calls, _ := os.ReadFile(log)
	list := "run list --repo acme/shop --workflow deploy.yml --branch main --event workflow_dispatch --limit 20 --json databaseId,createdAt"
	want := []string{
		list,
		"workflow run deploy.yml --repo acme/shop --ref main -f back=def5678 -f note=${HOME} $$ $9; rm -rf / -f ref=abc1234",
		list,
		"run watch 42 --repo acme/shop --exit-status --interval 15",
	}
	if got := strings.Split(strings.TrimSpace(string(calls)), "\n"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("gh calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestWorkflowHookFailedRun(t *testing.T) {
	gh, _ := fakeGH(t, 1)
	r := &Runner{Config: factoryconfig.Config{Release: &factoryconfig.Release{Repo: "acme/shop", Branch: "main"}}, GH: gh, Out: &bytes.Buffer{}, Now: time.Now}
	if err := r.run(context.Background(), factoryconfig.Hook{Workflow: "deploy.yml"}, "abc1234", ""); err == nil {
		t.Error("a failed run passed")
	}
}

func TestWorkflowRunNeverAppears(t *testing.T) {
	dir := t.TempDir()
	gh := filepath.Join(dir, "gh")
	if err := os.WriteFile(gh, []byte("#!/bin/sh\n[ \"$1 $2\" = 'run list' ] && echo '[]'\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	defer func(d time.Duration) { findRunFor = d }(findRunFor)
	findRunFor = 0
	r := &Runner{Config: factoryconfig.Config{Release: &factoryconfig.Release{Repo: "acme/shop", Branch: "main"}}, GH: gh, Out: &bytes.Buffer{}, Now: time.Now}
	if err := r.run(context.Background(), factoryconfig.Hook{Workflow: "deploy.yml"}, "abc1234", ""); err == nil || !strings.Contains(err.Error(), "did not appear") {
		t.Errorf("got %v", err)
	}
}
