package frontdesk

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/text"
)

// Task timing: how long a task took from Admin's ask to done, by stage. Three kinds of facts are stored, each with the time it
// happened, and the stage durations are worked out from them when read:
//   - task_timing: when the task was asked for (exact when Front desk passes it, approximate when it is a worker's start time)
//     and when it became done, deployed or cancelled;
//   - stage_changes: every change of the task's stage, as the task's step and state say;
//   - asks: each card posted for the task, from its post until his answer, read from the cards table.
//
// Tasks without an ask time have none.
const timingSchema = `
CREATE TABLE IF NOT EXISTS task_timing (
	task_id      TEXT PRIMARY KEY REFERENCES tasks(id),
	asked_at     TEXT NOT NULL DEFAULT '',
	asked_approx INTEGER NOT NULL DEFAULT 0,
	done_at      TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS stage_changes (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	task_id TEXT NOT NULL REFERENCES tasks(id),
	at      TEXT NOT NULL,
	stage   TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS stage_changes_by_task ON stage_changes(task_id, at);`

// stageOf is where a task is in its life: its step while it is open and someone is on it, otherwise its state. Time waiting
// on Admin comes from its cards.
func stageOf(t Task) string {
	if t.State == "running" || t.State == "blocked" {
		return t.Step
	}
	return t.State
}

func finishedStage(stage string) bool {
	return stage == "deployed" || stage == "done" || stage == "cancelled" || stage == "stopped"
}

// Timing is one task's time from the ask to the end, by stage. Stages are in the order they first happened, and their seconds
// add up to TotalSeconds. Start is the time from the ask until the task had a stage.
type Timing struct {
	AskedAt      time.Time   `json:"asked_at"`
	AskedApprox  bool        `json:"asked_approx"`
	DoneAt       *time.Time  `json:"done_at,omitempty"`
	TotalSeconds int64       `json:"total_seconds"` // up to done_at, or to now while the task is unfinished
	Stages       []StageTime `json:"stages"`
	Text         string      `json:"text"`
}

// StageTime is the seconds a task spent in a stage: start, building, testing, blocked or waiting (on Admin).
type StageTime struct {
	Stage   string `json:"stage"`
	Seconds int64  `json:"seconds"`
}

type stageChange struct {
	At    time.Time
	Stage string
}

type wait struct{ Opened, Closed time.Time } // Closed is zero while the ask is open

// timingOf works out the breakdown, or returns nil when the ask time or the stages are not known. The time from the ask to the
// first stage is "start". An ask of Admin's counts as waiting wherever it falls, a finished stage counts only when the task was
// reopened (otherwise the task ends there), and the total is the stages added up.
func timingOf(asked time.Time, approx bool, done time.Time, changes []stageChange, waits []wait, now time.Time) *Timing {
	if asked.IsZero() || len(changes) == 0 {
		return nil
	}
	// whole seconds throughout, so the stages add up to the total exactly
	asked, done, now = asked.Truncate(time.Second), done.Truncate(time.Second), now.Truncate(time.Second)
	changes = append([]stageChange(nil), changes...)
	for i := range changes {
		changes[i].At = changes[i].At.Truncate(time.Second)
	}
	waits = append([]wait(nil), waits...)
	for i := range waits {
		waits[i].Opened, waits[i].Closed = waits[i].Opened.Truncate(time.Second), waits[i].Closed.Truncate(time.Second)
	}
	sort.SliceStable(changes, func(i, j int) bool { return changes[i].At.Before(changes[j].At) })
	end := now
	if !done.IsZero() {
		end = done
	}
	if !asked.Before(end) {
		return nil
	}
	out := &Timing{AskedAt: asked, AskedApprox: approx, Stages: []StageTime{}}
	if !done.IsZero() {
		out.DoneAt = &done
	}
	spent := map[string]time.Duration{}
	var order []string
	current := ""
	// the cut points are the ask, the end, every stage change and every edge of a wait, so each piece is in one stage and either waiting or not
	cuts := []time.Time{asked, end}
	for _, c := range changes {
		cuts = append(cuts, c.At)
	}
	span := func(w wait) (time.Time, time.Time) {
		if w.Closed.IsZero() || w.Closed.After(end) {
			return w.Opened, end
		}
		return w.Opened, w.Closed
	}
	for _, w := range waits {
		a, b := span(w)
		cuts = append(cuts, a, b)
	}
	sort.Slice(cuts, func(i, j int) bool { return cuts[i].Before(cuts[j]) })
	for i := 0; i+1 < len(cuts); i++ {
		a, b := cuts[i], cuts[i+1]
		if a.Before(asked) || b.After(end) || !a.Before(b) {
			continue
		}
		stage := "start"
		for _, c := range changes {
			if !c.At.After(a) {
				stage = c.Stage
			}
		}
		for _, w := range waits {
			if wa, wb := span(w); !wa.After(a) && !wb.Before(b) {
				stage = "waiting"
			}
		}
		if _, seen := spent[stage]; !seen {
			order = append(order, stage)
		}
		spent[stage] += b.Sub(a)
		current = stage
	}
	for _, stage := range order {
		if sec := seconds(spent[stage]); sec > 0 {
			out.Stages = append(out.Stages, StageTime{stage, sec})
			out.TotalSeconds += sec
		}
	}
	out.Text = out.text(done.IsZero(), current)
	return out
}

