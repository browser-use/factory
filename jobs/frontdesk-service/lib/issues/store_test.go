package issues

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "tasks.db")+"?_pragma=foreign_keys(1)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if err := EnsureSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func execSQL(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func seedFinding(t *testing.T, db *sql.DB) {
	t.Helper()
	execSQL(t, db, `INSERT INTO review (id, source, repo, pr, sha, lanes, failed_lanes, pr_state)
VALUES ('r1', 'live', 'your-org/cloud', 1, 'sha', '["security"]', '[]', 'draft');
INSERT INTO pull_request (repo, pr, title, author, state, url, labels, body, created_at, updated_at)
VALUES ('your-org/cloud', 1, '', '', 'draft', 'https://github.com/your-org/cloud/pull/1', '[]', 'Fixes m:1.', '2026-11-01T03:00:00Z', '2026-11-01T03:00:00Z');
INSERT INTO review_lane (id, review_id, lane, partial) VALUES (1, 'r1', 'security', false);
INSERT INTO review_finding (id, lane_run_id, position, severity, category, file, title, kept)
VALUES (9, 1, 0, 'high', 'bug', 'src/app/a b.go', 'finding', true), (10, 1, 1, 'low', 'bug', 'x.go', 'dropped', false)`)
}

func admin(s *Store) *http.ServeMux {
	mux := http.NewServeMux()
	s.MountAdmin(mux)
	return mux
}

func callRoute(t *testing.T, handler http.Handler, method, path, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s %s: want %d, got %d %s", method, path, want, w.Code, w.Body.String())
	}
	return w
}

