package frontdesk

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

type changeEnv struct {
	st    *store
	c     *changeClock
	now   time.Time
	sent  []notification
	ags   []agent
	said  time.Time
	reads int // thread reads
	fail  int // how many notifications fail before one goes
	agErr error
	held  error
	start time.Time
}

func newChangeEnv(t *testing.T) *changeEnv {
	t.Helper()
	e := &changeEnv{st: testStore(t), start: time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC)}
	e.now = e.start
	ctx := context.Background()
	if err := e.st.update(ctx, "prop", func(t *Task) { t.Title, t.Session = "Proposal task", "prop-worker" }, &TaskEvent{Text: "started"}, ""); err != nil {
		t.Fatal(err)
	}
	e.c = &changeClock{st: e.st, now: func() time.Time { return e.now },
		agents: func(context.Context) ([]agent, error) { return e.ags, e.agErr },
		held:   func() error { return e.held },
		workerSaid: func(context.Context, string, string) time.Time {
			e.reads++
			return e.said
		},
		notify: func(_ context.Context, x notification) error {
			if e.fail > 0 {
				e.fail--
				return errMemoryHeld
			}
			e.sent = append(e.sent, x)
			return nil
		}}
	return e
}

func (e *changeEnv) card(t *testing.T, ts string, todo bool, at time.Time) {
	t.Helper()
	post, err := json.Marshal(postLine{TS: ts, Task: "prop", Todo: todo})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.recordCard(context.Background(), ts, cardWrite{Action: "posted", Task: "prop", Title: "Pick a design?", Post: string(post)}, at); err != nil {
		t.Fatal(err)
	}
}

func (e *changeEnv) chat(t *testing.T, card, sender string, at time.Time) {
	t.Helper()
	if _, err := e.st.writer.Exec("INSERT INTO card_chat (card, at, sender, text) VALUES (?, ?, ?, 'x')", card, at.UTC().Format(timeFormat), sender); err != nil {
		t.Fatal(err)
	}
}

func (e *changeEnv) message(t *testing.T, id, sender, task, text string, at time.Time) {
	t.Helper()
	if err := e.st.addMessage(context.Background(), primaryAdminLogin, InboxLine{ID: id, Sender: sender, Task: task, Text: text, At: at.In(ist)}); err != nil {
		t.Fatal(err)
	}
}

