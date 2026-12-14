package frontdesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	debounce          = 500 * time.Millisecond // webhook bursts (one per check) become one look
	reconcileInterval = 15 * time.Minute       // catches whatever a restart or a lost delivery missed
	sweepInterval     = time.Minute            // deploy and status deliveries arrive by the hundred an hour; one sweep a minute answers them

	stagedLabel = "tested-in-staging"
)

// tracker turns what GitHub says about linked pull requests into their steps and the task's events. A webhook only says which
// pull request to look at again; every conclusion comes from reading GitHub, so a missed or repeated delivery changes nothing.
type tracker struct {
	st *store
	gh *github
	// checkout is the shared software-factory checkout and deployLog the file frontdesk-deploy logs to.
	checkout, deployLog string
	// liveCommit is the file naming the commit ~/factory-live was exported from; unreadable falls back to the checkout's HEAD.
	liveCommit string

	mu        sync.Mutex
	pending   map[prKey]bool
	due       map[string]map[string]bool // per repo, the commits deliveries named since the last sweep ("" for none)
	ancestors map[[3]string]bool
	wake      chan struct{}
	polled    map[string]time.Time // per polled list (pulls or runs, and repo), the newest GitHub update time seen

	inboxes *sessionInboxes // the sessions told of their own pull requests' steps; nil tells none
	started time.Time       // steps from before it are not told
}

func newTracker(st *store, gh *github, checkout, deployLog string) *tracker {
	return &tracker{st: st, gh: gh, checkout: checkout, deployLog: deployLog, pending: map[prKey]bool{}, polled: map[string]time.Time{}, wake: make(chan struct{}, 1), started: time.Now()}
}

