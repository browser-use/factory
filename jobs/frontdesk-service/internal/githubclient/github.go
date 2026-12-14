package githubclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Client reads pull requests, runs and statuses through the configured GitHub API.
type Client struct {
	base      string
	client    *http.Client
	notServed string
	kept      KeptReads

	mu      sync.Mutex
	saved   map[string]savedRead // the last full answer per path, sent back as If-None-Match
	logs    map[string]string    // finished jobs' logs by path: they never change, and GitHub sends no ETag for them
	missing map[string]time.Time // repos the integration does not serve, and when that was seen
	served  map[string]bool      // repos that answered a read: a 404 there is about the path, or passing, never the repo

	searchGap time.Duration // the least time between two searches
	searched  time.Time     // when the last search went, or is due to go
}

// ErrRepoUnreadable is a read skipped because its repo is outside the integration (see checkRepo); the skip was logged once.
var ErrRepoUnreadable = errors.New("repo not readable through the integration")

// missingFor is how long a repo the integration does not serve is skipped, so one an admin adds is read again within it.
const missingFor = time.Hour

// skip says whether repo's reads are skipped: it answered 404 within missingFor and never answered a read.
func (g *Client) skip(repo string) bool {
	if repo == "" {
		return false
	}
	return g.skipped(repo)
}

// answered records that repo served a read, so a later 404 never skips it.
func (g *Client) answered(repo string) {
	if repo == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.served == nil {
		g.served = map[string]bool{}
	}
	g.served[repo] = true
}

// skipped says whether repo answered 404 within missingFor.
func (g *Client) skipped(repo string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	at, ok := g.missing[repo]
	return ok && !g.served[repo] && time.Since(at) < missingFor // a read that answered meanwhile wins
}

// repoPath is the owner/name a /repos/ API path reads, or "" for any other path.
func repoPath(path string) string {
	if !strings.HasPrefix(path, "/repos/") {
		return ""
	}
	return RepoOf(path)
}

// errNotFound is GitHub answering 404.
var errNotFound = errors.New("404 Not Found")

// ErrUnprocessable is GitHub answering 422, which a commit lookup gives for a commit GitHub does not have.
var ErrUnprocessable = errors.New("422 Unprocessable Entity")

// markMissing skips repo's reads for missingFor, unless it has served a read; it warns once per period.
func (g *Client) markMissing(repo string) {
	g.mu.Lock()
	if g.missing == nil {
		g.missing = map[string]time.Time{}
	}
	at, seen := g.missing[repo]
	// a repo that has served a read is never skipped, so passing 404s cannot hide a served repo; two reads that 404
	// together warn once
	fresh := !g.served[repo] && (!seen || time.Since(at) >= missingFor)
	if fresh {
		g.missing[repo] = time.Now()
	}
	g.mu.Unlock()
	if fresh {
		slog.Warn(fmt.Sprintf("GitHub: %s is not served by the integration; its reads are skipped for %s", repo, missingFor))
	}
}

// checkRepo is called after a 404 inside repo: when the repo itself answers 404 too, the integration does not serve it, so
// its reads are skipped for missingFor instead of failing the same way every minute.
func (g *Client) checkRepo(ctx context.Context, repo string) {
	var ignored json.RawMessage
	if err := g.Get(ctx, "/repos/"+repo, &ignored); errors.Is(err, errNotFound) {
		g.markMissing(repo)
	}
}

// savedRead is an answer GitHub can confirm unchanged with a 304, which does not count against the hourly limit that every
// session and task VM shares.
type savedRead struct {
	etag string
	body []byte
}

const maxSavedReads = 500 // far more paths than are read again and again; past it an arbitrary answer makes room

// KeptReads keeps the answers GitHub can confirm unchanged across restarts; a path missing from memory is looked up there.
type KeptReads interface {
	KeptRead(ctx context.Context, url string) (etag string, body []byte, ok bool)
	KeepRead(ctx context.Context, url, etag string, body []byte)
}

