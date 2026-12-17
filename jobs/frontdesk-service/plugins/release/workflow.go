package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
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
		value := os.Expand(hook.Inputs[k], func(name string) string {
			switch name {
			case "SHA":
				return sha
			case "PREVIOUS_SHA":
				return previous
			}
			return "$" + name
		})
		args = append(args, "-f", k+"="+value)
	}
	started := r.Now().Add(-5 * time.Second) // GitHub's clock may run a little behind ours
	if err := r.gh(ctx, gh, nil, args...); err != nil {
		return fmt.Errorf("dispatching %s: %w", hook.Workflow, err)
	}
	id, err := r.findRun(ctx, gh, rel, hook.Workflow, started)
	if err != nil {
		return err
	}
	r.say("following run %d of %s", id, hook.Workflow)
	return r.gh(ctx, gh, nil, "run", "watch", strconv.FormatInt(id, 10), "--repo", rel.Repo, "--exit-status", "--interval", "15")
}

func (r *Runner) findRun(ctx context.Context, gh string, rel factoryconfig.Release, workflow string, after time.Time) (int64, error) {
	deadline := time.Now().Add(findRunFor)
	for {
		var out bytes.Buffer
		err := r.gh(ctx, gh, &out, "run", "list", "--repo", rel.Repo, "--workflow", workflow, "--branch", rel.Branch,
			"--event", "workflow_dispatch", "--limit", "10", "--json", "databaseId,createdAt")
		if err != nil {
			return 0, fmt.Errorf("finding the %s run: %w", workflow, err)
		}
		var runs []struct {
			ID        int64     `json:"databaseId"`
			CreatedAt time.Time `json:"createdAt"`
		}
		if err := json.Unmarshal(out.Bytes(), &runs); err != nil {
			return 0, fmt.Errorf("finding the %s run: %w", workflow, err)
		}
		// the oldest run created since the dispatch is ours: one release runs at a time
		var found int64
		var at time.Time
		for _, run := range runs {
			if !run.CreatedAt.Before(after) && (found == 0 || run.CreatedAt.Before(at)) {
				found, at = run.ID, run.CreatedAt
			}
		}
		if found != 0 {
			return found, nil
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