func (t *tracker) enqueue(keys ...prKey) {
	t.mu.Lock()
	for _, k := range keys {
		t.pending[k] = true
	}
	t.mu.Unlock()
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// enqueueUnfinished looks again at every linked pull request that can still change, and at unlinked ones on a task branch.
func (t *tracker) enqueueUnfinished(ctx context.Context) {
	rows, err := t.st.linkedPRs(ctx, true)
	if err != nil {
		slog.Error(fmt.Sprintf("tracker: %v", err))
		return
	}
	for _, r := range rows {
		t.enqueue(r.key())
	}
	repos, err := t.st.prRepos(ctx)
	if err != nil {
		slog.Error(fmt.Sprintf("tracker: %v", err))
		return
	}
	for _, repo := range repos {
		if _, err := t.enqueueNamed(ctx, repo, time.Time{}); err != nil && !errors.Is(err, errRepoUnreadable) {
			slog.Error(fmt.Sprintf("tracker: pull requests of %s: %v", repo, err))
		}
	}
}

// enqueueNamed queues each pull request among the repo's 50 most recently updated that changed after since and is not deployed
// (a closed one may be reopened) or unlinked on a branch that names an open task, because workers open some pull requests without gh pr create. It returns
// the newest update time it saw.
func (t *tracker) enqueueNamed(ctx context.Context, repo string, since time.Time) (time.Time, error) {
	var ps []pull
	if err := t.gh.Get(ctx, "/repos/"+repo+"/pulls?state=all&sort=updated&direction=desc&per_page=50", &ps); err != nil {
		return since, err
	}
	newest := since
	for _, p := range ps {
		if !p.UpdatedAt.After(since) {
			continue
		}
		if p.UpdatedAt.After(newest) {
			newest = p.UpdatedAt
		}
		row, linked, err := t.st.linkedPR(ctx, repo, p.Number)
		if err != nil {
			return since, err
		}
		if linked && row.Step != "deployed" || !linked && t.st.taskOfBranch(ctx, p.Head.Ref) != "" {
			t.enqueue(prKey{repo, p.Number})
		}
	}
	return newest, nil
}

// poll stands in for the GitHub webhooks, which cannot reach the private factory VM without a credential in their URL
// It queues changed pull requests and checks for updated workflow runs.
func (t *tracker) poll(ctx context.Context) {
	for _, repo := range []string{cloudRepo, factoryRepo} {
		if repo == "" {
			continue
		}
		pulls, runs := "pulls "+repo, "runs "+repo
		var err error
		if t.polled[pulls], err = t.enqueueNamed(ctx, repo, cmp.Or(t.polled[pulls], t.started)); err != nil {
			slog.Error(fmt.Sprintf("tracker: poll pull requests of %s: %v", repo, err))
		}
		if t.polled[runs], err = t.sweepRuns(ctx, repo, cmp.Or(t.polled[runs], t.started)); err != nil {
			slog.Error(fmt.Sprintf("tracker: poll workflow runs of %s: %v", repo, err))
		}
	}
}

// sweepRuns notes each of the repo's 50 newest workflow runs that changed after since for the next sweep, as its delivery
// did, and returns the newest update time it saw.
func (t *tracker) sweepRuns(ctx context.Context, repo string, since time.Time) (time.Time, error) {
	var out struct {
		Runs []struct {
			HeadSHA   string    `json:"head_sha"`
			UpdatedAt time.Time `json:"updated_at"`
		} `json:"workflow_runs"`
	}
	if err := t.gh.Get(ctx, "/repos/"+repo+"/actions/runs?per_page=50", &out); err != nil {
		return since, err
	}
	newest := since
	for _, r := range out.Runs {
		if r.UpdatedAt.After(since) {
			if r.UpdatedAt.After(newest) {
				newest = r.UpdatedAt
			}
			t.sweepSoon(repo, r.HeadSHA)
		}
	}
	return newest, nil
}

// sweepSoon notes a delivery that names a repo and maybe a commit but no pull request, for the next sweep tick, so a burst
// of deliveries costs one look.
func (t *tracker) sweepSoon(repo, sha string) {
	t.mu.Lock()
	if t.due == nil {
		t.due = map[string]map[string]bool{}
	}
	if t.due[repo] == nil {
		t.due[repo] = map[string]bool{}
	}
	t.due[repo][sha] = true
	t.mu.Unlock()
}

// sweepDue looks again at what the deliveries since the last tick can have changed: in each delivering repo, the open pull
// requests headed at a delivered commit (all of them when a delivery named none) and its merged ones waiting for a deploy, and
// every merged cloud and software-factory one, since their deploys show in local files (the factory's deploy log, the cloud
// clone's tags) that no delivery names.
// A full look at every unfinished pull request a minute re-read each one whose answer a push to its repo had changed.
func (t *tracker) sweepDue(ctx context.Context) {
	t.mu.Lock()
	due := t.due
	t.due = nil
	t.mu.Unlock()
	if len(due) == 0 {
		return
	}
	rows, err := t.st.linkedPRs(ctx, true)
	if err != nil {
		slog.Error(fmt.Sprintf("tracker: %v", err))
		return
	}
	for _, r := range rows {
		shas, delivered := due[r.Repo]
		local := r.Repo == cloudRepo || r.Repo == factoryRepo
		if r.State == "merged" && (delivered || local) || shas[""] || shas[r.HeadSHA] {
			t.enqueue(r.key())
		}
	}
}

func (t *tracker) run(ctx context.Context) {
	t.enqueueUnfinished(context.WithoutCancel(ctx))
	tick := time.NewTicker(reconcileInterval)
	defer tick.Stop()
	sweep := time.NewTicker(sweepInterval)
	defer sweep.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			t.enqueueUnfinished(context.WithoutCancel(ctx))
		case <-sweep.C:
			t.poll(context.WithoutCancel(ctx))
			t.sweepDue(context.WithoutCancel(ctx))
		case <-t.wake:
			select {
			case <-ctx.Done():
				return
			case <-time.After(debounce):
			}
			t.mu.Lock()
			batch := t.pending
			t.pending = map[prKey]bool{}
			t.mu.Unlock()
			for k := range batch {
				if err := t.refresh(ctx, k); err != nil && !errors.Is(err, errRepoUnreadable) {
					slog.Error(fmt.Sprintf("tracker: %s#%d: %v", k.repo, k.n, err))
				}
			}
		}
	}
}

