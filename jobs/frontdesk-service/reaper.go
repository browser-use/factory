package frontdesk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	reapIdle          = 10 * time.Minute // a finished worker must have sat idle this long before its process is stopped
	reapWaitIdle      = 20 * time.Minute // a worker whose task waits only on a card
	reapDeclaredIdle  = 15 * time.Minute // a worker whose declared wait ends more than reapDeclaredMin from now
	reapDeclaredMin   = 30 * time.Minute // a shorter declared wait keeps its worker
	reapNoTaskIdle    = time.Hour        // a session with no task
	reapRetry         = 10 * time.Minute // after a failed stop
	reapEvent         = "Session stopped to free memory; resumable"
	reapWaitEvent     = "Session stopped to free memory while it waits; the answer starts a worker again"
	reapDeclaredEvent = "Stopping the idle worker to free memory while it waits; chat-check resumes the same conversation when the wait ends"
)

// reaper stops the process of a background session idle at a prompt, so sessions that are not working do not hold memory:
// a worker whose task is done or cancelled after reapIdle; after reapWaitIdle a worker whose task waits on a card and has a
// brief (once its cards are closed, by whatever answer, wakeReaped has resume.go start a worker from that brief); after
// reapDeclaredIdle a worker whose declared wait is long and whose task has a brief or notes (chat-check resumes the same
// conversation when the wait ends, so its job record must name it); after reapNoTaskIdle a session with no task. A session
// with background work running, a schedule of its own included, is kept.
// `claude stop` keeps the conversation (`claude attach <id>` resumes it), and a stopped session is listed without a pid,
// which is how resume.go already sees a retired worker. Desks and the watchdog's permanent sessions are never stopped, except
// an on-demand one after reapNoTaskIdle with no unfinished task: a sender wakes it (`frontdesk-service wake`).
type reaper struct {
	st          *store
	watchdog    string // permanent sessions are never stopped
	sessionsDir string // ~/.claude/sessions: <pid>.json holds when the status last changed
	jobsDir     string // ~/.claude/jobs: <id>/state.json lists the session's background work; "" reads none
	stop        func(ctx context.Context, id string) error
	res         *resumer // starts a worker again for a waiting task; nil: no waiting worker is stopped
	failed      map[string]time.Time
	idleAt      func(pid int) (time.Time, bool) // tests: replaces the read of sessionsDir
}

func newReaper(st *store, watchdog, sessionsDir string) *reaper {
	return &reaper{st: st, watchdog: watchdog, sessionsDir: sessionsDir, failed: map[string]time.Time{}, stop: stopClaudeSession}
}

func stopClaudeSession(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "claude", "stop", id).Run() //nolint:gosec // The session ID comes from Claude agent records.
}

// isDesk: Front desk and the teammates' desks are never stopped.
func isDesk(name string) bool {
	return name == "Front desk" || strings.HasPrefix(name, "Front desk – ")
}

// idleSince is when the process of pid last became idle, and false while it is busy or unreadable.
func (r *reaper) idleSince(pid int) (time.Time, bool) {
	if r.idleAt != nil {
		return r.idleAt(pid)
	}
	return readIdleSince(r.sessionsDir, pid)
}

func readIdleSince(sessionsDir string, pid int) (time.Time, bool) {
	raw, err := os.ReadFile(filepath.Join(sessionsDir, strconv.Itoa(pid)+".json")) //nolint:gosec // The session record path comes from the configured sessions directory and a numeric process ID.
	if err != nil {
		return time.Time{}, false
	}
	var rec struct {
		Status          string `json:"status"`
		StatusUpdatedAt int64  `json:"statusUpdatedAt"`
	}
	if json.Unmarshal(raw, &rec) != nil || rec.Status != "idle" || rec.StatusUpdatedAt <= 0 {
		return time.Time{}, false
	}
	return time.UnixMilli(rec.StatusUpdatedAt), true
}

// jobState is the session's saved job: the background work it runs, and whether chat-check can resume it by its name.
type jobState struct {
	kinds     []string
	resumable bool
}

func (j jobState) same(o jobState) bool {
	return slices.Equal(j.kinds, o.kinds) && j.resumable == o.resumable
}

func (r *reaper) job(ag agent) (jobState, error) {
	if r.jobsDir == "" {
		return jobState{resumable: true}, nil
	}
	raw, err := os.ReadFile(filepath.Join(r.jobsDir, ag.ID, "state.json"))
	if err != nil {
		return jobState{}, err
	}
	var st struct {
		Name      string `json:"name"`
		SessionID string `json:"sessionId"`
		InFlight  struct {
			Kinds []string `json:"kinds"`
		} `json:"inFlight"`
	}
	err = json.Unmarshal(raw, &st)
	return jobState{st.InFlight.Kinds, st.Name == ag.Name && st.SessionID != "" && st.SessionID == ag.SessionID}, err
}

