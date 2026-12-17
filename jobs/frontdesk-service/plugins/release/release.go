// Package release ships a revision with the install's own deploy hook and watches production after it.
//
// The factory does not own the deploy or the monitoring: factory.config declares a deploy command,
// an optional rollback command and a health signal, and this package runs them. A release samples
// a baseline, runs the deploy hook, then judges health window by window for the watch. A regression
// is confirmed only after several bad windows in a row that are also worse than the same windows
// after recent releases; then the rollback hook runs, unless the install turned that off.
// Each release's samples and verdict are appended to the history the next release compares with.
package release

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/lib/factoryconfig"
)

// Verdicts recorded in the history.
const (
	Healthy      = "healthy"
	Regression   = "regressed"   // confirmed, left to a person
	RolledBack   = "rolled-back" // confirmed, rollback hook succeeded
	DeployFailed = "deploy-failed"
)

// Exit codes of `release deploy`, for the agent that runs it.
const (
	ExitHealthy      = 0
	ExitError        = 1
	ExitRolledBack   = 2
	ExitRegressed    = 3 // no rollback ran, or it failed: a person must act
	ExitDeployFailed = 4
)

func Plugin() factory.Plugin {
	return factory.Plugin{Name: "plugins/release", Version: "1", Commands: []string{"release", "config"}}
}

// Record is one release in the history.
type Record struct {
	SHA      string    `json:"sha"`
	Previous string    `json:"previous,omitempty"`
	At       time.Time `json:"at"`
	Baseline Sample    `json:"baseline"`
	Windows  []Sample  `json:"windows,omitempty"`
	Verdict  string    `json:"verdict"`
}

var shaPattern = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// Runner holds what a release needs. Window and Watch default from the config; tests shorten them.
type Runner struct {
	Config  factoryconfig.Config
	Signal  Signal
	History string // the history file
	GH      string // the gh CLI that dispatches workflow hooks; "gh" when empty
	Window  time.Duration
	Watch   time.Duration
	Out     io.Writer
	Now     func() time.Time
	// signalErr is why the health signal could not be set up; only what needs health fails on it,
	// so a person can still roll back.
	signalErr error
}

// NewRunner builds a runner from factory.config in home.
func NewRunner(home string, out io.Writer) (*Runner, error) {
	cfg, err := factoryconfig.Load(home)
	if err != nil {
		return nil, err
	}
	r := &Runner{Config: cfg, History: filepath.Join(home, ".local", "state", "factory", "releases.jsonl"),
		Window: 5 * time.Minute, Watch: 30 * time.Minute, Out: out, Now: time.Now}
	if cfg.Health != nil {
		r.Signal = URLSignal{URL: cfg.Health.URL}
		if cfg.Health.Datadog != nil {
			if r.Signal, r.signalErr = NewDatadogSignal(*cfg.Health.Datadog); r.signalErr != nil {
				r.Signal = nil
			}
		}
		if cfg.Health.WatchMinutes > 0 {
			r.Watch = time.Duration(cfg.Health.WatchMinutes) * time.Minute
		}
	}
	return r, nil
}

