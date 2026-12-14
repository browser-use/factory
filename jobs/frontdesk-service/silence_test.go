package frontdesk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSilenceSteps(t *testing.T) {
	for _, dead := range []bool{false, true} {
		name := "live"
		if dead {
			name = "retired"
		}
		t.Run(name, func(t *testing.T) {
			f := newStallFixture(t)
			f.task("task", "worker", "running")
			f.task("thread", "", "running")
			ctx := t.Context()
			start := f.now
			var actions []string
			watch := func() *stallWatch {
				return &stallWatch{st: f.st, watchdog: f.w.watchdog,
					nudge: func(_ context.Context, session, text string) error {
						if session != "worker" || !strings.HasPrefix(text, "Resume task,") || !strings.Contains(text, "frontdesk-service wait task --until") {
							t.Fatalf("bad wake: %s: %s", session, text)
						}
						actions = append(actions, "send")
						return nil
					},
					revive: func(_ context.Context, task Task) (string, error) {
						actions = append(actions, "revive:"+task.ID)
						return "worker resumed", nil
					},
					startSilent: func(_ context.Context, task Task) error {
						actions = append(actions, "start:"+task.ID)
						return nil
					},
					tellSilent: func(id string, _ time.Time) error {
						actions = append(actions, "tell:"+id)
						return nil
					},
				}
			}
			w := watch()
			var agents []agent
			if !dead {
				agents = []agent{{Name: "worker", PID: 1}}
			}
			pass := func(minute int, want ...string) {
				t.Helper()
				f.now = start.Add(time.Duration(minute) * time.Minute)
				snap, err := f.st.snapshot(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if err := w.checkSilence(ctx, snap.Tasks, agents, f.now); err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(actions, want) {
					t.Fatalf("minute %d: actions %v, want %v", minute, actions, want)
				}
				actions = nil
			}
			pass(0)
			pass(14)
			wake := []string{"send"}
			if dead {
				wake = []string{"revive:task", "send"}
			}
			pass(15, wake...)
			w = watch()
			pass(16)
			pass(29)
			pass(30, "start:task")
			w = watch()
			pass(44)
			pass(45, "tell:task")
			w = watch()
			pass(60)
			task, err := f.st.task(ctx, "task")
			if err != nil {
				t.Fatal(err)
			}
			var events []string
			for _, event := range task.Events {
				events = append(events, event.Text)
			}
			if !slices.Equal(events, []string{silenceTell, silenceRestart, silenceWake}) {
				t.Fatalf("events = %v", events)
			}
			if err := f.st.setWait(ctx, "task", start.Add(65*time.Minute), "real wait"); err != nil {
				t.Fatal(err)
			}
			pass(61)
			pass(65)
			pass(79)
			pass(80, wake...)
			if err := f.st.setWait(ctx, "task", start.Add(85*time.Minute), "another wait"); err != nil {
				t.Fatal(err)
			}
			pass(81)
			pass(85)
			pass(95)
			pass(100, wake...)
			closeIf(f.st, "task", "done")
			pass(115)
			spells, err := f.st.silenceSpells(ctx)
			if err != nil || len(spells) != 0 {
				t.Fatalf("spells after close: %v, %v", spells, err)
			}
		})
	}
}

func TestSilenceWorkerBudget(t *testing.T) {
	f := newStallFixture(t)
	ctx := t.Context()
	var tasks []Task
	for _, tc := range []struct {
		id   string
		age  time.Duration
		step int
	}{
		{"later-wake", 19, 0}, {"tell", 47, 2}, {"restart", 51, 1}, {"wake", 53, 0}, {"oldest-restart", 55, 1},
	} {
		f.task(tc.id, tc.id, "running")
		tasks = append(tasks, Task{ID: tc.id, Session: tc.id})
		since := f.now.Add(-tc.age * time.Minute).UTC().Format(timeFormat)
		cardRuleExec(t, f.st, `INSERT INTO task_silence (task_id, since, step) VALUES (?, ?, ?)`, tc.id, since, tc.step)
	}
	var actions []string
	f.w.revive = func(_ context.Context, task Task) (string, error) {
		actions = append(actions, "wake:"+task.ID)
		return "worker resumed", nil
	}
	f.w.startSilent = func(_ context.Context, task Task) error {
		actions = append(actions, "restart:"+task.ID)
		return nil
	}
	f.w.tellSilent = func(id string, _ time.Time) error {
		actions = append(actions, "tell:"+id)
		return nil
	}
	pass := func(now time.Time, want ...string) {
		t.Helper()
		if err := f.w.checkSilence(ctx, tasks, nil, now); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(actions, want) {
			t.Fatalf("actions = %v, want %v", actions, want)
		}
		actions = nil
	}
	pass(f.now, "restart:oldest-restart", "wake:wake", "restart:restart")
	pass(f.now.Add(time.Minute), "tell:oldest-restart", "restart:wake", "tell:restart")
	pass(f.now.Add(2*time.Minute), "tell:wake", "tell:tell", "wake:later-wake")
}

func TestSilenceSkipsProtectedSessions(t *testing.T) {
	for _, tc := range []struct{ id, session string }{
		{"task", "Front desk"}, {"task", "Front desk – teammate"}, {"task", "Frontend"},
		{"task", "Browser-harness"}, {"Monitor", "worker"},
	} {
		t.Run(tc.session, func(t *testing.T) {
			f := newStallFixture(t)
			ctx := t.Context()
			f.task(tc.id, tc.session, "running")
			f.w.nudge = func(context.Context, string, string) error { return errors.New("nudged protected session") }
			f.w.revive = func(context.Context, Task) (string, error) { return "", errors.New("revived protected session") }
			f.w.startSilent = func(context.Context, Task) error { return errors.New("restarted protected session") }
			f.w.tellSilent = func(string, time.Time) error { return errors.New("handed off protected session") }
			stamp := f.now.Add(-45 * time.Minute).UTC().Format(timeFormat)
			for _, step := range []int{silenceNone, silenceWoken, silenceRestarted} {
				cardRuleExec(t, f.st, `INSERT INTO task_silence VALUES (?, ?, ?)`, tc.id, stamp, step)
				if err := f.w.silencePass(ctx, []agent{worker(tc.session, 1)}, f.now); err != nil {
					t.Fatalf("step %d: %v", step, err)
				}
				if spells, err := f.st.silenceSpells(ctx); err != nil || len(spells) != 0 {
					t.Fatalf("step %d: protected task has a spell: %v, %v", step, spells, err)
				}
			}
		})
	}
}

func TestSilenceRetriesHeldRestart(t *testing.T) {
	f := newStallFixture(t)
	ctx := t.Context()
	f.task("task", "worker", "running")
	tasks := []Task{{ID: "task", Session: "worker"}}
	stamp := f.now.Add(-30 * time.Minute).UTC().Format(timeFormat)
	cardRuleExec(t, f.st, `INSERT INTO task_silence (task_id, since, step) VALUES ('task', ?, ?)`, stamp, silenceWoken)
	attempts := 0
	f.w.startSilent = func(context.Context, Task) error {
		attempts++
		if attempts == 1 {
			return errMemoryHeld
		}
		return nil
	}
	for pass := range 3 {
		err := f.w.checkSilence(ctx, tasks, nil, f.now.Add(time.Duration(pass)*time.Minute))
		if pass == 0 && !errors.Is(err, errMemoryHeld) || pass != 0 && err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		spells, err := f.st.silenceSpells(ctx)
		if err != nil || spells["task"].step != silenceWoken+min(pass, 1) || attempts != min(pass+1, 2) {
			t.Fatalf("pass %d: spells %v, attempts %d, error %v", pass, spells, attempts, err)
		}
	}
	task, err := f.st.task(ctx, "task")
	if err != nil || len(task.Events) != 1 || task.Events[0].Text != silenceRestart {
		t.Fatalf("expected one restart event, got %v, error %v", task.Events, err)
	}
}

func TestSilenceRechecksTimerAfterSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name string
		step int
	}{{"wake", silenceNone}, {"restart", silenceWoken}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStallFixture(t)
			ctx := t.Context()
			f.task("task", "worker", "running")
			stamp := f.now.Add(-30 * time.Minute).UTC().Format(timeFormat)
			cardRuleExec(t, f.st, `INSERT INTO task_silence (task_id, since, step) VALUES ('task', ?, ?)`, stamp, tc.step)
			snap, err := f.st.snapshot(ctx)
			if err != nil || len(snap.Tasks) != 1 || snap.Tasks[0].Why != "" {
				t.Fatalf("expected silent task in snapshot: %+v, %v", snap.Tasks, err)
			}
			if err := f.st.setWait(ctx, "task", f.now.Add(time.Hour), "new timer"); err != nil {
				t.Fatal(err)
			}
			f.w.nudge = func(context.Context, string, string) error {
				t.Fatal("woke worker after it declared a timer")
				return nil
			}
			f.w.startSilent = func(context.Context, Task) error {
				t.Fatal("restarted worker after it declared a timer")
				return nil
			}
			if err := f.w.checkSilence(ctx, snap.Tasks, []agent{{Name: "worker", PID: 1}}, f.now); err != nil {
				t.Fatal(err)
			}
			if spells, err := f.st.silenceSpells(ctx); err != nil || len(spells) != 0 {
				t.Fatalf("timer did not end spell: %v, %v", spells, err)
			}
		})
	}
}

