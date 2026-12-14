package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	stallIdle    = 10 * time.Minute
	stallEvery   = 5 * time.Minute
	stallsThread = "stalls"
	issueStill   = 24 * time.Hour // an in-review issue stalls once nothing moved it for this long

	nudgeEvent     = "Front desk asked the idle worker to post its card or declare a wait"
	cardEvent      = "Stuck task: Admin told in the task thread"
	batchCardEvent = "Stuck task: Admin told in the stalls thread"
	oldCardEvent   = "Stuck task: to-do card posted for Admin" // the same event as written before the message replaced the to-do card
)

// priorAnswers sends a worker to the answers it already has before it posts a card, so it never re-asks a decision or revokes an
// approval that is still in scope (AGENTS.md, Who has authority).
const priorAnswers = "your task's answered cards (`~/.local/bin/frontdesk-service cards -all`, the cards whose task field names your task or its feature; `~/.local/bin/frontdesk-service chat <its id>` shows a card's chat) and the unspent " +
	"approvals for its feature (`~/.local/bin/frontdesk-service ledger match --scope '{\"kind\":\"feature\",\"feature\":\"<feature>\"}'`, " +
	"adding `\"card\":\"<its id>\"` for a card an admin shared with a teammate, whose answer matches only with its card). " +
	"Act on an answer that still covers this step; never re-ask it or revoke it."

var untilForm = regexp.MustCompile(`^(\d{1,2}):(\d{2})(?:\s*IST)?(?:\s+(\d{1,2})\s+([A-Za-z]{3})[A-Za-z]*(?:\s+(\d{4}))?)?$`)

// parseUntil reads "HH:MM", "HH:MM IST", "HH:MM IST d Mon [yyyy]" or an RFC 3339 time, in IST. A time without a date is
// the next time the clock reads it after now.
func parseUntil(text string, now time.Time) (time.Time, error) {
	text = strings.TrimSpace(text)
	if t, err := time.Parse(time.RFC3339, text); err == nil {
		return t, nil
	}
	m := untilForm.FindStringSubmatch(text)
	if m == nil {
		return time.Time{}, fmt.Errorf("until must look like 02:00, 02:00 IST 6 Nov or an RFC 3339 time, got %q", text)
	}
	h, _ := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	if h > 23 || min > 59 {
		return time.Time{}, fmt.Errorf("until %q is not a clock time", text)
	}
	at := now.In(ist)
	if m[3] == "" {
		t := time.Date(at.Year(), at.Month(), at.Day(), h, min, 0, 0, ist)
		if !t.After(at) {
			t = t.AddDate(0, 0, 1)
		}
		return t, nil
	}
	day, _ := strconv.Atoi(m[3])
	month := 0
	for i := time.January; i <= time.December; i++ {
		if strings.EqualFold(i.String()[:3], m[4]) {
			month = int(i)
		}
	}
	year := at.Year()
	if m[5] != "" {
		year, _ = strconv.Atoi(m[5])
	}
	if month == 0 || day < 1 || day > 31 {
		return time.Time{}, fmt.Errorf("until %q has no valid date", text)
	}
	t := time.Date(year, time.Month(month), day, h, min, 0, 0, ist)
	if t.Day() != day { // time.Date rolls 31 Nov over to 1 Dec
		return time.Time{}, fmt.Errorf("until %q has no such date", text)
	}
	if m[5] == "" && t.Before(at.AddDate(0, 0, -1)) {
		t = t.AddDate(1, 0, 0)
	}
	return t, nil
}

const waitSchema = `
CREATE TABLE IF NOT EXISTS task_waits (
	task_id TEXT PRIMARY KEY REFERENCES tasks(id),
	until   TEXT NOT NULL, -- RFC 3339
	what    TEXT NOT NULL
);`

