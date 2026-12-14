package frontdesk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestReaperStopsOnlyFinishedIdleWorkers(t *testing.T) {
	st := testStore(t)
	now := time.Now()
	dir := t.TempDir()
	wd := filepath.Join(t.TempDir(), "watchdog")
	os.WriteFile(wd, []byte(watchdogFixture), 0o644)
	session := func(pid int, status string, idle time.Duration) {
		rec := fmt.Sprintf(`{"pid":%d,"status":%q,"statusUpdatedAt":%d}`, pid, status, now.Add(-idle).UnixMilli())
		os.WriteFile(filepath.Join(dir, fmt.Sprint(pid)+".json"), []byte(rec), 0o600)
	}
	task := func(id, sess, state string) {
		st.update(context.Background(), id, func(x *Task) { newTask(id)(x); x.Session = sess }, nil, "")
		closeIf(st, id, state)
	}
	task("fin", "fin", "done")
	task("canc", "canc", "cancelled")
	task("recent", "recent", "done")
	task("busy", "busy", "done")
	task("running", "running", "running")
	task("blocked", "blocked", "blocked")
	task("twin", "twin", "done")
	task("frontend", "Frontend", "done")
	task("desk", "Front desk – zz", "done")
	task("flaky", "flaky", "done")
	ag := func(id, name string, pid int, status string) agent {
		return agent{ID: id, Name: name, Kind: "background", State: "done", Status: status, PID: pid}
	}
	agents := []agent{
		ag("a1", "fin", 1, "idle"), ag("a2", "canc", 2, "idle"), ag("a3", "recent", 3, "idle"), ag("a4", "busy", 4, "idle"),
		ag("a5", "running", 5, "idle"), ag("a6", "blocked", 6, "idle"), ag("a7", "twin", 7, "idle"), ag("a8", "twin", 8, "idle"),
		ag("a9", "Frontend", 9, "idle"), ag("a10", "Front desk – zz", 10, "idle"), ag("a11", "orphan", 11, "idle"),
		ag("a12", "gone", 0, ""), ag("a13", "flaky", 13, "idle"),
	}
	for _, p := range []int{1, 2, 5, 6, 7, 8, 9, 10, 11, 13} {
		session(p, "idle", time.Hour)
	}
	session(3, "idle", 5*time.Minute)
	session(4, "busy", time.Hour) // the process went busy since the list was read

	var stopped []string
	r := newReaper(st, wd, dir)
	r.stop = func(_ context.Context, id string) error {
		if id == "a13" {
			return errors.New("boom")
		}
		stopped = append(stopped, id)
		return nil
	}
	r.reap(context.Background(), agents, now)
	if fmt.Sprint(stopped) != "[a1 a2 a11]" {
		t.Fatalf("stopped %v, want [a1 a2 a11]", stopped)
	}
	got, _ := st.task(context.Background(), "fin")
	if n := len(got.Events); n != 2 || got.Events[0].Text != reapEvent || got.State != "done" {
		t.Fatalf("events: %+v", got.Events)
	}
	if other, _ := st.task(context.Background(), "recent"); len(other.Events) != 1 {
		t.Fatalf("event on a worker that was not stopped: %+v", other.Events)
	}
	// the failed stop of a13 is not retried on the next read
	calls := 0
	r.stop = func(_ context.Context, id string) error {
		if id == "a13" {
			calls++
			return errors.New("boom")
		}
		return nil
	}
	r.reap(context.Background(), agents, now.Add(time.Minute))
	if calls != 0 {
		t.Fatalf("a13 retried at once")
	}
	r.reap(context.Background(), agents, now.Add(reapRetry+time.Minute))
	if calls != 1 {
		t.Fatalf("a13 not retried after %s", reapRetry)
	}
	// a finished worker idle for 30 minutes qualifies
	session(3, "idle", reapIdle)
	stopped = nil
	r.stop = func(_ context.Context, id string) error { stopped = append(stopped, id); return nil }
	r.reap(context.Background(), agents, now)
	found := false
	for _, id := range stopped {
		found = found || id == "a3"
	}
	if !found {
		t.Fatalf("a3 not stopped after 30 minutes idle: %v", stopped)
	}
}

