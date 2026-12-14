package frontdesk

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

// The cards are the one record of what was asked of Admin: the old waits move into them once, a card posted after a close
// reopens the task (also under an alias), and a task's waiting time comes from its cards posted after its ask.
func TestAsksComeFromCards(t *testing.T) {
	s := testStore(t)
	for _, q := range []string{
		"CREATE TABLE waits (thread_ts TEXT PRIMARY KEY, task_id TEXT NOT NULL, opened TEXT NOT NULL, closed TEXT NOT NULL DEFAULT '')",
		"INSERT INTO waits VALUES ('1.1', 'old', '2026-11-04T08:00:00.000000000Z', '2026-11-04T09:00:00.000000000Z')",
		"INSERT INTO cards (ts, task, kind, posted_at) VALUES ('2.2', 'kept', 'todo', '2026-11-05T08:00:00.000000000Z')",
		"INSERT INTO waits VALUES ('2.2', 'kept', '2026-11-05T08:00:00.000000000Z', '')",
		"PRAGMA user_version = 1",
	} {
		if _, err := s.writer.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	if err := migrateWaits(context.Background(), s.writer); err != nil {
		t.Fatal(err)
	}
	var n int
	var answered, kind string
	s.db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE name = 'waits'").Scan(&n)
	if n != 0 {
		t.Fatal("the waits table is still there")
	}
	if err := s.db.QueryRow("SELECT answered_at FROM cards WHERE ts = '1.1'").Scan(&answered); err != nil || answered != "2026-11-04T09:00:00.000000000Z" {
		t.Fatalf("moved wait: %q %v", answered, err)
	}
	if err := s.db.QueryRow("SELECT kind FROM cards WHERE ts = '2.2'").Scan(&kind); err != nil || kind != "todo" {
		t.Fatalf("a card already recorded was changed: %q %v", kind, err)
	}

	asked := time.Date(2026, 11, 6, 8, 0, 0, 0, time.UTC)
	s.update(context.Background(), "fix", newTask("Fix login"), nil, "")
	if err := s.setAsked(context.Background(), "fix", asked, false); err != nil {
		t.Fatal(err)
	}
	s.writer.Exec("INSERT INTO aliases (alias, task_id) VALUES ('fix-old', 'fix')")
	at := func(m int) string { return asked.Add(time.Duration(m) * time.Minute).Format(timeFormat) }
	s.writer.Exec("INSERT INTO cards (ts, task, kind, posted_at, answered_at) VALUES ('3.3', 'fix', 'ask', ?, ?)", at(-30), at(-20)) // before the ask
	s.writer.Exec("INSERT INTO cards (ts, task, kind, posted_at, answered_at) VALUES ('4.4', 'fix-old', 'ask', ?, ?)", at(10), at(25))
	s.update(context.Background(), "fix", nil, &TaskEvent{Text: "done", Kind: eventDone, At: asked.Add(time.Hour)}, "")
	// stages and the finish are stamped with the time of the write: put them where the test needs them
	s.writer.Exec("UPDATE stage_changes SET at = ? WHERE task_id = 'fix' AND stage NOT IN ('done', 'deployed', 'cancelled')", at(-60))
	s.writer.Exec("UPDATE stage_changes SET at = ? WHERE task_id = 'fix' AND stage = 'done'", at(60))
	s.writer.Exec("UPDATE task_timing SET done_at = ? WHERE task_id = 'fix'", at(60))
	task := func() Task {
		t.Helper()
		snap, err := s.snapshot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range snap.Tasks {
			if x.ID == "fix" {
				return x
			}
		}
		t.Fatal("no task")
		return Task{}
	}
	got := task()
	if got.closed != "done" {
		t.Fatalf("closed: %q", got.closed)
	}
	if got.Timing == nil {
		t.Fatal("no timing")
	}
	var waiting int64
	for _, st := range got.Timing.Stages {
		if st.Stage == "waiting" {
			waiting = st.Seconds
		}
	}
	if waiting != 15*60 {
		t.Fatalf("waiting %ds, want 900 (only the card after the ask, under its alias): %+v", waiting, got.Timing.Stages)
	}
	// the ask time moved later than a card after the close: that card was not the task's own, so the task stays closed
	s.writer.Exec("INSERT INTO cards (ts, task, kind, posted_at, answered_at) VALUES ('7.7', 'fix', 'ask', ?, ?)", at(70), at(75))
	s.writer.Exec("UPDATE task_timing SET asked_at = ? WHERE task_id = 'fix'", at(80))
	if got := task(); got.closed != "done" {
		t.Fatalf("a card from before the ask reopened the task: %q", got.closed)
	}
	s.writer.Exec("UPDATE task_timing SET asked_at = ? WHERE task_id = 'fix'", at(0))
	if got := task(); got.closed != "" {
		t.Fatal("a card posted after the close and after the ask left the task closed")
	}
	s.writer.Exec("UPDATE cards SET answered_at = ? WHERE ts = '7.7'", at(75))
	s.writer.Exec("INSERT INTO cards (ts, task, kind, posted_at) VALUES ('5.5', 'fix-old', 'ask', ?)", at(90))
	if got := task(); got.closed != "" {
		t.Fatalf("a card posted after the close left the task %q", got.closed)
	}
	// an open card on record holds the VM
	f, err := s.vmFacts(context.Background(), "fix", asked.Add(5*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(f.Holds, func(hold factory.TaskHold) bool { return hold.Kind == factory.HoldUnansweredCard }) {
		t.Fatalf("holds: %v", f.Holds)
	}
}