func (s *store) setWait(ctx context.Context, id string, until time.Time, what string) error {
	if _, err := s.task(ctx, id); err != nil {
		return errNoTask
	}
	if _, err := s.writer.ExecContext(ctx, `INSERT INTO task_waits (task_id, until, what) VALUES (?, ?, ?)
		ON CONFLICT(task_id) DO UPDATE SET until = excluded.until, what = excluded.what`, id, until.Format(time.RFC3339), what); err != nil {
		return err
	}
	return s.update(ctx, id, nil, &TaskEvent{Text: "Waiting until " + until.In(ist).Format("15:04 IST 2 Jan") + ": " + what}, "")
}

// waitUntil is when the declared wait of the task ends; the zero time when it has none.
func (s *store) waitUntil(ctx context.Context, id string) time.Time {
	var v string
	if s.db.QueryRowContext(ctx, "SELECT until FROM task_waits WHERE task_id = ?", id).Scan(&v) != nil {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339, v)
	return t
}

// waitWhat is what the declared wait of the task is for; "" when it has none.
func (s *store) waitWhat(ctx context.Context, id string) string {
	var v string
	_ = s.db.QueryRowContext(ctx, "SELECT what FROM task_waits WHERE task_id = ?", id).Scan(&v)
	return v
}

type stallSpell struct {
	Since   time.Time `json:"since,omitzero"`
	Nudged  time.Time `json:"nudged,omitzero"`
	Alerted time.Time `json:"alerted,omitzero"`
	Pushed  time.Time `json:"carded,omitzero"`
	State   string    `json:"state,omitempty"` // an issue's state, and when it last moved
	Moved   time.Time `json:"moved,omitzero"`
}

type stallWatch struct {
	st                  *store
	watchdog, statePath string
	off                 func() bool
	nudge               func(context.Context, string, string) error
	revive              func(context.Context, Task) (string, error)
	startSilent         func(context.Context, Task) error
	tellSilent          func(string, time.Time) error
	readAgents          func(context.Context) ([]agent, error)
	alert               func(string) bool
	push                func(context.Context, notification) error // the Admin step: his Front desk hears of it
	mu                  sync.Mutex
	spells              map[string]stallSpell
	nextPass            time.Time
	held                bool // issue starts are held for memory
}

// setHeld records whether issue starts are held for memory, so a stalled todo issue's notice says so.
func (w *stallWatch) setHeld(held bool) {
	w.mu.Lock()
	w.held = held
	w.mu.Unlock()
}

func newStallWatch(st *store, home, socket string) *stallWatch {
	inbox := filepath.Join(home, ".local", "state", "factory-main", "inbox.jsonl")
	w := &stallWatch{
		st:        st,
		watchdog:  filepath.Join(home, "factory-live", "jobs", "watchdog", "watchdog"),
		statePath: filepath.Join(home, ".local", "state", "front-desk", "stuck.json"),
		off:       func() bool { return factoryOff(filepath.Join(home, "factory-notes", "factory-switch.json")) },
		alert:     func(text string) bool { return tellMain(inbox, text, time.Now()) },
		nudge: func(ctx context.Context, session, text string) error {
			return sendToSession(ctx, filepath.Join(home, "software-factory"), session, text)
		},
		revive:     func(ctx context.Context, task Task) (string, error) { return reviveWorker(ctx, socket, home, task) },
		tellSilent: func(id string, now time.Time) error { return tellSilent(inbox, id, now) },
		readAgents: readAgentsNow,
	}
	w.startSilent = func(ctx context.Context, task Task) error {
		stopOld := func() error {
			permanent, err := permanentSessions(w.watchdog)
			if err != nil {
				return err
			}
			agents, err := w.readAgents(ctx)
			if err != nil {
				return err
			}
			for _, ag := range agents {
				if !protectedSession(ag.Name, permanent) && matchesWorker(ag.Name, task.ID, task.Session) && workerAlive(ag) {
					if err := stopClaudeSession(ctx, ag.ID); err != nil {
						return err
					}
				}
			}
			return nil
		}
		//nolint:contextcheck // The start command owns its launch timeout.
		_, err := restartWorkerFromNotes(socket, home, task, stopOld)
		return err
	}
	w.load()
	return w
}