func TestSilenceRechecksLiveFactsAfterSnapshot(t *testing.T) {
	for _, fact := range []string{"aliased card", "transcript"} {
		t.Run(fact, func(t *testing.T) {
			f := newStallFixture(t)
			ctx := t.Context()
			f.task("task", "worker", "running")
			f.st.projects = t.TempDir()
			agents := []agent{worker("worker", 1)}
			if _, err := f.st.loadLiveFacts(ctx, agents); err != nil {
				t.Fatal(err)
			}
			snap, err := f.st.snapshot(ctx)
			if err != nil || len(snap.Tasks) != 1 || snap.Tasks[0].Why != "" {
				t.Fatalf("expected silent task: %+v, %v", snap.Tasks, err)
			}
			stamp := f.now.Add(-30 * time.Minute).UTC().Format(timeFormat)
			cardRuleExec(t, f.st, `INSERT INTO task_silence VALUES ('task', ?, ?)`, stamp, silenceWoken)
			switch fact {
			case "aliased card":
				cardRuleExec(t, f.st, `INSERT INTO aliases VALUES ('old-task', 'task')`)
				err = f.st.writeCard(ctx, "1.1", cardWrite{Action: "posted", Task: "old-task", Kind: "ask", Post: `{"ts":"1.1","task":"old-task"}`}, f.now)
			case "transcript":
				path := filepath.Join(f.st.projects, "project", agents[0].SessionID+".jsonl")
				if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				err = os.Chtimes(path, f.now, f.now)
			}
			if err != nil {
				t.Fatal(err)
			}
			f.w.startSilent = func(context.Context, Task) error { return errors.New("restarted despite " + fact) }
			if err := f.w.checkSilence(ctx, snap.Tasks, agents, f.now); err != nil {
				t.Fatal(err)
			}
			if spells, err := f.st.silenceSpells(ctx); err != nil || len(spells) != 0 {
				t.Fatalf("fact did not end spell: %v, %v", spells, err)
			}
		})
	}
}