func (g *Client) Get(ctx context.Context, path string, out any) error {
	repo := repoPath(path)
	if g.skip(repo) {
		return fmt.Errorf("GitHub %s: %w", path, ErrRepoUnreadable)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	g.mu.Lock()
	saved, haveSaved := g.saved[path]
	g.mu.Unlock()
	if !haveSaved && g.kept != nil {
		saved.etag, saved.body, haveSaved = g.kept.KeptRead(ctx, g.base+path)
		if haveSaved {
			g.keep(path, saved)
		}
	}
	if haveSaved {
		req.Header.Set("If-None-Match", saved.etag)
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotModified && haveSaved {
		g.answered(repo)
		return json.Unmarshal(saved.body, out)
	}
	if resp.StatusCode != http.StatusOK {
		head, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		if resp.StatusCode == http.StatusForbidden && repo != "" && g.notServed != "" && bytes.Contains(head, []byte(g.notServed)) {
			g.markMissing(repo)
			return fmt.Errorf("GitHub %s: %w", path, ErrRepoUnreadable)
		}
		if resp.StatusCode == http.StatusNotFound {
			return fmt.Errorf("GitHub %s: %w", path, errNotFound)
		}
		if resp.StatusCode == http.StatusUnprocessableEntity {
			return fmt.Errorf("GitHub %s: %w", path, ErrUnprocessable)
		}
		return fmt.Errorf("GitHub %s: %s", path, resp.Status)
	}
	g.answered(repo)
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if etag := resp.Header.Get("ETag"); etag != "" {
		g.keep(path, savedRead{etag, body})
		if g.kept != nil {
			g.kept.KeepRead(ctx, g.base+path, etag, body)
		}
	}
	return json.Unmarshal(body, out)
}

// keep holds an answer in memory; past maxSavedReads an arbitrary one makes room.
func (g *Client) keep(path string, read savedRead) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.saved == nil {
		g.saved = map[string]savedRead{}
	}
	for k := range g.saved {
		if len(g.saved) < maxSavedReads {
			break
		}
		delete(g.saved, k)
	}
	g.saved[path] = read
}

// maxLogs is how many finished jobs' logs are kept: the release pages read the same few every minute.
const maxLogs = 20

// text reads a finished job's log, the only plain-text endpoint read. It never changes, so each is read from GitHub once.
func (g *Client) Text(ctx context.Context, path string) (string, error) {
	g.mu.Lock()
	log, ok := g.logs[path]
	g.mu.Unlock()
	if ok {
		return log, nil
	}
	if g.skip(repoPath(path)) {
		return "", fmt.Errorf("GitHub %s: %w", path, ErrRepoUnreadable)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.base+path, nil)
	if err != nil {
		return "", err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub %s: %s", path, resp.Status)
	}
	g.answered(repoPath(path))
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return "", err
	}
	g.mu.Lock()
	if g.logs == nil {
		g.logs = map[string]string{}
	}
	for k := range g.logs {
		if len(g.logs) < maxLogs {
			break
		}
		delete(g.logs, k)
	}
	g.logs[path] = string(raw)
	g.mu.Unlock()
	return string(raw), nil
}

type Pull struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	URL       string    `json:"html_url"`
	State     string    `json:"state"`
	Merged    bool      `json:"merged"`
	MergeSHA  string    `json:"merge_commit_sha"`
	CreatedAt time.Time `json:"created_at"`
	MergedAt  time.Time `json:"merged_at"`
	ClosedAt  time.Time `json:"closed_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// MergeableState is dirty when the pull request conflicts with its base; GitHub fills it on a read of the one pull request.
	MergeableState string `json:"mergeable_state"`
	ReviewComments int    `json:"review_comments"`
	Head           struct {
		SHA string `json:"sha"`
		Ref string `json:"ref"`
	} `json:"head"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

func (p Pull) Labeled(name string) bool {
	for _, l := range p.Labels {
		if l.Name == name {
			return true
		}
	}
	return false
}

func (g *Client) Pull(ctx context.Context, repo string, n int) (Pull, error) {
	var p Pull
	err := g.Get(ctx, fmt.Sprintf("/repos/%s/pulls/%d", repo, n), &p)
	if errors.Is(err, errNotFound) {
		g.checkRepo(ctx, repo)
	}
	return p, err
}

