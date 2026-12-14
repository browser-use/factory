package issues

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	FindingLabels = []string{"fixed", "will-fix", "by-design", "wont-fix", "pre-existing", "wrong"}
	ReviewLabels  = []string{"incident", "reverted"}
	idPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,199}$`)
	// needsRef labels claim something happened elsewhere, so they must point at it.
	needsRef = []string{"fixed", "incident", "reverted"}
)

// Outcome is a staff verdict as the dashboard reads it.
type Outcome struct {
	Label string    `json:"label"`
	Ref   *string   `json:"ref"`
	Note  *string   `json:"note"`
	By    *string   `json:"by"` // staff email; stored as review_outcome.source
	At    time.Time `json:"at"`
}

type OutcomeBody struct {
	Label string  `json:"label"`
	Ref   *string `json:"ref"`
	Note  *string `json:"note"`
}

func registerOutcomes(handle func(string, func(http.ResponseWriter, *http.Request)), s *Store, prefix string) {
	for _, k := range []struct {
		path string
		kind kind
	}{{prefix + "/reviews/{id}/outcome", ofReview}, {prefix + "/reviews/{id}/findings/{finding_id}/outcome", ofFinding}, {prefix + "/issues/{id}/outcome", ofIssue}} {
		handle("PUT "+k.path, func(w http.ResponseWriter, r *http.Request) { setOutcome(w, r, s, k.kind) })
		handle("DELETE "+k.path, func(w http.ResponseWriter, r *http.Request) { clearOutcome(w, r, s, k.kind) })
	}
}

type kind int

const (
	ofReview kind = iota
	ofFinding
	ofIssue
)

// target is what a label is set on: a review, one of its findings, or a manual issue.
type target struct {
	kind    kind
	review  string
	finding int64
	issue   int64
}

func parseTarget(k kind, id, finding string) (target, error) {
	t := target{kind: k}
	var err error
	switch k {
	case ofIssue:
		if t.issue, err = strconv.ParseInt(id, 10, 64); err != nil || t.issue < 1 {
			return t, errNoIssue
		}
		return t, nil
	case ofFinding:
		if t.finding, err = strconv.ParseInt(finding, 10, 64); err != nil || t.finding < 1 {
			return t, errBadFinding
		}
	case ofReview:
	}
	if t.review = id; !idPattern.MatchString(t.review) {
		return t, errNoReview
	}
	return t, nil
}

var (
	errNoReview   = errors.New("review not found")
	errBadFinding = errors.New("finding not found")
	errNoFinding  = errors.New("finding not found in this review")
	errNoIssue    = errors.New("issue not found")
)

func withTarget(ctx context.Context, s *Store, t target, write func(*sql.Tx) error) error {
	return inTx(ctx, s.writer, func(tx *sql.Tx) error {
		var found bool
		if t.kind == ofIssue {
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM issue WHERE id = ?1)`, t.issue).Scan(&found); err != nil {
				return err
			}
			if !found {
				return errNoIssue
			}
			return write(tx)
		}
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM review WHERE id = ?1)`, t.review).Scan(&found); err != nil {
			return err
		}
		if !found {
			return errNoReview
		}
		if t.kind == ofFinding {
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM review_finding f JOIN review_lane l ON l.id = f.lane_run_id
	WHERE f.id = ?1 AND l.review_id = ?2)`, t.finding, t.review).Scan(&found); err != nil {
				return err
			}
			if !found {
				return errNoFinding
			}
		}
		return write(tx)
	})
}

func setOutcome(w http.ResponseWriter, r *http.Request, s *Store, k kind) {
	var b OutcomeBody
	if !readBody(w, r, &b, "label, ref and note") {
		return
	}
	o, err := s.changeOutcome(r.Context(), k, r.PathValue("id"), r.PathValue("finding_id"), &b, actor(r))
	if err != nil {
		replyStoreError(w, r, "outcome", err)
		return
	}
	replyJSON(w, 200, o)
}

func (s *Store) ChangeManualOutcome(ctx context.Context, id int64, b *OutcomeBody, actor string) (Outcome, error) {
	return s.changeOutcome(ctx, ofIssue, strconv.FormatInt(id, 10), "", b, actor)
}

func (s *Store) ChangeFindingOutcome(ctx context.Context, review string, finding int64, b *OutcomeBody, actor string) (Outcome, error) {
	return s.changeOutcome(ctx, ofFinding, review, strconv.FormatInt(finding, 10), b, actor)
}

