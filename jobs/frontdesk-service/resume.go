package frontdesk

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// resumer starts a fresh worker when an answer reaches a task whose worker the Claude daemon retired while it waited. It
// does nothing unless the card's task has a session, is open, that session is not alive and the task has a brief
// (~/factory-notes/brief-<task>.md). Then it appends a CONTINUED section to the brief, runs `claude --bg` from it and points
// the task at the new session. A start that fails is kept in the resume_pending records and retried, as is a repoint.
type resumer struct {
	notes    string // ~/factory-notes, where the briefs are
	jobs     string // ~/.claude/jobs
	projects string // ~/.claude/projects
	workdir  string // where workers start: ~/software-factory
	home     string // holds factory-live, with the workers' settings files
	st       *store
	mu       sync.Mutex      // one retry pass at a time, so an answer starts one worker
	started  map[string]bool // answers this process started a worker for, even if the resumed records could not take it
}

const resumeAttempts = 10

// resumedLine is a worker started for an answer, or, with Repointed a key, the late repoint of one.
type resumedLine struct {
	At        float64 `json:"at"`
	TS        string  `json:"ts,omitempty"`
	Task      string  `json:"task,omitempty"`
	Session   string  `json:"session,omitempty"`
	Previous  string  `json:"previous,omitempty"`
	Approval  string  `json:"approval,omitempty"`
	Repointed any     `json:"repointed"` // true or false on a start; the start's key on a late repoint
	Brief     string  `json:"brief,omitempty"`
	Key       string  `json:"key,omitempty"`
}

// pendingLine is a worker asked for, or, with Retry set, one attempt at it, or, with Done set, its end: a worker was started
// or none was needed.
type pendingLine struct {
	At       float64 `json:"at,omitempty"`
	TS       string  `json:"ts,omitempty"`
	Task     string  `json:"task,omitempty"`
	Answer   string  `json:"answer,omitempty"`
	Approval string  `json:"approval,omitempty"`
	Key      string  `json:"key,omitempty"`
	Retry    float64 `json:"retry,omitempty"`
	Done     bool    `json:"done,omitempty"`
}

// answerKey is one answer: a card takes several change requests, so the words are part of it.
func answerKey(ts, answer string) string { return ts + "|" + answer }

// resume asks for a fresh worker for one answer. The request is written down first, so a failed start or a restart of the
// service retries it; retryPending starts it.
func (r *resumer) resume(task, ts, answer, approval string) {
	if err := r.ask(context.Background(), task, ts, answer, approval); err != nil {
		slog.Error(fmt.Sprintf("resume %s: %v", task, err))
	}
}

// ask writes the request down.
func (r *resumer) ask(ctx context.Context, task, ts, answer, approval string) error {
	return r.st.appendRecord(ctx, "resume_pending", pendingLine{At: unixNow(), TS: ts, Task: task, Answer: answer, Approval: approval})
}

// repointedKeys is the starts whose repoint was settled later.
func repointedKeys(done []resumedLine) map[string]bool {
	out := map[string]bool{}
	for _, d := range done {
		if k, ok := d.Repointed.(string); ok {
			out[k] = true
		}
	}
	return out
}

// openSession is the task's session while the task is open, and "" when there is nothing to resume.
func (r *resumer) openSession(ctx context.Context, task string) (string, error) {
	t, err := r.st.task(ctx, task)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil || t.closed != "" {
		return "", err
	}
	return t.Session, nil
}