// run looks at the clocks at each minute up to the time.
func (e *changeEnv) run(t *testing.T, until time.Time) {
	t.Helper()
	for ; !e.now.After(until); e.now = e.now.Add(time.Minute) {
		if err := e.c.check(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func (e *changeEnv) deskLines(t *testing.T) []string {
	t.Helper()
	rows, err := e.st.db.Query("SELECT json_extract(line, '$.text') FROM messages WHERE desk = ? AND json_extract(line, '$.text') LIKE ?", primaryAdminLogin, changeLine+"%")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	_ = scanRows(rows, func() error {
		var s string
		err := rows.Scan(&s)
		out = append(out, s)
		return err
	})
	return out
}

func TestChangeAnswerLateIsToldOnceWithWhy(t *testing.T) {
	e := newChangeEnv(t)
	e.card(t, "1795000000.000001", false, e.start.Add(-time.Hour))
	asked := e.start.Add(2 * time.Minute)
	if err := e.st.recordCard(context.Background(), "1795000000.000001", cardWrite{Action: "answered", Answer: "changes", By: "front-desk", Sender: primaryAdminLogin}, asked); err != nil {
		t.Fatal(err)
	}
	e.run(t, asked.Add(9*time.Minute))
	if len(e.sent) != 0 {
		t.Fatalf("told before 10 minutes: %+v", e.sent)
	}
	e.run(t, asked.Add(40*time.Minute))
	if len(e.sent) != 1 {
		t.Fatalf("want one notification, got %+v", e.sent)
	}
	x := e.sent[0]
	if x.Login != primaryAdminLogin || x.Severity != "late" || x.Task != "prop" || !strings.Contains(x.Title, "Proposal task: your change is 10 min late") ||
		!strings.Contains(x.Body, "its worker is not running") {
		t.Fatalf("notification: %+v", x)
	}
	if lines := e.deskLines(t); len(lines) != 1 || !strings.HasPrefix(lines[0], "change late · prop · asked ") || !strings.Contains(lines[0], "why: its worker is not running") {
		t.Fatalf("desk lines: %q", lines)
	}
	if m := deskLineTask.FindStringSubmatch(e.deskLines(t)[0]); m == nil || m[1] != "prop" {
		t.Fatalf("the desk line does not join the task's thread: %q", m)
	}
}

func TestChangeBackInTimeIsNotTold(t *testing.T) {
	for name, back := range map[string]func(e *changeEnv, at time.Time){
		"replacing card":            func(e *changeEnv, at time.Time) { e.card(t, "1795000000.000002", false, at) },
		"worker in the card's chat": func(e *changeEnv, at time.Time) { e.chat(t, "1795000000.000001", "", at) },
		"report": func(e *changeEnv, at time.Time) {
			e.message(t, "r1", deskLinesSender, "", "report posted · prop · New version · ", at)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newChangeEnv(t)
			e.card(t, "1795000000.000001", false, e.start.Add(-time.Hour))
			asked := e.start.Add(time.Minute)
			e.chat(t, "1795000000.000001", primaryAdminLogin, asked)
			back(e, asked.Add(8*time.Minute))
			e.run(t, asked.Add(30*time.Minute))
			if len(e.sent) != 0 || e.reads != 0 {
				t.Fatalf("told a change that came back (%d thread reads): %+v", e.reads, e.sent)
			}
		})
	}
}

func TestChangeInThreadNeedsOpenDecisionCard(t *testing.T) {
	e := newChangeEnv(t)
	e.message(t, "m0", primaryAdminLogin, "prop", "no card yet", e.start)
	e.run(t, e.start.Add(20*time.Minute))
	if len(e.sent) != 0 {
		t.Fatalf("a thread message with no open card started a clock: %+v", e.sent)
	}
	e.card(t, "1795000000.000001", true, e.now)
	e.message(t, "m1", primaryAdminLogin, "prop", "to-do only", e.now.Add(time.Minute))
	e.run(t, e.now.Add(20*time.Minute))
	if len(e.sent) != 0 {
		t.Fatalf("a to-do started a clock: %+v", e.sent)
	}
	e.card(t, "1795000000.000002", false, e.now)
	asked := e.now.Add(time.Minute)
	e.message(t, "m2", primaryAdminLogin, "prop", "make the header smaller", asked)
	e.message(t, "m3", primaryAdminLogin, "prop", "and blue", asked.Add(3*time.Minute))
	e.ags = []agent{{Name: "prop-worker", Kind: "background", State: "working", Status: "busy", PID: 7}}
	if err := e.st.recordStatusLine(context.Background(), "prop", "prop-worker", "sid", "Rendering the new header", asked); err != nil {
		t.Fatal(err)
	}
	if err := e.st.setWait(context.Background(), "prop", asked.Add(20*time.Minute), "the render"); err != nil {
		t.Fatal(err)
	}
	e.run(t, asked.Add(30*time.Minute))
	if len(e.sent) != 1 {
		t.Fatalf("want one notification for both messages, got %+v", e.sent)
	}
	if b := e.sent[0].Body; !strings.Contains(b, "its worker is busy: Rendering the new header") || !strings.Contains(b, "It said it is back by") || !strings.Contains(b, "(the render)") {
		t.Fatalf("body: %q", b)
	}
}

func TestChangeWhy(t *testing.T) {
	ctx := context.Background()
	e := newChangeEnv(t)
	task, _ := e.st.task(ctx, "prop")
	if got := e.c.why(ctx, task, e.start); got != "its worker is not running" {
		t.Fatalf("no session: %q", got)
	}
	e.held = errMemoryHeld
	if err := e.st.update(ctx, "prop", nil, &TaskEvent{Text: reapWaitEvent}, ""); err != nil {
		t.Fatal(err)
	}
	task, _ = e.st.task(ctx, "prop")
	if got := e.c.why(ctx, task, e.start); got != "its worker was stopped to free memory and has not started again; the memory guard is holding new sessions" {
		t.Fatalf("reaped: %q", got)
	}
	e.ags = []agent{{Name: "prop-worker", Kind: "background", State: "working", Status: "idle", PID: 7}}
	if got := e.c.why(ctx, task, e.start); got != "no reason known; its worker is idle and has not answered" {
		t.Fatalf("idle: %q", got)
	}
}

func TestChangeWorkerInThreadOrLateLookIsNotTold(t *testing.T) {
	e := newChangeEnv(t)
	e.card(t, "1795000000.000001", false, e.start.Add(-time.Hour))
	e.chat(t, "1795000000.000001", primaryAdminLogin, e.start)
	e.said = e.start.Add(2 * time.Minute)
	e.run(t, e.start.Add(30*time.Minute))
	if len(e.sent) != 0 {
		t.Fatalf("told although the worker answered in the thread: %+v", e.sent)
	}
	// he asks again after the worker's answer: that change has its own clock
	asked := e.start.Add(3 * time.Minute)
	e.chat(t, "1795000000.000001", primaryAdminLogin, asked)
	e.now = asked
	e.run(t, asked.Add(30*time.Minute))
	if len(e.sent) != 1 || !strings.Contains(e.sent[0].Body, "Asked "+asked.In(ist).Format("15:04")) {
		t.Fatalf("the change asked after the worker's answer was not told: %+v", e.sent)
	}
	// the service was down from minute 5 to minute 20: a change first looked at that late is not told
	e2 := newChangeEnv(t)
	e2.card(t, "1795000000.000001", false, e2.start.Add(-time.Hour))
	e2.chat(t, "1795000000.000001", primaryAdminLogin, e2.start)
	e2.now = e2.start.Add(changeDue + changeCatch)
	e2.run(t, e2.start.Add(time.Hour))
	if len(e2.sent) != 0 {
		t.Fatalf("told a stale change: %+v", e2.sent)
	}
}

func TestChangeStarts(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 11, 27, 8, m, 0, 0, time.UTC) }
	got := changeStarts(
		[]changeMark{{"a", at(1)}, {"a", at(5)}, {"a", at(9)}, {"b", at(2)}, {"c", at(3)}},
		[]changeMark{{"a", at(4)}, {"b", at(6)}})
	if len(got) != 2 || !got["a"].Equal(at(5)) || !got["c"].Equal(at(3)) {
		t.Fatalf("starts: %v", got)
	}
}

