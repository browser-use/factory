package frontdesk

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os/exec"
	"sync"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/internal/proc"
)

const (
	threadInterval = 3 * time.Second
	goneAfter      = 10 * time.Minute // a session can drop out of the list while it restarts: unseen this long, it has stopped
	stoppedLine    = "Stopped"        // the status line of a task that nothing is working on
)

type agent = proc.Agent

type agentRead struct {
	done   chan struct{}
	agents []agent
	err    error
}

type agentCache struct {
	mu       sync.Mutex
	agents   []agent
	finished time.Time
	inFlight *agentRead
}

var agentsCache agentCache

// agentsMaxAge is how old a shared claude agents result may be for the loops that only follow sessions.
const agentsMaxAge = 4 * time.Second

// readAgents shares one claude agents result between the loops that follow sessions.
func readAgents(ctx context.Context) ([]agent, error) {
	return agentsCache.read(ctx, agentsMaxAge)
}

// readAgentsNow always reads, or joins a read already running: followThreads counts consecutive reads that lack a session,
// so every read it sees must be a new one.
func readAgentsNow(ctx context.Context) ([]agent, error) {
	return agentsCache.read(ctx, 0)
}

func (c *agentCache) read(ctx context.Context, maxAge time.Duration) ([]agent, error) {
	c.mu.Lock()
	if !c.finished.IsZero() && time.Since(c.finished) < maxAge {
		agents := c.agents
		c.mu.Unlock()
		return agents, nil
	}
	call := c.inFlight
	if call == nil {
		call = &agentRead{done: make(chan struct{})}
		c.inFlight = call
		// the command outlives a caller that gives up, so the callers waiting on it still get their answer
		go c.run(call) //nolint:contextcheck // The shared agent read must outlive any caller that stops waiting.
	}
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-call.done:
		return call.agents, call.err
	}
}

func (c *agentCache) run(call *agentRead) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "claude", "agents", "--json", "--all").Output()
	if err == nil {
		err = json.Unmarshal(raw, &call.agents)
	}
	call.err = err
	c.mu.Lock()
	if err == nil {
		c.agents, c.finished = call.agents, time.Now()
	}
	c.inFlight = nil
	close(call.done)
	c.mu.Unlock()
}

// threadOf is what the page shows for a session: working while it runs a turn, waiting while it is alive but idle or
// blocked, finished once it has no live process or its work is done.
func threadOf(a agent) string {
	switch {
	case !liveSession(a):
		return "finished"
	case a.State == "done", a.State == "working" && a.Status != "idle": // a live session listed as done is on a later turn
		return "working"
	default:
		return "waiting"
	}
}

// alive: the worker has not finished, stopped or failed.
func alive(a agent) bool { return a.State != "done" && a.State != "stopped" && a.State != "failed" }

// liveSession: the session can still act. A retired one is listed without a process; a busy desk has none either. A session
// listed as done that is busy with a process is running a later turn.
func liveSession(a agent) bool {
	return alive(a) && (a.PID > 0 || isDesk(a.Name)) || a.State == "done" && a.PID > 0 && a.Status == "busy"
}

// liveFacts is what a task's shown state is worked out from besides the database. Nothing is known before the first read
// of the session list.
type liveFacts struct {
	now      time.Time            // the last usable read of the list
	sessions map[string]agent     // the newest session of each name
	seen     map[string]time.Time // when each session name was last live, or was last given to a task
	cards    map[string]bool      // tasks with a card open for Admin
	activity map[string]time.Time
	people   map[string]string
}

// shown is the part of a task that is worked out on read; a change to it is announced like a write.
type shown struct{ state, step, thread, line, why string }