func TestReaperStopsNothingWithoutPermanentList(t *testing.T) {
	st := testStore(t)
	st.update(context.Background(), "fin", func(x *Task) { newTask("fin")(x); x.Session = "fin" }, nil, "")
	closeIf(st, "fin", "done")
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "1.json"), []byte(fmt.Sprintf(`{"status":"idle","statusUpdatedAt":%d}`, time.Now().Add(-time.Hour).UnixMilli())), 0o600)
	r := newReaper(st, filepath.Join(t.TempDir(), "missing"), dir)
	r.stop = func(context.Context, string) error { t.Fatal("stopped with no permanent list"); return nil }
	r.reap(context.Background(), []agent{{ID: "a1", Name: "fin", Kind: "background", Status: "idle", PID: 1}}, time.Now())
}

func TestReaperKeepsReusedNamesAndUnfinishedTasks(t *testing.T) {
	st := testStore(t)
	now := time.Now()
	dir := t.TempDir()
	wd := filepath.Join(t.TempDir(), "watchdog")
	os.WriteFile(wd, []byte(watchdogFixture), 0o644)
	for _, p := range []int{1, 2} {
		os.WriteFile(filepath.Join(dir, fmt.Sprint(p)+".json"), []byte(fmt.Sprintf(`{"status":"idle","statusUpdatedAt":%d}`, now.Add(-time.Hour).UnixMilli())), 0o600)
	}
	st.update(context.Background(), "old", func(x *Task) { newTask("old")(x); x.Session = "w" }, nil, "")
	closeIf(st, "old", "done")
	st.update(context.Background(), "new", func(x *Task) { newTask("new")(x); x.Session = "w" }, nil, "") // same session name, still running
	st.update(context.Background(), "ended", func(x *Task) { newTask("ended")(x); x.Session = "v" }, nil, "")
	closeIf(st, "ended", "done")
	r := newReaper(st, wd, dir)
	r.stop = func(_ context.Context, id string) error { t.Fatalf("stopped %s", id); return nil }
	agents := []agent{
		{ID: "a1", Name: "w", Kind: "background", Status: "idle", PID: 1},
		{ID: "a2", Name: "v", Kind: "background", Status: "idle", PID: 2, StartedAt: now.Add(time.Hour).UnixMilli()}, // began after its task ended
	}
	r.reap(context.Background(), agents, now.Add(-time.Minute)) // a2 counts as a session with no task: not yet an hour idle
}