// Deploy samples a baseline, runs the deploy hook for sha, watches, and rolls back a confirmed regression.
func (r *Runner) Deploy(ctx context.Context, sha string) (int, error) {
	rel, err := r.release()
	if err != nil {
		return ExitError, err
	}
	if !shaPattern.MatchString(sha) {
		return ExitError, fmt.Errorf("%q is not a commit SHA (7-40 lowercase hex)", sha)
	}
	if r.signalErr != nil {
		return ExitError, r.signalErr
	}
	if r.Signal == nil {
		return ExitError, errors.New("factory.config has no health section: nothing to watch the release with")
	}
	past, err := r.read()
	if err != nil {
		return ExitError, err
	}
	rec := Record{SHA: sha, Previous: lastHealthy(past), At: r.Now()}
	r.say("sampling a %s baseline before deploying %s", r.Window, sha)
	if rec.Baseline, err = r.Signal.Sample(ctx, r.Window); err != nil {
		return ExitError, fmt.Errorf("baseline: %w", err)
	}
	r.say("baseline: %s", describe(rec.Baseline))
	r.say("deploying %s", sha)
	if err := r.run(ctx, rel.Deploy, sha, rec.Previous); err != nil {
		rec.Verdict = DeployFailed
		return ExitDeployFailed, errors.Join(fmt.Errorf("deploy hook: %w", err), r.append(rec))
	}
	var healthy []Record // only releases that passed calibrate: a bad one must not excuse the next
	for _, p := range past {
		if p.Verdict == Healthy {
			healthy = append(healthy, p)
		}
	}
	recent := healthy[max(0, len(healthy)-pastDeploys):]
	if s, ok := r.Signal.(interface{ Restart() }); ok {
		s.Restart() // the first window starts after the deploy, not where the baseline ended
	}
	windows := int((r.Watch + r.Window - 1) / r.Window) // whole windows covering the whole watch
	for range max(confirmAfter, windows) {              // never too few to confirm a regression
		w, err := r.Signal.Sample(ctx, r.Window)
		if err != nil {
			return ExitError, errors.Join(fmt.Errorf("window %d: %w", len(rec.Windows)+1, err), r.append(rec))
		}
		rec.Windows = append(rec.Windows, w)
		r.say("window %d: %s", len(rec.Windows), describe(w))
		if Regressed(rec.Baseline, rec.Windows, recent) {
			return r.regressed(ctx, rel, rec)
		}
	}
	rec.Verdict = Healthy
	r.say("healthy after %s", r.Watch)
	if err := r.append(rec); err != nil { // healthy, but the next release would lack this one
		return ExitError, fmt.Errorf("deployed and healthy, but the history was not saved: %w", err)
	}
	return ExitHealthy, nil
}

func (r *Runner) regressed(ctx context.Context, rel factoryconfig.Release, rec Record) (int, error) {
	rec.Verdict = Regression
	r.say("REGRESSION confirmed: %d bad windows in a row against the baseline and recent releases", confirmAfter)
	if !rel.AutoRollbackOn() {
		return ExitRegressed, r.append(rec)
	}
	if rec.Previous == "" {
		r.say("no earlier healthy release to roll back to")
		return ExitRegressed, r.append(rec)
	}
	r.say("rolling back to %s", rec.Previous)
	if err := r.run(ctx, *rel.Rollback, rec.SHA, rec.Previous); err != nil {
		return ExitRegressed, errors.Join(fmt.Errorf("rollback hook: %w", err), r.append(rec))
	}
	rec.Verdict = RolledBack
	return ExitRolledBack, r.append(rec)
}

// Rollback runs the rollback hook to the last healthy release, for a person's call.
func (r *Runner) Rollback(ctx context.Context) error {
	rel, err := r.release()
	if err != nil {
		return err
	}
	if rel.Rollback == nil {
		return errors.New("factory.config has no release.rollback")
	}
	past, err := r.read()
	if err != nil {
		return err
	}
	if len(past) == 0 {
		return errors.New("no release recorded yet")
	}
	current := past[len(past)-1]
	switch current.Verdict {
	case RolledBack:
		return fmt.Errorf("%s was already rolled back", current.SHA)
	case Healthy, Regression:
	default: // a deploy that failed or stopped: what is live is unknown, so a person checks first
		return fmt.Errorf("the last release (%s) ended %s: check what is live before rolling back", current.SHA, current.Verdict)
	}
	previous := lastHealthy(past[:len(past)-1])
	if previous == "" {
		return errors.New("no earlier healthy release to roll back to")
	}
	r.say("rolling back %s to %s", current.SHA, previous)
	if err := r.run(ctx, *rel.Rollback, current.SHA, previous); err != nil {
		return err
	}
	current.Verdict = RolledBack
	current.At = r.Now()
	return r.append(current)
}

// Check reads the config and takes one health probe, for setup.
func (r *Runner) Check(ctx context.Context) error {
	if r.Config.Release != nil {
		if err := r.checkHooks(ctx, *r.Config.Release); err != nil {
			return err
		}
	} else {
		r.say("release: none (releases are off; health alone is checked)")
	}
	if r.signalErr != nil {
		return r.signalErr
	}
	if r.Signal == nil {
		return errors.New("factory.config has no health section")
	}
	if v, ok := r.Signal.(interface {
		Verify(context.Context) (string, error)
	}); ok {
		note, err := v.Verify(ctx)
		if err != nil {
			return err
		}
		if note != "" {
			r.say("note: %s", note)
		}
	}
	s, err := r.Signal.Sample(ctx, 0)
	if err != nil {
		return err
	}
	r.say("health now: %s", describe(s))
	if _, probe := r.Signal.(URLSignal); probe && s.ErrorRate > 0 {
		return errors.New("the health URL did not answer 2xx")
	}
	return nil
}