// derive works out the shown fields of the given tasks: closed (see closedView), else waiting on an open card, else working while
// its session lives or a declared wait runs, else done once every pull request is deployed, else stopped. It holds the
// task's step at building while the task is unfinished, since more pull requests may come.
func (s *store) derive(ctx context.Context, db dbReader, tasks []Task) error {
	only := "" // one task reads its own rows alone: task_closed groups every event otherwise
	if len(tasks) == 1 {
		only = tasks[0].ID
	}
	query, args := ofTask(`SELECT task_id, repo, state, step, state = 'open' AND NOT EXISTS (SELECT 1 FROM events WHERE ref IN (
			printf('pr:%s#%d:checks:%s:passed', repo, number, head_sha),
			printf('pr:%s#%d:checks:%s:failed', repo, number, head_sha))) FROM prs`, "task_id", "", only)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func(r *sql.Rows) { _ = r.Close() }(rows) // rows is reused for the next query
	least := map[string]string{}
	ci := map[string]bool{}
	for rows.Next() {
		var pr prRow
		var pending bool
		if err := rows.Scan(&pr.TaskID, &pr.Repo, &pr.State, &pr.Step, &pending); err != nil {
			return err
		}
		ci[pr.TaskID] = ci[pr.TaskID] || pending || pr.State == "merged" && !pr.finished()
		if cur, ok := least[pr.TaskID]; pr.State != "closed" && (!ok || stepOrder[pr.Step] < stepOrder[cur]) {
			least[pr.TaskID] = pr.Step
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	query, args = ofTask("SELECT task_id, until, what FROM task_waits", "task_id", "", only)
	if rows, err = db.QueryContext(ctx, query, args...); err != nil {
		return err
	}
	defer func(r *sql.Rows) { _ = r.Close() }(rows) // rows is reused for the next query
	type taskWait struct {
		until time.Time
		what  string
	}
	waits := map[string]taskWait{}
	for rows.Next() {
		var id, until, what string
		if err := rows.Scan(&id, &until, &what); err != nil {
			return err
		}
		waits[id] = taskWait{until: parseTime(until), what: what}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	query, args = ofTask("SELECT task_id, closed, closed_at FROM task_closed", "task_id", "", only)
	if rows, err = db.QueryContext(ctx, query, args...); err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	closed := map[string]string{}
	closedAt := map[string]time.Time{}
	for rows.Next() {
		var id, kind, at string
		if err := rows.Scan(&id, &kind, &at); err != nil {
			return err
		}
		closed[id], closedAt[id] = kind, parseTime(at)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	now := s.now()
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	f := s.facts
	for i := range tasks {
		t := &tasks[i]
		t.Step, t.closedAt, t.closed = least[t.ID], closedAt[t.ID], closed[t.ID]
		t.waitUntil, t.waitWhat = waits[t.ID].until, waits[t.ID].what
		t.waitingCI = ci[t.ID]
		deployed := t.Step == "deployed"
		if t.Step == "" {
			t.Step = "building"
		}
		working, card := true, false
		t.Thread = ""
		var activity time.Time
		var person string
		if f != nil {
			activity = f.activity[t.Session]
			person = f.people[t.ID]
			last, ok := f.seen[t.Session]
			working = ok && f.now.Sub(last) < goneAfter || t.waitUntil.After(f.now)
			card = f.cards[t.ID]
			t.Thread = "finished"
			if a, ok := f.sessions[t.Session]; ok {
				t.Thread = threadOf(a)
			}
			if card {
				t.Thread = "waiting"
			}
		}
		if t.closed == "" {
			t.Why = whyOf(person, t.waitingCI, t.waitUntil, activity, now)
		}
		switch {
		case closed[t.ID] != "":
			t.State = closed[t.ID]
		case card:
			t.State = "blocked"
		case working:
			t.State = "running"
		case deployed:
			t.State = "done"
		default:
			t.State, t.StatusLine = "stopped", stoppedLine
		}
		if deployed && (t.State == "running" || t.State == "blocked") {
			t.Step = "building"
		}
	}
	return nil
}

// syncThreads takes in a read of the session list and the open cards. A task whose shown fields changed is announced, and
// its stage noted for the timing.
func (s *store) syncThreads(ctx context.Context, agents []agent) error {
	if len(agents) == 0 {
		return nil // an empty list is a failed read, not every session gone
	}
	if err := s.rememberShown(ctx); err != nil {
		return err
	}
	// the first pass that succeeds settles every task at once, so nothing it shows is news
	first := !s.synced
	f, err := s.loadLiveFacts(ctx, agents)
	if err != nil {
		return err
	}
	now := f.now
	snap, err := s.snapshot(ctx)
	if err != nil {
		return err
	}
	s.tellBlocked(ctx, f.sessions, snap.Tasks, now)
	// One read and one write for the whole pass, never one full snapshot per task: after a restart nearly every task's shown
	// fields change at once, and a read per task held the store's single connection for minutes.
	changed, staged := map[string]shown{}, map[string]bool{}
	var live []Task
	for _, t := range snap.Tasks {
		v := shown{t.State, t.Step, t.Thread, t.StatusLine, t.Why}
		old, known := s.shown[t.ID]
		if known && old == v {
			continue
		}
		changed[t.ID] = v
		if s.wentLive != nil && known && !first && old.step != "deployed" && t.Step == "deployed" {
			live = append(live, t)
		}
		if !known || stageOf(Task{State: old.state, Step: old.step}) != stageOf(t) {
			staged[t.ID] = true
		}
	}
	if len(changed) == 0 {
		s.synced = true
		s.tellLive(ctx, nil)
		return nil
	}
	if err := s.noteAndPublish(ctx, staged, changed, now); err != nil {
		return err // nothing is marked shown, so the next pass tries again
	}
	s.synced = true
	for id, v := range changed {
		s.shown[id] = v
	}
	s.tellLive(ctx, live)
	return nil
}

// tellLive tells wentLive of each task that turned live, and again on later passes of each one that failed, until it is
// told, whatever the task shows by then.
func (s *store) tellLive(ctx context.Context, live []Task) {
	if s.wentLive == nil {
		return
	}
	if s.liveRetry == nil {
		s.liveRetry = map[string]Task{}
	}
	for _, t := range live {
		s.liveRetry[t.ID] = t
	}
	for id, t := range s.liveRetry {
		if err := s.wentLive(ctx, t); err != nil {
			slog.Error(fmt.Sprintf("live %s: %v", id, err))
			continue
		}
		delete(s.liveRetry, id)
	}
}

func (s *store) rememberShown(ctx context.Context) error {
	if s.shown != nil {
		return nil
	}
	snap, err := s.snapshot(ctx)
	if err != nil {
		return err
	}
	s.shown = make(map[string]shown, len(snap.Tasks))
	for _, t := range snap.Tasks {
		s.shown[t.ID] = shown{t.State, t.Step, t.Thread, t.StatusLine, t.Why}
	}
	return nil
}

func newestAgents(agents []agent) map[string]agent {
	sessions := map[string]agent{}
	for _, a := range agents {
		if old, ok := sessions[a.Name]; !ok || a.StartedAt >= old.StartedAt { // a restarted session keeps its name
			sessions[a.Name] = a
		}
	}
	return sessions
}

func (s *store) loadLiveFacts(ctx context.Context, agents []agent) (*liveFacts, error) {
	now := s.now()
	f := &liveFacts{now: now, sessions: newestAgents(agents), seen: map[string]time.Time{}, cards: map[string]bool{}, activity: map[string]time.Time{}}
	var err error
	f.people, err = s.openCardOwners(ctx, "")
	if err != nil {
		return nil, err
	}
	if s.cards != nil {
		cards, err := s.cards()
		if err != nil {
			return nil, err
		}
		f.cards = maps.Clone(cards)
	}
	for name, a := range f.sessions {
		if name != "" && s.projects != "" && a.SessionID != "" {
			_, f.activity[name] = sessionTranscript(s.projects, a.SessionID)
		}
	}
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	if s.facts != nil {
		f.seen = s.facts.seen
	}
	for _, a := range agents {
		if liveSession(a) {
			f.seen[a.Name] = now
		}
	}
	s.facts = f
	s.factsGeneration++
	return f, nil
}

// noteAndPublish records the stage each staged task is in now, unless that is the one last recorded, then sends every
// changed task to the live readers. It reads under s.writing, so a write made since the caller's snapshot is neither undone
// by an older stage nor followed by an older copy of its task.
func (s *store) noteAndPublish(ctx context.Context, staged map[string]bool, changed map[string]shown, at time.Time) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	snap, err := s.snapshot(ctx)
	if err != nil {
		return err
	}
	if len(staged) > 0 {
		err = inTx(ctx, s.writer, func(tx *sql.Tx) error {
			for _, t := range snap.Tasks {
				if staged[t.ID] {
					if err := recordStage(ctx, tx, t, at, false); err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if snap, err = s.snapshot(ctx); err != nil { // with the timings just recorded
			return err
		}
	}
	for _, t := range snap.Tasks {
		if _, ok := changed[t.ID]; ok {
			s.publish(t)
		}
	}
	return nil
}

// liveRead: the sessions and open cards were read since the start, so task states are known; until then every open task reads as running.
func (s *store) liveRead() bool {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	return s.facts != nil
}

// sawSession starts a session's time from now: a task just pointed at it may be ahead of the list.
func (s *store) sawSession(name string) {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	if s.facts != nil {
		s.facts.seen[name] = s.now()
		s.factsGeneration++
	}
}

func (s *store) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

// followThreads reads the session list every few seconds until ctx ends.
func (s *store) followThreads(ctx context.Context, read func(context.Context) ([]agent, error)) {
	tick := time.NewTicker(threadInterval)
	defer tick.Stop()
	for {
		agents, err := read(ctx)
		if err == nil {
			err = s.syncThreads(context.WithoutCancel(ctx), agents)
		}
		if err != nil && ctx.Err() == nil {
			slog.Error(fmt.Sprintf("threads: %v", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
