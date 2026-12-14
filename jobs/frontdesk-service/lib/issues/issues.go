// Package issues stores the factory issue list, pull request metadata and Stats.
package issues

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// IssueStates are Linear's issue statuses; the first four leave an issue open. An issue without a stored state is in todo;
// Legacy backlog rows are not closed but stay out of the Issues tab's open list and open count.
var IssueStates = []string{"backlog", "todo", "in_progress", "in_review", "done", "canceled", "duplicate"}

const backlogGone = "backlog is gone: a filed issue starts its worker; close it if it shouldn't be worked"

var Severities = []string{"critical", "high", "medium", "low", "info"}

func openState(s string) bool { return slices.Index(IssueStates, s) < 4 }

// IssueTypes say what kind of work an issue is; an issue without one has none set yet, which the list filter calls none.
var IssueTypes = []string{"bug", "improvement", "feature", "investigation"}

// Issue is one row of the Factory Issues tab: a review finding or a manual issue.
type Issue struct {
	ID        string  `json:"id"`
	Source    string  `json:"source"`
	Title     string  `json:"title"`
	Summary   *string `json:"summary"`
	Abuse     *string `json:"abuse"`
	Severity  string  `json:"severity"` // staff override when set, else as reported
	Reported  *string `json:"reported_severity,omitempty"`
	Lane      *string `json:"lane"`
	Category  *string `json:"category"`
	Area      *string `json:"area"`
	Repo      *string `json:"repo"`
	PR        *int64  `json:"pr"`
	PRTitle   *string `json:"pr_title"`
	PRURL     *string `json:"pr_url"`
	File      *string `json:"file"`
	Line      *int64  `json:"line"`
	FileURL   *string `json:"file_url"`
	ReviewID  *string `json:"review_id"`
	FindingID *int64  `json:"finding_id"`
	Notes     *string `json:"notes"`
	Type      *string `json:"type"`   // one of IssueTypes, or null until staff set it
	Status    string  `json:"status"` // open or closed, from State; a backlog issue is open
	// State is the workflow status; StateRef is the fixing PR or evidence of done, or the original of a duplicate.
	State     string     `json:"state"`
	StateRef  *string    `json:"state_ref"`
	StateNote *string    `json:"state_note"`
	StateBy   *string    `json:"state_by"`
	StateAt   *time.Time `json:"state_at"`
	// LinkedPR is an open PR whose description names the issue (f:<id> or m:<id>); it shows the issue in review.
	LinkedPR    *string  `json:"linked_pr"`
	Outcome     *Outcome `json:"outcome"` // the review grade, independent of State
	ClosingPR   *string  `json:"closing_pr"`
	OpenedAt    string   `json:"opened_at"`
	ClosedAt    *string  `json:"closed_at"`
	By          *string  `json:"by"`
	CreatedBy   *string  `json:"created_by"`
	severityKey int
	opened      time.Time
	stored      string // State as issue_state holds it, before an open PR that names the issue shows it in review
}

// IssueList is one page of issues; Total counts every match of the status, Counts every match of the other filters by
// open (without backlog), closed and each of IssueStates.
type IssueList struct {
	Issues []Issue        `json:"issues"`
	Total  int            `json:"total"`
	Counts map[string]int `json:"counts"`
}

