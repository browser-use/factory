package issues

import (
	"cmp"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed schema.sql
var schema string

const (
	IssueBodyLimit  = 64 << 10
	ChangeBodyLimit = 16 << 10
)

func EnsureSchema(ctx context.Context, db *sql.DB) error {
	return inTx(ctx, db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, schema)
		return err
	})
}

type Store struct {
	db, writer *sql.DB
	stats      overviews
}

func New(db, writer *sql.DB) *Store { return &Store{db: db, writer: writer} }

func (s *Store) MountAdmin(mux *http.ServeMux) {
	registerIssues(mux.HandleFunc, s, "/admin")
	registerOutcomes(mux.HandleFunc, s, "/admin")
}

func (s *Store) MountFactory(handle func(string, func(http.ResponseWriter, *http.Request)), staff func(*http.Request) string, admin func(*http.Request) bool) {
	withStaff := func(pattern string, next func(http.ResponseWriter, *http.Request)) {
		handle(pattern, func(w http.ResponseWriter, r *http.Request) {
			who := staff(r)
			if who == "" {
				replyError(w, 403, "A staff session is required")
				return
			}
			next(w, r.WithContext(context.WithValue(r.Context(), actorKey{}, who)))
		})
	}
	registerIssues(withStaff, s, "/factory")
	registerOutcomes(withStaff, s, "/factory")
	stats := func(pattern string, next http.HandlerFunc) {
		handle(pattern, func(w http.ResponseWriter, r *http.Request) {
			if !admin(r) {
				replyError(w, 403, "Stats are visible only to Admin")
				return
			}
			next(w, r)
		})
	}
	stats("GET /factory/now", func(w http.ResponseWriter, r *http.Request) { liveNow(w, r, s) })
	stats("GET /factory/issue-flow", func(w http.ResponseWriter, r *http.Request) { issueFlowGet(w, r, s) })
	stats("GET /factory/overview", s.overview)
}

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)

type invalid string

func (e invalid) Error() string { return string(e) }

type actorKey struct{}

func actor(r *http.Request) string {
	if who, ok := r.Context().Value(actorKey{}).(string); ok {
		return who
	}
	return "frontdesk-service"
}

func inTx(ctx context.Context, db *sql.DB, run func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := run(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func requireRow(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	matched, err := result.RowsAffected()
	if err == nil && matched == 0 {
		return errNoIssue
	}
	return err
}

func storedTime(t time.Time) string {
	return t.UTC().Truncate(time.Microsecond).Format("2006-01-02T15:04:05.000000000Z")
}

const reviewTime = `COALESCE(finished_at, started_at, queued_at, received_at)`

var shippedIST = time.FixedZone("IST", 5*3600+1800)

func median(values []float64) float64 {
	slices.Sort(values)
	length := len(values)
	if length%2 == 1 {
		return values[length/2]
	}
	return (values[length/2-1] + values[length/2]) / 2
}

func rfc3339(t *time.Time) *string {
	if t == nil {
		return nil
	}
	stamp := t.UTC().Format(time.RFC3339Nano)
	return &stamp
}

func replyJSON(w http.ResponseWriter, status int, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		slog.Error("issue JSON encoding failed", "error", err)
		status = http.StatusInternalServerError
		body = []byte(`{"detail":"Internal server error"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

func replyError(w http.ResponseWriter, status int, detail string) {
	replyJSON(w, status, map[string]string{"detail": detail})
}

func ErrorStatus(err error) (int, string) {
	var bad invalid
	switch {
	case errors.As(err, &bad):
		return 422, bad.Error()
	case errors.Is(err, errNoIssue):
		return 404, "Issue not found"
	case errors.Is(err, errNoReview):
		return 404, "Review not found"
	case errors.Is(err, errBadFinding):
		return 404, "Finding not found"
	case errors.Is(err, errNoFinding):
		return 404, "Finding not found in this review"
	default:
		return 503, "Review store unavailable"
	}
}

func replyStoreError(w http.ResponseWriter, r *http.Request, route string, err error) {
	status, detail := ErrorStatus(err)
	if status == 503 {
		slog.Default().ErrorContext(r.Context(), "dashboard.review_store_failed", "route", route, "error", err.Error())
	}
	replyError(w, status, detail)
}

func intQuery(key, value string, fallback, floor, ceiling int) (int, error) {
	if value == "" {
		return fallback, nil
	}
	number, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || number < floor || number > ceiling {
		return 0, invalid(fmt.Sprintf("%s must be an integer from %d to %d", key, floor, ceiling))
	}
	return number, nil
}

func sortQuery(query url.Values, keys []string) (string, bool, error) {
	key, direction := query.Get("sort"), cmp.Or(query.Get("dir"), "asc")
	if key != "" && !slices.Contains(keys, key) {
		return "", false, invalid("sort must be one of " + strings.Join(keys, ", "))
	}
	if direction != "asc" && direction != "desc" {
		return "", false, invalid("dir must be asc or desc")
	}
	return key, direction == "desc", nil
}