func tellMain(path, text string, now time.Time) bool {
	line, _ := json.Marshal(map[string]string{"kind": "stall", "text": text, "at": now.Format(time.RFC3339)}) //nolint:errchkjson // Strings only.
	if err := appendLine(path, line); err != nil {
		slog.Error("stall: tell Factory main", "err", err)
		return false
	}
	return true
}

func (w *stallWatch) load() {
	w.spells = nil
	if raw, err := os.ReadFile(w.statePath); err == nil {
		_ = json.Unmarshal(raw, &w.spells)
	}
	if w.spells == nil {
		w.spells = map[string]stallSpell{}
	}
}

func (w *stallWatch) ensureStallsThread(ctx context.Context) error {
	if _, err := w.st.createTask(ctx, stallsThread, "Stalled work", nil); err != nil {
		return err
	}
	asker, err := w.st.askerOfStrict(ctx, stallsThread)
	if err != nil || asker != "" {
		return err
	}
	return w.st.setAsker(ctx, stallsThread, primaryAdminLogin)
}

func (w *stallWatch) report(ctx context.Context, note notification, body string, now time.Time) bool {
	if err := w.ensureStallsThread(ctx); err != nil {
		slog.Error("stall: ensure report thread", "err", err)
		return false
	}
	if _, err := w.st.linkThread(ctx, primaryAdminLogin, note.Task); err != nil {
		slog.Error("stall: link report thread", "task", note.Task, "err", err)
		return false
	}
	text := fmt.Sprintf("[task: %s]\n**%s**\n%s", note.Task, note.Title, body)
	if err := w.st.addSayWithID(ctx, fixedID("stall-"+note.Tag), primaryAdminLogin, text, now); err != nil {
		slog.Error("stall: post report", "task", note.Task, "err", err)
		return false
	}
	if w.push != nil {
		if err := w.push(ctx, note); err != nil {
			slog.Error("stall: tell Front desk", "task", note.Task, "err", err)
			return false
		}
	}
	return true
}

// stallToFrontDesk is the stall rule's Admin step: the report goes to his Front desk as an inbox line, not as a push to
// him; the desk reads the report in its thread and decides what reaches him.
func (s *store) stallToFrontDesk(ctx context.Context, note notification) error {
	text := fmt.Sprintf("stall report · %s · %s\n%s", note.Task, note.Title, note.Body)
	line := InboxLine{ID: fixedID("stall-desk-" + note.Tag), At: s.now().In(ist), Sender: deskLinesSender, Text: text}
	return s.addMessage(ctx, primaryAdminLogin, line)
}

// sendToSession puts text into a running session the way one session writes to another: a one-shot Haiku session that
// calls SendMessage. The page delivers to desks only, so this is the one route into a worker.
func sendToSession(ctx context.Context, dir, session, text string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	prompt := fmt.Sprintf("Call the SendMessage tool once, with to=%q and as message exactly the text between the markers, unchanged. Then say SENT if it succeeded, or FAILED if not.\n<message>\n%s\n</message>", session, text)
	cmd := exec.CommandContext(ctx, "claude", "-p", "--model", "haiku", "--no-session-persistence", "--permission-mode", "bypassPermissions", "--output-format", "json", prompt) //nolint:gosec // The prompt comes from saved worker state and the executable and flags are fixed.
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var run claudeRun
	if json.Unmarshal(out, &run) == nil {
		run.Record(llmCallsPath, "haiku-send")
	}
	if err != nil {
		return fmt.Errorf("send to %s: %w: %s", session, err, trimTo(stderr.String()+string(out), 300))
	}
	// a clean exit is not a sent message: the caller retries what this refuses
	if run.IsError || !strings.Contains(run.Result, "SENT") || strings.Contains(run.Result, "FAILED") {
		return fmt.Errorf("send to %s: %s", session, trimTo(run.Result, 300))
	}
	return nil
}