// refresh reads one pull request from GitHub and brings its task up to date. A pull request that is not linked to a task
// is linked to the open one its branch names; with none, it is ignored. A failed read changes nothing, and a pull
// request never moves back to an earlier step than it was recorded at.
func (t *tracker) refresh(ctx context.Context, k prKey) error {
	if k.repo == "" || k.n <= 0 { // a record with no pull request has nothing to read
		return nil
	}
	p, err := t.gh.Pull(ctx, k.repo, k.n)
	if err != nil {
		return err
	}
	row, linked, err := t.st.linkedPR(context.WithoutCancel(ctx), k.repo, k.n)
	if err != nil {
		return err
	}
	if !linked {
		id := t.st.taskOfBranch(context.WithoutCancel(ctx), p.Head.Ref)
		if id == "" {
			return nil
		}
		if id, err = t.st.linkPR(context.WithoutCancel(ctx), id, k.repo, k.n); err != nil {
			return err
		}
		row = prRow{Repo: k.repo, Number: k.n, TaskID: id, Step: "building"}
	}
	events := []refEvent{{"opened", TaskEvent{At: p.CreatedAt, Text: "PR opened: " + p.Title, URL: p.URL}}}
	headMoved := row.HeadSHA != p.Head.SHA
	row.HeadSHA, row.MergeSHA = p.Head.SHA, p.MergeSHA
	step := "building"
	switch {
	case p.Merged:
		row.State, step = "merged", "testing"
		events = append(events, refEvent{"merged", TaskEvent{At: p.MergedAt, Text: "PR merged: " + p.Title, URL: p.URL, Kind: eventNote}})
	case p.State == "closed":
		row.State = "closed"
		events = append(events, refEvent{"closed", TaskEvent{At: p.ClosedAt, Text: "PR closed without merging: " + p.Title, URL: p.URL, Kind: eventNote}})
	default:
		row.State = "open"
		done, failed, err := t.gh.Checks(ctx, k.repo, p.Head.SHA)
		if err != nil {
			return err
		}
		if failed {
			events = append(events, refEvent{"checks:" + p.Head.SHA + ":failed", TaskEvent{At: time.Now(), Text: fmt.Sprintf("Checks failed on #%d (%s)", k.n, shortSHA(p.Head.SHA)), URL: p.URL}})
		} else if done {
			events = append(events, refEvent{"checks:" + p.Head.SHA + ":passed", TaskEvent{At: time.Now(), Text: fmt.Sprintf("Checks passed on #%d (%s)", k.n, shortSHA(p.Head.SHA)), URL: p.URL, Kind: eventNote}})
		}
	}
	if p.Labeled(stagedLabel) {
		events = append(events, refEvent{"label:" + stagedLabel, TaskEvent{At: time.Now(), Text: "Verified on staging (label " + stagedLabel + ")", URL: p.URL, Kind: eventNote}})
	}
	if p.Merged && row.Step != "deployed" {
		files, truncated, err := githubPullRequestFiles(t.gh, ctx, k.repo, k.n)
		if err != nil {
			return err
		}
		text, url, at, ok, err := t.deployed(ctx, row, files, truncated)
		if err != nil {
			return err
		}
		if ok {
			step = "deployed"
			if at.IsZero() {
				at = time.Now()
			}
			events = append(events, refEvent{"deployed", TaskEvent{At: at, Text: text, URL: url, Kind: eventNote}})
		}
	}
	if stepOrder[row.Step] > stepOrder[step] && p.Merged {
		step = row.Step // set by hand, or seen deployed before
	}
	row.Step = step
	prefix := fmt.Sprintf("pr:%s#%d:", k.repo, k.n)
	for _, e := range events {
		ev := e.TaskEvent
		if err := t.st.update(context.WithoutCancel(ctx), row.TaskID, nil, &ev, prefix+e.ref); err != nil {
			return err
		}
	}
	if err := t.tellSession(ctx, row.TaskID, k, p, events); err != nil {
		return err // unsaved, so the next reconcile looks again
	}
	// the pull request is recorded last: a crash before this leaves it unfinished, so the next reconcile redoes the above
	if err := t.st.savePR(context.WithoutCancel(ctx), row); err != nil {
		return err
	}
	// last and best effort, and only when the files can have changed: a failure or a slow answer must not hold up the
	// pull requests behind this one; areaFiller tries again
	if known, err := t.st.hasPRArea(context.WithoutCancel(ctx), k.repo, k.n); err == nil && (!known || headMoved) {
		actx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if err := recordArea(actx, t.st, t.gh, row.TaskID, k.repo, k.n, p.CreatedAt); err != nil && !errors.Is(err, errRepoUnreadable) {
			slog.Error(fmt.Sprintf("tracker: area of %s#%d: %v", k.repo, k.n, err))
		}
	}
	return nil
}

