package issues

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type StateBody struct {
	Status string  `json:"status"`
	Ref    *string `json:"ref"`
	Note   *string `json:"note"`
}

var issueKey = regexp.MustCompile(`^[fm]:[1-9][0-9]{0,17}$`)

// issueID reads f:<finding id> or m:<issue id> (a bare number is a manual issue) from the route.
func issueID(w http.ResponseWriter, r *http.Request) (finding, issue int64, ok bool) {
	finding, issue = parseIssueID(r.PathValue("id"))
	if finding == 0 && issue == 0 {
		replyError(w, 404, "Issue not found")
		return 0, 0, false
	}
	return finding, issue, true
}

func parseIssueID(id string) (finding, issue int64) {
	if _, err := strconv.ParseInt(id, 10, 64); err == nil {
		id = "m:" + id
	}
	if !issueKey.MatchString(id) {
		return 0, 0
	}
	n, _ := strconv.ParseInt(id[2:], 10, 64)
	if id[0] == 'f' {
		return n, 0
	}
	return 0, n
}

// readBody decodes one JSON object into v, rejecting unknown fields; it answers the error itself.
func readBody(w http.ResponseWriter, r *http.Request, v any, what string) bool {
	if actor(r) == "" {
		replyError(w, 403, "A staff session is required")
		return false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, ChangeBodyLimit))
	if err != nil {
		replyError(w, 413, "Body must be at most 16 KB")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(v); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		replyError(w, 422, "Body must be one JSON object of "+what)
		return false
	}
	return true
}

// stateFailed answers a write error: a missing finding or issue (also one deleted under the write) is a 404.
func setState(w http.ResponseWriter, r *http.Request, s *Store) {
	var b StateBody
	if !readBody(w, r, &b, "status, ref and note") {
		return
	}
	saved, err := s.SetState(r.Context(), r.PathValue("id"), b, actor(r))
	replyState(w, r, saved, err)
}

// SetState leaves the review grade and any omitted ref or note alone. Each status change is recorded in history.
func (s *Store) SetState(ctx context.Context, id string, b StateBody, actor string) (Issue, error) {
	finding, issue := parseIssueID(id)
	if finding == 0 && issue == 0 {
		return Issue{}, errNoIssue
	}
	self := "m:" + strconv.FormatInt(issue, 10)
	if finding != 0 {
		self = "f:" + strconv.FormatInt(finding, 10)
	}
	switch {
	case b.Status == "backlog":
		return Issue{}, invalid(backlogGone)
	case !slices.Contains(IssueStates, b.Status):
		return Issue{}, invalid("status must be one of " + strings.Join(IssueStates[1:], ", "))
	case b.Status == "duplicate" && b.Ref == nil:
		return Issue{}, invalid("ref (the original issue, f:<id>, m:<id> or a URL) is required for duplicate")
	case b.Ref != nil && !httpsURL(*b.Ref) && !issueKey.MatchString(*b.Ref):
		return Issue{}, invalid("ref must be an https URL of at most 500 characters, f:<id> or m:<id>")
	case b.Ref != nil && *b.Ref == self:
		return Issue{}, invalid("an issue cannot duplicate itself")
	case b.Note != nil && len(*b.Note) > 1024:
		return Issue{}, invalid("note must be at most 1024 bytes")
	case strings.ContainsRune(deref(b.Ref)+deref(b.Note), 0):
		return Issue{}, invalid(`Strings must not contain \u0000`)
	}
	err := inTx(ctx, s.writer, func(tx *sql.Tx) error {
		return writeState(ctx, tx, finding, issue, b, actor, storedTime(time.Now()))
	})
	if err != nil {
		return Issue{}, err
	}
	return s.Get(ctx, self)
}

// setSeverity sets an issue's severity: a manual issue's own, or a staff override of a finding's, which is dropped
// again when it matches what the reviewer reported.
func setSeverity(w http.ResponseWriter, r *http.Request, s *Store) {
	var b struct {
		Severity string `json:"severity"`
	}
	if !readBody(w, r, &b, "severity") {
		return
	}
	saved, err := s.SetSeverity(r.Context(), r.PathValue("id"), b.Severity)
	replyState(w, r, saved, err)
}