type ReviewComment struct {
	ID   int64  `json:"id"`
	Path string `json:"path"`
	User struct {
		Login string `json:"login"`
	} `json:"user"`
}

// newestReviewComment is a pull request's latest review comment; a zero ID means none.
func (g *Client) NewestReviewComment(ctx context.Context, repo string, n int) (ReviewComment, error) {
	var cs []ReviewComment
	err := g.Get(ctx, fmt.Sprintf("/repos/%s/pulls/%d/comments?sort=created&direction=desc&per_page=1", repo, n), &cs)
	if err != nil || len(cs) == 0 {
		return ReviewComment{}, err
	}
	return cs[0], nil
}

// checks says whether the head commit's checks have all finished, and whether any failed.
func (g *Client) Checks(ctx context.Context, repo, sha string) (done, failed bool, err error) {
	var runs struct {
		Total int `json:"total_count"`
		Runs  []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
		} `json:"check_runs"`
	}
	if err := g.Get(ctx, fmt.Sprintf("/repos/%s/commits/%s/check-runs?per_page=100", repo, sha), &runs); err != nil {
		return false, false, err
	}
	done = len(runs.Runs) > 0 && runs.Total <= len(runs.Runs)
	// a check that ran again counts by its latest Run: an earlier failure of the same name no longer stands
	latest := map[string]int{}
	for i, r := range runs.Runs {
		if j, ok := latest[r.Name]; !ok || r.ID > runs.Runs[j].ID {
			latest[r.Name] = i
		}
	}
	for _, i := range latest {
		r := runs.Runs[i]
		if r.Status != "completed" {
			done = false
		}
		switch r.Conclusion {
		case "failure", "timed_out", "cancelled", "action_required":
			failed = true
		}
	}
	var combined struct {
		State string `json:"state"`
	}
	if err := g.Get(ctx, fmt.Sprintf("/repos/%s/commits/%s/status", repo, sha), &combined); err != nil {
		return false, false, err
	}
	switch combined.State {
	case "failure", "error":
		failed = true
	case "pending":
		done = false
	}
	return done, failed, nil
}

type Run struct {
	ID        int64     `json:"id"`
	URL       string    `json:"html_url"`
	HeadSHA   string    `json:"head_sha"`
	CreatedAt time.Time `json:"created_at"`
}

// successfulRuns lists the latest completed, successful runs of a workflow file, newest first.
func (g *Client) SuccessfulRuns(ctx context.Context, repo, workflow string) ([]Run, error) {
	var out struct {
		Runs []Run `json:"workflow_runs"`
	}
	err := g.Get(ctx, fmt.Sprintf("/repos/%s/actions/workflows/%s/runs?status=success&per_page=30", repo, workflow), &out)
	return out.Runs, err
}

// jobSucceeded reports whether the Run has a successful job whose name starts with prefix.
func (g *Client) JobSucceeded(ctx context.Context, repo string, runID int64, prefix string) (bool, error) {
	var out struct {
		Jobs []struct {
			Name       string `json:"name"`
			Conclusion string `json:"conclusion"`
		} `json:"jobs"`
	}
	if err := g.Get(ctx, fmt.Sprintf("/repos/%s/actions/runs/%d/jobs?per_page=100", repo, runID), &out); err != nil {
		return false, err
	}
	for _, j := range out.Jobs {
		if strings.HasPrefix(j.Name, prefix) && j.Conclusion == "success" {
			return true, nil
		}
	}
	return false, nil
}

// statusSuccess reports whether the commit has the named commit status in state success.
func (g *Client) StatusSuccess(ctx context.Context, repo, sha, context_ string) (found, success bool, err error) {
	var out struct {
		Statuses []struct {
			Context string `json:"context"`
			State   string `json:"state"`
		} `json:"statuses"`
	}
	if err := g.Get(ctx, fmt.Sprintf("/repos/%s/commits/%s/status", repo, sha), &out); err != nil {
		return false, false, err
	}
	for _, s := range out.Statuses {
		if s.Context == context_ {
			return true, s.State == "success", nil
		}
	}
	return false, false, nil
}

