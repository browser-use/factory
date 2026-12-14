package frontdesk

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type stallFixture struct {
	t      *testing.T
	w      *stallWatch
	st     *store
	now    time.Time
	nudges []string
	alerts []string
	pushes []notification
}

func newStallFixture(t *testing.T) *stallFixture {
	f := &stallFixture{t: t, st: testStore(t), now: time.Date(2026, 11, 5, 12, 0, 0, 0, ist)}
	wd := filepath.Join(t.TempDir(), "watchdog")
	os.WriteFile(wd, []byte(watchdogFixture), 0o644)
	f.w = &stallWatch{
		st: f.st, watchdog: wd, off: func() bool { return false },
		statePath: filepath.Join(t.TempDir(), "stuck.json"),
		spells:    map[string]stallSpell{},
		nudge: func(_ context.Context, session, text string) error {
			f.nudges = append(f.nudges, session)
			return nil
		},
		alert: func(text string) bool { f.alerts = append(f.alerts, text); return true },
		push:  func(_ context.Context, sent notification) error { f.pushes = append(f.pushes, sent); return nil },
	}
	f.st.clock = func() time.Time { return f.now }
	return f
}

func (f *stallFixture) task(id, session, state string) {
	f.st.update(context.Background(), id, func(x *Task) { newTask("Fix " + id)(x); x.Session = session }, nil, "")
	closeIf(f.st, id, state)
}

func (f *stallFixture) checkIssues(issues ...openIssue) {
	var batch stallBatch
	f.w.issues(issues, nil, nil, f.now, &batch)
	f.w.flush(context.Background(), batch)
}

func worker(name string, pid int) agent {
	return agent{ID: "id-" + name, Name: name, Kind: "background", State: "working", Status: "idle", PID: pid, SessionID: "sess-" + name}
}

func (f *stallFixture) counts() [3]int {
	return [3]int{len(f.nudges), len(f.alerts), len(f.pushes)}
}

func stallReplies(t *testing.T, st *store) []Item {
	t.Helper()
	replies, err := st.says(context.Background(), primaryAdminLogin)
	if err != nil {
		t.Fatal(err)
	}
	return replies
}

func TestStallBacklogBatch(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		issues  int
		restart bool
	}{
		{"forty issues", 40, false}, {"single issue", 1, false}, {"restart mid-ladder", 40, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newStallFixture(t)
			ctx := context.Background()
			f.now = forceFrom.Add(time.Hour)
			var issues []openIssue
			for index := range scenario.issues {
				issues = append(issues, openIssue{ID: fmt.Sprintf("m:%02d", index), State: "todo", Title: "Fix an issue"})
			}
			start := f.now.Add(72 * time.Hour)
			for replay := range 2 {
				for _, step := range []struct{ minute, alerts, reports int }{
					{0, 0, 0}, {10, 0, 0}, {19, 0, 0}, {20, 1, 0}, {29, 1, 0}, {30, 1, 1},
				} {
					f.now = start.Add(time.Duration(step.minute) * time.Minute)
					if scenario.restart && replay == 0 && step.minute == 29 {
						f.w.spells = nil
						f.w.load()
					}
					f.checkIssues(issues...)
					want := [3]int{0, step.alerts, step.reports}
					if replay > 0 {
						want = [3]int{0, 1, 1}
					}
					if got, replies := f.counts(), stallReplies(t, f.st); got != want || len(replies) != want[2] {
						t.Fatalf("replay %d at +%dm: actions %v, replies %d; want %v", replay, step.minute, got, len(replies), want)
					}
				}
			}
			items := stallReplies(t, f.st)
			report := items[0]
			wantThread := stallsThread
			if task, err := f.st.task(ctx, stallsThread); err != nil || task.Title != "Stalled work" || task.Asker != primaryAdminLogin {
				t.Fatalf("stalls task: %+v, %v", task, err)
			}
			wantURL := "/factory?task=" + wantThread
			if report.Task != wantThread || !report.Said || report.Role != "front-desk" ||
				f.pushes[0].Task != wantThread || f.pushes[0].URL != wantURL {
				t.Fatalf("report %+v, push %+v; want a desk reply in %q and URL %q", report, f.pushes[0], wantThread, wantURL)
			}
			if lines := f.st.inbox(ctx, primaryAdminLogin); len(lines) != 0 {
				t.Fatalf("report also posted as an inbox line: %+v", lines)
			}
			for _, issue := range issues {
				id := issue.ID
				if !strings.Contains(f.alerts[0], id) || !strings.Contains(report.Text, id) {
					t.Errorf("missing %s in the alert or report", id)
				}
				if spell := f.w.spell("issue:" + id); !spell.Since.Equal(start) {
					t.Errorf("%s since %s, want %s", id, spell.Since, start)
				}
			}
			f.checkReportRemoveAndUndo(report)
		})
	}
}