func registerIssues(handle func(string, func(http.ResponseWriter, *http.Request)), s *Store, prefix string) {
	handle("GET "+prefix+"/issues", func(w http.ResponseWriter, r *http.Request) { listIssues(w, r, s) })
	handle("POST "+prefix+"/issues", func(w http.ResponseWriter, r *http.Request) { saveIssue(w, r, s, 0) })
	handle("PUT "+prefix+"/issues/{id}/severity", func(w http.ResponseWriter, r *http.Request) { setSeverity(w, r, s) })
	handle("PUT "+prefix+"/issues/{id}/status", func(w http.ResponseWriter, r *http.Request) { setState(w, r, s) })
	handle("PUT "+prefix+"/issues/{id}/type", func(w http.ResponseWriter, r *http.Request) { setType(w, r, s) })
	handle("PUT "+prefix+"/issues/{id}", func(w http.ResponseWriter, r *http.Request) {
		if actor(r) == "" {
			replyError(w, 403, "A staff session is required")
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id < 1 {
			replyError(w, 404, "Issue not found")
			return
		}
		saveIssue(w, r, s, id)
	})
}

// issueQuery lists every candidate issue with its current grade, state and priority; filtering happens in Go because the set is small.
// Review issues are the kept findings of each PR's latest live review plus any graded, statused or typed finding of an earlier
// one, so staff work never silently disappears; an untouched finding gone from the latest review was dealt with in the PR.
const issueQuery = `WITH latest AS (
	SELECT id FROM (SELECT id, row_number() OVER (PARTITION BY repo, pr ORDER BY ` + reviewTime + ` DESC, id DESC) AS rank FROM review
	WHERE source = 'live' AND pr IS NOT NULL AND status IS DISTINCT FROM 'superseded'
	) WHERE rank = 1
), found AS (
	SELECT f.id AS finding_id FROM latest JOIN review_lane l ON l.review_id = latest.id
	JOIN review_finding f ON f.lane_run_id = l.id AND f.kept
	UNION
	-- Reached from the grades, statuses and types, which are few, so earlier reviews' findings are never scanned.
	SELECT f.id FROM (
		SELECT finding_id FROM review_outcome WHERE superseded_at IS NULL AND finding_id IS NOT NULL
		UNION SELECT finding_id FROM issue_state WHERE finding_id IS NOT NULL
		UNION SELECT id FROM review_finding WHERE type IS NOT NULL
	) t JOIN review_finding f ON f.id = t.finding_id JOIN review_lane l ON l.id = f.lane_run_id JOIN review r ON r.id = l.review_id
	WHERE r.source = 'live' AND r.pr IS NOT NULL AND r.status IS DISTINCT FROM 'superseded' AND r.id NOT IN (SELECT id FROM latest)
)
SELECT 'f:' || f.id AS id, 'review', f.title, f.scenario, f.abuse, COALESCE(f.severity_override, f.severity), f.severity_override IS NOT NULL,
	f.severity, l.lane, f.category, NULL, r.repo, r.pr,
	r.pr_title, r.pr_url, r.sha, f.file, f.line, r.id AS review_id, f.id AS finding_id, NULL,
	CAST(COALESCE(r.finished_at, r.received_at) AS TEXT), NULL, o.label, o.ref, o.note, o.source, o.at, s.status, s.ref, s.note, s.set_by, s.set_at, f.type
FROM found JOIN review_finding f ON f.id = found.finding_id JOIN review_lane l ON l.id = f.lane_run_id JOIN review r ON r.id = l.review_id
LEFT JOIN review_outcome o ON o.finding_id = f.id AND o.superseded_at IS NULL
LEFT JOIN issue_state s ON s.finding_id = f.id
UNION ALL
SELECT 'm:' || i.id, 'manual', i.title, i.summary, i.abuse, i.severity, false, NULL, NULL, i.category, i.area, i.repo, i.pr,
	NULL, NULL, NULL, i.file, i.line, NULL, NULL, i.notes, CAST(i.created_at AS TEXT), i.created_by, o.label, o.ref, o.note, o.source, o.at,
	s.status, s.ref, s.note, s.set_by, s.set_at, i.type
FROM issue i LEFT JOIN review_outcome o ON o.issue_id = i.id AND o.superseded_at IS NULL LEFT JOIN issue_state s ON s.issue_id = i.id`

// referencedQuery is the description and URL of each PR open now; a description that names an
// issue shows it in review until the PR closes.
const referencedQuery = `SELECT body, url FROM pull_request WHERE state IN ('open', 'draft') AND body <> '' ORDER BY repo, pr`

var issueRef = regexp.MustCompile(`[fm]:[1-9][0-9]{0,17}`)

// mentions lists the issue ids a PR description names as whole tokens: f:12 in "Fixes f:12." but not in "f:12-3" or "if:12".
func mentions(body string) []string {
	part := func(c byte) bool {
		return c == '_' || c == '-' || c == ':' || c == '/' || c >= '0' && c <= '9' || c|0x20 >= 'a' && c|0x20 <= 'z'
	}
	var out []string
	for _, m := range issueRef.FindAllStringIndex(body, -1) {
		a, b := m[0], m[1]
		dotted := b+1 < len(body) && body[b] == '.' && body[b+1] >= '0' && body[b+1] <= '9'
		if (a == 0 || !part(body[a-1])) && (b == len(body) || !part(body[b])) && !dotted {
			out = append(out, body[a:b])
		}
	}
	return out
}

// issueSorts are the Issues tab's sortable columns, ascending; ties keep the default order.
var issueSorts = map[string]func(a, b Issue) int{
	"priority": func(a, b Issue) int { return cmp.Compare(a.severityKey, b.severityKey) },
	"status": func(a, b Issue) int {
		return cmp.Compare(slices.Index(IssueStates, a.State), slices.Index(IssueStates, b.State))
	},
	"issue": func(a, b Issue) int { return cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)) },
	// as the column shows it: the lane's name, else the area
	"area": func(a, b Issue) int {
		return cmp.Compare(strings.ToLower(cmp.Or(deref(a.Lane), deref(a.Area))), strings.ToLower(cmp.Or(deref(b.Lane), deref(b.Area))))
	},
	// youngest first, as the column shows age
	"age": func(a, b Issue) int { return b.opened.Compare(a.opened) },
}

