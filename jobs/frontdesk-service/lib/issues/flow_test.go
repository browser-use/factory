package issues

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The history gets a row for each real status change, from the create and the status route, on a manual issue and a
// finding alike; a write that keeps the status (a note or ref) adds none.
func TestIssueStateHistoryRecordsRealChanges(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	seedFinding(t, db)
	mux := http.NewServeMux()
	New(db, db).MountAdmin(mux)
	staff := context.WithValue(ctx, actorKey{}, "a@staff.example.com")
	call := func(method, path, body string) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(staff))
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code/100 != 2 || err != nil {
			t.Fatalf("%s %s %s: %d %s", method, path, body, w.Code, w.Body.String())
		}
		return out
	}
	history := func(where string) string {
		t.Helper()
		var got string
		if err := db.QueryRowContext(ctx, `SELECT COALESCE(group_concat(status || '/' || set_by || '/' || source, ' ' ORDER BY at, id), '')
FROM issue_state_history WHERE `+where).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	m := call("POST", "/admin/issues", `{"title":"m","severity":"low","status":"todo"}`)["id"].(string)
	id := strings.TrimPrefix(m, "m:")
	if got := history("issue_id = " + id); got != "todo/a@staff.example.com/live" {
		t.Fatalf("after create: %q", got)
	}
	for _, body := range []string{
		`{"status":"in_progress"}`,
		`{"status":"in_progress","note":"halfway"}`,
		`{"status":"in_review","ref":"https://github.com/o/r/pull/1"}`,
		`{"status":"in_review","note":"waits on CI"}`,
		`{"status":"done"}`,
		`{"status":"done","note":"live"}`,
	} {
		call("PUT", "/admin/issues/"+m+"/status", body)
	}
	if got := history("issue_id = " + id); got != "todo/a@staff.example.com/live in_progress/a@staff.example.com/live in_review/a@staff.example.com/live done/a@staff.example.com/live" {
		t.Fatalf("manual issue: %q", got)
	}
	var setAt, lastAt time.Time
	if err := db.QueryRowContext(ctx, `SELECT s.set_at, h.at FROM issue_state s, issue_state_history h WHERE s.issue_id = ?1
AND h.issue_id = ?1 ORDER BY h.at DESC LIMIT 1`, id).Scan(&setAt, &lastAt); err != nil || !setAt.Equal(lastAt) {
		t.Fatalf("set_at %v, last change %v (%v)", setAt, lastAt, err)
	}
	call("POST", "/admin/issues", `{"title":"no status","severity":"low"}`)
	call("PUT", "/admin/issues/f:9/status", `{"status":"todo"}`)
	call("PUT", "/admin/issues/f:9/status", `{"status":"todo","note":"again"}`)
	if got := history("finding_id = 9"); got != "todo/a@staff.example.com/live" {
		t.Fatalf("finding: %q", got)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM issue_state_history`).Scan(&n); err != nil || n != 5 {
		t.Fatalf("rows: %d (%v): an issue created without a status records none", n, err)
	}
}

// Writers of one issue take turns, so concurrent status writes never skip a change: the history alternates and ends at
// the stored status.
func TestIssueStateHistoryConcurrentWrites(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	mux := http.NewServeMux()
	New(db, db).MountAdmin(mux)
	staff := context.WithValue(ctx, actorKey{}, "a@staff.example.com")
	put := func(path, body string) int {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("PUT", path, strings.NewReader(body)).WithContext(staff))
		return w.Code
	}
	var id int64
	if err := db.QueryRowContext(ctx, `INSERT INTO issue (title, severity, created_by) VALUES ('c', 'low', 'a@b.c') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	path := "/admin/issues/m:" + strconv.FormatInt(id, 10) + "/status"
	codes := make(chan int, 40)
	var wg sync.WaitGroup
	for n := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- put(path, `{"status":"`+[]string{"todo", "in_progress"}[n%2]+`"}`)
		}()
	}
	wg.Wait()
	close(codes)
	for c := range codes {
		if c != 200 {
			t.Fatalf("PUT: %d", c)
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT status FROM issue_state_history WHERE issue_id = ?1 ORDER BY at, id`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var seq []string
	for rows.Next() {
		var st string
		if err := rows.Scan(&st); err != nil {
			t.Fatal(err)
		}
		seq = append(seq, st)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	var final string
	if err := db.QueryRowContext(ctx, `SELECT status FROM issue_state WHERE issue_id = ?1`, id).Scan(&final); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(seq); i++ {
		if seq[i] == seq[i-1] {
			t.Fatalf("history repeats %s at %d: %v", seq[i], i, seq)
		}
	}
	if len(seq) == 0 || seq[len(seq)-1] != final {
		t.Fatalf("history %v ends away from the stored %s", seq, final)
	}
}

// Ages come from the stored state's time, except where an open PR only shows the issue in review; weeks count openings
// and every move to a closed state, with the median time to done; history_from skips the rows seeded from issue_state.
func TestIssueFlow(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) // Friday, 17:30 IST
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	pr := "https://github.com/o/r/pull/1"
	issue := func(id, state, stored, opened string, stateAt string, linked bool) Issue {
		i := Issue{ID: id, Title: "t" + id, State: state, stored: stored, opened: at(opened)}
		if stateAt != "" {
			v := at(stateAt)
			i.StateAt = &v
		}
		if linked {
			i.LinkedPR = &pr
		}
		return i
	}
	all := []Issue{
		issue("m:1", "in_progress", "in_progress", "2026-11-16T00:00:00Z", "2026-11-25T00:00:00Z", false),
		issue("m:2", "in_review", "todo", "2026-11-24T00:00:00Z", "", true),
		issue("m:3", "in_review", "in_review", "2026-11-20T00:00:00Z", "2026-11-24T00:00:00Z", true),
		issue("m:4", "done", "done", "2026-11-23T00:00:00Z", "2026-11-25T00:00:00Z", false),
		issue("m:5", "canceled", "canceled", "2026-09-01T00:00:00Z", "2026-11-26T00:00:00Z", false),
		issue("m:6", "done", "done", "2026-10-06T00:00:00Z", "2026-10-06T06:00:00Z", false),
		issue("m:7", "done", "done", "2026-11-17T00:00:00Z", "2026-11-18T00:00:00Z", false),
	}
	history := []stateChange{
		{issue: "m:5", status: "canceled", at: at("2026-11-10T00:00:00Z"), source: "state"},
		{issue: "m:1", status: "in_progress", at: at("2026-11-25T00:00:00Z"), source: "audit"},
		{issue: "m:4", status: "done", at: at("2026-11-24T00:00:00Z"), source: "audit"},
		{issue: "m:4", status: "in_review", at: at("2026-11-24T06:00:00Z"), source: "live"},
		{issue: "m:4", status: "done", at: at("2026-11-25T00:00:00Z"), source: "live"},
		{issue: "m:4", status: "canceled", at: at("2026-11-25T01:00:00Z"), source: "live"},
	}
	// history is ordered by issue, as historyQuery reads it
	more := []stateChange{
		{issue: "m:6", status: "done", at: at("2026-10-06T06:00:00Z"), source: "state"},
		{issue: "m:7", status: "canceled", at: at("2026-11-17T12:00:00Z"), source: "audit"},
		{issue: "m:7", status: "done", at: at("2026-11-18T00:00:00Z"), source: "audit"},
	}
	f := issueFlow(all, append([]stateChange{history[1], history[2], history[3], history[4], history[5], history[0]}, more...), now)
	if f.HistoryFrom == nil || !f.HistoryFrom.Equal(at("2026-11-17T12:00:00Z")) {
		t.Fatalf("history_from: %v", f.HistoryFrom)
	}
	var ids []string
	for _, a := range f.Active {
		ids = append(ids, a.ID)
	}
	if strings.Join(ids, " ") != "m:3 m:1 m:2" || f.Active[2].StateAt != nil || f.Active[0].StateAt == nil {
		t.Fatalf("active: %+v", f.Active)
	}
	if len(f.Weeks) != flowWeeks || f.Weeks[flowWeeks-1].Start != "2026-11-23" || f.Weeks[0].Start != "2026-10-05" {
		t.Fatalf("weeks: %+v", f.Weeks)
	}
	last, before := f.Weeks[flowWeeks-1], f.Weeks[flowWeeks-2]
	// m:4 closed twice (done, reopened, done); its move from done to canceled is no new close
	if last.Opened != 2 || last.Closed != 2 || last.Done != 2 || last.MedianDoneHours == nil || *last.MedianDoneHours != 36 {
		t.Fatalf("this week: %+v", last)
	}
	// m:7 closed once (canceled), then moved to done: one close, one done
	if before.Opened != 3 || before.Closed != 1 || before.Done != 1 || before.MedianDoneHours == nil || *before.MedianDoneHours != 24 {
		t.Fatalf("last week: %+v", before)
	}
	if first := f.Weeks[0]; first.Opened != 1 || first.Closed != 1 || first.Done != 1 { // the oldest week keeps its counts
		t.Fatalf("first week: %+v", first)
	}
	if f.Weeks[flowWeeks-3].Closed != 1 { // m:5's seeded close, in its week
		t.Fatalf("seeded close: %+v", f.Weeks)
	}
}