func (f *stallFixture) checkReportRemoveAndUndo(report Item) {
	f.t.Helper()
	ctx := context.Background()
	srv := &server{cfg: config{store: f.st}}
	items := func(deskID string) ([]Item, error) {
		desk := &desk{id: deskID}
		chat := srv.withSays(ctx, desk, nil)
		srv.resolveTasks(ctx, desk, chat)
		srv.applyTidy(ctx, desk, chat)
		return chat, nil
	}
	var out bytes.Buffer
	view := &deskView{st: f.st, items: items, out: &out, now: f.now}
	if err := view.run(ctx, []string{primaryAdminLogin, report.Task, "rm", report.ID}); err != nil {
		f.t.Fatal(err)
	}
	if chat, _ := items(primaryAdminLogin); len(chat) != 1 || onPage(chat[0]) || !chat[0].Hidden || chat[0].Text != report.Text {
		f.t.Fatalf("report not hidden unchanged: %+v", chat)
	}
	if err := runTidyCommand(ctx, f.st, []string{"-desk", primaryAdminLogin, "-undo", report.ID}, &out, items, f.now); err != nil {
		f.t.Fatal(err)
	}
	if chat, _ := items(primaryAdminLogin); len(chat) != 1 || !onPage(chat[0]) || chat[0].Text != report.Text {
		f.t.Fatalf("report not restored: %+v", chat)
	}
}

func TestStallReportReplayKeepsOriginalReply(t *testing.T) {
	f := newStallFixture(t)
	ctx := context.Background()
	note := notification{Login: primaryAdminLogin, Task: stallsThread, Tag: "spell", Title: "Stalled"}
	if !f.w.report(ctx, note, "Original report", f.now) || !f.w.report(ctx, note, "Retried report", f.now.Add(time.Minute)) {
		t.Fatal("posting report failed")
	}
	if replies := stallReplies(t, f.st); len(replies) != 1 || replies[0].Text != "**Stalled**\nOriginal report" || !replies[0].At.Equal(f.now) {
		t.Fatalf("retry changed or duplicated the reply: %+v", replies)
	}
}