func (r *reaper) reap(ctx context.Context, agents []agent, now time.Time) {
	if r.res != nil {
		r.res.wakeReaped(context.WithoutCancel(ctx))
	}
	var cands []agent
	for _, ag := range agents {
		if ag.PID > 0 && ag.Kind == "background" && ag.Status == "idle" && ag.Name != "" && !isDesk(ag.Name) {
			cands = append(cands, ag)
		}
	}
	if len(cands) == 0 {
		return
	}
	permanent, onDemand, err := watchdogSessions(r.watchdog) // unreadable: stop nothing
	if err != nil {
		return
	}
	byName, err := r.sessionTasks(ctx)
	if err != nil {
		return
	}
	for _, ag := range cands {
		if permanent[ag.Name] && !onDemand[ag.Name] {
			continue
		}
		if sameNameLive(agents, ag) {
			continue // another session of that name has a process: it may be the one doing the work
		}
		v := r.verdict(ctx, ag, byName[ag.Name], now, onDemand[ag.Name])
		if v.wait == 0 {
			continue
		}
		job, err := r.job(ag)
		if err != nil || len(job.kinds) > 0 {
			continue // unreadable, or background work runs, which the stop would lose: a schedule of its own too
		}
		if (v.what == declaredWaiter || onDemand[ag.Name]) && (!job.resumable || slices.ContainsFunc(agents, func(o agent) bool { return o.Name == ag.Name && o.StartedAt > ag.StartedAt })) {
			continue // chat-check resumes the newest saved session of the name, so it must be this one
		}
		since, idle := r.idleSince(ag.PID)
		if !idle || now.Sub(since) < v.wait {
			continue
		}
		if at, bad := r.failed[ag.ID]; bad && now.Sub(at) < reapRetry {
			continue
		}
		// read again right before the stop, which may wait for the resumer's lock: the session may have taken a turn or a task
		unchanged := func() bool {
			again, idle := r.idleSince(ag.PID)
			tasks, err := r.sessionTasks(ctx)
			jobAgain, jerr := r.job(ag)
			if !idle || !again.Equal(since) || err != nil || jerr != nil || !jobAgain.same(job) {
				return false
			}
			fresh := r.verdict(ctx, ag, tasks[ag.Name], time.Now(), onDemand[ag.Name])
			// A declared waiter's tasks must still end in its stop note.
			return fresh.same(v) && (v.what != declaredWaiter || !slices.ContainsFunc(fresh.tasks, func(t Task) bool { return !declaredNoted(t) }))
		}
		// the idle time once more as the very last step: what is left is the time `claude stop` itself takes
		stop := func() error {
			if again, idle := r.idleSince(ag.PID); !idle || !again.Equal(since) {
				return errSessionChanged
			}
			return r.stop(ctx, ag.ID)
		}
		stopped, err := false, error(nil)
		if v.what == waitingWorker {
			stopped, err = r.res.stopWaiting(context.WithoutCancel(ctx), taskIDs(v.tasks), ag.Name, unchanged, stop)
		} else {
			for _, t := range v.tasks { // a declared waiter's stop is recorded once, before the last checks, so nothing comes between them and the stop
				if v.what == declaredWaiter && err == nil && !declaredNoted(t) {
					err = r.st.update(context.WithoutCancel(ctx), t.ID, nil, &TaskEvent{Text: reapDeclaredEvent, Kind: eventNote}, "")
				}
			}
			if err == nil && unchanged() {
				stopped, err = true, stop()
			}
		}
		if errors.Is(err, errSessionChanged) {
			continue
		}
		if err != nil {
			r.failed[ag.ID] = now
			slog.Error(fmt.Sprintf("stop %s %s (%s): %v", v.what, ag.Name, ag.ID, err))
			continue
		}
		if !stopped {
			continue // it changed since the first read
		}
		log.Printf("stopped %s %q (%s), tasks %v, idle %s", v.what, ag.Name, ag.ID, taskIDs(v.tasks), now.Sub(since).Round(time.Minute))
		if v.what == declaredWaiter {
			continue
		}
		event := reapEvent
		if v.what == waitingWorker {
			event = reapWaitEvent
		}
		for _, t := range v.tasks {
			if err := r.st.update(context.WithoutCancel(ctx), t.ID, nil, &TaskEvent{Text: event, Kind: eventNote}, ""); err != nil {
				slog.Error(fmt.Sprintf("record stop for %s: %v", t.ID, err))
			}
		}
	}
}