func seconds(d time.Duration) int64 { return int64(d / time.Second) }

var (
	stageLabel   = map[string]string{"start": "Asked → started", "building": "built", "testing": "tested", "deployed": "live", "done": "done", "cancelled": "cancelled", "stopped": "session ended", "blocked": "blocked", "waiting": "waiting on you"}
	runningLabel = map[string]string{"building": "building", "testing": "testing", "deployed": "live", "start": "starting"}
)

// text is the one-line breakdown, such as "Asked → started 1m · built 9m · waiting on you 12m · tested 4m · total 28m". Only
// stages that happened show; while the task runs, the stage it is in now reads "building", not "built", and the total says
// "so far".
func (t *Timing) text(running bool, current string) string {
	var parts []string
	for _, s := range t.Stages {
		label := stageLabel[s.Stage]
		if l, ok := runningLabel[s.Stage]; ok && running && s.Stage == current {
			label = l
		}
		parts = append(parts, label+" "+shortDuration(s.Seconds))
	}
	total := "total " + shortDuration(t.TotalSeconds)
	if running {
		total += " so far"
	}
	return strings.Join(append(parts, total), " · ")
}

var shortDuration = text.ShortDuration

func parseTime(s string) time.Time {
	t, _ := parseStored(s)
	return t
}

// recordStage notes the task's stage when it differs from the last one noted, and keeps done_at as the time the task first
// became done, deployed or cancelled (cleared when it is reopened). It runs inside the write that changed the task.
func recordStage(ctx context.Context, tx *sql.Tx, t Task, at time.Time, created bool) error {
	stage := stageOf(t)
	var last string
	err := tx.QueryRowContext(ctx, "SELECT stage FROM stage_changes WHERE task_id = ? ORDER BY at DESC, id DESC LIMIT 1", t.ID).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && last == stage {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) && !created {
		return nil // a task from before stages were kept: its earlier history is unknown, so it gets no breakdown
	}
	ts := at.UTC().Format(timeFormat)
	if _, err := tx.ExecContext(ctx, "INSERT INTO stage_changes (task_id, at, stage) VALUES (?, ?, ?)", t.ID, ts, stage); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO task_timing (task_id) VALUES (?)", t.ID); err != nil {
		return err
	}
	if !finishedStage(stage) {
		_, err = tx.ExecContext(ctx, "UPDATE task_timing SET done_at = '' WHERE task_id = ?", t.ID)
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE task_timing SET done_at = ? WHERE task_id = ? AND done_at = ''", ts, t.ID)
	return err
}

// setAsked records when the task was asked for. An exact time replaces an approximate one and nothing replaces an exact one
// with an approximate one.
func (s *store) setAsked(ctx context.Context, id string, at time.Time, approx bool) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO task_timing (task_id) VALUES (?)", id); err != nil {
		return err
	}
	var cur string
	if err := tx.QueryRowContext(ctx, "SELECT asked_at FROM task_timing WHERE task_id = ?", id).Scan(&cur); err != nil {
		return err
	}
	if cur != "" && approx {
		return nil // the first approximate time stands, and an exact one is never replaced by a guess
	}
	if _, err := tx.ExecContext(ctx, "UPDATE task_timing SET asked_at = ?, asked_approx = ? WHERE task_id = ?", at.UTC().Format(timeFormat), approx, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.announce(ctx, id)
	return nil
}