// listIssues serves the Issues tab: status (open default, which leaves out backlog; closed, all or one of States), severity, type (one of IssueTypes or none), lane (lane or category), repo and q
// (text in title, summary, abuse, file, area or notes) filter; open issues come first, then by severity and newest, unless sort and
// dir (see issueSorts) pick a column.
func listIssues(w http.ResponseWriter, r *http.Request, s *Store) {
	page, err := s.List(r.Context(), r.URL.Query())
	if err != nil {
		replyStoreError(w, r, "issues", err)
		return
	}
	replyJSON(w, 200, page)
}

func (s *Store) List(ctx context.Context, q url.Values) (IssueList, error) {
	status := cmp.Or(q.Get("status"), "open")
	if status != "open" && status != "closed" && status != "all" && !slices.Contains(IssueStates, status) {
		return IssueList{}, invalid("status must be open, closed, all or one of " + strings.Join(IssueStates, ", "))
	}
	var sevs []string // severity takes one value or a comma-separated list
	if v := strings.ToLower(q.Get("severity")); v != "" {
		sevs = strings.Split(v, ",")
	}
	for _, v := range sevs {
		if !slices.Contains(Severities, v) {
			return IssueList{}, invalid("severity must be one of " + strings.Join(Severities, ", "))
		}
	}
	kind := strings.ToLower(q.Get("type"))
	if kind != "" && kind != "none" && !slices.Contains(IssueTypes, kind) {
		return IssueList{}, invalid("type must be none or one of " + strings.Join(IssueTypes, ", "))
	}
	lane, repo, text := q.Get("lane"), q.Get("repo"), strings.ToLower(q.Get("q"))
	limit, err := intQuery("limit", q.Get("limit"), 500, 1, 1000)
	if err != nil {
		return IssueList{}, err
	}
	offset, err := intQuery("offset", q.Get("offset"), 0, 0, 1_000_000)
	if err != nil {
		return IssueList{}, err
	}
	sort, desc, err := sortQuery(q, slices.Sorted(maps.Keys(issueSorts)))
	if err != nil {
		return IssueList{}, err
	}
	all, err := s.loadIssues(ctx, "")
	if err != nil {
		return IssueList{}, err
	}
	counts := map[string]int{"open": 0, "closed": 0}
	for _, v := range IssueStates {
		counts[v] = 0
	}
	out := []Issue{}
	for _, i := range all {
		match := (sevs == nil || slices.Contains(sevs, i.Severity)) && (kind == "" || cmp.Or(deref(i.Type), "none") == kind) && (lane == "" || deref(i.Lane) == lane || deref(i.Category) == lane) &&
			(repo == "" || deref(i.Repo) == repo) && (text == "" || strings.Contains(strings.ToLower(strings.Join([]string{i.Title,
			deref(i.Summary), deref(i.Abuse), deref(i.File), deref(i.Area), deref(i.Notes)}, "\n")), text))
		if !match {
			continue
		}
		parked := i.State == "backlog"
		if !parked {
			counts[i.Status]++
		}
		counts[i.State]++
		if status == "all" || i.Status == status && !parked || i.State == status {
			out = append(out, i)
		}
	}
	slices.SortStableFunc(out, func(a, b Issue) int {
		by := 0
		if sort != "" {
			by = issueSorts[sort](a, b)
			if desc {
				by = -by
			}
		}
		return cmp.Or(by, cmp.Compare(b.Status, a.Status), cmp.Compare(a.severityKey, b.severityKey), b.opened.Compare(a.opened), cmp.Compare(a.ID, b.ID))
	})
	page := out[min(offset, len(out)):min(offset+limit, len(out))]
	return IssueList{Issues: page, Total: len(out), Counts: counts}, nil
}