func TestStallBatchPersistsBeforeSending(t *testing.T) {
	f := newStallFixture(t)
	issues := []openIssue{{ID: "m:1", State: "todo"}, {ID: "m:2", State: "todo"}}
	start := f.now
	f.checkIssues(issues...)
	statePath := f.w.statePath
	badPath := filepath.Join(statePath, "stuck.json")
	reload := func() {
		f.w.spells = nil
		f.w.load()
	}
	checkSaved := func(stamp func(stallSpell) time.Time) {
		t.Helper()
		restarted := &stallWatch{statePath: statePath}
		restarted.load()
		for _, issue := range issues {
			if got := stamp(restarted.spell("issue:" + issue.ID)); !got.Equal(f.now) {
				t.Errorf("%s not recorded before delivery: %s", issue.ID, got)
			}
		}
	}
	alert, push := f.w.alert, f.w.push
	f.w.alert = func(text string) bool {
		checkSaved(func(spell stallSpell) time.Time { return spell.Alerted })
		return alert(text)
	}
	f.w.push = func(ctx context.Context, note notification) error {
		checkSaved(func(spell stallSpell) time.Time { return spell.Pushed })
		return push(ctx, note)
	}
	for _, step := range []struct {
		minute       int
		want, before [3]int
	}{
		{20, [3]int{0, 1, 0}, [3]int{}},
		{30, [3]int{0, 1, 1}, [3]int{0, 1, 0}},
	} {
		f.now = start.Add(time.Duration(step.minute) * time.Minute)
		f.w.statePath = badPath
		f.checkIssues(issues...)
		if got := f.counts(); got != step.before || len(stallReplies(t, f.st)) != step.before[2] {
			t.Fatalf("sent despite failed state write: %v", got)
		}
		f.w.statePath = statePath
		reload()
		f.checkIssues(issues...)
		reload()
		f.checkIssues(issues...)
		if got := f.counts(); got != step.want || len(stallReplies(t, f.st)) != step.want[2] {
			t.Fatalf("delivery after restart: %v, want %v", got, step.want)
		}
	}
}

func TestStallBatchRetriesFailedWrites(t *testing.T) {
	f := newStallFixture(t)
	ctx := context.Background()
	issues := []openIssue{{ID: "m:1", State: "todo"}, {ID: "m:2", State: "todo"}}
	start := f.now
	alert := f.w.alert
	f.w.alert = func(string) bool { return false }
	if _, err := f.st.writer.ExecContext(ctx, `CREATE TRIGGER fail_report BEFORE INSERT ON desk_says BEGIN SELECT RAISE(FAIL, 'report unavailable'); END;`); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ minute, alerts, reports int }{
		{0, 0, 0}, {20, 0, 0}, {21, 1, 0}, {30, 1, 0}, {31, 1, 1}, {35, 1, 1},
	} {
		f.now = start.Add(time.Duration(step.minute) * time.Minute)
		switch step.minute {
		case 21:
			f.w.alert = alert
		case 31:
			if _, err := f.st.writer.ExecContext(ctx, `DROP TRIGGER fail_report`); err != nil {
				t.Fatal(err)
			}
		}
		f.checkIssues(issues...)
		if got, want := f.counts(), ([3]int{0, step.alerts, step.reports}); got != want {
			t.Fatalf("+%dm: actions %v, want %v", step.minute, got, want)
		}
		for _, issue := range issues {
			spell := f.w.spell("issue:" + issue.ID)
			if spell.Alerted.IsZero() != (step.alerts == 0) || spell.Pushed.IsZero() != (step.reports == 0) {
				t.Errorf("+%dm: %s recorded wrong delivery state: %+v", step.minute, issue.ID, spell)
			}
		}
		if step.minute == 20 || step.minute == 30 {
			f.w.spells = nil
			f.w.load()
		}
	}
}

func TestFYIWithoutATaskStillPushesIntoItsNamedThread(t *testing.T) {
	asker, server, push, _, _ := askFixture(t)
	// critical, the one kind of report that still reaches Admin's devices (primaryAdminHears)
	if err := asker.ask([]string{"--fyi", "--critical", "--task", "request-abc", "--title", "Codex is stalled", "request-abc", "No reply."}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-push.got:
	case <-time.After(2 * time.Second):
		t.Fatal("no push for a report without a task row")
	}
	ctx := context.Background()
	items := server.threadedItems(ctx, server.desks.layout(primaryAdminLogin, true), nil, false, false)
	if thread := chatView(items, "request-abc"); len(thread) != 1 || !strings.Contains(thread[0].Text, "No reply.") {
		t.Fatalf("thread %+v", thread)
	}
}