func TestSilenceResetsToExpiredTimerBetweenPasses(t *testing.T) {
	f := newStallFixture(t)
	ctx := t.Context()
	f.task("task", "worker", "running")
	agents := []agent{worker("worker", 1)}
	stamp := f.now.Add(-25 * time.Minute).UTC().Format(timeFormat)
	cardRuleExec(t, f.st, `INSERT INTO task_silence VALUES ('task', ?, ?)`, stamp, silenceWoken)
	f.w.startSilent = func(context.Context, Task) error { return errors.New("restarted after a transient timer") }
	pass := func(now time.Time) {
		t.Helper()
		f.now = now
		if err := f.w.silencePass(ctx, agents, now); err != nil {
			t.Fatal(err)
		}
	}
	pass(f.now)
	until := f.now.Add(2 * time.Minute)
	f.now = f.now.Add(time.Minute)
	if err := f.st.setWait(ctx, "task", until, "one-minute timer"); err != nil {
		t.Fatal(err)
	}
	pass(until.Add(3 * time.Minute))
	want := silenceSpell{since: until.UTC().Format(timeFormat), step: silenceNone}
	if spells, err := f.st.silenceSpells(ctx); err != nil || spells["task"] != want {
		t.Fatalf("spell = %v, %v; want %v", spells, err, want)
	}
	pass(until.Add(14 * time.Minute))
	if len(f.nudges) != 0 {
		t.Fatalf("woke early: %v", f.nudges)
	}
	pass(until.Add(15 * time.Minute))
	if !slices.Equal(f.nudges, []string{"worker"}) {
		t.Fatalf("wakes = %v, want worker", f.nudges)
	}
}

