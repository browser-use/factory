package frontdesk

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

// closeIf closes the task when the state a test names is a closed one.
func closeIf(s *store, id, state string) {
	if state == "done" || state == "cancelled" {
		s.update(context.Background(), id, nil, &TaskEvent{Text: state, Kind: state}, "")
	}
}

// deriveStore has one task on session "w" and a clock the test moves.
func deriveStore(t *testing.T) (*store, *time.Time) {
	t.Helper()
	s := testStore(t)
	now := time.Now()
	s.clock = func() time.Time { return now }
	s.syncThreads(context.Background(), []agent{{Name: "other", State: "working", PID: 1}})
	if err := s.update(context.Background(), "a", func(t *Task) { newTask("A")(t); t.Session, t.StatusLine = "w", "Fixing the thing" }, nil, ""); err != nil {
		t.Fatal(err)
	}
	return s, &now
}

var liveW = []agent{{Name: "w", State: "working", Status: "busy", PID: 7}}

// Maintenance decides a VM is finished from this query (skills/vm-cleanup-rules, step 3); it must say what the page says.
func TestMaintenanceFinishedQueryAgreesWithThePage(t *testing.T) {
	s := testStore(t)
	for _, id := range []string{"closed", "reopened", "open"} {
		s.update(context.Background(), id, func(x *Task) { newTask(id)(x); x.Session = "w" }, nil, "")
	}
	closeIf(s, "closed", "done")
	closeIf(s, "reopened", "done")
	s.update(context.Background(), "reopened", nil, &TaskEvent{Text: "Checks failed on #1 (abc)"}, "")
	closeIf(s, "closed", "cancelled")
	for id, want := range map[string]string{"closed": "cancelled", "reopened": "", "open": ""} {
		var got string
		if err := s.db.QueryRow("SELECT closed FROM task_closed WHERE task_id = ?", id).Scan(&got); err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		task, _ := s.task(context.Background(), id)
		if got != want || (got != "") != (task.State == "done" || task.State == "cancelled") {
			t.Errorf("%s: query says %q, want %q, page says %q", id, got, want, task.State)
		}
	}
}

// A card posted after a close reopens its task, under the task id or an alias of it, and task_closed finds those cards by the
// cards_by_task index and the closes by events_closes: every page read derives through the view, and a scan of every card
// per closed task held the one connection long enough for the dashboard to answer 503.
func TestClosedViewReadsCardsByTask(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for _, id := range []string{"plain", "aliased", "earlier", "other"} {
		s.update(ctx, id, newTask(id), nil, "")
		closeIf(s, id, "done")
	}
	if _, err := s.writer.Exec("INSERT INTO aliases (alias, task_id) VALUES ('nick', 'aliased')"); err != nil {
		t.Fatal(err)
	}
	later, before := time.Now().Add(time.Hour).UTC().Format(timeFormat), "2000-01-01T00:00:00.000000000Z"
	for ts, card := range map[string][2]string{"1": {"plain", later}, "2": {"nick", later}, "3": {"earlier", before}, "4": {"elsewhere", later}} {
		if _, err := s.writer.Exec("INSERT INTO cards (ts, task, kind, posted_at) VALUES (?, ?, 'ask', ?)", ts, card[0], card[1]); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]string{"plain": "", "aliased": "", "earlier": "done", "other": "done"} {
		var got string
		if err := s.db.QueryRow("SELECT closed FROM task_closed WHERE task_id = ?", id).Scan(&got); err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s: closed %q, want %q", id, got, want)
		}
	}
	rows, err := s.db.Query("EXPLAIN QUERY PLAN SELECT * FROM task_closed")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if p := strings.Join(plan, "\n"); !strings.Contains(p, "cards_by_task") || strings.Contains(p, "SCAN k") || strings.Contains(p, "SCAN aliases") {
		t.Errorf("task_closed reads every card per task:\n%s", p)
	}
	// every full snapshot reads the view, so its newest close per task comes from the close events alone, not every event
	if p := strings.Join(plan, "\n"); !strings.Contains(p, "USING INDEX events_closes") {
		t.Errorf("task_closed goes through every event:\n%s", p)
	}
}