// Open returns every non-closed issue, including legacy backlog rows, for the worker starter.
func (s *Store) Open(ctx context.Context) ([]Issue, error) {
	all, err := s.loadIssues(ctx, "")
	return slices.DeleteFunc(all, func(i Issue) bool { return i.Status != "open" }), err
}

// loadIssues reads every issue, or just the one with id only when it is set.
func (s *Store) loadIssues(ctx context.Context, only string) ([]Issue, error) {
	inReview, err := s.referenced(ctx)
	if err != nil {
		return nil, err
	}
	return s.readIssues(ctx, only, inReview)
}

// readIssues reads the issues as loadIssues does, with inReview naming the open pull request that shows each one in review.
func (s *Store) readIssues(ctx context.Context, only string, inReview map[string]string) ([]Issue, error) {
	query, args := issueQuery, []any{}
	if only != "" {
		query, args = `SELECT * FROM (`+issueQuery+`) x WHERE id = ?1`, []any{only}
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Issue{}
	for rows.Next() {
		var i Issue
		var sha, label, ref, note, by, state, reported *string
		var at *time.Time
		var overridden bool
		var opened string
		if err := rows.Scan(&i.ID, &i.Source, &i.Title, &i.Summary, &i.Abuse, &i.Severity, &overridden, &reported, &i.Lane, &i.Category,
			&i.Area, &i.Repo, &i.PR, &i.PRTitle, &i.PRURL, &sha, &i.File, &i.Line, &i.ReviewID, &i.FindingID, &i.Notes, &opened,
			&i.CreatedBy, &label, &ref, &note, &by, &at, &state, &i.StateRef, &i.StateNote, &i.StateBy, &i.StateAt, &i.Type); err != nil {
			return nil, err
		}
		var err error
		if i.opened, err = time.Parse(time.RFC3339Nano, opened); err != nil {
			return nil, err
		}
		if overridden {
			i.Reported = reported
		}
		i.State = cmp.Or(deref(state), "todo")
		i.stored = i.State
		if pr, ok := inReview[i.ID]; ok && openState(i.State) {
			i.State, i.LinkedPR = "in_review", &pr
		}
		i.OpenedAt, i.Status = i.opened.UTC().Format(time.RFC3339Nano), "open"
		if !openState(i.State) {
			i.Status, i.ClosedAt = "closed", rfc3339(i.StateAt)
		}
		if sha != nil && i.Repo != nil && i.File != nil {
			segments := strings.Split(strings.TrimPrefix(*i.File, "/"), "/")
			for k, seg := range segments {
				segments[k] = url.PathEscape(seg)
			}
			u := "https://github.com/" + *i.Repo + "/blob/" + *sha + "/" + strings.Join(segments, "/")
			if i.Line != nil && *i.Line > 0 {
				u += "#L" + strconv.FormatInt(*i.Line, 10)
			}
			i.FileURL = &u
		}
		if i.Area == nil && i.File != nil {
			i.Area = area(*i.File)
		}
		if label != nil {
			i.Outcome = &Outcome{Label: *label, Ref: ref, Note: note, By: by, At: *at}
			i.By = by
			if *label == "fixed" {
				i.ClosingPR = ref
			}
		}
		if i.State == "done" && i.StateRef != nil {
			i.ClosingPR = i.StateRef
		}
		i.severityKey = slices.Index([]string{"critical", "high", "medium", "low", "info"}, i.Severity)
		out = append(out, i)
	}
	return out, rows.Err()
}

// referenced maps each issue id named in an open PR's description to that PR's URL.
func (s *Store) referenced(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, referencedQuery)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var body, u *string
		if err := rows.Scan(&body, &u); err != nil {
			return nil, err
		}
		for _, id := range mentions(deref(body)) {
			out[id] = deref(u)
		}
	}
	return out, rows.Err()
}