func TestChangeFailedNotificationIsRetriedOnce(t *testing.T) {
	e := newChangeEnv(t)
	e.card(t, "1795000000.000001", false, e.start.Add(-time.Hour))
	e.chat(t, "1795000000.000001", primaryAdminLogin, e.start)
	e.fail = 2
	e.run(t, e.start.Add(30*time.Minute))
	if len(e.sent) != 1 || len(e.deskLines(t)) != 1 {
		t.Fatalf("want one notification and one desk line after retries, got %d and %q", len(e.sent), e.deskLines(t))
	}
}

func TestChangeOnTeammateTaskIsNotTold(t *testing.T) {
	e := newChangeEnv(t)
	if err := e.st.setAsker(context.Background(), "prop", "lena.w"); err != nil {
		t.Fatal(err)
	}
	e.card(t, "1795000000.000001", false, e.start.Add(-time.Hour))
	e.chat(t, "1795000000.000001", primaryAdminLogin, e.start)
	e.run(t, e.start.Add(30*time.Minute))
	if len(e.sent) != 0 {
		t.Fatalf("told a change on a teammate's task: %+v", e.sent)
	}
}

func TestChangeWhyWhenSessionsUnreadable(t *testing.T) {
	ctx := context.Background()
	e := newChangeEnv(t)
	e.agErr = errMemoryHeld
	task, _ := e.st.task(ctx, "prop")
	if got := e.c.why(ctx, task, e.start); got != "no reason known; the sessions could not be read" {
		t.Fatalf("unreadable sessions: %q", got)
	}
}

func TestChangeAskedLongAfterWorkerAnswerIsTold(t *testing.T) {
	e := newChangeEnv(t)
	e.card(t, "1795000000.000001", false, e.start.Add(-time.Hour))
	e.chat(t, "1795000000.000001", primaryAdminLogin, e.start)
	e.said = e.start.Add(2 * time.Minute)
	asked := e.start.Add(8 * time.Minute)
	e.chat(t, "1795000000.000001", primaryAdminLogin, asked)
	e.run(t, asked.Add(30*time.Minute))
	if len(e.sent) != 1 || !strings.Contains(e.sent[0].Body, "Asked "+asked.In(ist).Format("15:04")) {
		t.Fatalf("the ask after the worker's answer was not told once: %+v", e.sent)
	}
}
