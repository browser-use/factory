package frontdesk

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
)

// Proposal change clock. A change is asked when he answers a card with Changes, writes in a
// card's chat, or writes in the thread of a task that has an open decision card. It is back once the task posts a card (a
// new version replaces the old one), its worker writes in one of its cards' chats, it posts a report, or its worker's
// message reaches the thread. A change not back after changeDue is told once, to him and to his desk, with why, from what the
// service knows of the worker. Workers get no new rule: everything is read from what is already kept, and only what was told
// is stored, so each late change is told once.

const (
	changeDue      = 10 * time.Minute
	changeCatch    = 5 * time.Minute  // a change first looked at this long after it fell due (the service was down) is not told
	changeLookback = 24 * time.Hour   // how far back the asks and answers of a task are read
	changeEvery    = time.Minute      // how often the clocks are looked at
	changeMessages = 5000             // the newest messages of the desk that are read for asks and reports
	changeEvent    = "change-late-"   // the desk line's event, so a retry adds nothing
	changeLine     = "change late · " // the desk line's start, which joins the task's thread (deskLineTask)
)

const changeLateSchema = `
CREATE TABLE IF NOT EXISTS change_late (
	task     TEXT NOT NULL,
	asked_at TEXT NOT NULL, -- the first change asked since the task last came back
	told_at  TEXT NOT NULL,
	PRIMARY KEY (task, asked_at)
);`

// changeClock looks at the clocks; the server fills the parts that read sessions and chats, and tests replace them.
type changeClock struct {
	st     *store
	now    func() time.Time
	agents func(context.Context) ([]agent, error)
	held   func() error
	// workerSaid is when a message of the session last reached the task's thread on Admin's desk; zero if never
	workerSaid func(ctx context.Context, task, session string) time.Time
	notify     func(context.Context, notification) error
}

// changeMark is one ask or one answer of a task.
type changeMark struct {
	task string
	at   time.Time
}

func (s *server) followChangeClocks(ctx context.Context) {
	c := &changeClock{st: s.cfg.store, now: time.Now, agents: readAgents, held: func() error { return sessionHold() },
		workerSaid: s.workerSaid,
		notify: func(ctx context.Context, x notification) error {
			_, err := s.notes.notify(ctx, x)
			return err
		}}
	tick := time.NewTicker(changeEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if err := c.check(context.WithoutCancel(ctx)); err != nil {
			slog.Error("change clock", "err", err)
		}
	}
}

// workerSaid reads the task's thread from the cache the page reads share (threadPage), built from transcripts, so it runs
// only for a change about to be told late, and a build the page made is reused.
func (s *server) workerSaid(ctx context.Context, task, session string) time.Time {
	x, ok := s.desks.lookup(primaryAdminLogin)
	if !ok || session == "" {
		return time.Time{}
	}
	raw, err := s.threadPage(ctx, x, task)
	var page Conversation
	if err == nil {
		err = json.Unmarshal(raw, &page)
	}
	if err != nil {
		slog.Warn("change clock: read thread", "task", task, "err", err)
		return time.Time{}
	}
	var last time.Time
	for _, it := range page.Items {
		for _, r := range it.Received {
			if r.Kind == "message" && r.Name == session && r.At.After(last) {
				last = r.At
			}
		}
	}
	return last
}

// check tells each change that fell due in the last changeCatch and is not back. Only Admin's asks are read, and only
// on his own tasks, whose thread and reports are on his desk.
func (c *changeClock) check(ctx context.Context) error {
	now := c.now()
	due := func(start time.Time) bool {
		return !now.Before(start.Add(changeDue)) && now.Sub(start.Add(changeDue)) < changeCatch
	}
	asks, backs, err := c.marks(ctx, now.Add(-changeLookback))
	if err != nil {
		return err
	}
	// a task is looked at while one of its asks is due: the worker's thread messages, read only then, may make that ask
	// the start of the change still waiting
	answered := func(a changeMark) bool {
		return slices.ContainsFunc(backs, func(b changeMark) bool { return b.task == a.task && b.at.After(a.at) })
	}
	tasks := map[string]Task{}
	var said []changeMark
	for _, a := range asks {
		task := a.task
		if _, seen := tasks[task]; seen || !due(a.at) || answered(a) || cmp.Or(c.st.askerOf(ctx, task), primaryAdminLogin) != primaryAdminLogin || c.told(ctx, task, a.at) {
			continue
		}
		t, err := c.st.task(ctx, task)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		tasks[task] = t
		// the worker's messages in the thread answer too; read only now, since the read is slow
		if c.workerSaid != nil {
			if at := c.workerSaid(ctx, task, t.Session); !at.IsZero() {
				said = append(said, changeMark{task, at})
			}
		}
	}
	if len(tasks) == 0 {
		return nil
	}
	// read again after the slow part: an answer that came meanwhile counts
	if asks, backs, err = c.marks(ctx, now.Add(-changeLookback)); err != nil {
		return err
	}
	starts := changeStarts(asks, append(backs, said...))
	for task, t := range tasks {
		if start, ok := starts[task]; ok && due(start) {
			if err := c.tell(ctx, t, task, start, now); err != nil {
				slog.Error("change clock: tell", "task", task, "err", err)
			}
		}
	}
	return nil
}