// loadTimings fills the breakdown of the given tasks; a non-empty only reads that task's rows alone.
func loadTimings(ctx context.Context, tx *sql.Tx, tasks []Task, only string, now time.Time) error {
	type row struct {
		asked, done time.Time
		approx      bool
		changes     []stageChange
		waits       []wait
	}
	rows := map[string]*row{}
	get := func(id string) *row {
		if rows[id] == nil {
			rows[id] = &row{}
		}
		return rows[id]
	}
	query, args := ofTask("SELECT task_id, asked_at, asked_approx, done_at FROM task_timing", "task_id", "", only)
	q, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func(r *sql.Rows) { _ = r.Close() }(q) // q is reused for the next query
	for q.Next() {
		var id, asked, done string
		var approx bool
		if err := q.Scan(&id, &asked, &approx, &done); err != nil {
			return err
		}
		r := get(id)
		r.asked, r.approx, r.done = parseTime(asked), approx, parseTime(done)
	}
	_ = q.Close()
	if err := q.Err(); err != nil {
		return err
	}
	query, args = ofTask("SELECT task_id, at, stage FROM stage_changes", "task_id", " ORDER BY at, id", only)
	q, err = tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func(r *sql.Rows) { _ = r.Close() }(q) // q is reused for the next query
	for q.Next() {
		var id, at, stage string
		if err := q.Scan(&id, &at, &stage); err != nil {
			return err
		}
		get(id).changes = append(get(id).changes, stageChange{parseTime(at), stage})
	}
	_ = q.Close()
	if err := q.Err(); err != nil {
		return err
	}
	waits := cardWaits
	if only != "" { // the task's own cards and its aliases' cards, through cards_by_task
		waits += " WHERE c.task IN (SELECT ? UNION ALL SELECT alias FROM aliases WHERE task_id = ?)"
	}
	query, args = ofTask("SELECT id, posted, answered FROM ("+waits+")", "id", " ORDER BY posted", only)
	if only != "" {
		args = append([]any{only, only}, args...)
	}
	q, err = tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = q.Close() }()
	for q.Next() {
		var id, opened, closed string
		if err := q.Scan(&id, &opened, &closed); err != nil {
			return err
		}
		r, w := get(id), wait{parseTime(opened), parseTime(closed)}
		if w.Opened.Before(r.asked) {
			continue // posted before the task was asked for, so not its own
		}
		r.waits = append(r.waits, w)
	}
	_ = q.Close()
	if err := q.Err(); err != nil {
		return err
	}
	for i := range tasks {
		if r := rows[tasks[i].ID]; r != nil {
			tasks[i].Timing = timingOf(r.asked, r.approx, r.done, r.changes, r.waits, now)
		}
	}
	return nil
}

// cardWaits reads each card as the task it was posted under (an alias names its task), when it was posted and when it was
// answered (” while open).
const cardWaits = `SELECT COALESCE(a.task_id, c.task) AS id, c.posted_at AS posted, c.answered_at AS answered FROM cards c LEFT JOIN aliases a ON a.alias = c.task`

// migrateWaits moves the asks the old waits table holds that no card records into cards, once, and drops the table: the
// cards are now the one record of what was asked of Admin and when he answered.
func migrateWaits(ctx context.Context, db *sql.DB) error {
	return inTx(ctx, db, func(tx *sql.Tx) error {
		var version, has int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version >= 2 {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'waits'").Scan(&has); err != nil {
			return err
		}
		if has > 0 {
			// a card already recorded is never changed: it, the posts file and the minute repair are the record.
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO cards (ts, task, kind, posted_at, answered_at, answer)
				SELECT thread_ts, task_id, 'approval', opened, closed, CASE WHEN closed = '' THEN '' ELSE 'answered' END FROM waits`); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DROP TABLE waits"); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, "PRAGMA user_version = 2")
		return err
	})
}