// checkHooks shows the release hooks and makes sure gh can see each workflow one.
func (r *Runner) checkHooks(ctx context.Context, rel factoryconfig.Release) error {
	r.say("deploy: %s", hookText(rel.Deploy, rel))
	if rel.Rollback != nil {
		r.say("rollback: %s (automatic: %t)", hookText(*rel.Rollback, rel), rel.AutoRollbackOn())
	} else {
		r.say("rollback: none (a regression is left to a person)")
	}
	for _, h := range []*factoryconfig.Hook{&rel.Deploy, rel.Rollback} {
		if h != nil && h.Workflow != "" {
			said, err := exec.CommandContext(ctx, r.ghPath(), "workflow", "view", h.Workflow, "--repo", rel.Repo).CombinedOutput() //nolint:gosec // fixed gh subcommand; values are separate arguments
			if err != nil {
				return fmt.Errorf("gh cannot see workflow %s in %s (is it on the default branch, and is gh signed in with access?): %w: %s", h.Workflow, rel.Repo, err, strings.TrimSpace(string(said)))
			}
		}
	}
	return nil
}

func hookText(h factoryconfig.Hook, rel factoryconfig.Release) string {
	if h.Workflow != "" {
		return fmt.Sprintf("workflow %s in %s on %s", h.Workflow, rel.Repo, rel.Branch)
	}
	return h.Command + " (a command: check shows it but does not run it)"
}

func (r *Runner) release() (factoryconfig.Release, error) {
	if r.Config.Release == nil {
		return factoryconfig.Release{}, errors.New("factory.config has no release section")
	}
	return *r.Config.Release, nil
}

// run runs a hook: a command in sh, with the revisions in its environment rather than in its text,
// or a GitHub Actions workflow it dispatches and follows to the end.
func (r *Runner) run(ctx context.Context, hook factoryconfig.Hook, sha, previous string) error {
	if hook.Workflow != "" {
		return r.dispatch(ctx, hook, sha, previous)
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", hook.Command) //nolint:gosec // the hook is the install's own command from its own factory.config
	cmd.Env = append(os.Environ(), "SHA="+sha, "PREVIOUS_SHA="+previous)
	cmd.Stdout, cmd.Stderr = r.Out, r.Out
	return cmd.Run()
}

// wait sleeps for d, or until ctx ends.
func wait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (r *Runner) say(format string, args ...any) {
	_, _ = fmt.Fprintf(r.Out, "%s %s\n", r.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
}

func describe(s Sample) string {
	return fmt.Sprintf("errors %.1f%%, p95 %s, volume %d", 100*s.ErrorRate, s.LatencyP95.Round(time.Millisecond), s.Volume)
}

// lastHealthy is the newest release that passed its watch and was not rolled back later.
func lastHealthy(past []Record) string {
	rolled := map[string]bool{}
	for i := len(past) - 1; i >= 0; i-- {
		switch past[i].Verdict {
		case RolledBack:
			rolled[past[i].SHA] = true
		case Healthy:
			if !rolled[past[i].SHA] {
				return past[i].SHA
			}
		}
	}
	return ""
}

func (r *Runner) read() ([]Record, error) {
	f, err := os.Open(r.History)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []Record
	scan := bufio.NewScanner(f)
	scan.Buffer(nil, 1<<20)
	for scan.Scan() {
		var rec Record
		if err := json.Unmarshal(scan.Bytes(), &rec); err != nil {
			return nil, fmt.Errorf("%s: %w", r.History, err)
		}
		out = append(out, rec)
	}
	return out, scan.Err()
}

func (r *Runner) append(rec Record) error {
	if err := os.MkdirAll(filepath.Dir(r.History), 0o700); err != nil {
		return err
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(r.History, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return errors.Join(err, f.Close())
}
