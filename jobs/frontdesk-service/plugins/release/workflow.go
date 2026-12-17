package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/factoryconfig"
)

// findRunFor is how long dispatch looks for the run it started before giving up.
var findRunFor = 2 * time.Minute

// dispatch starts the hook's workflow on release.branch and waits for that run's result.
// Inputs go to gh as separate arguments, with only $SHA and $PREVIOUS_SHA replaced.
func (r *Runner) dispatch(ctx context.Context, hook factoryconfig.Hook, sha, previous string) error {
	rel := *r.Config.Release
	gh := r.GH
	if gh == "" {
		gh = "gh"
	}
	args := []string{"workflow", "run", hook.Workflow, "--repo", rel.Repo, "--ref", rel.Branch}
	keys := make([]string, 0, len(hook.Inputs))
	for k := range hook.Inputs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		value := strings.NewReplacer("$PREVIOUS_SHA", previous, "$SHA", sha).Replace(hook.Inputs[k])
		args = append(args, "-f", k+"="+value)
	}
	before, err := r.listRuns(ctx, gh, rel, hook.Workflow)
	if err != nil {
		return err
	}
	if err := r.gh(ctx, gh, nil, args...); err != nil {
		return fmt.Errorf("dispatching %s: %w", hook.Workflow, err)
	}
	id, err := r.findRun(ctx, gh, rel, hook.Workflow, before)
	if err != nil {
		return err
	}
	r.say("following run %d of %s", id, hook.Workflow)
	return r.gh(ctx, gh, nil, "run", "watch", strconv.FormatInt(id, 10), "--repo", rel.Repo, "--exit-status", "--interval", "15")
}

type workflowRun struct {
	ID        int64     `json:"databaseId"`
	CreatedAt time.Time `json:"createdAt"`
}

// listRuns lists the workflow's latest dispatched runs on the release branch.
func (r *Runner) listRuns(ctx context.Context, gh string, rel factoryconfig.Release, workflow string) ([]workflowRun, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out bytes.Buffer
	err := r.gh(ctx, gh, &out, "run", "list", "--repo", rel.Repo, "--workflow", workflow, "--branch", rel.Branch,
		"--event", "workflow_dispatch", "--limit", "20", "--json", "databaseId,createdAt")
	if err != nil {
		return nil, fmt.Errorf("listing %s runs: %w", workflow, err)
	}
	var runs []workflowRun
	if err := json.Unmarshal(out.Bytes(), &runs); err != nil {
		return nil, fmt.Errorf("listing %s runs: %w", workflow, err)
	}
	return runs, nil
}

// findRun waits for the run the dispatch started: the oldest one that was not there before it.
// A run someone else dispatches in the same moment cannot be told apart, so releases run one at a time.
func (r *Runner) findRun(ctx context.Context, gh string, rel factoryconfig.Release, workflow string, before []workflowRun) (int64, error) {
	seen := map[int64]bool{}
	for _, run := range before {
		seen[run.ID] = true
	}
	deadline := time.Now().Add(findRunFor)
	for {
		runs, err := r.listRuns(ctx, gh, rel, workflow)
		if err != nil {
			return 0, err
		}
		var found *workflowRun
		for i, run := range runs {
			if !seen[run.ID] && (found == nil || run.CreatedAt.Before(found.CreatedAt)) {
				found = &runs[i]
			}
		}
		if found != nil {
			return found.ID, nil
		}
		if time.Now().After(deadline) {
			return 0, errors.New("the dispatched " + workflow + " run did not appear")
		}
		if err := wait(ctx, 3*time.Second); err != nil {
			return 0, err
		}
	}
}

// gh runs the gh CLI; its output goes to out, or to the release log.
func (r *Runner) gh(ctx context.Context, gh string, out *bytes.Buffer, args ...string) error {
	cmd := exec.CommandContext(ctx, gh, args...) //nolint:gosec // fixed gh subcommands; values are separate arguments
	cmd.Stdout, cmd.Stderr = r.Out, r.Out
	if out != nil {
		cmd.Stdout = out
	}
	return cmd.Run()
}