// area is the first two segments of a repository path, e.g. backend/go.
func area(file string) *string {
	parts := strings.SplitN(file, "/", 3)
	if len(parts) < 2 {
		return nil
	}
	a := parts[0] + "/" + parts[1]
	return &a
}

type IssueBody struct {
	Title    string  `json:"title"`
	Summary  *string `json:"summary"`
	Abuse    *string `json:"abuse"`
	Severity string  `json:"severity"`
	Area     *string `json:"area"`
	Category *string `json:"category"`
	Repo     *string `json:"repo"`
	PR       *int64  `json:"pr"`
	File     *string `json:"file"`
	Line     *int64  `json:"line"`
	Notes    *string `json:"notes"`
	Status   *string `json:"status,omitempty"` // create only: todo; left out, the issue has no stored status
	Type     *string `json:"type,omitempty"`   // create only: one of IssueTypes; later through PUT /admin/issues/{id}/type
}

func (b *IssueBody) validate() error {
	b.Severity = strings.ToLower(b.Severity)
	switch {
	case b.Status != nil && *b.Status == "backlog":
		return invalid(backlogGone)
	case strings.TrimSpace(b.Title) == "" || utf8.RuneCountInString(b.Title) > 1000:
		return invalid("title is required, at most 1000 characters")
	case !slices.Contains(Severities, b.Severity):
		return invalid("severity must be one of " + strings.Join(Severities, ", "))
	case b.Repo != nil && !repoPattern.MatchString(*b.Repo):
		return invalid("repo must be owner/name or null")
	case b.Status != nil && *b.Status != "todo":
		return invalid("status must be todo")
	case b.Type != nil && !validType(b.Type):
		return invalid("type must be one of " + strings.Join(IssueTypes, ", "))
	}
	if err := count("pr", b.PR, 1, 1<<31-1); err != nil {
		return err
	}
	if err := count("line", b.Line, 0, 1<<31-1); err != nil {
		return err
	}
	for _, f := range []struct {
		name string
		v    *string
		max  int
	}{{"summary", b.Summary, 10000}, {"abuse", b.Abuse, 2000}, {"area", b.Area, 200}, {"category", b.Category, 200}, {"file", b.File, 1000}, {"notes", b.Notes, 10000}} {
		if err := text(f.name, f.v, f.max); err != nil {
			return err
		}
	}
	if strings.ContainsRune(b.Title+deref(b.Summary)+deref(b.Abuse)+deref(b.Area)+deref(b.Category)+deref(b.File)+deref(b.Notes), 0) {
		return invalid(`Strings must not contain \u0000`)
	}
	return nil
}

func text(name string, value *string, max int) error {
	if value != nil && utf8.RuneCountInString(*value) > max {
		return invalid(fmt.Sprintf("%s must be at most %d characters", name, max))
	}
	return nil
}

func count(name string, value *int64, lo, hi int64) error {
	if value != nil && (*value < lo || *value > hi) {
		return invalid(fmt.Sprintf("%s must be an integer from %d to %d or null", name, lo, hi))
	}
	return nil
}