// productionDeployment reports whether the newest successful production deployment of repo holds sha, with its commit's link.
func (g *Client) ProductionDeployment(ctx context.Context, repo, sha string) (url string, ok bool, err error) {
	var deployments []struct {
		ID  int64  `json:"id"`
		SHA string `json:"sha"`
	}
	if err := g.Get(ctx, "/repos/"+repo+"/deployments?environment=production&per_page=10", &deployments); err != nil {
		return "", false, err
	}
	for _, d := range deployments {
		var statuses []struct {
			State string `json:"state"`
		}
		if err := g.Get(ctx, fmt.Sprintf("/repos/%s/deployments/%d/statuses?per_page=1", repo, d.ID), &statuses); err != nil {
			return "", false, err
		}
		if len(statuses) == 0 || statuses[0].State != "success" {
			continue
		}
		var diff struct {
			Status string `json:"status"`
		}
		if err := g.Get(ctx, fmt.Sprintf("/repos/%s/compare/%s...%s", repo, sha, d.SHA), &diff); err != nil {
			return "", false, err
		}
		return "https://github.com/" + repo + "/commit/" + d.SHA, diff.Status == "ahead" || diff.Status == "identical", nil
	}
	return "", false, nil
}

// laterCommits lists commits on the default branch after sha, oldest first (at most 30).
func (g *Client) LaterCommits(ctx context.Context, repo, sha string) ([]string, error) {
	var out struct {
		Commits []struct {
			SHA string `json:"sha"`
		} `json:"commits"`
	}
	if err := g.Get(ctx, fmt.Sprintf("/repos/%s/compare/%s...main", repo, sha), &out); err != nil {
		return nil, err
	}
	var shas []string
	for _, c := range out.Commits {
		shas = append(shas, c.SHA)
		if len(shas) == 30 {
			break
		}
	}
	return shas, nil
}

func ShortSHA(s string) string { return s[:min(7, len(s))] }

var repoName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*/[A-Za-z0-9_-][A-Za-z0-9_.-]*$`)

func SplitRepoRef(s string) (repo string, n int, ok bool) {
	repo, num, found := strings.Cut(s, "#")
	if !found || !repoName.MatchString(repo) {
		return "", 0, false
	}
	_, err := fmt.Sscanf(num, "%d", &n)
	return repo, n, err == nil && n > 0
}

// PRAuthor is the display name of a pull request's author and whether the pull request is open.
func (g *Client) PRAuthor(ctx context.Context, repo string, n int) (name string, open bool, err error) {
	var pr struct {
		State string `json:"state"`
		User  struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	if err := g.Get(ctx, fmt.Sprintf("/repos/%s/pulls/%d", repo, n), &pr); err != nil {
		return "", false, err
	}
	if pr.State != "open" {
		return "", false, nil
	}
	var user struct {
		Name string `json:"name"`
	}
	err = g.Get(ctx, "/users/"+pr.User.Login, &user)
	return user.Name, true, err
}

// RepoOf is the owner/name a GitHub API path names (/repos/<owner>/<name>/...).
func RepoOf(p string) string {
	parts := strings.SplitN(strings.TrimPrefix(p, "/repos/"), "/", 3)
	if len(parts) < 2 {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

type Config struct {
	BaseURL    string
	HTTPClient *http.Client
	// NotServed is the configured proxy's 403 marker for repos outside its integration, not a generic GitHub error.
	NotServed string
	// SearchGap is the least time between two searches; none in tests.
	SearchGap time.Duration
	// Kept keeps answers across restarts; nil keeps them in memory only.
	Kept KeptReads
}

func New(cfg Config) *Client {
	return &Client{base: cfg.BaseURL, client: cfg.HTTPClient, notServed: cfg.NotServed, searchGap: cfg.SearchGap, kept: cfg.Kept}
}

// Search performs a search read, preserving the shared spacing between searches.
func (g *Client) Search(ctx context.Context, path string, out any) error {
	g.mu.Lock()
	wait := time.Until(g.searched.Add(g.searchGap))
	g.searched = time.Now().Add(max(wait, 0))
	g.mu.Unlock()
	if wait > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	return g.Get(ctx, path, out)
}