// changeStarts is, for each task, its first ask after its last answer: the change still waiting, if any.
func changeStarts(asks, backs []changeMark) map[string]time.Time {
	last := map[string]time.Time{}
	for _, b := range backs {
		if b.at.After(last[b.task]) {
			last[b.task] = b.at
		}
	}
	starts := map[string]time.Time{}
	for _, a := range asks {
		if !a.at.After(last[a.task]) {
			continue
		}
		if s, ok := starts[a.task]; !ok || a.at.Before(s) {
			starts[a.task] = a.at
		}
	}
	return starts
}

// marks reads the asks and answers since the time, each under the task its name or alias stands for.
func (c *changeClock) marks(ctx context.Context, since time.Time) (asks, backs []changeMark, err error) {
	from := since.UTC().Format(timeFormat)
	type card struct {
		task             string
		todo             bool
		posted, answered time.Time
	}
	var cards []card
	ids := map[string]string{}
	id := func(name string) string {
		if v, ok := ids[name]; ok {
			return v
		}
		ids[name] = cmp.Or(c.st.taskID(ctx, name), name)
		return ids[name]
	}
	// every card of the last day: a post is an answer, a Changes answer from him an ask, and an open decision card makes
	// his thread messages asks
	rows, err := c.st.db.QueryContext(ctx, `SELECT task,
		CASE WHEN json_valid(post) THEN COALESCE(json_extract(post, '$.todo'), 0) = 1
			AND COALESCE(json_array_length(post, '$.choices'), 0) = 0 ELSE kind = 'todo' END,
		posted_at, answered_at, answer, sender FROM cards
		WHERE task != '' AND (posted_at >= ?1 OR answered_at = '' OR answered_at >= ?1)`, from)
	if err != nil {
		return nil, nil, err
	}
	err = scanRows(rows, func() error {
		var name, posted, answeredAt, answer, sender string
		var todo bool
		if err := rows.Scan(&name, &todo, &posted, &answeredAt, &answer, &sender); err != nil {
			return err
		}
		x := card{task: name, todo: todo, posted: storedTime("cards", posted)}
		if answeredAt != "" {
			x.answered = storedTime("cards", answeredAt)
		}
		cards = append(cards, x)
		if answer == "changes" && sender == primaryAdminLogin && x.answered.After(since) {
			asks = append(asks, changeMark{name, x.answered})
		}
		if x.posted.After(since) {
			backs = append(backs, changeMark{name, x.posted})
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	// a card's chat: his words ask, the worker's (no sender) answer
	rows, err = c.st.db.QueryContext(ctx, `SELECT c.task, h.at, h.sender FROM card_chat h JOIN cards c ON c.ts = h.card
		WHERE c.task != '' AND h.at >= ? AND h.sender IN ('', ?)`, from, primaryAdminLogin)
	if err != nil {
		return nil, nil, err
	}
	err = scanRows(rows, func() error {
		var name, at, sender string
		if err := rows.Scan(&name, &at, &sender); err != nil {
			return err
		}
		m := changeMark{name, storedTime("card_chat", at)}
		if sender == "" {
			backs = append(backs, m)
		} else {
			asks = append(asks, m)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	// his desk: his message in a task's thread while it has an open decision card asks; a report posted for it answers
	rows, err = c.st.db.QueryContext(ctx, "SELECT line FROM messages WHERE desk = ? ORDER BY n DESC LIMIT ?", primaryAdminLogin, changeMessages)
	if err != nil {
		return nil, nil, err
	}
	var lines []InboxLine
	err = scanRows(rows, func() error {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		var l InboxLine
		if json.Unmarshal([]byte(raw), &l) == nil && l.At.After(since) {
			lines = append(lines, l)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	for _, l := range lines {
		switch {
		case l.Sender == primaryAdminLogin && l.Task != "":
			task := id(l.Task)
			if slices.ContainsFunc(cards, func(x card) bool {
				return !x.todo && id(x.task) == task && x.posted.Before(l.At) && (x.answered.IsZero() || x.answered.After(l.At))
			}) {
				asks = append(asks, changeMark{task, l.At})
			}
		case l.Sender == deskLinesSender && strings.HasPrefix(l.Text, "report posted · "):
			if m := deskLineTask.FindStringSubmatch(l.Text); m != nil {
				backs = append(backs, changeMark{m[1], l.At})
			}
		}
	}
	for _, list := range [][]changeMark{asks, backs} {
		for i := range list {
			list[i].task = id(list[i].task)
		}
	}
	return asks, backs, nil
}

func scanRows(rows *sql.Rows, each func() error) error {
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := each(); err != nil {
			return err
		}
	}
	return rows.Err()
}

// told is whether a change of the task asked at or after the time was told: one notification per change, and a told change
// is not looked at again.
func (c *changeClock) told(ctx context.Context, task string, since time.Time) bool {
	var n int
	_ = c.st.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM change_late WHERE task = ? AND asked_at >= ?", task, since.UTC().Format(timeFormat)).Scan(&n)
	return n > 0
}

// tell sends the late change's one desk line and notification, unless they were sent before. The desk line goes first,
// under a fixed id, so a failure is retried on the next look without a second line; the change counts as told once the
// notification went.
func (c *changeClock) tell(ctx context.Context, t Task, task string, start, now time.Time) error {
	asked := start.UTC().Format(timeFormat)
	var told int
	if err := c.st.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM change_late WHERE task = ? AND asked_at = ?", task, asked).Scan(&told); err != nil || told > 0 {
		return err
	}
	why := c.why(ctx, t, start)
	mins := int(now.Sub(start).Round(time.Minute).Minutes())
	if err := c.st.tellDesk(ctx, task, changeEvent+fixedID(task+asked),
		fmt.Sprintf("%s%s · asked %s, nothing back in %d min · why: %s", changeLine, task, start.In(ist).Format("15:04 IST"), mins, why)); err != nil {
		return err
	}
	if c.notify != nil {
		title := fmt.Sprintf("%s: your change is %d min late", cmp.Or(t.Title, task), mins)
		body := fmt.Sprintf("Asked %s. Why: %s", start.In(ist).Format("15:04 IST"), why)
		if err := c.notify(ctx, notification{Login: primaryAdminLogin, Severity: "late", Task: task, Title: cleanText(title, 200),
			Body: cleanText(body, 500), URL: "/factory?task=" + quoteAll(task), Tag: fixedID(changeEvent + task + asked)}); err != nil {
			return err
		}
	}
	_, err := c.st.writer.ExecContext(ctx, "INSERT INTO change_late (task, asked_at, told_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING",
		task, asked, now.UTC().Format(timeFormat))
	return err
}

// why says, from what the service knows, why the task's change is not back: its worker is not running (stopped to free
// memory, or held by the memory guard), busy with its current step, or idle with no reason known; and the time the worker
// said it would be back, when it declared a wait.
func (c *changeClock) why(ctx context.Context, t Task, start time.Time) string {
	var ag agent
	agents, readErr := c.agents(ctx)
	if readErr == nil && t.Session != "" {
		for _, a := range agents {
			if a.Name == t.Session && (ag.Name == "" || liveSession(a) && !liveSession(ag) || a.StartedAt >= ag.StartedAt && liveSession(a) == liveSession(ag)) {
				ag = a
			}
		}
	}
	var why string
	switch {
	case t.ID == "":
		why = "no task is known by this name, so no worker is on it"
	case readErr != nil:
		why = "no reason known; the sessions could not be read"
	case !liveSession(ag):
		why = "its worker is not running"
		if reaped(t) {
			why = "its worker was stopped to free memory and has not started again"
		}
		if c.held != nil && c.held() != nil {
			why += "; the memory guard is holding new sessions"
		}
	case ag.Status == "busy" || threadOf(ag) == "working":
		why = "its worker is busy"
		if step := c.st.lastStatus(ctx, t.ID); step != "" {
			why += ": " + step
		}
	default:
		why = "no reason known; its worker is idle and has not answered"
	}
	if until := c.st.waitUntil(ctx, t.ID); until.After(start) {
		why += fmt.Sprintf(". It said it is back by %s", until.In(ist).Format("15:04 IST"))
		if what := c.st.waitWhat(ctx, t.ID); what != "" {
			why += " (" + what + ")"
		}
	}
	return why
}

// reaped is whether the task's newest event is the reaper stopping its worker to free memory.
func reaped(t Task) bool {
	if len(t.Events) == 0 {
		return false
	}
	e := t.Events[0] // newest first
	return e.Text == reapEvent || e.Text == reapWaitEvent || e.Text == reapDeclaredEvent
}

// lastStatus is the newest status line written for the task: what its worker is doing.
func (s *store) lastStatus(ctx context.Context, taskID string) string {
	var line string
	_ = s.db.QueryRowContext(ctx, "SELECT line FROM status_lines WHERE task_id = ? ORDER BY at DESC LIMIT 1", taskID).Scan(&line)
	return trimTo(redact(line), 200)
}