// ChangeListedFindingOutcome resolves the finding as listed in GET /admin/issues and changes its grade in the same transaction.
func (s *Store) ChangeListedFindingOutcome(ctx context.Context, id string, body func(string, int64) (*OutcomeBody, error), actor string) (Outcome, error) {
	var outcome Outcome
	err := inTx(ctx, s.writer, func(tx *sql.Tx) error {
		target := target{kind: ofFinding}
		err := tx.QueryRowContext(ctx, `SELECT review_id, finding_id FROM (`+issueQuery+`) WHERE id = ?1`, id).Scan(&target.review, &target.finding)
		if errors.Is(err, sql.ErrNoRows) {
			return errNoIssue
		}
		if err != nil {
			return err
		}
		b, err := body(target.review, target.finding)
		if err != nil {
			return err
		}
		if err := validateOutcome(ofFinding, b); err != nil {
			return err
		}
		outcome, err = writeOutcome(ctx, tx, target, b, actor)
		return err
	})
	return outcome, err
}

func validateOutcome(k kind, b *OutcomeBody) error {
	if b == nil {
		return nil
	}
	allowed := FindingLabels
	if k == ofReview {
		allowed = ReviewLabels
	}
	switch {
	case !slices.Contains(allowed, b.Label):
		return invalid("label must be one of " + strings.Join(allowed, ", "))
	case b.Ref != nil && !httpsURL(*b.Ref):
		return invalid("ref must be an https URL of at most 500 characters")
	case b.Ref == nil && slices.Contains(needsRef, b.Label):
		return invalid("ref (the PR or issue URL) is required for " + b.Label)
	case b.Note != nil && len(*b.Note) > 1024:
		return invalid("note must be at most 1024 bytes")
	case strings.ContainsRune(b.Label+deref(b.Ref)+deref(b.Note), 0):
		return invalid(`Strings must not contain \u0000`)
	}
	return nil
}

func (s *Store) changeOutcome(ctx context.Context, k kind, id, finding string, b *OutcomeBody, actor string) (Outcome, error) {
	if err := validateOutcome(k, b); err != nil {
		return Outcome{}, err
	}
	t, err := parseTarget(k, id, finding)
	if err != nil {
		return Outcome{}, err
	}
	var outcome Outcome
	err = withTarget(ctx, s, t, func(tx *sql.Tx) error {
		var err error
		outcome, err = writeOutcome(ctx, tx, t, b, actor)
		return err
	})
	return outcome, err
}

func writeOutcome(ctx context.Context, tx *sql.Tx, t target, b *OutcomeBody, actor string) (Outcome, error) {
	at := time.Now().UTC().Truncate(time.Microsecond)
	stamp := storedTime(at)
	if err := supersede(ctx, tx, t, stamp); err != nil || b == nil {
		return Outcome{}, err
	}
	var review *string
	if t.kind == ofReview {
		review = &t.review
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO review_outcome (finding_id, review_id, issue_id, label, ref, note, source, at, by_staff)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, true)`, nullID(t.finding), review, nullID(t.issue), b.Label, b.Ref, b.Note, actor, stamp)
	return Outcome{Label: b.Label, Ref: b.Ref, Note: b.Note, By: &actor, At: at}, err
}

func clearOutcome(w http.ResponseWriter, r *http.Request, s *Store, k kind) {
	actor := actor(r)
	if actor == "" {
		replyError(w, 403, "A staff session is required")
		return
	}
	if _, err := s.changeOutcome(r.Context(), k, r.PathValue("id"), r.PathValue("finding_id"), nil, actor); err != nil {
		replyStoreError(w, r, "outcome", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// supersede retires the target's current label, keeping it as history.
func supersede(ctx context.Context, tx *sql.Tx, t target, stamp string) error {
	var q string
	var arg any
	switch t.kind {
	case ofReview:
		q, arg = `UPDATE review_outcome SET superseded_at = ?2 WHERE review_id = ?1 AND superseded_at IS NULL`, t.review
	case ofFinding:
		q, arg = `UPDATE review_outcome SET superseded_at = ?2 WHERE finding_id = ?1 AND superseded_at IS NULL`, t.finding
	case ofIssue:
		q, arg = `UPDATE review_outcome SET superseded_at = ?2 WHERE issue_id = ?1 AND superseded_at IS NULL`, t.issue
	}
	_, err := tx.ExecContext(ctx, q, arg, stamp)
	return err
}

func httpsURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && len(s) <= 500 && u.Scheme == "https" && u.Hostname() != "" && u.User == nil
}

func nullID(id int64) *int64 {
	if id == 0 {
		return nil
	}
	return &id
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