type refEvent struct {
	ref string
	TaskEvent
}

// deployed applies the per-kind evidence: has the merged change reached where it ships? A pull
// request with more files than GitHub lists counts as touching every part. An error means the evidence could not be read.
// at is when it was deployed where the evidence says so (software-factory's log), else zero: it was deployed by now.
func (t *tracker) deployed(ctx context.Context, row prRow, files []string, truncated bool) (text, url string, at time.Time, ok bool, err error) {
	sha := row.MergeSHA
	if sha == "" {
		return "", "", at, false, nil
	}
	has := func(prefix string) bool {
		for _, f := range files {
			if strings.HasPrefix(f, prefix) {
				return true
			}
		}
		return truncated
	}
	switch row.Repo {
	case factoryRepo:
		text, url, at, ok = t.factoryDeployed(ctx, sha, has("jobs/frontdesk-service/"))
		return text, url, at, ok, nil

	}
	// elsewhere a deploy is a GitHub production deployment (Vercel, Actions); infra has none, so its applied plan is reported by hand
	url, ok, err = t.gh.ProductionDeployment(ctx, row.Repo, sha)
	return "Deployed: production deployment", url, at, ok, err
}

// factoryDeployed: software-factory work has no staging; it is live once the shared checkout holds the commit and, for the
// Front desk service, frontdesk-deploy logged a deploy of that commit or a later one. at is the first logged refresh of the
// live copy (or deploy, for the service) that held it, so a pull request linked to its task late keeps the time it shipped.
func (t *tracker) factoryDeployed(ctx context.Context, sha string, service bool) (string, string, time.Time, bool) {
	if !t.inCheckout(ctx, sha, t.liveRef()) {
		return "", "", time.Time{}, false
	}
	url := "https://github.com/" + factoryRepo + "/commit/" + sha
	mark := " factory-live refreshed "
	if service {
		mark = " frontdesk-deploy deployed "
	}
	// lines logged before the merge cannot hold it, so the scan starts at its minute; the first after it that holds it
	// counts, also when a later deploy rolled back
	out, err := exec.CommandContext(ctx, "git", "-C", t.checkout, "show", "-s", "--format=%ct", sha).Output() //nolint:gosec // The checkout comes from operator configuration and the SHA from a tracked pull request.
	if err != nil {
		return "", "", time.Time{}, false
	}
	secs, _ := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	merged := time.Unix(secs, 0).Truncate(time.Minute)
	raw, _ := os.ReadFile(t.deployLog)
	for _, l := range strings.Split(string(raw), "\n") {
		when, rest, found := strings.Cut(l, mark)
		if !found {
			continue
		}
		at, err := time.ParseInLocation("2006-01-02 15:04 IST", when, ist)
		if err != nil || at.Before(merged) {
			continue
		}
		commit := strings.TrimSpace(rest)
		if _, to, ok := strings.Cut(commit, ".."); ok { // a refresh logs from..to
			commit = to
		}
		if !t.inCheckout(ctx, sha, commit) {
			continue
		}
		if service {
			return "Merged and deployed by frontdesk-deploy (" + commit + ")", url, at, true
		}
		return "Merged and in the shared checkout", url, at, true
	}
	return "", "", time.Time{}, false // no logged copy holds it yet: not live, so it is never dated by when it was first seen
}