// sessionTasks is every task by its session's name.
func (r *reaper) sessionTasks(ctx context.Context) (map[string][]Task, error) {
	snap, err := r.st.snapshot(context.WithoutCancel(ctx))
	if err != nil {
		return nil, err
	}
	byName := map[string][]Task{}
	for _, t := range snap.Tasks {
		if t.Session != "" {
			byName[t.Session] = append(byName[t.Session], t)
		}
	}
	return byName, nil
}

// declaredNoted: the task's newest event is the reaper's note that it stops the worker of a declared wait.
func declaredNoted(t Task) bool {
	return len(t.Events) > 0 && t.Events[0].Text == reapDeclaredEvent
}

// errSessionChanged: the session left idle since the reaper read it, so it is not stopped.
var errSessionChanged = errors.New("session no longer idle")

const (
	finishedWorker = "finished worker"
	waitingWorker  = "waiting worker"
	declaredWaiter = "worker with a declared wait"
	noTask         = "session with no task"
)

// reapVerdict is how long a session must sit idle before it is stopped, 0 for never, what it is, the tasks the stop is
// noted on (every waiting task of a waiting worker, the last task of a finished one), and when a declared wait ends.
type reapVerdict struct {
	wait  time.Duration
	what  string
	tasks []Task
	until time.Time
}

func (v reapVerdict) same(o reapVerdict) bool {
	return v.wait == o.wait && v.what == o.what && slices.Equal(taskIDs(v.tasks), taskIDs(o.tasks)) && v.until.Equal(o.until)
}

// hasNotes: the task has a brief or ~/factory-notes/<task>/notes.md, so a resumed worker finds its state.
func (r *reaper) hasNotes(ctx context.Context, task, session string) bool {
	if r.res == nil {
		return false
	}
	if r.res.brief(ctx, task, session) != "" {
		return true
	}
	_, err := os.Stat(filepath.Join(r.res.notes, task, "notes.md"))
	return err == nil
}