func (s *Store) SetSeverity(ctx context.Context, id, severity string) (Issue, error) {
	finding, issue := parseIssueID(id)
	if finding == 0 && issue == 0 {
		return Issue{}, errNoIssue
	}
	if !slices.Contains(Severities, severity) {
		return Issue{}, invalid("severity must be one of " + strings.Join(Severities, ", "))
	}
	self, q, n := "m:"+strconv.FormatInt(issue, 10), `UPDATE issue SET severity = ?1, updated_at = strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now') WHERE id = ?2`, issue
	if finding != 0 {
		self, q, n = "f:"+strconv.FormatInt(finding, 10), `UPDATE review_finding SET severity_override = NULLIF(?1, severity) WHERE id = ?2`, finding
	}
	if err := requireRow(s.writer.ExecContext(ctx, q, severity, n)); err != nil {
		return Issue{}, err
	}
	return s.Get(ctx, self)
}

// validType lowercases t in place and says whether it is one of IssueTypes.
func validType(t *string) bool {
	*t = strings.ToLower(*t)
	return slices.Contains(IssueTypes, *t)
}

// setType sets or, with an explicit null, clears an issue's type: a manual issue's own column, or the finding's.
func setType(w http.ResponseWriter, r *http.Request, s *Store) {
	var b struct {
		Type json.RawMessage `json:"type"`
	}
	if !readBody(w, r, &b, "type") {
		return
	}
	id := r.PathValue("id")
	if _, _, ok := issueID(w, r); !ok {
		return
	}
	var typ *string
	if len(b.Type) == 0 || json.Unmarshal(b.Type, &typ) != nil {
		replyState(w, r, Issue{}, invalidType())
		return
	}
	saved, err := s.SetType(r.Context(), id, typ)
	replyState(w, r, saved, err)
}

func invalidType() error {
	return invalid("type must be null or one of " + strings.Join(IssueTypes, ", "))
}

func (s *Store) SetType(ctx context.Context, id string, typ *string) (Issue, error) {
	finding, issue := parseIssueID(id)
	if finding == 0 && issue == 0 {
		return Issue{}, errNoIssue
	}
	if typ != nil && !validType(typ) {
		return Issue{}, invalidType()
	}
	self, q, n := "m:"+strconv.FormatInt(issue, 10), `UPDATE issue SET type = ?1, updated_at = strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now') WHERE id = ?2`, issue
	if finding != 0 {
		self, q, n = "f:"+strconv.FormatInt(finding, 10), `UPDATE review_finding SET type = ?1 WHERE id = ?2`, finding
	}
	if err := requireRow(s.writer.ExecContext(ctx, q, typ, n)); err != nil {
		return Issue{}, err
	}
	return s.Get(ctx, self)
}

func replyState(w http.ResponseWriter, r *http.Request, saved Issue, err error) {
	if err != nil {
		replyStoreError(w, r, "issue_state", err)
		return
	}
	replyJSON(w, 200, saved)
}

// Get finds one issue as the list shows it, excluding findings no longer listed.
func (s *Store) Get(ctx context.Context, id string) (Issue, error) {
	if id == "" {
		return Issue{}, errNoIssue
	}
	saved, err := s.loadIssues(ctx, id)
	if err != nil {
		return Issue{}, err
	}
	if len(saved) != 1 {
		return Issue{}, errNoIssue
	}
	return saved[0], nil
}

func writeState(ctx context.Context, tx *sql.Tx, finding, issue int64, body StateBody, who, stamp string) error {
	column, table, id := "issue_id", "issue", issue
	if finding != 0 {
		column, table, id = "finding_id", "review_finding", finding
	}
	var previous *string
	err := tx.QueryRowContext(ctx, `SELECT s.status FROM `+table+` t LEFT JOIN issue_state s ON s.`+column+` = t.id WHERE t.id = ?1`, id).Scan(&previous)
	if errors.Is(err, sql.ErrNoRows) {
		return errNoIssue
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO issue_state (finding_id, issue_id, status, ref, note, set_by, set_at)
        VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7) ON CONFLICT DO UPDATE SET status = excluded.status,
        ref = COALESCE(excluded.ref, issue_state.ref), note = COALESCE(excluded.note, issue_state.note), set_by = excluded.set_by,
        set_at = CASE WHEN issue_state.status = excluded.status THEN issue_state.set_at ELSE excluded.set_at END`,
		nullID(finding), nullID(issue), body.Status, body.Ref, body.Note, who, stamp); err != nil {
		return err
	}
	if deref(previous) == body.Status {
		return nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO issue_state_history (finding_id, issue_id, status, at, set_by) VALUES (?1, ?2, ?3, ?4, ?5)`, nullID(finding), nullID(issue), body.Status, stamp, who)
	return err
}
