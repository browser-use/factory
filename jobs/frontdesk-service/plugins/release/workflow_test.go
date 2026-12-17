package release

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/factoryconfig"
)

// fakeGH writes a gh stand-in that logs its arguments; workflow run prints the given output.
func fakeGH(t *testing.T, runOutput string, watchExit int) (string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\n" +
		"case \"$1 $2\" in\n" +
		"'workflow run') printf '%s\\n' '" + runOutput + "' ;;\n" +
		"'run watch') exit " + map[bool]string{true: "0", false: "1"}[watchExit == 0] + " ;;\n" +
		"esac\n"
	path := filepath.Join(dir, "gh")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path, log
}

func workflowRunner(gh string) *Runner {
	return &Runner{Config: factoryconfig.Config{Release: &factoryconfig.Release{Repo: "acme/shop", Branch: "main"}}, GH: gh, Out: &bytes.Buffer{}, Now: time.Now}
}

const created = "https://github.com/acme/shop/actions/runs/42"

func TestWorkflowHookFollowsTheRunItStarted(t *testing.T) {
	gh, log := fakeGH(t, created, 0)
	hook := factoryconfig.Hook{Workflow: "deploy.yml", Inputs: map[string]string{"ref": "$SHA", "back": "$PREVIOUS_SHA", "note": "$SHA256 ${HOME} $$SHA; rm -rf /"}}
	if err := workflowRunner(gh).run(context.Background(), hook, "abc1234", "def5678"); err != nil {
		t.Fatal(err)
	}
	calls, _ := os.ReadFile(log)
	want := "workflow run deploy.yml --repo acme/shop --ref main -f back=def5678 -f note=$SHA256 ${HOME} $$SHA; rm -rf / -f ref=abc1234\n" +
		"run watch 42 --repo acme/shop --exit-status --interval 15"
	if got := strings.TrimSpace(string(calls)); got != want {
		t.Errorf("gh calls:\n%s\nwant:\n%s", got, want)
	}
}

func TestWorkflowHookFailedRun(t *testing.T) {
	gh, log := fakeGH(t, created, 1)
	if err := workflowRunner(gh).run(context.Background(), factoryconfig.Hook{Workflow: "deploy.yml"}, "abc1234", ""); err == nil {
		t.Error("a failed run passed")
	}
	if calls, _ := os.ReadFile(log); !strings.HasSuffix(strings.TrimSpace(string(calls)), "run watch 42 --repo acme/shop --exit-status --interval 15") {
		t.Errorf("the failure did not come from following run 42:\n%s", calls)
	}
}

func TestWorkflowHookWithoutARunURL(t *testing.T) {
	gh, log := fakeGH(t, "Created workflow_dispatch event for deploy.yml at main", 0)
	err := workflowRunner(gh).run(context.Background(), factoryconfig.Hook{Workflow: "deploy.yml"}, "abc1234", "")
	if err == nil || !strings.Contains(err.Error(), "did not say which run") {
		t.Errorf("got %v", err)
	}
	if calls, _ := os.ReadFile(log); strings.Contains(string(calls), "run watch") {
		t.Error("followed a run it could not name")
	}
}

func TestCheckFindsTheWorkflow(t *testing.T) {
	srv := httptest.NewServer(&health{})
	defer srv.Close()
	for _, view := range []int{0, 1} {
		dir := t.TempDir()
		gh := filepath.Join(dir, "gh")
		script := "#!/bin/sh\n[ \"$1 $2 $3 $4 $5\" = 'workflow view deploy.yml --repo acme/shop' ] && exit " + strconv.Itoa(view) + "\nexit 9\n"
		if err := os.WriteFile(gh, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		r, out := runner(t, srv.URL, "", "", nil)
		r.GH, r.Config.Release.Deploy = gh, factoryconfig.Hook{Workflow: "deploy.yml"}
		err := r.Check(context.Background())
		if (err == nil) != (view == 0) {
			t.Errorf("gh workflow view exit %d: check said %v\n%s", view, err, out)
		}
	}
}
