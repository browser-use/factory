package release

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"slices"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/factoryconfig"
)

// runURL is the run `gh workflow run` reports having created.
var runURL = regexp.MustCompile(`/actions/runs/([0-9]+)`)

// dispatch starts the hook's workflow on release.branch and follows the run it created to its result.
// Inputs go to gh as separate arguments; an input whose whole value is $SHA or $PREVIOUS_SHA gets
// that revision, and every other value is passed as written.
func (r *Runner) dispatch(ctx context.Context, hook factoryconfig.Hook, sha, previous string) error {
	rel := *r.Config.Release
	gh := r.ghPath()
	args := []string{"workflow", "run", hook.Workflow, "--repo", rel.Repo, "--ref", rel.Branch}
	keys := make([]string, 0, len(hook.Inputs))
	for k := range hook.Inputs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		value := hook.Inputs[k]
		switch value {
		case "$SHA":
			value = sha
		case "$PREVIOUS_SHA":
			value = previous
		}
		args = append(args, "-f", k+"="+value)
	}
	var out bytes.Buffer
	if err := r.gh(ctx, gh, &out, args...); err != nil {
		return fmt.Errorf("dispatching %s: %w", hook.Workflow, err)
	}
	_, _ = r.Out.Write(out.Bytes())
	// only the run gh reports is ours: guessing from a run list could follow someone else's
	m := runURL.FindSubmatch(out.Bytes())
	if m == nil {
		return fmt.Errorf("dispatched %s, but gh did not say which run it started: update gh, then check by hand what is deploying", hook.Workflow)
	}
	r.say("following run %s of %s", m[1], hook.Workflow)
	return r.gh(ctx, gh, nil, "run", "watch", string(m[1]), "--repo", rel.Repo, "--exit-status", "--interval", "15")
}

func (r *Runner) ghPath() string {
	if r.GH == "" {
		return "gh"
	}
	return r.GH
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