func (w *stallWatch) save() bool {
	raw, err := json.Marshal(w.spells)
	if err == nil {
		err = writeAtomic(w.statePath, raw)
	}
	if err != nil {
		slog.Error("stall: save state", "err", err)
	}
	return err == nil
}

func (w *stallWatch) spell(key string) stallSpell {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.spells[key]
}

func (w *stallWatch) keep(key string, spell stallSpell) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if spell != w.spells[key] {
		w.spells[key] = spell
		w.save()
	}
}

func (w *stallWatch) prune(prefix string, seen map[string]bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	changed := false
	for key := range w.spells {
		if strings.HasPrefix(key, prefix) && !seen[key] {
			delete(w.spells, key)
			changed = true
		}
	}
	if changed {
		w.save()
	}
}

type stallNotice struct {
	key, clause, title, body string
	reported                 func()
}

type stallDue struct {
	stallNotice
	spell       stallSpell
	now         time.Time
	alert, push bool
}

type stallBatch []stallDue

func (w *stallWatch) step(batch *stallBatch, notice stallNotice, spell stallSpell, now time.Time, nudge func() bool) {
	w.keep(notice.key, spell)
	age := now.Sub(spell.Since)
	if nudge != nil && spell.Nudged.IsZero() && age >= stallIdle && nudge() {
		spell.Nudged = now
		w.keep(notice.key, spell)
		return
	}
	alert := spell.Alerted.IsZero() && age >= 2*stallIdle
	push := spell.Pushed.IsZero() && age >= 3*stallIdle
	if alert || push {
		*batch = append(*batch, stallDue{notice, spell, now, alert, push})
	}
}

func (d stallDue) summary() string {
	return d.clause + " since " + d.spell.Since.In(ist).Format("2 Jan 2006 15:04 IST")
}