// A worker whose task waits on a card is stopped after an hour idle only when a worker could start again from its brief; a
// session with no task after an hour; never a desk or a permanent session. Once the cards are closed, by any answer, a worker
// is asked for once.
func TestReaperStopsWaitingWorkersAndTasklessSessions(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	now := time.Now()
	dir, notes := t.TempDir(), t.TempDir()
	wd := filepath.Join(t.TempDir(), "watchdog")
	os.WriteFile(wd, []byte(watchdogFixture), 0o644)
	idle := func(pid int, d time.Duration) {
		os.WriteFile(filepath.Join(dir, fmt.Sprint(pid)+".json"), []byte(fmt.Sprintf(`{"status":"idle","statusUpdatedAt":%d}`, now.Add(-d).UnixMilli())), 0o600)
	}
	for _, id := range []string{"wait", "nobrief", "fresh", "mixed", "mixed-run", "timed"} {
		sess := id
		if id == "mixed-run" {
			sess = "mixed"
		}
		st.update(ctx, id, func(x *Task) { newTask(id)(x); x.Session = sess }, nil, "")
		if id != "nobrief" {
			os.WriteFile(filepath.Join(notes, "brief-"+id+".md"), []byte("brief"), 0o600)
		}
	}
	for i, task := range []string{"wait", "nobrief", "fresh", "mixed", "timed"} {
		ts := fmt.Sprintf("%d.1", i+1)
		raw, _ := json.Marshal(postLine{TS: ts, Feature: task, Task: task, Note: "Go?", Title: "Go?", At: 1793840000, Images: []string{}})
		if err := st.recordCard(ctx, ts, cardWrite{Action: "posted", Task: task, Title: "Go?", Kind: "approval", Post: string(raw)}, now); err != nil {
			t.Fatal(err)
		}
	}
	st.cards = func() (map[string]bool, error) { return openCards(ctx, st) }
	ag := func(id, name string, pid int) agent {
		return agent{ID: id, Name: name, Kind: "background", State: "done", Status: "idle", PID: pid}
	}
	agents := []agent{ag("a1", "wait", 1), ag("a2", "nobrief", 2), ag("a3", "fresh", 3), ag("a4", "mixed", 4),
		ag("a5", "one-off", 5), ag("a6", "new-one-off", 6), ag("a7", "Frontend", 7), ag("a8", "Front desk – zz", 8), ag("a9", "timed", 9)}
	if err := st.setWait(ctx, "timed", now.Add(time.Hour), "the 05:00 deploy"); err != nil { // its card waits on a timer too
		t.Fatal(err)
	}
	if err := st.syncThreads(ctx, agents); err != nil {
		t.Fatal(err)
	}
	for _, p := range []int{1, 2, 4, 7, 8, 9} {
		idle(p, reapWaitIdle)
	}
	idle(3, reapWaitIdle-time.Minute)
	idle(5, reapNoTaskIdle)
	idle(6, reapNoTaskIdle-time.Minute)
	res := &resumer{notes: notes, st: st}
	r := newReaper(st, wd, dir)
	r.res = res
	var stopped []string
	r.stop = func(_ context.Context, id string) error { stopped = append(stopped, id); return nil }
	r.reap(ctx, agents, now)
	if fmt.Sprint(stopped) != "[a1 a5]" {
		t.Fatalf("stopped %v, want [a1 a5]", stopped)
	}
	got, _ := st.task(ctx, "wait")
	if got.State != "blocked" || got.Events[len(got.Events)-1].Text != reapWaitEvent {
		t.Fatalf("waiting task: %s %+v", got.State, got.Events)
	}
	pending := func() []pendingLine { return recordsAs[pendingLine](ctx, st, "resume_pending") }
	// the card is still open: no worker is asked for
	r.reap(ctx, nil, now)
	if n := len(pending()); n != 0 {
		t.Fatalf("%d resumes asked for while the card is open", n)
	}
	// closed by a path that asks for no worker itself (backlog): one worker is asked for, once
	if err := st.recordCard(ctx, "1.1", cardWrite{Action: "answered", Answer: "backlogged", By: "issue-7", Sender: "admin"}, now); err != nil {
		t.Fatal(err)
	}
	r.reap(ctx, nil, now)
	r.reap(ctx, nil, now)
	if p := pending(); len(p) != 1 || p[0].Task != "wait" || !strings.Contains(p[0].Answer, "card 1.1: backlogged (by issue-7)") {
		t.Fatalf("resumes asked for: %+v", p)
	}
}

// An on-demand session is stopped only after reapNoTaskIdle with no unfinished task; a finished task does not shorten that.
func TestReaperStopsAnIdleOnDemandSession(t *testing.T) {
	for _, tc := range []struct {
		name  string
		task  string // the session's task state, "" for none
		wait  bool   // the task declares a long wait, which would stop a worker
		other bool   // its saved job belongs to another session, so chat-check could not resume it
		idle  time.Duration
		reaps bool
	}{
		{"no task, idle an hour", "", false, false, reapNoTaskIdle, true},
		{"no task, idle less", "", false, false, reapNoTaskIdle - time.Minute, false},
		{"finished task, idle past the finished limit", "done", false, false, reapIdle, false},
		{"finished task, idle an hour", "done", false, false, reapNoTaskIdle, true},
		{"unfinished task", "running", false, false, 2 * reapNoTaskIdle, false},
		{"unfinished task with a long declared wait", "running", true, false, 2 * reapNoTaskIdle, false},
		{"no task, but its job cannot be resumed", "", false, true, reapNoTaskIdle, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := testStore(t)
			now := time.Now()
			dir := t.TempDir()
			wd := filepath.Join(t.TempDir(), "watchdog")
			os.WriteFile(wd, []byte(watchdogFixture), 0o644)
			os.WriteFile(filepath.Join(dir, "1.json"), []byte(fmt.Sprintf(`{"status":"idle","statusUpdatedAt":%d}`, now.Add(-tc.idle).UnixMilli())), 0o600)
			if tc.task != "" {
				st.update(context.Background(), "t", func(x *Task) { newTask("t")(x); x.Session = "Browser-harness" }, nil, "")
				closeIf(st, "t", tc.task)
			}
			notes := t.TempDir()
			if tc.wait {
				os.MkdirAll(filepath.Join(notes, "t"), 0o700)
				os.WriteFile(filepath.Join(notes, "t", "notes.md"), []byte("state"), 0o600)
				st.setWait(context.Background(), "t", now.Add(2*time.Hour), "a review")
			}
			r := newReaper(st, wd, dir)
			r.res = &resumer{notes: notes, st: st}
			r.jobsDir = t.TempDir()
			job := `{"name":"Browser-harness","sessionId":"s1"}`
			if tc.other {
				job = `{"name":"other","sessionId":"s1"}`
			}
			os.MkdirAll(filepath.Join(r.jobsDir, "a1"), 0o700)
			os.WriteFile(filepath.Join(r.jobsDir, "a1", "state.json"), []byte(job), 0o600)
			stopped := false
			r.stop = func(context.Context, string) error { stopped = true; return nil }
			r.reap(context.Background(), []agent{{ID: "a1", Name: "Browser-harness", SessionID: "s1", Kind: "background", Status: "idle", PID: 1}}, now)
			if stopped != tc.reaps {
				t.Fatalf("stopped %v, want %v", stopped, tc.reaps)
			}
		})
	}
}