// liveRef is the commit the running copy holds, or HEAD of the checkout before the first export.
func (t *tracker) liveRef() string {
	if b, err := os.ReadFile(t.liveCommit); err == nil && len(strings.TrimSpace(string(b))) >= 7 {
		return strings.TrimSpace(string(b))
	}
	return "HEAD"
}

// inCheckout reports whether ancestor is contained in descendant in the shared checkout.
func (t *tracker) inCheckout(ctx context.Context, ancestor, descendant string) bool {
	return t.isAncestor(ctx, t.checkout, ancestor, descendant)
}

// isAncestor reports whether ancestor is contained in descendant in the clone at dir, remembering a yes.
func (t *tracker) isAncestor(ctx context.Context, dir, ancestor, descendant string) bool {
	key := [3]string{dir, ancestor, descendant}
	t.mu.Lock()
	known := descendant != "HEAD" && t.ancestors[key]
	t.mu.Unlock()
	if known {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ok := exec.CommandContext(ctx, "git", "-C", dir, "merge-base", "--is-ancestor", ancestor, descendant).Run() == nil //nolint:gosec // The checkout and revisions come from tracked release and pull request state.
	if ok && descendant != "HEAD" {
		t.mu.Lock()
		if t.ancestors == nil {
			t.ancestors = map[[3]string]bool{}
		}
		t.ancestors[key] = true
		t.mu.Unlock()
	}
	return ok
}

// tellSession gives the session that owns a pull request (prSession) the steps it acts on: checks failed or passed, a conflict
// with main, new review comments, merged, closed and deployed.
func (t *tracker) tellSession(ctx context.Context, taskID string, k prKey, p pull, events []refEvent) error {
	if t.inboxes == nil {
		return nil
	}
	session, err := t.st.prSession(ctx, taskID, p)
	if err != nil || session == "" {
		if err != nil {
			slog.Error(fmt.Sprintf("tracker: session of %s#%d: %v", k.repo, k.n, err))
		}
		return nil
	}
	name := fmt.Sprintf("%s#%d", strings.TrimPrefix(k.repo, githubOrg+"/"), k.n)
	var failed error
	tell := func(ref, text string) {
		failed = cmp.Or(failed, t.inboxes.tell(ctx, session, fmt.Sprintf("pr:%s#%d:%s", k.repo, k.n, ref), githubLine{Text: name + " · " + text, URL: p.URL, PR: fmt.Sprintf("%s#%d", k.repo, k.n)}))
	}
	for _, e := range events {
		told := strings.HasPrefix(e.ref, "checks:") || e.ref == "merged" || e.ref == "closed" || e.ref == "deployed"
		// a deploy is found only once (the pull request is then recorded deployed), so it is new even when it is dated earlier
		if told && (e.ref == "deployed" || !e.At.Before(t.started)) {
			tell(e.ref, e.Text)
		}
	}
	if p.State != "open" || p.Merged {
		return failed
	}
	if p.MergeableState == "dirty" {
		tell("conflicting:"+p.Head.SHA, fmt.Sprintf("conflicts with main at %s", shortSHA(p.Head.SHA)))
	}
	if p.ReviewComments > 0 && t.gh != nil {
		c, err := t.gh.NewestReviewComment(ctx, k.repo, k.n)
		if err != nil {
			if !errors.Is(err, errRepoUnreadable) {
				slog.Error(fmt.Sprintf("tracker: review comments of %s#%d: %v", k.repo, k.n, err))
			}
		} else if c.ID != 0 {
			tell(fmt.Sprintf("review-comment:%d", c.ID), fmt.Sprintf("new review comments, the latest by %s on %s", c.User.Login, c.Path))
		}
	}
	return failed
}