//nolint:contextcheck // Worker startup keeps its own timeout and outlives the retry caller.
func (r *resumer) start(ctx context.Context, task, ts, answer, approval string) error {
	session, err := r.openSession(ctx, task)
	if err != nil || session == "" {
		return err
	}
	done := recordsAs[resumedLine](ctx, r.st, "resumed")
	// a worker started by an earlier answer is the task's worker even while its repoint is still pending
	fixed := repointedKeys(done)
	for _, d := range slices.Backward(done) {
		if d.Task == task && d.Repointed == false && !fixed[d.Key] {
			if d.Previous == session {
				session = d.Session
			}
			break
		}
	}
	brief := r.briefOf(task, session, done)
	if brief == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	running, err := readAgentsNow(ctx)
	if err != nil {
		return err
	}
	var mine *agent
	for i, a := range running {
		if a.Name != session {
			continue
		}
		if workerAlive(a) {
			return nil // the worker is alive and reads the answer itself
		}
		if mine == nil || a.StartedAt > mine.StartedAt {
			mine = &running[i]
		}
	}
	name := nextName(task, running, done)
	sessionID := ""
	if mine != nil {
		sessionID = mine.SessionID
	}
	previous := r.transcriptOf(sessionID, session)
	k := answerKey(ts, answer)
	marker := fmt.Sprintf("(answer %s)", k)
	text, err := os.ReadFile(brief) //nolint:gosec // The brief path comes from the saved task record.
	if err != nil {
		return err
	}
	if !strings.Contains(string(text), marker) { // a retry must not repeat the section
		said := answer
		if said == "" {
			said = "approved"
		}
		quoted, _ := json.Marshal(said) //nolint:errchkjson // A string always encodes.
		shown := approval
		if shown == "" {
			shown = "none"
		}
		f, err := os.OpenFile(brief, os.O_APPEND|os.O_WRONLY, 0) //nolint:gosec // The brief path comes from the saved task record.
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(f, "\n## CONTINUED (%s IST) %s: %s, approval %s\nThe previous worker (%s) was retired while it waited. Its transcript: %s\n",
			time.Now().In(ist).Format("15:04"), marker, quoted, shown, session, previous)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	prompt := fmt.Sprintf("Read %s and do exactly what it says, starting from the CONTINUED section at the end; read the previous session's transcript %s first.", brief, previous)
	ctx, cancel = context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "--bg", "-n", name, "--permission-mode", "bypassPermissions", "--settings", workerSettings(r.home), prompt) //nolint:gosec // The executable is fixed (claude on PATH, wherever an upgrade puts it); arguments come from saved task and session state.
	cmd.Dir = r.workdir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("claude --bg: %w: %s", err, trimTo(string(out), 200))
	}
	if r.started == nil {
		r.started = map[string]bool{}
	}
	r.started[k] = true
	ok := r.repoint(context.WithoutCancel(ctx), task, name)
	if err := r.st.appendRecord(context.WithoutCancel(ctx), "resumed", resumedLine{At: unixNow(), TS: ts, Task: task, Session: name, Previous: session,
		Approval: approval, Repointed: ok, Brief: brief, Key: k}); err != nil {
		slog.Error(fmt.Sprintf("resume %s: started %s but could not record it: %v", task, name, err)) // not retried: that would start a second worker
	}
	note := ""
	if !ok {
		note = "; the task could not be repointed, retrying"
	}
	log.Printf("resume %s: %s is gone, started %s from %s%s", task, session, name, brief, note)
	return nil
}

// workerAlive: the session has a live process. A retired or killed one is listed without a pid, even as working; a busy
// desk has no pid either.
func workerAlive(a agent) bool {
	return (a.State == "working" || a.State == "starting") && strings.HasPrefix(a.Name, "Front desk") || a.PID > 0 && processAlive(a.PID)
}

func (r *resumer) repoint(ctx context.Context, task, name string) bool {
	r.st.workers.Lock()
	defer r.st.workers.Unlock()
	err := r.st.update(ctx, task, func(t *Task) { t.Session, t.Owner = name, name }, nil, "")
	if err != nil {
		slog.Error(fmt.Sprintf("resume %s: repoint to %s: %v", task, name, err))
	}
	return err == nil
}

// briefOf is the brief the task's workers start from; a later resume renamed the session, so the first one's is remembered.
func (r *resumer) briefOf(task, session string, done []resumedLine) string {
	for _, d := range slices.Backward(done) {
		if d.Task == task && d.Brief != "" {
			if _, err := os.Stat(d.Brief); err == nil {
				return d.Brief
			}
		}
	}
	for _, name := range []string{task, session} {
		path := filepath.Join(r.notes, "brief-"+name+".md")
		if _, err := os.Stat(path); name != "" && err == nil {
			return path
		}
	}
	return ""
}