// A card answered after the reaper's read keeps the worker: stopWaiting reads the cards again before it stops.
func TestStopWaitingRechecksCards(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	st.update(ctx, "wait", func(x *Task) { newTask("wait")(x); x.Session = "wait" }, nil, "")
	raw, _ := json.Marshal(postLine{TS: "1.1", Feature: "wait", Task: "wait", Note: "Go?", Title: "Go?", At: 1793840000, Images: []string{}})
	if err := st.recordCard(ctx, "1.1", cardWrite{Action: "posted", Task: "wait", Title: "Go?", Kind: "approval", Post: string(raw)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	res := &resumer{notes: t.TempDir(), st: st}
	answered := func() bool { // the answer lands while the reaper waits for the lock
		st.recordCard(ctx, "1.1", cardWrite{Action: "answered", Answer: "backlogged", By: "issue-7", Sender: "admin"}, time.Now())
		return true
	}
	ok, err := res.stopWaiting(ctx, []string{"wait"}, "wait", answered, func() error { t.Fatal("stopped after the card was answered"); return nil })
	if ok || err != nil || len(recordsAs[reapedLine](ctx, st, "reaped_waiting")) != 0 {
		t.Fatalf("stopWaiting = %v, %v", ok, err)
	}
}

// A stop that fails in an unknown way keeps its record, so the worker is still woken if it did stop; one that surely did
// not happen is settled.
func TestStopWaitingSettlesOnlyKnownMisses(t *testing.T) {
	for _, tc := range []struct {
		err     error
		settled bool
	}{{errSessionChanged, true}, {errors.New("timeout"), false}} {
		st := testStore(t)
		ctx := context.Background()
		st.update(ctx, "wait", func(x *Task) { newTask("wait")(x); x.Session = "wait" }, nil, "")
		raw, _ := json.Marshal(postLine{TS: "1.1", Feature: "wait", Task: "wait", Note: "Go?", Title: "Go?", At: 1793840000, Images: []string{}})
		st.recordCard(ctx, "1.1", cardWrite{Action: "posted", Task: "wait", Title: "Go?", Kind: "approval", Post: string(raw)}, time.Now())
		res := &resumer{notes: t.TempDir(), st: st}
		ok, err := res.stopWaiting(ctx, []string{"wait"}, "wait", func() bool { return true }, func() error { return tc.err })
		lines := recordsAs[reapedLine](ctx, st, "reaped_waiting")
		if ok || !errors.Is(err, tc.err) || (len(lines) == 2) != tc.settled || len(lines) == 0 {
			t.Fatalf("%v: stopWaiting = %v, %v, records %+v", tc.err, ok, err, lines)
		}
	}
}

// Two waiting tasks on one session: both are recorded, and closing either one's card asks for a worker for that task.
func TestReaperRecordsEveryWaitingTaskOfASession(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	now := time.Now()
	dir, notes := t.TempDir(), t.TempDir()
	wd := filepath.Join(t.TempDir(), "watchdog")
	os.WriteFile(wd, []byte(watchdogFixture), 0o644)
	for i, id := range []string{"a", "b"} {
		st.update(ctx, id, func(x *Task) { newTask(id)(x); x.Session = "w" }, nil, "")
		os.WriteFile(filepath.Join(notes, "brief-"+id+".md"), []byte("brief"), 0o600)
		ts := fmt.Sprintf("%d.1", i+1)
		raw, _ := json.Marshal(postLine{TS: ts, Feature: id, Task: id, Note: "Go?", Title: "Go?", At: 1793840000, Images: []string{}})
		if err := st.recordCard(ctx, ts, cardWrite{Action: "posted", Task: id, Title: "Go?", Kind: "approval", Post: string(raw)}, now); err != nil {
			t.Fatal(err)
		}
	}
	st.cards = func() (map[string]bool, error) { return openCards(ctx, st) }
	agents := []agent{{ID: "a1", Name: "w", Kind: "background", Status: "idle", PID: 1}}
	st.syncThreads(ctx, agents)
	os.WriteFile(filepath.Join(dir, "1.json"), []byte(fmt.Sprintf(`{"status":"idle","statusUpdatedAt":%d}`, now.Add(-reapWaitIdle).UnixMilli())), 0o600)
	r := newReaper(st, wd, dir)
	r.res = &resumer{notes: notes, st: st}
	stops := 0
	r.stop = func(context.Context, string) error { stops++; return nil }
	r.reap(ctx, agents, now)
	if lines := recordsAs[reapedLine](ctx, st, "reaped_waiting"); stops != 1 || len(lines) != 2 {
		t.Fatalf("stops %d, records %+v", stops, lines)
	}
	st.recordCard(ctx, "1.1", cardWrite{Action: "answered", Answer: "approved", By: "ledger", Sender: "admin"}, now)
	r.reap(ctx, nil, now)
	if p := recordsAs[pendingLine](ctx, st, "resume_pending"); len(p) != 1 || p[0].Task != "a" {
		t.Fatalf("resumes asked for: %+v", p)
	}
}

// A session that changed while the reaper waited for the resumer's lock is kept.
func TestStopWaitingKeepsAChangedSession(t *testing.T) {
	st := testStore(t)
	res := &resumer{notes: t.TempDir(), st: st}
	ok, err := res.stopWaiting(context.Background(), []string{"wait"}, "wait", func() bool { return false }, func() error { t.Fatal("stopped a changed session"); return nil })
	if ok || err != nil || len(recordsAs[reapedLine](context.Background(), st, "reaped_waiting")) != 0 {
		t.Fatalf("stopWaiting = %v, %v", ok, err)
	}
}

// A session that leaves idle just before the stop is kept, and its waiting records settled.
func TestReaperKeepsASessionThatWentBusy(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	now := time.Now()
	dir := t.TempDir()
	wd := filepath.Join(t.TempDir(), "watchdog")
	os.WriteFile(wd, []byte(watchdogFixture), 0o644)
	rec := filepath.Join(dir, "1.json")
	os.WriteFile(rec, []byte(fmt.Sprintf(`{"status":"idle","statusUpdatedAt":%d}`, now.Add(-reapNoTaskIdle).UnixMilli())), 0o600)
	r := newReaper(st, wd, dir)
	reads := 0
	stopped := false
	r.stop = func(context.Context, string) error { stopped = true; return nil }
	// the third read of the idle time is the one inside stop: by then the session took a turn
	r.idleAt = func(pid int) (time.Time, bool) {
		reads++
		if reads >= 3 {
			return time.Time{}, false
		}
		return readIdleSince(dir, pid)
	}
	r.reap(ctx, []agent{{ID: "a1", Name: "one-off", Kind: "background", Status: "idle", PID: 1}}, now)
	if stopped || reads != 3 {
		t.Fatalf("stopped %v after %d idle reads", stopped, reads)
	}
}

// A worker whose declared wait ends more than 30 minutes ahead is stopped after 15 idle minutes, recorded first, if its task
// has a brief or notes and chat-check can find its job by name. Background work, a schedule of its own included, keeps the
// session, since the stop would lose it.
func TestReaperStopsWorkersWithALongDeclaredWait(t *testing.T) {
	named := func(kinds string) string { return `{"name":"w","sessionId":"s1","inFlight":{"kinds":` + kinds + `}}` }
	for _, tc := range []struct {
		name  string
		state string        // the task's state
		wait  time.Duration // from now; 0 for none
		notes bool
		job   string        // the job's saved state
		idle  time.Duration // since the last turn
		first bool          // stopped on the first pass, else only 15 minutes later
		later bool
		twin  bool // a newer session of the same name is saved
	}{
		{"long wait", "running", 2 * time.Hour, true, named(`[]`), reapDeclaredIdle, true, true, false},
		{"long wait, idle too briefly", "running", 2 * time.Hour, true, named(`[]`), reapDeclaredIdle - time.Minute, false, true, false},
		{"short wait", "running", reapDeclaredMin, true, named(`[]`), time.Hour, false, false, false},
		{"long wait, no brief or notes", "running", 2 * time.Hour, false, named(`[]`), time.Hour, false, false, false},
		{"long wait, own schedule", "running", 2 * time.Hour, true, named(`["session_cron"]`), time.Hour, false, false, false},
		{"long wait, background shell", "running", 2 * time.Hour, true, named(`["session_cron","local_bash"]`), time.Hour, false, false, false},
		{"long wait, job record chat-check cannot find", "running", 2 * time.Hour, true, `{"inFlight":{"kinds":[]}}`, time.Hour, false, false, false},
		{"long wait, job record of another conversation", "running", 2 * time.Hour, true, `{"name":"w","sessionId":"s0","inFlight":{"kinds":[]}}`, time.Hour, false, false, false},
		{"long wait, newer session of the name", "running", 2 * time.Hour, true, named(`[]`), time.Hour, false, false, true},
		{"finished, own schedule", "done", 0, true, named(`["session_cron"]`), time.Hour, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := testStore(t)
			ctx := context.Background()
			now := time.Now()
			dir, notes, jobs := t.TempDir(), t.TempDir(), t.TempDir()
			wd := filepath.Join(t.TempDir(), "watchdog")
			os.WriteFile(wd, []byte(watchdogFixture), 0o644)
			st.update(ctx, "w", func(x *Task) { newTask("w")(x); x.Session = "w"; x.State = tc.state }, nil, "")
			closeIf(st, "w", tc.state)
			if tc.wait != 0 {
				if err := st.setWait(ctx, "w", now.Add(tc.wait), "CI"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.notes {
				os.MkdirAll(filepath.Join(notes, "w"), 0o700)
				os.WriteFile(filepath.Join(notes, "w", "notes.md"), []byte("state"), 0o600)
			}
			os.MkdirAll(filepath.Join(jobs, "a1"), 0o700)
			os.WriteFile(filepath.Join(jobs, "a1", "state.json"), []byte(tc.job), 0o600)
			os.WriteFile(filepath.Join(dir, "1.json"), []byte(fmt.Sprintf(`{"status":"idle","statusUpdatedAt":%d}`, now.Add(-tc.idle).UnixMilli())), 0o600)
			r := newReaper(st, wd, dir)
			r.res, r.jobsDir = &resumer{notes: notes, st: st}, jobs
			stopped := []bool{}
			r.stop = func(context.Context, string) error {
				got, _ := st.task(ctx, "w")
				if got.Events[0].Text != reapDeclaredEvent {
					t.Fatalf("stopped before the stop was recorded: %+v", got.Events)
				}
				stopped = append(stopped, true)
				return nil
			}
			agents := []agent{{ID: "a1", Name: "w", Kind: "background", Status: "idle", PID: 1, SessionID: "s1"}}
			if tc.twin {
				agents = append(agents, agent{ID: "a2", Name: "w", Kind: "background", StartedAt: 1})
			}
			r.reap(ctx, agents, now)
			if first := len(stopped) == 1; first != tc.first {
				t.Fatalf("stopped on the first pass: %v, want %v", first, tc.first)
			}
			if !tc.first {
				r.reap(ctx, agents, now.Add(reapDeclaredIdle))
				if later := len(stopped) == 1; later != tc.later {
					t.Fatalf("stopped 15 minutes later: %v, want %v", later, tc.later)
				}
			}
		})
	}
}

// A declared waiter whose stop does not happen gets the stop note once, and is stopped only while that note is newest.
func TestReaperNotesADeclaredStopOnce(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	now := time.Now()
	dir, notes := t.TempDir(), t.TempDir()
	wd := filepath.Join(t.TempDir(), "watchdog")
	os.WriteFile(wd, []byte(watchdogFixture), 0o644)
	st.update(ctx, "w", func(x *Task) { newTask("w")(x); x.Session = "w" }, nil, "")
	if err := st.setWait(ctx, "w", now.Add(2*time.Hour), "CI"); err != nil {
		t.Fatal(err)
	}
	st.update(ctx, "w", nil, &TaskEvent{Text: reapWaitEvent, Kind: eventNote}, "") // an older stop note of another kind is newest
	os.MkdirAll(filepath.Join(notes, "w"), 0o700)
	os.WriteFile(filepath.Join(notes, "w", "notes.md"), []byte("state"), 0o600)
	os.WriteFile(filepath.Join(dir, "1.json"), []byte(fmt.Sprintf(`{"status":"idle","statusUpdatedAt":%d}`, now.Add(-time.Hour).UnixMilli())), 0o600)
	r := newReaper(st, wd, dir)
	r.res = &resumer{notes: notes, st: st}
	r.stop = func(context.Context, string) error { return errSessionChanged }
	agents := []agent{{ID: "a1", Name: "w", Kind: "background", Status: "idle", PID: 1}}
	r.reap(ctx, agents, now)
	r.reap(ctx, agents, now.Add(time.Minute))
	got, _ := st.task(ctx, "w")
	if n := len(slices.DeleteFunc(got.Events, func(e TaskEvent) bool { return e.Text != reapDeclaredEvent })); n != 1 {
		t.Fatalf("%d stop notes after two passes, want 1", n)
	}
	reads, stops := 0, 0
	r.idleAt = func(pid int) (time.Time, bool) {
		if reads++; reads == 1 { // an event lands after the reaper's snapshot
			st.update(ctx, "w", nil, &TaskEvent{Text: "progress", Kind: eventNote}, "")
		}
		return readIdleSince(dir, pid)
	}
	r.stop = func(context.Context, string) error {
		if got, _ := st.task(ctx, "w"); got.Events[0].Text != reapDeclaredEvent {
			t.Fatalf("stopped with %q as the newest event", got.Events[0].Text)
		}
		stops++
		return nil
	}
	r.reap(ctx, agents, now.Add(2*time.Minute))
	r.reap(ctx, agents, now.Add(3*time.Minute))
	if stops != 1 {
		t.Fatalf("%d stops after the event, want 1 on the pass that notes it again", stops)
	}
}

// Background work that starts after the reaper's first read keeps the session: the job is read again right before the stop.
func TestReaperKeepsASessionThatStartedBackgroundWork(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	now := time.Now()
	dir, jobs := t.TempDir(), t.TempDir()
	wd := filepath.Join(t.TempDir(), "watchdog")
	os.WriteFile(wd, []byte(watchdogFixture), 0o644)
	st.update(ctx, "fin", func(x *Task) { newTask("fin")(x); x.Session = "fin" }, nil, "")
	closeIf(st, "fin", "done")
	state := filepath.Join(jobs, "a1", "state.json")
	os.MkdirAll(filepath.Dir(state), 0o700)
	os.WriteFile(state, []byte(`{"name":"fin","sessionId":"s1","inFlight":{"kinds":[]}}`), 0o600)
	os.WriteFile(filepath.Join(dir, "1.json"), []byte(fmt.Sprintf(`{"status":"idle","statusUpdatedAt":%d}`, now.Add(-time.Hour).UnixMilli())), 0o600)
	r := newReaper(st, wd, dir)
	r.jobsDir = jobs
	reads := 0
	r.idleAt = func(pid int) (time.Time, bool) {
		if reads++; reads == 2 { // the re-read before the stop: a background shell started meanwhile
			os.WriteFile(state, []byte(`{"name":"fin","sessionId":"s1","inFlight":{"kinds":["local_bash"]}}`), 0o600)
		}
		return readIdleSince(dir, pid)
	}
	r.stop = func(context.Context, string) error {
		t.Fatal("stopped a session that started background work")
		return nil
	}
	r.reap(ctx, []agent{{ID: "a1", Name: "fin", Kind: "background", Status: "idle", PID: 1}}, now)
	if reads != 2 {
		t.Fatalf("%d idle reads, want 2", reads)
	}
}