func taskIDs(tasks []Task) []string {
	ids := make([]string, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	return ids
}

// verdict judges a session by its tasks. Any task still being worked on keeps it, unless its declared wait is long and it
// has a brief or notes; so does one waiting on a card that no brief would resume, and a mix of both kinds of wait. An
// on-demand session counts as one with no task, and any unfinished task keeps it, since only a sender wakes it.
func (r *reaper) verdict(ctx context.Context, ag agent, tasks []Task, now time.Time, onDemand bool) reapVerdict {
	var last Task
	var waiting, declared []Task
	var until time.Time
	for _, t := range tasks {
		switch {
		case t.State == "done" || t.State == "cancelled":
		case onDemand:
			return reapVerdict{}
		case t.State == "blocked":
			// only the answer wakes this worker, so one with a declared wait still ahead is kept for its timer
			if r.res == nil || r.res.brief(ctx, t.ID, ag.Name) == "" || r.st.waitUntil(ctx, t.ID).After(now) {
				return reapVerdict{}
			}
			waiting = append(waiting, t)
		default:
			u := r.st.waitUntil(ctx, t.ID)
			if u.Sub(now) <= reapDeclaredMin || !r.hasNotes(ctx, t.ID, ag.Name) {
				return reapVerdict{}
			}
			declared = append(declared, t)
			if until.IsZero() || u.Before(until) {
				until = u
			}
		}
		if last.ID == "" || t.Updated.After(last.Updated) {
			last = t
		}
	}
	switch {
	case len(waiting) > 0 && len(declared) > 0:
		return reapVerdict{} // two ways to wake one worker could start it twice
	case len(declared) > 0:
		return reapVerdict{reapDeclaredIdle, declaredWaiter, declared, until}
	case len(waiting) > 0:
		return reapVerdict{reapWaitIdle, waitingWorker, waiting, time.Time{}}
	case onDemand || last.ID == "" || ag.StartedAt > last.Updated.UnixMilli():
		// no task, or started after its tasks ended: a new session that reuses the name
		return reapVerdict{reapNoTaskIdle, noTask, nil, time.Time{}}
	}
	return reapVerdict{reapIdle, finishedWorker, []Task{last}, time.Time{}}
}

// sameNameLive: another session with this name has a process.
func sameNameLive(agents []agent, ag agent) bool {
	for _, o := range agents {
		if o.Name == ag.Name && o.ID != ag.ID && o.PID > 0 {
			return true
		}
	}
	return false
}

// reapedLine is a waiting worker the reaper stopped, or, with Done set, the end of it: a worker was asked for, or the task
// closed.
type reapedLine struct {
	At      float64  `json:"at,omitempty"`
	Key     string   `json:"key"`
	Task    string   `json:"task,omitempty"`
	Session string   `json:"session,omitempty"`
	Cards   []string `json:"cards,omitempty"`
	Done    bool     `json:"done,omitempty"`
}

// brief is the brief a worker of the task would be started from, "" for none.
func (r *resumer) brief(ctx context.Context, task, session string) string {
	return r.briefOf(task, session, recordsAs[resumedLine](ctx, r.st, "resumed"))
}

// openCardTS is the task's open cards, to-dos included, aliases resolved.
func (r *resumer) openCardTS(ctx context.Context, task string) ([]string, error) {
	open, err := r.st.openPosts(ctx, cmp.Or(r.st.taskID(ctx, task), task))
	ts := make([]string, 0, len(open))
	for _, p := range open {
		ts = append(ts, p.TS)
	}
	return ts, err
}

// stopWaiting stops the worker of tasks that wait on cards, recorded first for wakeReaped, so a stop is never without its
// record. It holds r.mu, as every worker start does, and reads again under it: a session that changed (unchanged) or a task
// whose cards were all answered since the reaper's read keeps the worker, and an answer that comes during the stop starts
// its worker only after the stop, when the worker is seen gone.
func (r *resumer) stopWaiting(ctx context.Context, tasks []string, session string, unchanged func() bool, stop func() error) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !unchanged() {
		return false, nil
	}
	lines := make([]reapedLine, 0, len(tasks))
	for _, task := range tasks {
		cards, err := r.openCardTS(ctx, task)
		if err != nil || len(cards) == 0 {
			return false, err
		}
		lines = append(lines, reapedLine{At: unixNow(), Key: fmt.Sprintf("%s|%s|%d", task, session, time.Now().UnixNano()), Task: task, Session: session, Cards: cards})
	}
	var err error
	written := 0
	for _, l := range lines {
		if err = r.st.appendRecord(ctx, "reaped_waiting", l); err != nil {
			break
		}
		written++
	}
	if err == nil {
		err = stop()
	}
	if errors.Is(err, errSessionChanged) || written < len(lines) {
		// surely not stopped (a failed record write comes before the stop): nothing to wake. Any other stop error keeps the
		// records, as the stop may have gone through; start does nothing while the worker is alive.
		for _, l := range lines[:written] {
			if derr := r.st.appendRecord(ctx, "reaped_waiting", reapedLine{Key: l.Key, Done: true}); derr != nil {
				slog.Error(fmt.Sprintf("settle unstopped worker %s: %v", session, derr)) // harmless: start does nothing while it is alive
			}
		}
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// wakeReaped asks for a worker for each task whose waiting worker was stopped, once all its cards are closed by any path:
// some answers (a ledger approval, backlog, investigate, resolved) never ask for one themselves. retryPending starts it
// within a minute; start does nothing while the task's worker is alive, as when the answer's own resume came first.
func (r *resumer) wakeReaped(ctx context.Context) {
	lines := recordsAs[reapedLine](ctx, r.st, "reaped_waiting")
	done := map[string]bool{}
	for _, l := range lines {
		if l.Done {
			done[l.Key] = true
		}
	}
	for _, l := range lines {
		if l.Done || done[l.Key] {
			continue
		}
		session, err := r.openSession(ctx, l.Task)
		if err != nil {
			continue
		}
		if session != "" {
			if open, err := r.openCardTS(ctx, l.Task); err != nil || len(open) > 0 {
				continue
			}
			if err := r.ask(ctx, l.Task, "reaped:"+l.Key, r.cardsAnswered(ctx, l.Cards), ""); err != nil {
				slog.Error(fmt.Sprintf("wake %s: %v", l.Task, err)) // asked again on the next pass
				continue
			}
		}
		if err := r.st.appendRecord(ctx, "reaped_waiting", reapedLine{Key: l.Key, Done: true}); err != nil {
			slog.Error(fmt.Sprintf("record woken worker %s: %v", l.Session, err))
		}
		done[l.Key] = true
	}
}

// cardsAnswered says how the cards a stopped worker waited on were closed, for its CONTINUED section.
func (r *resumer) cardsAnswered(ctx context.Context, cards []string) string {
	said := make([]string, 0, len(cards))
	for _, ts := range cards {
		var answer, by string
		if err := r.st.db.QueryRowContext(ctx, "SELECT answer, answered_by FROM cards WHERE ts = ?", ts).Scan(&answer, &by); err != nil {
			answer = "unknown"
		}
		said = append(said, fmt.Sprintf("card %s: %s (by %s)", ts, cmp.Or(answer, "closed"), cmp.Or(by, "unknown")))
	}
	return "Your worker was stopped to free memory while it waited; since then " + strings.Join(said, ", ") + ". Check the answer and carry on."
}