func nextName(task string, running []agent, done []resumedLine) string {
	taken := map[string]bool{}
	for _, a := range running {
		taken[a.Name] = true
	}
	for _, d := range done {
		taken[d.Session] = true
	}
	n := 2
	for taken[fmt.Sprintf("%s-%d", task, n)] {
		n++
	}
	return fmt.Sprintf("%s-%d", task, n)
}

// transcriptOf finds the retired session's transcript: by its id, or, once the daemon has dropped it, from the newest job
// started with its name.
func (r *resumer) transcriptOf(sessionID, name string) string {
	if sessionID != "" {
		if found, _ := filepath.Glob(filepath.Join(r.projects, "*", sessionID+".jsonl")); len(found) > 0 {
			return found[0]
		}
		return "(not found)"
	}
	states, _ := filepath.Glob(filepath.Join(r.jobs, "*", "state.json"))
	mtime := func(p string) time.Time {
		fi, err := os.Stat(p)
		if err != nil {
			return time.Time{}
		}
		return fi.ModTime()
	}
	slices.SortFunc(states, func(a, b string) int { return mtime(b).Compare(mtime(a)) })
	for _, p := range states {
		var st struct {
			RespawnFlags []string `json:"respawnFlags"`
			LinkScanPath string   `json:"linkScanPath"`
		}
		if raw, err := os.ReadFile(p); err != nil || json.Unmarshal(raw, &st) != nil { //nolint:gosec // Session state paths come from the configured sessions directory.
			continue
		}
		if i := slices.Index(st.RespawnFlags, "-n"); i >= 0 && i+1 < len(st.RespawnFlags) && st.RespawnFlags[i+1] == name && st.LinkScanPath != "" {
			return st.LinkScanPath
		}
	}
	return "(not found)"
}

// retryPending starts the workers asked for and not started yet, at most resumeAttempts times each, and retries the repoints
// that failed.
func (r *resumer) retryPending(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	done := map[string]bool{}
	for _, d := range recordsAs[resumedLine](ctx, r.st, "resumed") {
		done[d.Key] = true
	}
	pending := recordsAs[pendingLine](ctx, r.st, "resume_pending")
	tries := map[string]int{}
	for _, p := range pending {
		if p.Retry != 0 {
			tries[p.Key]++
		}
		if p.Done {
			done[p.Key] = true
		}
	}
	for _, p := range pending {
		k := answerKey(p.TS, p.Answer)
		if p.Retry != 0 || p.Done || done[k] || r.started[k] || tries[k] >= resumeAttempts {
			continue
		}
		if sessionHold() != nil {
			break // a hold for memory spends no attempt, and a later pass tries again
		}
		if err := r.st.appendRecord(ctx, "resume_pending", pendingLine{Key: k, Retry: unixNow()}); err != nil {
			slog.Error("record resume attempt", "task", p.Task, "err", err)
		}
		tries[k]++
		if err := r.start(ctx, p.Task, p.TS, p.Answer, p.Approval); err != nil {
			slog.Error(fmt.Sprintf("resume %s failed, will retry: %v", p.Task, err))
			continue
		}
		done[k] = true // a worker was started, or none was needed because its worker is alive: a later pass must not start one
		if err := r.st.appendRecord(ctx, "resume_pending", pendingLine{Key: k, Done: true}); err != nil {
			slog.Error("record resume done", "task", p.Task, "err", err)
		}
	}
	resumed := recordsAs[resumedLine](ctx, r.st, "resumed")
	fixed := repointedKeys(resumed)
	for _, d := range resumed {
		if d.Repointed != false || fixed[d.Key] {
			continue
		}
		// a task that was reassigned or finished since is left alone
		if session, err := r.openSession(ctx, d.Task); err == nil && (session != d.Previous || r.repoint(ctx, d.Task, d.Session)) {
			if err := r.st.appendRecord(ctx, "resumed", resumedLine{At: unixNow(), Repointed: d.Key}); err != nil {
				slog.Error("record repoint", "task", d.Task, "err", err) // the repoint is tried again on the next pass
			}
		}
	}
}
