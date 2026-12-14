package frontdesk

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/internal/sqltx"
	"github.com/browser-use/factory/jobs/frontdesk-service/lib/issues"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/usage"
	_ "modernc.org/sqlite"
)

var inTx = sqltx.Run

const schema = `
CREATE TABLE IF NOT EXISTS tasks (
	id          TEXT PRIMARY KEY,
	title       TEXT NOT NULL,
	owner       TEXT NOT NULL DEFAULT '',
	session     TEXT NOT NULL DEFAULT '',
	status_line TEXT NOT NULL DEFAULT '',
	updated     TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS events (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	task_id TEXT NOT NULL REFERENCES tasks(id),
	at      TEXT NOT NULL,
	text    TEXT NOT NULL,
	url     TEXT NOT NULL DEFAULT '',
	ref     TEXT UNIQUE, -- the source's own id for the event, so a webhook and a reconcile never add it twice
	kind    TEXT NOT NULL DEFAULT '' -- empty is activity; done or cancelled closes the task; note neither closes nor reopens it
);
CREATE INDEX IF NOT EXISTS events_by_task ON events(task_id, at DESC);
-- the close events alone, for task_closed (closedView), which every full snapshot reads: without it the view went through
-- every event of every task
CREATE INDEX IF NOT EXISTS events_closes ON events(task_id, at) WHERE kind IN ('done', 'cancelled');
-- every status line ever generated; tasks.status_line holds only the latest
CREATE TABLE IF NOT EXISTS status_lines (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	task_id    TEXT NOT NULL,
	at         TEXT NOT NULL,
	session    TEXT NOT NULL,
	session_id TEXT NOT NULL,
	line       TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS status_lines_by_task ON status_lines(task_id, at);`

// closedView is the one rule for whether a task is closed: its newest close event has no activity (an event of no kind, or
// a new ask of Admin) after it; a status line never reopens a task. Resume (resume.go) and Maintenance read it too. It runs
// after every table it names exists. The k.task IN (...) only narrows the cards to the index (cards_by_task); every page read
// derives through this view, so a scan of every card per closed task held the one connection for seconds.
const closedView = `
DROP VIEW IF EXISTS task_closed;
CREATE VIEW task_closed AS
SELECT c.task_id, c.kind AS closed, c.at AS closed_at
FROM (SELECT task_id, kind, MAX(at) AS at FROM events WHERE kind IN ('done', 'cancelled') GROUP BY task_id) c
WHERE NOT EXISTS (SELECT 1 FROM events e WHERE e.task_id = c.task_id AND e.kind = '' AND e.at > c.at)
	AND NOT EXISTS (SELECT 1 FROM cards k LEFT JOIN aliases a ON a.alias = k.task
		WHERE k.task IN (SELECT c.task_id UNION ALL SELECT alias FROM aliases WHERE task_id = c.task_id)
			AND COALESCE(a.task_id, k.task) = c.task_id AND k.posted_at > c.at
			AND k.posted_at >= COALESCE((SELECT asked_at FROM task_timing WHERE task_id = c.task_id), ''));`

// timeFormat is fixed width, so text order is time order.
const timeFormat = "2006-01-02T15:04:05.000000000Z"

const taskColumns = "id, title, owner, session, status_line, updated"

const snapshotMaxAge = 5 * time.Second

type cachedTaskSnapshot struct {
	tasks           Tasks
	writes          [2]int64
	factsGeneration uint64
	at              time.Time
}

func storeRegistrations(s *store) []Registration {
	if s == nil {
		return nil
	}
	return s.registrations
}