// saveIssue creates (id 0) or fully replaces a manual issue; after creation its status changes only through its own route.
func saveIssue(w http.ResponseWriter, r *http.Request, s *Store, id int64) {
	actor := actor(r)
	if actor == "" {
		replyError(w, 403, "A staff session is required")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, IssueBodyLimit))
	if err != nil {
		replyError(w, 413, "Body must be at most 64 KB")
		return
	}
	var b IssueBody
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&b); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		replyError(w, 422, "Body must be one JSON object of issue fields")
		return
	}
	saved, err := s.Save(r.Context(), id, b, actor)
	if err != nil {
		replyStoreError(w, r, "issues", err)
		return
	}
	status := 200
	if id == 0 {
		status = 201
	}
	replyJSON(w, status, saved)
}

func (s *Store) Save(ctx context.Context, id int64, b IssueBody, actor string) (Issue, error) {
	if err := b.validate(); err != nil {
		return Issue{}, err
	}
	if id != 0 && b.Status != nil {
		return Issue{}, invalid("status is set through PUT /admin/issues/{id}/status")
	}
	if id != 0 && b.Type != nil {
		return Issue{}, invalid("type is set through PUT /admin/issues/{id}/type")
	}
	args := b.fields()
	var err error
	if id == 0 {
		err = inTx(ctx, s.writer, func(tx *sql.Tx) error {
			stamp := storedTime(time.Now())
			if err := tx.QueryRowContext(ctx, `INSERT INTO issue (title, summary, severity, area, category, repo, pr, file, line, notes, abuse,
            created_by, type, created_at, updated_at) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?14) RETURNING id`, append(args, actor, b.Type, stamp)...).Scan(&id); err != nil {
				return err
			}
			if b.Status == nil {
				return nil
			}
			return writeState(ctx, tx, 0, id, StateBody{Status: *b.Status}, actor, stamp)
		})
	} else {
		err = replaceIssue(ctx, s.writer, id, b, false, nil)
	}

	if err != nil {
		return Issue{}, err
	}
	return s.Get(ctx, "m:"+strconv.FormatInt(id, 10))
}

func (b IssueBody) fields() []any {
	return []any{b.Title, b.Summary, b.Severity, b.Area, b.Category, b.Repo, b.PR, b.File, b.Line, b.Notes, b.Abuse}
}

func replaceIssue(ctx context.Context, writer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, id int64, b IssueBody, setType bool, typ *string) error {
	return requireRow(writer.ExecContext(ctx, `UPDATE issue SET title = ?1, summary = ?2, severity = ?3, area = ?4, category = ?5, repo = ?6,
        pr = ?7, file = ?8, line = ?9, notes = ?10, abuse = ?11, updated_at = ?13, type = CASE WHEN ?14 THEN ?15 ELSE type END
        WHERE id = ?12`, append(b.fields(), id, storedTime(time.Now()), setType, typ)...))
}

// UpdateManual applies a partial edit to the raw manual fields under the writer's immediate transaction.
func (s *Store) UpdateManual(ctx context.Context, id int64, edit func(*IssueBody) error, setType bool, typ *string) (Issue, error) {
	if setType && typ != nil && !validType(typ) {
		return Issue{}, invalidType()
	}
	err := inTx(ctx, s.writer, func(tx *sql.Tx) error {
		var b IssueBody
		err := tx.QueryRowContext(ctx, `SELECT title, summary, severity, area, category, repo, pr, file, line, notes, abuse FROM issue WHERE id = ?1`, id).
			Scan(&b.Title, &b.Summary, &b.Severity, &b.Area, &b.Category, &b.Repo, &b.PR, &b.File, &b.Line, &b.Notes, &b.Abuse)
		if errors.Is(err, sql.ErrNoRows) {
			return errNoIssue
		}
		if err != nil {
			return err
		}
		if err := edit(&b); err != nil {
			return err
		}
		if err := b.validate(); err != nil {
			return err
		}
		return replaceIssue(ctx, tx, id, b, setType, typ)
	})
	if err != nil {
		return Issue{}, err
	}
	return s.Get(ctx, "m:"+strconv.FormatInt(id, 10))
}