func (w *stallWatch) sendBatch(batch []stallDue, stamp func(*stallSpell) *time.Time, send func() bool) bool {
	if len(batch) == 0 {
		return false
	}
	w.mu.Lock()
	for _, due := range batch {
		spell := due.spell
		*stamp(&spell) = due.now
		w.spells[due.key] = spell
	}
	saved := w.save()
	w.mu.Unlock()
	if saved && send() {
		return true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, due := range batch {
		w.spells[due.key] = due.spell
	}
	if saved {
		w.save()
	}
	return false
}

func (w *stallWatch) flush(ctx context.Context, batch stallBatch) {
	var alerts []stallDue
	var summaries []string
	for _, due := range batch {
		if due.alert {
			alerts = append(alerts, due)
			summaries = append(summaries, due.summary())
		}
	}
	alerted := w.sendBatch(alerts, func(spell *stallSpell) *time.Time { return &spell.Alerted }, func() bool {
		return w.alert("Stalled work: " + strings.Join(summaries, "; "))
	})
	var reports []stallDue
	for _, due := range batch {
		if due.push && (!due.alert || !alerted) {
			reports = append(reports, due)
		}
	}
	if len(reports) == 0 {
		return
	}
	note := notification{Login: primaryAdminLogin, Task: stallsThread}
	var body string
	if len(reports) == 1 {
		due := reports[0]
		note.Tag, note.Title, note.Body = stallTag(due.key, due.spell.Since), due.title, due.body
		body = note.Body
	} else {
		var clauses, tags []string
		for _, due := range reports {
			clauses = append(clauses, "- "+due.summary())
			tags = append(tags, stallTag(due.key, due.spell.Since))
		}
		slices.Sort(tags)
		note.Tag = fixedID(strings.Join(tags, ""))
		note.Title = fmt.Sprintf("%d stalled items", len(reports))
		note.Body = "See the stall report in the stalls thread."
		body = strings.Join(clauses, "\n")
	}
	note.URL = "/factory?task=" + quoteAll(note.Task)
	if w.sendBatch(reports, func(spell *stallSpell) *time.Time { return &spell.Pushed }, func() bool {
		return w.report(ctx, note, body, reports[0].now)
	}) {
		for _, due := range reports {
			if due.reported != nil {
				due.reported()
			}
		}
	}
}

func (w *stallWatch) follow(ctx context.Context, starter *issueStarter) {
	tickAt := time.Now()
	tick := time.NewTicker(issueSyncEvery)
	defer tick.Stop()
	for {
		w.tick(ctx, tickAt, starter, readAgents)
		select {
		case <-ctx.Done():
			return
		case tickAt = <-tick.C:
		}
	}
}

func (w *stallWatch) tick(ctx context.Context, now time.Time, starter *issueStarter, read func(context.Context) ([]agent, error)) {
	if w.off() {
		return
	}
	stallPass := !now.Before(w.nextPass)
	var batch *stallBatch
	if stallPass {
		w.nextPass = now.Add(stallEvery)
		batch = new(stallBatch)
		agents, err := read(ctx)
		if err == nil {
			if err := w.silencePass(ctx, agents, now); err != nil {
				slog.Error("silence ladder", "err", err)
			}
		}
	}
	if err := starter.collect(ctx, batch); err != nil && !errors.Is(err, errLocalIssuesDisabled) {
		slog.Warn("issue start", "err", err)
	}
}

func taskStallActivity(task Task) time.Time {
	since := task.Updated
	for _, event := range task.Events {
		switch text := event.Text; {
		case text == nudgeEvent || stallReportEvent(text) || waitLine.MatchString(text):
			if event.At.Equal(task.Updated) {
				since = time.Time{}
			}
		default:
			if event.At.After(since) {
				since = event.At
			}
			return since
		}
	}
	return since
}

func stallReportEvent(text string) bool {
	return text == cardEvent || text == batchCardEvent || text == oldCardEvent
}

func stallTag(key string, since time.Time) string {
	return fixedID(key + since.UTC().Format(time.RFC3339Nano))
}

// issues gives Factory main the stall ladder of each open issue with no live task and no linked wait: a todo or
// in-progress one at once, an in-review one once nothing moved it for issueStill. Moved is the issue's last state
// change, or the last event of a task linked to it, whichever is later; a move starts its ladder again.
func (w *stallWatch) issues(issues []openIssue, live map[string]bool, moved map[string]time.Time, now time.Time, batch *stallBatch) {
	if w.off() {
		return
	}
	seen := map[string]bool{}
	for _, issue := range issues {
		last := issue.OpenedAt
		for _, at := range []time.Time{issue.StateAt, moved[issue.ID]} {
			if at.After(last) {
				last = at
			}
		}
		open := issue.State == "todo" || issue.State == "in_progress" || issue.State == "in_review" && now.Sub(last) >= issueStill
		if !open || live[issue.ID] || issue.waits() {
			continue
		}
		key := "issue:" + issue.ID
		seen[key] = true
		spell := w.spell(key)
		switch {
		case spell.Since.IsZero() || spell.State != "" && (spell.State != issue.State || !spell.Moved.Equal(last)):
			spell = stallSpell{Since: now, State: issue.State, Moved: last}
		case spell.State == "": // a spell saved before spells knew the issue's state keeps its ladder
			spell.State, spell.Moved = issue.State, last
		}
		text := fmt.Sprintf("Factory issue %s (%s) is %s since %s, with no live task or linked wait.", issue.ID, issue.Title,
			strings.ReplaceAll(issue.State, "_", " "), last.In(ist).Format("2 Jan 15:04 IST"))
		clause := "Factory issue " + issue.ID + " (" + strings.ReplaceAll(issue.State, "_", " ") + ") has no live task or linked wait"
		w.mu.Lock()
		if w.held && issue.State == "todo" {
			text += " New workers are held for memory."
			clause += ", and new workers are held for memory"
		}
		w.mu.Unlock()
		w.step(batch, stallNotice{key: key, title: "Factory issue is stalled",
			clause: clause,
			body:   redact(text),
		}, spell, now, nil)
	}
	w.prune("issue:", seen)
}
