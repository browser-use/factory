package frontdesk

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/issues"
)

// A Factory issue's status follows the task that works on it, so no worker has to remember to set it. A task works on
// an issue when it is named issue-<m|f><n> (issue-m-7 is m:7) or when `frontdesk-service task <id> -issue-link m:7`
// linked it. Every minute the linked tasks are read and any issue whose wanted status changed is updated.

const issueLinkSchema = `
CREATE TABLE IF NOT EXISTS task_issue (
	task_id  TEXT PRIMARY KEY REFERENCES tasks(id),
	issue    TEXT NOT NULL,
	after_pr INTEGER NOT NULL DEFAULT 0 -- prs rowid up to which the task's pull requests are earlier work, not this issue's
);
-- per issue, the last want the sync settled and the status it last wrote, so a restart redoes nothing
CREATE TABLE IF NOT EXISTS issue_sync (
	issue  TEXT PRIMARY KEY,
	status TEXT NOT NULL,
	ref    TEXT NOT NULL,
	note   TEXT NOT NULL,
	wrote  TEXT NOT NULL DEFAULT ''
);`

var (
	issueTaskName = regexp.MustCompile(`^issue-([mf])-?([0-9]+)$`)
	issueKey      = regexp.MustCompile(`^[mf]:[0-9]+$`)
)

const (
	issueSyncEvery = time.Minute
	issuesPage     = 1000
)

// issueWant is the status a task wants its issue in: done carries the PR, todo the task's last status line.
type issueWant struct {
	Status, Ref, Note string
}

// issueLink is a task that works on a Factory issue, with what its issue status is worked out from.
type issueLink struct {
	task, issue, statusLine, closed string
	closedAt                        time.Time
	afterPR                         int64
}

// issuePRs drops the task's finished pull requests from before the link, so a reused task cannot close a new issue with them.
func (l issueLink) issuePRs(prs []prRow) []prRow {
	if l.afterPR == 0 {
		return prs
	}
	return slices.DeleteFunc(slices.Clone(prs), func(p prRow) bool { return p.seq <= l.afterPR && p.finished() })
}

// linkIssueSQL links task ?1 to issue ?2 and records the task's newest pull request that prRow.finished already matches.
const linkIssueSQL = `INSERT INTO task_issue (task_id, issue, after_pr) VALUES (?1, ?2, (SELECT COALESCE(MAX(rowid), 0) FROM prs
	WHERE task_id = ?1 AND (state = 'closed' OR state = 'merged' AND (step = 'deployed' OR repo NOT IN (?3, ?4)))))
ON CONFLICT(task_id) DO UPDATE SET issue = excluded.issue, after_pr = excluded.after_pr WHERE issue != excluded.issue`

// migrateIssueLinkAfterPR adds the after_pr column to a task_issue table made before it; links already there keep every PR.
func migrateIssueLinkAfterPR(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, "ALTER TABLE task_issue ADD COLUMN after_pr INTEGER NOT NULL DEFAULT 0")
	if err != nil && strings.Contains(err.Error(), "duplicate column name") {
		return nil
	}
	return err
}