func TestSilenceWakesAfterLedgerAnswer(t *testing.T) {
	f := newStallFixture(t)
	ctx := t.Context()
	f.task("task", "worker", "running")
	agents := []agent{worker("worker", 1)}
	cardRuleExec(t, f.st, `INSERT INTO aliases VALUES ('old-task', 'task')`)
	if err := f.st.writeCard(ctx, "1.1", cardWrite{Action: "posted", Task: "old-task", Kind: "ask", Post: `{"ts":"1.1","task":"old-task"}`}, f.now); err != nil {
		t.Fatal(err)
	}
	if err := f.st.appendRecord(ctx, "ledger", ledgerLine{SlackTS: "1.1", At: f.now.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.resetSilence(ctx, "task", f.now); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(15 * time.Minute)
	if err := f.w.silencePass(ctx, agents, f.now); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.nudges, []string{"worker"}) {
		t.Fatalf("nudges = %v; want a wake after the ledger answer", f.nudges)
	}
}

func TestSilenceResetsToLedgerAnswerBetweenPasses(t *testing.T) {
	f := newStallFixture(t)
	ctx := t.Context()
	f.task("task", "worker", "running")
	agents := []agent{worker("worker", 1)}
	stamp := f.now.Add(-29 * time.Minute).UTC().Format(timeFormat)
	cardRuleExec(t, f.st, `INSERT INTO task_silence VALUES ('task', ?, ?)`, stamp, silenceWoken)
	cardRuleExec(t, f.st, `INSERT INTO aliases VALUES ('old-task', 'task')`)
	f.w.startSilent = func(context.Context, Task) error { return errors.New("restarted immediately after ledger answer") }
	if err := f.w.silencePass(ctx, agents, f.now); err != nil {
		t.Fatal(err)
	}
	if err := f.st.writeCard(ctx, "1.1", cardWrite{Action: "posted", Task: "old-task", Kind: "ask", Post: `{"ts":"1.1","task":"old-task"}`}, f.now.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	answered := f.now.Add(time.Minute)
	if err := f.st.appendRecord(ctx, "ledger", ledgerLine{SlackTS: "1.1", At: answered.Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	f.now = answered.Add(time.Minute)
	if err := f.w.silencePass(ctx, agents, f.now); err != nil {
		t.Fatal(err)
	}
	want := silenceSpell{since: answered.UTC().Format(timeFormat), step: silenceNone}
	if spells, err := f.st.silenceSpells(ctx); err != nil || spells["task"] != want {
		t.Fatalf("spell = %v, %v; want %v", spells, err, want)
	}
}

func TestSilenceResetsToLatestCIBetweenPasses(t *testing.T) {
	for _, completion := range []struct{ text, ref, state, step, repo string }{
		{"Checks passed on #7 (head)", "checks:head:passed", "open", "testing", cloudRepo},
		{"Checks failed on #7 (head)", "checks:head:failed", "open", "testing", cloudRepo},
		{"Deployed: production release", "deployed", "merged", "deployed", cloudRepo},
		{"PR merged: fix", "merged", "merged", "testing", "org/other"},
	} {
		t.Run(completion.ref, func(t *testing.T) {
			f := newStallFixture(t)
			ctx := t.Context()
			f.task("task", "worker", "running")
			agents := []agent{worker("worker", 1)}
			stamp := f.now.Add(-29 * time.Minute).UTC().Format(timeFormat)
			cardRuleExec(t, f.st, `INSERT INTO task_silence VALUES ('task', ?, ?)`, stamp, silenceWoken)
			f.w.startSilent = func(context.Context, Task) error { return errors.New("restarted after transient CI") }
			if err := f.w.silencePass(ctx, agents, f.now); err != nil {
				t.Fatal(err)
			}
			pr := prRow{Repo: completion.repo, Number: 7, TaskID: "task", State: completion.state, Step: completion.step, HeadSHA: "head"}
			if _, err := f.st.linkPR(ctx, pr.TaskID, pr.Repo, pr.Number); err != nil {
				t.Fatal(err)
			}
			if err := f.st.savePR(ctx, pr); err != nil {
				t.Fatal(err)
			}
			latest := f.now.Add(time.Minute)
			if err := f.st.update(ctx, "task", nil, &TaskEvent{At: latest, Text: completion.text, Kind: eventNote}, "pr:"+pr.Repo+"#7:"+completion.ref); err != nil {
				t.Fatal(err)
			}
			f.now = latest.Add(time.Minute)
			task, err := f.st.task(ctx, "task")
			if err != nil {
				t.Fatal(err)
			}
			blocked, fact, err := f.st.freshSilenceFacts(ctx, task, agents[0], f.now)
			if err != nil || blocked || !fact.Equal(latest) {
				t.Fatalf("fresh facts: blocked = %v, time = %v, err = %v; want latest CI %v", blocked, fact, err, latest)
			}
			if err := f.w.silencePass(ctx, agents, f.now); err != nil {
				t.Fatal(err)
			}
			want := silenceSpell{since: latest.UTC().Format(timeFormat), step: silenceNone}
			if spells, err := f.st.silenceSpells(ctx); err != nil || spells["task"] != want {
				t.Fatalf("spell = %v, %v; want %v", spells, err, want)
			}
		})
	}
}

func TestSilenceRestartStopsRecordedSessionAndRefusesLiveDuplicate(t *testing.T) {
	w, task, calls := silenceRestartFixture(t)
	read := w.readAgents
	w.readAgents = func(ctx context.Context) ([]agent, error) {
		agents, err := read(ctx)
		return append(agents, worker("task-2", os.Getpid())), err
	}
	err := w.startSilent(t.Context(), task)
	if err == nil || !strings.Contains(err.Error(), "already has a live worker, session id-worker") {
		t.Fatalf("restart with old worker still live: %v", err)
	}
	if got := calls(); got != "stop id-worker\nagents --json --all\n" {
		t.Fatalf("commands = %q, want stop of recorded session and duplicate check", got)
	}
}

func TestSilenceRestartMemoryHoldStopsNothing(t *testing.T) {
	w, task, calls := silenceRestartFixture(t)
	oldHold := sessionHold
	t.Cleanup(func() { sessionHold = oldHold })
	sessionHold = func() error { return errMemoryHeld }
	if err := w.startSilent(t.Context(), task); !errors.Is(err, errMemoryHeld) || calls() != "" {
		t.Fatalf("held restart = %v, commands = %q; want hold and no commands", err, calls())
	}
}

func silenceRestartFixture(t *testing.T) (*stallWatch, Task, func() string) {
	t.Helper()
	home := t.TempDir()
	notes := filepath.Join(home, "factory-notes")
	if err := os.Mkdir(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notes, "brief-task.md"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "calls")
	t.Setenv("CLAUDE_CALLS", path)
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	ag := worker("worker", os.Getpid())
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> \"$CLAUDE_CALLS\"\nif [ \"$1\" = agents ]; then echo '[{\"id\":\"id-worker\",\"name\":\"worker\",\"state\":\"working\",\"pid\":%d}]'; fi\n", ag.PID)
	if err := os.WriteFile(filepath.Join(home, "claude"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	w := newStallWatch(testStore(t), home, filepath.Join(home, "admin.sock"))
	w.watchdog = filepath.Join(home, "watchdog")
	if err := os.WriteFile(w.watchdog, []byte("SESSIONS=\"task-2|test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.readAgents = func(context.Context) ([]agent, error) { return []agent{ag}, nil }
	return w, Task{ID: "task", Session: "worker", Title: "task"}, func() string {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		return string(raw)
	}
}

func TestSilenceRetriesAfterRecordWriteFails(t *testing.T) {
	f := newStallFixture(t)
	ctx := t.Context()
	f.task("task", "worker", "running")
	agents := []agent{{Name: "worker", PID: 1}}
	stamp := f.now.Add(-15 * time.Minute).UTC().Format(timeFormat)
	cardRuleExec(t, f.st, `INSERT INTO task_silence (task_id, since) VALUES ('task', ?)`, stamp)
	cardRuleExec(t, f.st, `CREATE TRIGGER lose_step BEFORE UPDATE OF step ON task_silence
		BEGIN SELECT RAISE(ABORT, 'step write lost'); END`)
	if err := f.w.silencePass(ctx, agents, f.now); err == nil || !strings.Contains(err.Error(), "step write lost") {
		t.Fatalf("expected failed step write, got %v", err)
	}
	if len(f.nudges) != 1 {
		t.Fatalf("wake must precede step write, got %v", f.nudges)
	}
	cardRuleExec(t, f.st, `DROP TRIGGER lose_step`)
	for range 2 {
		f.now = f.now.Add(time.Minute)
		if err := f.w.silencePass(ctx, agents, f.now); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.nudges) != 2 {
		t.Fatalf("expected exactly one retry, got %v", f.nudges)
	}
	task, err := f.st.task(ctx, "task")
	if err != nil || len(task.Events) != 1 || task.Events[0].Text != silenceWake {
		t.Fatalf("expected one wake event, got %v, error %v", task.Events, err)
	}
}

func TestSilenceRunsWithoutConfiguration(t *testing.T) {
	f := newStallFixture(t)
	f.task("task", "worker", "running")
	read := func(context.Context) ([]agent, error) { return nil, nil }
	starter := &issueStarter{off: func() bool { return true }}
	f.w.tick(t.Context(), f.now, starter, read)
	spells, err := f.st.silenceSpells(t.Context())
	if err != nil || len(spells) != 1 {
		t.Fatalf("spells = %v, %v; want one spell", spells, err)
	}
}

func TestSilenceStatus(t *testing.T) {
	now := time.Now()
	since := now.Add(-45 * time.Minute).UTC().Format(timeFormat)
	for _, tc := range []struct {
		why    string
		step   int
		carded bool
		want   string
	}{
		{"person:admin", silenceNone, false, "idle"},
		{"person:admin", silenceNone, true, "needs_person"},
		{"unknown", silenceNone, false, "idle"},
		{"ci", silenceNone, false, "idle"},
		{"timer:" + now.Format(time.RFC3339), silenceNone, false, "idle"},
		{"building", silenceNone, false, "idle"},
		{"", silenceNone, false, "idle"},
		{"", silenceHandedToMain, false, "idle"},
		{"unknown", silenceHandedToMain, false, "idle"},
	} {
		row := statusRowOf("w", []Task{{ID: "a", Title: "A", State: "stopped", Why: tc.why,
			Events: []TaskEvent{{At: now, Text: silenceTell}}}}, now, false, map[string]bool{"a": tc.carded},
			map[string]silenceSpell{"a": {since: since, step: tc.step}})
		item := "Stopped: A"
		if tc.why != "" {
			item += " (" + tc.why + ")"
		} else if tc.step == silenceHandedToMain {
			item += " (" + silenceTell + ")"
		}
		if row.Health != tc.want || row.Item != item || !row.stopped {
			t.Errorf("why %q, step %d: got %+v, want %s: %s", tc.why, tc.step, row, tc.want, item)
		}
	}
}