func decodeJSON[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestProjectionAndFilters(t *testing.T) {
	db := testDB(t)
	seedFinding(t, db)
	handler := admin(New(db, db))
	refused := callRoute(t, handler, "POST", "/admin/issues", `{"title":"Parked","severity":"low","status":"backlog"}`, 422)
	if !strings.Contains(refused.Body.String(), backlogGone) {
		t.Fatalf("backlog create: %s", refused.Body)
	}
	callRoute(t, handler, "POST", "/admin/issues", `{"title":"Manual","severity":"low","notes":"a keyword","type":"bug"}`, 201)
	callRoute(t, handler, "POST", "/admin/issues", `{"title":"Parked","severity":"low"}`, 201)
	if _, err := db.Exec(`INSERT INTO issue_state (issue_id, status, set_by) VALUES (1, 'backlog', 'legacy'), (2, 'backlog', 'legacy')`); err != nil {
		t.Fatal(err)
	}
	callRoute(t, handler, "POST", "/admin/issues", `{"title":"Closed","severity":"critical"}`, 201)
	callRoute(t, handler, "PUT", "/admin/issues/3/status", `{"status":"done"}`, 200)
	for _, tc := range []struct {
		query string
		ids   []string
		open  int
	}{
		{"", []string{"f:9", "m:1"}, 2},
		{"status=backlog", []string{"m:2"}, 2},
		{"status=all&sort=issue&dir=desc", []string{"m:2", "m:1", "f:9", "m:3"}, 2},
		{"status=closed&severity=CRITICAL", []string{"m:3"}, 0},
		{"q=KEYWORD&type=bug&status=in_review", []string{"m:1"}, 1},
		{"repo=your-org%2Fcloud&lane=bug", []string{"f:9"}, 1},
	} {
		list := decodeJSON[IssueList](t, callRoute(t, handler, "GET", "/admin/issues?"+tc.query, "", 200))
		var ids []string
		for _, issue := range list.Issues {
			ids = append(ids, issue.ID)
		}
		if !slices.Equal(ids, tc.ids) || list.Total != len(tc.ids) || list.Counts["open"] != tc.open {
			t.Errorf("%s: %v, total=%d counts=%v", tc.query, ids, list.Total, list.Counts)
		}
	}
	list := decodeJSON[IssueList](t, callRoute(t, handler, "GET", "/admin/issues?status=open", "", 200))
	if item := list.Issues[0]; item.ID != "f:9" || deref(item.FileURL) != "https://github.com/your-org/cloud/blob/sha/src/app/a%20b.go" || deref(item.Area) != "src/app" {
		t.Fatalf("finding: %+v", item)
	}
	if item := list.Issues[1]; item.ID != "m:1" || item.State != "in_review" || item.Status != "open" || deref(item.LinkedPR) != "https://github.com/your-org/cloud/pull/1" {
		t.Fatalf("manual: %+v", item)
	}
	callRoute(t, handler, "PUT", "/admin/issues/1", `{"title":"Edited","severity":"low"}`, 200)
	for _, tc := range []struct {
		severity, reported string
	}{{"critical", "high"}, {"high", ""}} {
		item := decodeJSON[Issue](t, callRoute(t, handler, "PUT", "/admin/issues/f:9/severity", `{"severity":"`+tc.severity+`"}`, 200))
		if item.Severity != tc.severity || deref(item.Reported) != tc.reported {
			t.Errorf("severity %q reported %q", item.Severity, deref(item.Reported))
		}
	}
	callRoute(t, handler, "PUT", "/admin/issues/1/severity", `{"severity":"high"}`, 200)
	callRoute(t, handler, "PUT", "/admin/issues/1/status", `{"status":"duplicate","ref":"m:1"}`, 422)
	callRoute(t, handler, "PUT", "/admin/issues/f:999/status", `{"status":"done"}`, 404)
	execSQL(t, db, `INSERT INTO review (id, source, repo, pr, sha, lanes, failed_lanes, pr_state) VALUES ('superseded', 'live', 'your-org/cloud', 1, 'sha', '[]', '[]', 'closed');
UPDATE review SET status='superseded', received_at='2099-01-01T00:00:00.000000000Z' WHERE id='superseded';
UPDATE pull_request SET state='closed' WHERE repo='your-org/cloud' AND pr=1`)
	list = decodeJSON[IssueList](t, callRoute(t, handler, "GET", "/admin/issues?status=open", "", 200))
	if list.Total != 1 || list.Issues[0].ID != "f:9" {
		t.Fatalf("closed PR still references the issue or superseded review hides the finding: %+v", list)
	}
}

func TestOutcomes(t *testing.T) {
	db := testDB(t)
	seedFinding(t, db)
	handler := admin(New(db, db))
	callRoute(t, handler, "POST", "/admin/issues", `{"title":"manual","severity":"low"}`, 201)
	for _, target := range []struct{ path, label string }{
		{"/admin/issues/1/outcome", "fixed"},
		{"/admin/reviews/r1/findings/9/outcome", "fixed"},
		{"/admin/reviews/r1/outcome", "incident"},
	} {
		callRoute(t, handler, "PUT", target.path, `{"label":"`+target.label+`"}`, 422)
		body := `{"label":"` + target.label + `","ref":"https://github.com/o/r/pull/7"}`
		for range 2 {
			out := decodeJSON[Outcome](t, callRoute(t, handler, "PUT", target.path, body, 200))
			if out.Label != target.label || out.At.IsZero() || deref(out.By) != "frontdesk-service" {
				t.Fatalf("outcome %+v", out)
			}
		}
	}
	list := decodeJSON[IssueList](t, callRoute(t, handler, "GET", "/admin/issues", "", 200))
	if list.Total != 2 || deref(list.Issues[0].ClosingPR) != "https://github.com/o/r/pull/7" || list.Issues[0].State == "done" {
		t.Fatalf("grade changed state or did not include the PR: %+v", list)
	}
	for _, path := range []string{"/admin/issues/1/outcome", "/admin/reviews/r1/findings/9/outcome", "/admin/reviews/r1/outcome"} {
		callRoute(t, handler, "DELETE", path, "", 204)
		callRoute(t, handler, "DELETE", path, "", 204)
	}
	callRoute(t, handler, "DELETE", "/admin/reviews/r1/findings/99/outcome", "", 404)
	var total, current int
	if err := db.QueryRow(`SELECT count(*), count(*) FILTER (WHERE superseded_at IS NULL) FROM review_outcome`).Scan(&total, &current); err != nil || total != 6 || current != 0 {
		t.Fatalf("outcome history %d current %d: %v", total, current, err)
	}
}

func TestFactoryIssues(t *testing.T) {
	db := testDB(t)
	s := New(db, db)
	viewer := "staff@staff.example.com"
	route := http.NewServeMux()
	s.MountFactory(route.HandleFunc, func(*http.Request) string { return viewer }, func(*http.Request) bool { return viewer == "admin@staff.example.com" })
	callRoute(t, route, "POST", "/factory/issues", `{"title":"In progress","severity":"low","type":"bug"}`, 201)
	callRoute(t, route, "PUT", "/factory/issues/1/status", `{"status":"in_progress"}`, 200)
	callRoute(t, route, "GET", "/factory/issues", "", 200)
	callRoute(t, route, "GET", "/factory/now", "", 403)
	callRoute(t, route, "GET", "/factory/issue-flow", "", 403)
	viewer = "admin@staff.example.com"
	now := decodeJSON[IssuesNow](t, callRoute(t, route, "GET", "/factory/now", "", 200))
	flow := decodeJSON[IssueFlow](t, callRoute(t, route, "GET", "/factory/issue-flow", "", 200))
	if now.Fixing.Building != 1 || now.Open.Total != 1 || flow.HistoryFrom == nil || len(flow.Active) != 1 || flow.Active[0].StateAt == nil || len(flow.Weeks) != 8 {
		t.Fatalf("now %+v flow %+v", now, flow)
	}
	viewer = ""
	callRoute(t, route, "GET", "/factory/issues", "", 403)
}