// store keeps the tasks and their events in SQLite and tells every subscriber about each task a write changed.
type store struct {
	registrations []Registration
	deskOwner     func(id string) string
	// deskKnown says whether id names a desk in the registry; nil checks only the form of the id.
	deskKnown func(id string) bool
	// wentLive is told of each task whose step turns deployed after the first read of the sessions; nil tells nobody. A
	// task it fails for waits in liveRetry (syncThreads only) and is told again on each later read until it succeeds.
	wentLive  func(ctx context.Context, t Task) error
	liveRetry map[string]Task
	// db is the read pool: read-only connections that run every query outside a transaction, beside each other and the
	// writer (WAL), so a page load's reads never queue behind one another, the chat streams and the background loops.
	// A write through it fails: every write, transaction and migration goes through writer.
	db *sql.DB
	// writer is the one connection that writes. A write commits before it returns, so a later read on db sees it.
	writer    *sql.DB
	blobs     blobStore // where the bytes of task_images live, one blob per id
	postsRead postsCache
	watchdog  string // the watchdog script, whose SESSIONS are the permanent sessions, for `frontdesk-service status`
	projects  string
	home      string

	cards        func() (map[string]bool, error) // the tasks with an open card; nil means none
	openCardList func() []Approval               // the open cards as the page lists them, for `frontdesk-service cards`; nil means unavailable
	liveMu       sync.Mutex                      // guards facts, factsGeneration and sessionLines
	// sessionLines is what a session with no open task is doing now, by session name, for its status row; kept in memory only
	sessionLines    map[string]string
	facts           *liveFacts // the latest read of the session list and the cards
	factsGeneration uint64
	shown           map[string]shown      // what each task showed at the last read; used by syncThreads only
	synced          bool                  // syncThreads has made its first pass in this program
	blocked         map[string]blockedRun // the sessions blocked at the last read, by name; used by syncThreads only
	clock           func() time.Time      // nil means time.Now; tests set it
	workers         sync.Mutex            // orders the service's own task additions against Front desk's writes, which resolve a worker's task first
	writing         sync.Mutex            // one update at a time, from its first read to its announcement, so subscribers see changes in commit order

	// snapshotTurn serializes validation and builds, and a caller gives up waiting for it when its context ends; never
	// take it under liveMu or in a transaction. snapshotOnce makes it.
	snapshotTurn  chan struct{}
	snapshotOnce  sync.Once
	snapshotCache cachedTaskSnapshot
	snapshotBuilt func()
	events        eventsRead // read and written only under snapshotTurn

	mu   sync.Mutex // guards subs
	subs map[*liveSub]struct{}
	// transcriptsRead is when the last complete read of the transcripts started (unix ms; 0: none yet): every line
	// written before it is in llm_usage, so the activity meter shows minutes up to it (usage.go, activity.go)
	transcriptsRead atomic.Int64
	// usageRenames counts the times a session's llm_usage rows took a new name, so the activity meter reads its cached
	// per-session totals again (usage.go, activity.go)
	usageRenames atomic.Int64

	cardChanges atomic.Uint64
}

func openTasksWriter(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	// one writer; reads are small. Alerts and the commands write this file from other connections, so a transaction takes the
	// write lock as it begins: one that read first would fail, not wait, when another wrote in between.
	db.SetMaxOpenConns(1)
	return db, nil
}

const ()

func openStore(registrations []Registration, ctx context.Context, path string) (*store, error) {
	return openStoreWithPlugins(ctx, path, registrations)
}