// setIssueLink links the task to issue (m:<n> or f:<n>); an empty issue removes the link.
func (s *store) setIssueLink(ctx context.Context, id, issue string) error {
	if issue != "" && !issueKey.MatchString(issue) {
		return errors.New("issue link must be m:<n> or f:<n>")
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	if issue == "" {
		_, err := s.writer.ExecContext(ctx, "DELETE FROM task_issue WHERE task_id = ?", id)
		return err
	}
	_, err := s.writer.ExecContext(ctx, linkIssueSQL, id, issue, cloudRepo, factoryRepo)
	return err
}

// issueLinks lists the tasks that work on an issue, once per task and issue: an explicit link wins over the task's name
// and its aliases.
func (s *store) issueLinks(ctx context.Context) ([]issueLink, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, n.name, t.status_line, COALESCE(l.issue, ''), COALESCE(c.closed, ''), COALESCE(c.closed_at, ''), COALESCE(l.after_pr, 0)
FROM tasks t JOIN (SELECT id AS task_id, id AS name FROM tasks UNION ALL SELECT task_id, alias FROM aliases) n ON n.task_id = t.id
LEFT JOIN task_issue l ON l.task_id = t.id LEFT JOIN task_closed c ON c.task_id = t.id
WHERE n.name LIKE 'issue-%' OR l.issue IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []issueLink
	seen := map[[2]string]bool{}
	for rows.Next() {
		var l issueLink
		var name, at string
		if err := rows.Scan(&l.task, &name, &l.statusLine, &l.issue, &l.closed, &at, &l.afterPR); err != nil {
			return nil, err
		}
		if l.issue == "" {
			m := issueTaskName.FindStringSubmatch(name)
			if m == nil {
				continue
			}
			l.issue = m[1] + ":" + m[2]
		}
		if seen[[2]string{l.task, l.issue}] {
			continue
		}
		seen[[2]string{l.task, l.issue}] = true
		if at != "" {
			l.closedAt = parseTime(at)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// fixLive is whether the pull requests are all merged and deployed, at least one; unseen counts a merge in a repo without deploy signals.
func fixLive(prs []prRow, unseen bool) bool {
	merged := 0
	for _, p := range prs {
		live := p.Step == "deployed" || unseen && p.finished()
		if p.State == "open" || p.State == "merged" && !live {
			return false
		}
		if p.State == "merged" {
			merged++
		}
	}
	return merged > 0
}

// wantIssue is the status the task's issue should have, given the task's linked pull requests.
// The sync sets done once the task is closed as well as every PR live, so a PR that fixes only part of the issue leaves
// it in review while the task works on the rest; a worker whose fix is live sets done itself, and the sync keeps it.
func wantIssue(l issueLink, prs []prRow) issueWant {
	var open, merged, last int
	ref := ""
	for _, p := range prs {
		switch p.State {
		case "open":
			open++
		case "merged":
			merged++
			if p.Number > last {
				last, ref = p.Number, fmt.Sprintf("https://github.com/%s/pull/%d", p.Repo, p.Number)
			}
		}
	}
	switch {
	case fixLive(prs, false) && l.closed != "":
		return issueWant{Status: "done", Ref: ref}
	case merged > 0 || open > 0: // an open PR left by a closed task is a draft handed on, still in review
		return issueWant{Status: "in_review"}
	case l.closed != "":
		return issueWant{Status: "todo", Note: l.statusLine}
	default:
		return issueWant{Status: "in_progress"}
	}
}

// issuesAPI is the dashboard's issues API.
type issuesAPI interface {
	// states maps every issue id to its workflow status and note.
	states(ctx context.Context) (map[string]openIssue, error)
	setState(ctx context.Context, id string, w issueWant) error
	// switches maps every release switch to its production stage: internal, a percentage or everyone.
}

type issueSyncer struct {
	st  *store
	api issuesAPI
}

// issueSynced is an issue_sync row: the last want that was set or found needing nothing, so an unchanged want is not
// set again, and the status the sync last wrote, which it may change again, backwards too.
type issueSynced struct {
	want  issueWant
	wrote string
}

func (s *store) issueSyncs(ctx context.Context) (map[string]issueSynced, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT issue, status, ref, note, wrote FROM issue_sync")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]issueSynced{}
	for rows.Next() {
		var id string
		var r issueSynced
		if err := rows.Scan(&id, &r.want.Status, &r.want.Ref, &r.want.Note, &r.wrote); err != nil {
			return nil, err
		}
		out[id] = r
	}
	return out, rows.Err()
}

func (s *store) saveIssueSync(ctx context.Context, id string, r issueSynced) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	_, err := s.writer.ExecContext(ctx, `INSERT INTO issue_sync (issue, status, ref, note, wrote) VALUES (?, ?, ?, ?, ?)
ON CONFLICT(issue) DO UPDATE SET status = excluded.status, ref = excluded.ref, note = excluded.note, wrote = excluded.wrote`,
		id, r.want.Status, r.want.Ref, r.want.Note, r.wrote)
	return err
}

func (y *issueSyncer) follow(ctx context.Context) {
	tick := time.NewTicker(issueSyncEvery)
	defer tick.Stop()
	for {
		if err := y.sync(ctx); err != nil {
			slog.Warn("issue status sync", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// sync sets each linked issue whose wanted status changed. An issue that does not exist is skipped, and one that is
// already done, canceled or a duplicate is never moved; a failed set is tried again on the next sync.
func (y *issueSyncer) sync(ctx context.Context) error {
	synced, err := y.st.issueSyncs(ctx)
	if err != nil {
		return err
	}
	links, err := y.st.issueLinks(ctx)
	if err != nil {
		return err
	}
	prs, err := y.st.linkedPRs(ctx, false)
	if err != nil {
		return err
	}
	byTask := map[string][]prRow{}
	for _, p := range prs {
		byTask[p.TaskID] = append(byTask[p.TaskID], p)
	}
	// Every task on an issue counts: the issue is closed only when all of them are, and done only when all their PRs are live.
	issues := map[string]*issueLink{}
	prsOf := map[string][]prRow{}
	waits := map[string]string{} // an issue's named reason, from a task on it that waits
	cards := y.st.openCardsByTask(ctx)
	for _, l := range links {
		prsOf[l.issue] = append(prsOf[l.issue], l.issuePRs(byTask[l.task])...)
		if l.closed == "" {
			if n := y.st.waitNote(ctx, l.task, cards); n != "" {
				waits[l.issue] = n
			}
		}
		m, ok := issues[l.issue]
		if !ok {
			issues[l.issue] = &l
			continue
		}
		if l.closed == "" {
			m.closed = ""
		}
		if l.closedAt.After(m.closedAt) {
			m.closedAt, m.statusLine = l.closedAt, l.statusLine
			if m.closed != "" {
				m.closed = l.closed
			}
		}
	}
	wants := map[string]issueWant{}
	keep := map[string]bool{} // issues whose fix is live for customers, or whose switches could not be read: a done set on one stays
	var failed []error
	for id, l := range issues {
		w := wantIssue(*l, prsOf[id])
		if w.Status == "in_progress" {
			w.Note = waits[id] // shown on the issue while the wait lasts, and cleared after it
		}
		keep[id] = fixLive(prsOf[id], true)
		wants[id] = w
	}
	if len(wants) == 0 {
		return errors.Join(failed...)
	}
	// every sync reads the states, so a done set by hand while a fix is not live is found even when the want is unchanged
	states, err := y.api.states(ctx)
	if err != nil {
		return err
	}
	for id, w := range wants {
		cur, ok := states[id]
		state := cur.State
		if synced[id].want == w && (state != "done" || w.Status != "in_review") || state == "done" && keep[id] {
			continue
		}
		if w.Status == "todo" && cur.waits() {
			w.Note = "" // a closed task's last line never replaces a worker's linked wait
		}
		r := issueSynced{want: w, wrote: synced[id].wrote}
		if ok && issueMayMove(state, w, r.wrote) {
			if state == "done" && w.Note == "" {
				w.Note = "Set back from done: the sync keeps done once every linked PR is live."
			}
			if err := y.api.setState(ctx, id, w); err != nil {
				failed = append(failed, fmt.Errorf("%s to %s: %w", id, w.Status, err))
				continue
			}
			slog.Info("issue status set", "issue", id, "status", w.Status)
			r.wrote = w.Status
		}
		if err := y.st.saveIssueSync(ctx, id, r); err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

// waitNote is the named reason the task waits: its declared wait while it lasts, else its open card; "" when it waits on nothing.
func (s *store) waitNote(ctx context.Context, id string, cards map[string]Approval) string {
	if s.waitUntil(ctx, id).After(time.Now()) {
		return issueWaits + s.waitWhat(ctx, id)
	}
	if c, ok := cards[id]; ok {
		return issueWaits + "a card: " + trimTo(firstLine(cmp.Or(c.Title, c.Text)), 200)
	}
	return ""
}

// issueOrder is how far along an issue is; the sync only moves an issue forward along it.
var issueOrder = map[string]int{"backlog": 1, "todo": 1, "in_progress": 2, "in_review": 3}

// issueMayMove is whether the sync may set want on an issue now in state, given the status it last wrote there. Canceled
// and duplicate are never moved. A status the sync wrote itself it may change either way, as when a handed-on
// draft is closed unmerged; any other it moves only forward, so it never undoes a status someone set by hand, such as in
// review for a draft handed to a teammate. The one way back from a status set by hand is a closed task's todo, over in
// progress, or onto a todo issue to leave its note.
func issueMayMove(state string, w issueWant, wrote string) bool {
	now, known := issueOrder[state]
	switch {
	case state == "done": // the sync owns done, so an early done goes back to in review
		return w.Status == "in_review"
	case !known: // canceled or duplicate
		return false
	case state == "in_progress" && w.Status == state:
		return w.Note != "" || wrote == state // a task's wait note goes on, and an empty note clears only the one the sync wrote
	case state == wrote:
		return state != w.Status || w.Note != ""
	case w.Status == "todo":
		return state == "in_progress" || now == issueOrder["todo"] && w.Note != ""
	default:
		return issueOrder[w.Status] > now || w.Status == "done"
	}
}

// dashboardIssues uses the local issue ledger and reads release switches from Cloud.
type dashboardIssues struct {
	base      string
	tokenPath string
	http      *http.Client
	local     *issues.Store
}

var dashboardAPI = env("FRONTDESK_DASHBOARD_API_URL", "")

var errLocalIssuesDisabled = errors.New("local Factory issues are disabled; set FRONTDESK_ISSUES_ENABLED=1 or touch ~/.config/frontdesk-service/issues-enabled")

func configuredIssues(home string, local *issues.Store) dashboardIssues {
	client := newDashboardIssues(dashboardAPI, filepath.Join(home, ".config", "factory", "token"))
	client.local = local
	return client
}

func newDashboardIssues(base, tokenPath string) dashboardIssues {
	return dashboardIssues{base: base, tokenPath: tokenPath, http: &http.Client{Timeout: 30 * time.Second}}
}

func (d dashboardIssues) page(ctx context.Context, status string, offset int) ([]issues.Issue, error) {
	if d.local == nil {
		return nil, errLocalIssuesDisabled
	}
	page, err := d.local.List(ctx, url.Values{"status": {status}, "limit": {strconv.Itoa(issuesPage)}, "offset": {strconv.Itoa(offset)}})
	return page.Issues, err
}

func issueOpenedAt(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, value)
}

func (d dashboardIssues) states(ctx context.Context) (map[string]openIssue, error) {
	out := map[string]openIssue{}
	for offset := 0; ; offset += issuesPage {
		page, err := d.page(ctx, "all", offset)
		if err != nil {
			return nil, err
		}
		for _, i := range page {
			out[i.ID] = openIssue{ID: i.ID, State: i.State, StateNote: issueValue(i.StateNote), StateRef: issueValue(i.StateRef)}
		}
		if len(page) < issuesPage {
			return out, nil
		}
	}
}

// setState sets the issue's status; an issue that has gone in the meantime is not an error.
func (d dashboardIssues) setState(ctx context.Context, id string, w issueWant) error {
	if d.local == nil {
		return errLocalIssuesDisabled
	}
	body := issues.StateBody{Status: w.Status, Ref: issueOption(w.Ref)}
	if w.Note != "" || w.Status == "in_progress" {
		note := cleanText(w.Note, 1000)
		body.Note = &note
	}
	_, err := d.local.SetState(ctx, id, body, factoryIssueActor)
	if err != nil {
		if status, _ := issues.ErrorStatus(err); status == http.StatusNotFound {
			return nil
		}
	}
	return err
}