func openStoreWithPlugins(ctx context.Context, path string, registrations []Registration) (*store, error) {
	db, err := openTasksWriter(path)
	if err != nil {
		return nil, err
	}
	// under the write lock: the service and the commands open this store, and the view is dropped and made again each time
	if err := writeLocked(ctx, db, func(c *sql.Conn) error {
		// The legacy card_edits table is unused.
		if _, err := c.ExecContext(ctx, schema+prSchema+githubReadSchema+aliasSchema+timingSchema+imageSchema+aboutSchema+askerSchema+areaSchema+prSideSchema+chatMediaSchema+waitSchema+silenceSchema+notificationSchema+reminderSchema+explainerSchema+cardSchema+notificationCleanup+cardChatSchema+shareSchema+teammateThreadSchema); err != nil {
			return err
		}
		if err := usage.CreateTables(ctx, c); err != nil {
			return err
		}
		_, err := c.ExecContext(ctx, recordSchema+alertSchema+messageSchema+sessionLineSchema+threadFileSchema+deskThreadSchema+threadTidySchema+deskSaySchema+changeLateSchema+issueAckSchema+sideSentSchema+sideMessageSchema+pointsSchema+linkPreviewSchema+issueLinkSchema+chatQuestionSchema+voiceTurnSchema+voiceCallSchema+catchupSchema+closedView)
		return err
	}); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateIssues(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateWaits(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateCardPosts(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateCardSender(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateCardChatFiles(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateVoiceTurnSaid(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateIssueLinkAfterPR(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateDeskSayAnswers(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateCardRule(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateImageAbout(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := usage.MigrateTables(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := issues.EnsureSchema(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	// opened after the schema and migrations, which only the writer runs
	read, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	read.SetMaxOpenConns(readConns)
	return &store{registrations: registrations, db: read, writer: db, subs: map[*liveSub]struct{}{}}, nil
}

// readConns is how many reads run at once beside the writer.
const readConns = 4

// close closes the read pool and the writer (one and the same in a read-only store).
func (s *store) close() error {
	if s.writer == s.db {
		return s.db.Close()
	}
	return errors.Join(s.db.Close(), s.writer.Close())
}

// migrateIssues adds the events' issue mark and, once, sets it on the events the hourly VM check used to find by their words:
// any that names Admin, in any case, apart from those starting exactly with an approval or PR prefix and legacy stall
// notices. Kinds are untouched, so no task's state changes.
func migrateIssues(ctx context.Context, db *sql.DB) error {
	return inTx(ctx, db, func(tx *sql.Tx) error {
		var version, has int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version >= 1 {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_table_info('events') WHERE name = 'issue'").Scan(&has); err != nil {
			return err
		}
		if has == 0 {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE events ADD COLUMN issue INTEGER NOT NULL DEFAULT 0"); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE events SET issue = 1 WHERE lower(text) LIKE '%admin%'
			AND NOT (text GLOB 'PR opened:*' OR text GLOB 'PR merged:*' OR text GLOB 'Approved by Admin*' OR text GLOB 'Admin approved*'
				OR text GLOB 'approvals.jsonl: Admin approved*')
			AND text NOT IN ('Stopped: card posted for Admin: close, backlog or restart', ?, ?, ?)`, oldCardEvent, cardEvent, batchCardEvent); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "PRAGMA user_version = 1")
		return err
	})
}

type scanner interface{ Scan(...any) error }

func scanTask(r scanner) (Task, error) {
	var t Task
	var updated string
	if err := r.Scan(&t.ID, &t.Title, &t.Owner, &t.Session, &t.StatusLine, &updated); err != nil {
		return t, err
	}
	t.Updated = storedTime("task "+t.ID, updated) // a bad time reads as zero, and the task still shows
	t.Events = []TaskEvent{}
	return t, nil
}

// parseStored reads a stored time. The service writes timeFormat; a row written by hand may have fewer decimals, so any
// RFC 3339 time is read too.
func parseStored(s string) (time.Time, error) {
	if t, err := time.Parse(timeFormat, s); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339Nano, s)
}

var badTimes sync.Map // what storedTime already logged, so a bad row is logged once and not on every read

// storedTime is parseStored for a read that must not fail on one bad row: an unreadable time is logged once and read as zero.
func storedTime(what, s string) time.Time {
	t, err := parseStored(s)
	if err != nil {
		if _, seen := badTimes.LoadOrStore(what+"|"+s, true); !seen {
			slog.Error(fmt.Sprintf("skipping a bad time in %s: %v", what, err))
		}
	}
	return t
}

// loadEvents fills the events of the given tasks, newest first; a non-empty only reads that task's events alone.
func loadEvents(ctx context.Context, tx *sql.Tx, tasks []Task, only string) error {
	index := map[string]*Task{}
	for i := range tasks {
		index[tasks[i].ID] = &tasks[i]
	}
	query, args := ofTask("SELECT task_id, at, text, url, kind, COALESCE(ref, '') FROM events", "task_id", " ORDER BY at DESC, id DESC", only)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, at string
		var e TaskEvent
		if err := rows.Scan(&id, &at, &e.Text, &e.URL, &e.Kind, &e.ref); err != nil {
			return err
		}
		t := index[id]
		if t == nil {
			continue
		}
		if e.At = storedTime("an event of "+id, at); e.At.IsZero() {
			continue // one bad row must not hide every task
		}
		t.Events = append(t.Events, e)
	}
	return rows.Err()
}

// eventsRead is every task's events as last read, and the newest event id then.
type eventsRead struct {
	newest int64
	byTask map[string][]TaskEvent
}

// loadAllEvents fills the events of every task, read again only once an event is added: events are never changed or deleted.
func (s *store) loadAllEvents(ctx context.Context, tx *sql.Tx, tasks []Task) error {
	var newest int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(id), 0) FROM events").Scan(&newest); err != nil {
		return err
	}
	if s.events.byTask != nil && s.events.newest == newest {
		for i := range tasks {
			if events, ok := s.events.byTask[tasks[i].ID]; ok { // a task added since keeps its empty list
				tasks[i].Events = events
			}
		}
		return nil
	}
	if err := loadEvents(ctx, tx, tasks, ""); err != nil {
		return err
	}
	s.events = eventsRead{newest: newest, byTask: make(map[string][]TaskEvent, len(tasks))}
	for _, t := range tasks {
		s.events.byTask[t.ID] = t.Events
	}
	return nil
}

// snapshot returns every task, by priority then newest first, with its events.
func (s *store) snapshot(ctx context.Context) (Tasks, error) {
	snap, err := s.sharedSnapshot(ctx)
	if err != nil {
		return Tasks{}, err
	}
	return snap.clone(), nil
}

// sharedSnapshot returns an immutable snapshot. Capture the key before the build so changes during it cannot validate it later.
func (s *store) sharedSnapshot(ctx context.Context) (Tasks, error) {
	s.snapshotOnce.Do(func() { s.snapshotTurn = make(chan struct{}, 1) })
	select {
	case s.snapshotTurn <- struct{}{}:
	case <-ctx.Done():
		return Tasks{}, ctx.Err()
	}
	defer func() { <-s.snapshotTurn }()
	writes, err := s.writes(ctx)
	if err != nil {
		return Tasks{}, err
	}
	s.liveMu.Lock()
	generation := s.factsGeneration
	s.liveMu.Unlock()
	now := s.now()
	cached := s.snapshotCache
	if age := now.Sub(cached.at); cached.tasks.Tasks != nil && cached.writes == writes && cached.factsGeneration == generation && age >= 0 && age < snapshotMaxAge {
		return cached.tasks, nil
	}

	// one transaction, so a task never shows beside another write's event; read-only, so it takes no write lock
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Tasks{}, err
	}
	defer func() { _ = tx.Rollback() }()
	snap, err := s.snapshotIn(ctx, tx)
	if err != nil {
		return Tasks{}, err
	}
	s.snapshotCache = cachedTaskSnapshot{tasks: snap, writes: writes, factsGeneration: generation, at: now}
	if s.snapshotBuilt != nil {
		s.snapshotBuilt()
	}
	return snap, nil
}

// snapshotIn is snapshot inside a caller's transaction.
func (s *store) snapshotIn(ctx context.Context, tx *sql.Tx) (Tasks, error) {
	return s.tasksIn(ctx, tx, "")
}

// tasksIn reads what a snapshot shows of every task or, when id is set, of that one task only: the per-task tables are
// read for it alone, so one task costs a few indexed rows instead of the whole database.
func (s *store) tasksIn(ctx context.Context, tx *sql.Tx, id string) (Tasks, error) {
	query, args := "SELECT "+taskColumns+" FROM tasks ORDER BY updated DESC, id", []any(nil)
	if id != "" {
		query, args = "SELECT "+taskColumns+" FROM tasks WHERE id = ?", []any{id}
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return Tasks{}, err
	}
	defer func() { _ = rows.Close() }()
	tasks := []Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return Tasks{}, err
		}
		tasks = append(tasks, t)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return Tasks{}, err
	}
	if id == "" {
		err = s.loadAllEvents(ctx, tx, tasks)
	} else {
		err = loadEvents(ctx, tx, tasks, id)
	}
	if err != nil {
		return Tasks{}, err
	}
	if err := loadImages(ctx, tx, tasks, &s.postsRead); err != nil {
		return Tasks{}, err
	}
	if err := loadAbout(ctx, tx, tasks); err != nil {
		return Tasks{}, err
	}
	if err := loadAskers(ctx, tx, tasks); err != nil {
		return Tasks{}, err
	}
	if err := loadAreas(ctx, tx, tasks); err != nil {
		return Tasks{}, err
	}
	if err := s.derive(ctx, tx, tasks); err != nil {
		return Tasks{}, err
	}
	byPriority(tasks)
	now := s.now().UTC()
	if err := loadTimings(ctx, tx, tasks, id, now); err != nil {
		return Tasks{}, err
	}
	return Tasks{AsOf: now, Tasks: tasks}, nil
}

func (s *store) task(ctx context.Context, id string) (Task, error) {
	if id == "" {
		return Task{}, sql.ErrNoRows // tasksIn reads every task for an empty id
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Task{}, err
	}
	defer func() { _ = tx.Rollback() }()
	snap, err := s.tasksIn(ctx, tx, id)
	if err != nil {
		return Task{}, err
	}
	if len(snap.Tasks) == 0 {
		return Task{}, sql.ErrNoRows
	}
	return snap.Tasks[0], nil
}

// ofTask is sel narrowed to the rows whose col is id, then tail (such as an ORDER BY); an empty id keeps every row.
func ofTask(sel, col, tail, id string) (string, []any) {
	if id == "" {
		return sel + tail, nil
	}
	return sel + " WHERE " + col + " = ?" + tail, []any{id}
}

// sameFields compares everything but the events and the update time.
func sameFields(a, b Task) bool {
	a.Events, b.Events, a.Updated, b.Updated, a.Timing, b.Timing, a.Images, b.Images, a.Asker, b.Asker = nil, nil, time.Time{}, time.Time{}, nil, nil, nil, nil, "", ""
	return a.ID == b.ID && a.Title == b.Title && a.Owner == b.Owner && a.Session == b.Session && a.StatusLine == b.StatusLine
}

// update changes one task, creating it when it does not exist. change edits the task as stored (a new task starts with only its id).
// Nothing is written or announced unless a field changed or event is new. event is added once per non-empty ref.
func (s *store) update(ctx context.Context, id string, change func(*Task), event *TaskEvent, ref string) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	return s.updateLocked(ctx, id, change, event, ref)
}

// updateLocked is update for a caller that holds s.writing.
func (s *store) updateLocked(ctx context.Context, id string, change func(*Task), event *TaskEvent, ref string) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	t, err := scanTask(tx.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM tasks WHERE id = ?", id))
	created := errors.Is(err, sql.ErrNoRows)
	if created {
		t, err = Task{ID: id}, nil
	}
	if err != nil {
		return err
	}
	before := t
	if change != nil {
		change(&t)
	}
	if t.Title == "" {
		return fmt.Errorf("task %q needs a title", id)
	}
	updated := s.now().UTC()
	changed := created || !sameFields(t, before)
	if changed {
		// the row goes in first: an event refers to it
		t.Updated = updated
		if _, err := tx.ExecContext(ctx, `INSERT INTO tasks (`+taskColumns+`) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET title=excluded.title, owner=excluded.owner, session=excluded.session,
			status_line=excluded.status_line, updated=excluded.updated`,
			t.ID, t.Title, t.Owner, t.Session, t.StatusLine, t.Updated.Format(timeFormat)); err != nil {
			return err
		}
		if created || t.Session != before.Session {
			s.sawSession(t.Session)
		}
	}
	if event != nil {
		if event.Text == "" {
			return errors.New("an event needs text")
		}
		if event.Kind != "" && event.Kind != eventDone && event.Kind != eventCancelled && event.Kind != eventNote && event.Kind != eventNoNote {
			return fmt.Errorf("an event cannot be of kind %q", event.Kind)
		}
		if event.At.IsZero() {
			event.At = updated
		}
		if event.issuesVersion != nil { // checked inside this write, which every event write takes in turn
			v, err := issuesVersion(tx, id)
			if err != nil {
				return err
			}
			if v != *event.issuesVersion {
				return errStaleIssues
			}
		}
		var refArg any
		if ref != "" {
			refArg = ref
		}
		res, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO events (task_id, at, text, url, ref, kind, issue) VALUES (?, ?, ?, ?, ?, ?, ?)", id, event.At.UTC().Format(timeFormat), event.Text, event.URL, refArg, event.Kind, event.Issue)
		if err != nil {
			return err
		}
		if event.Kind == eventDone || event.Kind == eventCancelled {
			// a wait belongs to the run that declared it: a task reopened later starts with none
			if _, err := tx.ExecContext(ctx, "DELETE FROM task_waits WHERE task_id = ?", id); err != nil {
				return err
			}
		}
		if n, _ := res.RowsAffected(); n > 0 && !changed {
			changed = true
			t.Updated = updated
			if _, err := tx.ExecContext(ctx, "UPDATE tasks SET updated = ? WHERE id = ?", t.Updated.Format(timeFormat), id); err != nil {
				return err
			}
		}
	}
	if !changed {
		return nil
	}
	// after the event: a close or a reopen is one, and it changes what the task shows
	now := []Task{t}
	if err := s.derive(ctx, tx, now); err != nil {
		return err
	}
	if err := recordStage(ctx, tx, now[0], t.Updated, created); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.announce(ctx, id)
	return nil
}

// recordStatusLine keeps a generated status line with its task, session and time. It touches nothing a page shows.
func (s *store) recordStatusLine(ctx context.Context, taskID, session, sessionID, line string, at time.Time) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	_, err := s.writer.ExecContext(ctx, "INSERT INTO status_lines (task_id, at, session, session_id, line) VALUES (?, ?, ?, ?, ?)",
		taskID, at.UTC().Format(timeFormat), session, sessionID, line)
	return err
}

// lastStatusLine is when and for which session the latest status line of a task was written, as the zero time if none.
func (s *store) lastStatusLine(ctx context.Context, taskID string) (sessionID string, at time.Time) {
	var raw string
	if err := s.db.QueryRowContext(ctx, "SELECT session_id, at FROM status_lines WHERE task_id = ? ORDER BY at DESC LIMIT 1", taskID).Scan(&sessionID, &raw); err != nil {
		return "", time.Time{}
	}
	at, _ = parseStored(raw)
	return sessionID, at
}

func (s *store) announce(ctx context.Context, id string) {
	t, err := s.task(ctx, id)
	if err != nil {
		return
	}
	s.publish(t)
}

// liveSub is one live reader: each task as just read, and one flag per list that changed since the reader last looked
// (the cards, the card chats). A flag holds at most one wake-up, so any number of writes costs the reader one read of that
// list and never fills its queue.
type liveSub struct {
	tasks     chan Task
	approvals chan struct{} // a card was posted or answered
	cardChat  chan struct{} // a line was added to a card's chat or delivered
}

// publish sends the task, as just read, to every live reader.
func (s *store) publish(t Task) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for sub := range s.subs {
		select {
		case sub.tasks <- t:
		default: // a reader that fell behind is dropped and reconnects to a fresh snapshot
			delete(s.subs, sub)
			close(sub.tasks)
		}
	}
}

// cardsChanged follows every card write: the chats' marks move and the live readers read the cards again.
func (s *store) cardsChanged() {
	s.cardChanges.Add(1)
	s.flag(func(sub *liveSub) chan struct{} { return sub.approvals })
}

// cardChatChanged follows every card chat write.
func (s *store) cardChatChanged() { s.flag(func(sub *liveSub) chan struct{} { return sub.cardChat }) }

func (s *store) flag(which func(*liveSub) chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for sub := range s.subs {
		select {
		case which(sub) <- struct{}{}:
		default: // already flagged: the reader has not looked since
		}
	}
}

// subscribe returns a reader of the changes from now on, and a function to stop. Its tasks channel is closed if the reader
// falls behind.
func (s *store) subscribe() (*liveSub, func()) {
	sub := &liveSub{tasks: make(chan Task, 64), approvals: make(chan struct{}, 1), cardChat: make(chan struct{}, 1)}
	s.mu.Lock()
	s.subs[sub] = struct{}{}
	s.mu.Unlock()
	return sub, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.subs[sub]; ok {
			delete(s.subs, sub)
			close(sub.tasks)
		}
	}
}

// setSessionLine keeps what a session with no open task is doing now, for its status row.
func (s *store) setSessionLine(name, line string) {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	if s.sessionLines == nil {
		s.sessionLines = map[string]string{}
	}
	if line == "" {
		delete(s.sessionLines, name)
		return
	}
	s.sessionLines[name] = line
}

// writes moves whenever the database is written: total_changes() counts this service's writes (one writer connection,
// store.go SetMaxOpenConns(1)), data_version every commit through another connection (commands, Alerts). Both count for
// the connection they are read on, so they are read on the writer.
func (s *store) writes(ctx context.Context) ([2]int64, error) {
	var w [2]int64
	if err := s.writer.QueryRowContext(ctx, "SELECT total_changes()").Scan(&w[0]); err != nil {
		return w, err
	}
	err := s.writer.QueryRowContext(ctx, "PRAGMA data_version").Scan(&w[1])
	return w, err
}
