package frontdesk

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWantIssue(t *testing.T) {
	open := issueLink{task: "issue-m-1"}
	closed := issueLink{task: "issue-m-1", closed: "done", statusLine: "not reproducible"}
	pr := func(n int, state, step string) prRow {
		return prRow{Repo: cloudRepo, Number: n, State: state, Step: step}
	}
	for _, c := range []struct {
		name string
		l    issueLink
		prs  []prRow
		want issueWant
	}{
		{"started", open, nil, issueWant{Status: "in_progress"}},
		{"PR open", open, []prRow{pr(5, "open", "building")}, issueWant{Status: "in_review"}},
		{"on staging", open, []prRow{pr(5, "merged", "testing")}, issueWant{Status: "in_review"}},
		{"one of two live", open, []prRow{pr(5, "merged", "deployed"), pr(6, "merged", "testing")}, issueWant{Status: "in_review"}},
		{"live, a PR still open", closed, []prRow{pr(5, "merged", "deployed"), pr(6, "open", "building")}, issueWant{Status: "in_review"}},
		{"every PR live, task still working", open, []prRow{pr(6, "merged", "deployed"), pr(5, "merged", "deployed")}, issueWant{Status: "in_review"}},
		{"every PR live, task closed", closed, []prRow{pr(6, "merged", "deployed"), pr(5, "merged", "deployed"), pr(9, "closed", "building")},
			issueWant{Status: "done", Ref: "https://github.com/" + cloudRepo + "/pull/6"}},
		{"closed, no fix", closed, nil, issueWant{Status: "todo", Note: "not reproducible"}},
		{"closed, draft handed on", closed, []prRow{pr(5, "open", "building")}, issueWant{Status: "in_review"}},
		{"closed, PR closed unmerged", closed, []prRow{pr(5, "closed", "building")}, issueWant{Status: "todo", Note: "not reproducible"}},
	} {
		if got := wantIssue(c.l, c.prs); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

type fakeIssues struct {
	state  map[string]string
	notes  map[string]openIssue // the note and link of an issue that has them
	reads  int
	sets   []string
	fail   bool
	stages map[string]string
}

func (f *fakeIssues) switches(context.Context) (map[string]string, error) { return f.stages, nil }

func (f *fakeIssues) states(context.Context) (map[string]openIssue, error) {
	f.reads++
	out := map[string]openIssue{}
	for id, state := range f.state {
		i := f.notes[id]
		i.ID, i.State = id, state
		out[id] = i
	}
	return out, nil
}

func (f *fakeIssues) setState(_ context.Context, id string, w issueWant) error {
	if f.fail {
		return fmt.Errorf("503")
	}
	f.sets = append(f.sets, id+" "+w.Status+" "+w.Ref+" "+w.Note)
	f.state[id] = w.Status
	return nil
}

func TestIssueSync(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	for _, id := range []string{"issue-m-1", "issue-f-2", "issue-m-3", "issue-m-4", "issue-m-5", "issue-m-6", "issue-m-8", "linked", "issue-status-sync", "plain"} {
		if err := s.update(ctx, id, newTask(id), &TaskEvent{Text: "started"}, ""); err != nil {
			t.Fatal(err)
		}
	}
	link := func(task string, n int, state, step string) {
		t.Helper()
		if _, err := s.linkPR(ctx, task, cloudRepo, n); err != nil {
			t.Fatal(err)
		}
		if err := s.savePR(ctx, prRow{Repo: cloudRepo, Number: n, State: state, Step: step}); err != nil {
			t.Fatal(err)
		}
	}
	link("issue-f-2", 20, "open", "building")
	link("issue-m-3", 30, "merged", "deployed")
	for _, id := range []string{"issue-m-3", "issue-m-4", "issue-m-8"} {
		if err := s.update(ctx, id, func(t *Task) { t.StatusLine = "fixed elsewhere" }, &TaskEvent{Text: "done", Kind: eventDone}, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.setIssueLink(ctx, "linked", "m:7"); err != nil {
		t.Fatal(err)
	}
	if err := s.setIssueLink(ctx, "linked", "m:x"); err == nil {
		t.Fatal("a bad issue link was kept")
	}
	api := &fakeIssues{state: map[string]string{"m:1": "todo", "f:2": "in_progress", "m:3": "in_review", "m:4": "in_progress", "m:6": "done", "m:7": "backlog", "m:8": "in_review"}}
	y := &issueSyncer{st: s, api: api}
	if err := y.sync(ctx); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"m:1 in_progress  ": true, "f:2 in_review  ": true, "m:3 done https://github.com/" + cloudRepo + "/pull/30 ": true,
		"m:4 todo  fixed elsewhere": true, "m:7 in_progress  ": true}
	if len(api.sets) != len(want) {
		t.Fatalf("sets %q", api.sets)
	}
	for _, got := range api.sets {
		if !want[got] {
			t.Errorf("unexpected or repeated set %q", got)
		}
		delete(want, got)
	}
	// never moved back from done, nor from an in review set by hand (a draft handed on); m:5 does not exist and is skipped
	if api.state["m:6"] != "done" || api.state["m:8"] != "in_review" {
		t.Errorf("m:6 is %s, m:8 is %s", api.state["m:6"], api.state["m:8"])
	}

	api.sets = nil
	if err := y.sync(ctx); err != nil || len(api.sets) != 0 {
		t.Fatalf("unchanged sync: sets %q err %v", api.sets, err)
	}

	link("issue-m-1", 10, "open", "building")
	api.fail = true
	if err := y.sync(ctx); err == nil {
		t.Fatal("a failed set was not reported")
	}
	api.fail = false
	if err := y.sync(ctx); err != nil || len(api.sets) != 1 || api.sets[0] != "m:1 in_review  " {
		t.Fatalf("after a PR opened: sets %q err %v", api.sets, err)
	}
}

func TestTaskIssueLinkFlag(t *testing.T) {
	s := testStore(t)
	sock := filepath.Join(t.TempDir(), "admin.sock")
	startTestAdmin(t, sock, adminHandler(adminTestKey, s, newTracker(s, nil, "", ""), nil, nil, nil))
	var out bytes.Buffer
	if err := runTaskCommand(sock, []string{"fix-login", "-title", "Fix login", "-issue-link", "f:1929"}, &out); err != nil {
		t.Fatal(err)
	}
	if err := runTaskCommand(sock, []string{"fix-login", "-issue-link", "1929"}, &out); err == nil {
		t.Fatal("a bad issue link was accepted")
	}
	links, err := s.issueLinks(context.Background())
	if err != nil || len(links) != 1 || links[0].issue != "f:1929" {
		t.Fatalf("links %+v %v", links, err)
	}
	if err := runTaskCommand(sock, []string{"fix-login", "-issue-link", ""}, &out); err != nil {
		t.Fatal(err)
	}
	if links, _ := s.issueLinks(context.Background()); len(links) != 0 {
		t.Fatalf("link not removed: %+v", links)
	}
}

func TestIssueSyncSharedAliasAndNote(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	for _, id := range []string{"issue-m-1", "second", "actual", "issue-m-3", "issue-m-4", "issue-m-5"} {
		if err := s.update(ctx, id, newTask(id), &TaskEvent{Text: "started"}, ""); err != nil {
			t.Fatal(err)
		}
	}
	link := func(task string, n int, state, step string) {
		t.Helper()
		if _, err := s.linkPR(ctx, task, cloudRepo, n); err != nil {
			t.Fatal(err)
		}
		if err := s.savePR(ctx, prRow{Repo: cloudRepo, Number: n, State: state, Step: step}); err != nil {
			t.Fatal(err)
		}
	}
	// m:1 has two tasks: one live, one with a PR still open, so it is in review, not done
	link("issue-m-1", 10, "merged", "deployed")
	link("second", 11, "open", "building")
	if err := s.setIssueLink(ctx, "second", "m:1"); err != nil {
		t.Fatal(err)
	}
	// actual works on m:2 through an alias
	if _, err := s.writer.ExecContext(ctx, "INSERT INTO aliases (alias, task_id) VALUES ('issue-m-2', 'actual')"); err != nil {
		t.Fatal(err)
	}
	// m:3 is already todo when its task closes without a fix: the note still goes on
	if err := s.update(ctx, "issue-m-3", func(t *Task) { t.StatusLine = "no repro" }, &TaskEvent{Text: "done", Kind: eventDone}, ""); err != nil {
		t.Fatal(err)
	}
	// m:4 and m:5 carry their worker's linked wait when the task closes: the issue goes todo, and the wait stays its note
	for _, id := range []string{"issue-m-4", "issue-m-5"} {
		if err := s.update(ctx, id, func(t *Task) { t.StatusLine = "Running a command to check" }, &TaskEvent{Text: "done", Kind: eventDone}, ""); err != nil {
			t.Fatal(err)
		}
	}
	wait := openIssue{StateNote: "Waits on Carol: pricing", StateRef: "https://github.com/your-org/cloud/pull/1"}
	api := &fakeIssues{state: map[string]string{"m:1": "in_progress", "m:2": "todo", "m:3": "todo", "m:4": "todo", "m:5": "in_progress"},
		notes: map[string]openIssue{"m:4": wait, "m:5": wait}}
	y := &issueSyncer{st: s, api: api}
	if err := y.sync(ctx); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"m:1 in_review  ": true, "m:2 in_progress  ": true, "m:3 todo  no repro": true, "m:5 todo  ": true}
	if len(api.sets) != len(want) {
		t.Fatalf("sets %q", api.sets)
	}
	for _, got := range api.sets {
		if !want[got] {
			t.Errorf("unexpected or repeated set %q", got)
		}
		delete(want, got)
	}
	// both PRs live: still in review while a task works on; done with the newest PR once both are closed
	if err := s.savePR(ctx, prRow{Repo: cloudRepo, Number: 11, State: "merged", Step: "deployed"}); err != nil {
		t.Fatal(err)
	}
	api.sets = nil
	if err := s.update(ctx, "issue-m-1", nil, &TaskEvent{Text: "done", Kind: eventDone}, ""); err != nil {
		t.Fatal(err)
	}
	if err := y.sync(ctx); err != nil || len(api.sets) != 0 {
		t.Fatalf("one task still open: %q %v", api.sets, err)
	}
	if err := s.update(ctx, "second", nil, &TaskEvent{Text: "done", Kind: eventDone}, ""); err != nil {
		t.Fatal(err)
	}
	if err := y.sync(ctx); err != nil || len(api.sets) != 1 || api.sets[0] != "m:1 done https://github.com/"+cloudRepo+"/pull/11 " {
		t.Fatalf("both live: %q %v", api.sets, err)
	}
}

func TestIssueSyncSkipsAReusedTasksEarlierPRs(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	if err := s.update(ctx, "alert-db", newTask("alert-db"), &TaskEvent{Text: "started"}, ""); err != nil {
		t.Fatal(err)
	}
	set := func(n int, state, step string) {
		t.Helper()
		if _, err := s.linkPR(ctx, "alert-db", cloudRepo, n); err != nil {
			t.Fatal(err)
		}
		if err := s.savePR(ctx, prRow{Repo: cloudRepo, Number: n, State: state, Step: step}); err != nil {
			t.Fatal(err)
		}
	}
	deploy := func(n int) { t.Helper(); set(n, "merged", "deployed") }
	// the task's earlier work before it takes m:9: a draft still open, then a fix already live
	set(39, "open", "building")
	deploy(40)
	if err := s.setIssueLink(ctx, "alert-db", "m:9"); err != nil {
		t.Fatal(err)
	}
	set(39, "closed", "building")
	if err := s.update(ctx, "alert-db", func(t *Task) { t.StatusLine = "no fix needed" }, &TaskEvent{Text: "done", Kind: eventDone}, ""); err != nil {
		t.Fatal(err)
	}
	api := &fakeIssues{state: map[string]string{"m:9": "in_progress"}}
	y := &issueSyncer{st: s, api: api}
	if err := y.sync(ctx); err != nil || fmt.Sprint(api.sets) != "[m:9 todo  no fix needed]" {
		t.Fatalf("earlier PR counted: sets %q err %v", api.sets, err)
	}
	// linking the same issue again keeps the PRs made for it
	deploy(41)
	if err := s.setIssueLink(ctx, "alert-db", "m:9"); err != nil {
		t.Fatal(err)
	}
	api.sets = nil
	if err := y.sync(ctx); err != nil || fmt.Sprint(api.sets) != "[m:9 done https://github.com/"+cloudRepo+"/pull/41 ]" {
		t.Fatalf("after its own PR: sets %q err %v", api.sets, err)
	}
}

func TestIssueForward(t *testing.T) {
	for _, c := range []struct {
		state string
		w     issueWant
		wrote string
		ok    bool
	}{
		{"todo", issueWant{Status: "in_progress"}, "", true},
		{"backlog", issueWant{Status: "in_progress"}, "", true},
		{"in_review", issueWant{Status: "in_progress"}, "", false},
		{"in_review", issueWant{Status: "todo", Note: "closed"}, "", false},
		{"in_progress", issueWant{Status: "todo", Note: "closed"}, "", true},
		{"todo", issueWant{Status: "todo", Note: "closed"}, "", true},
		{"todo", issueWant{Status: "todo"}, "", false},
		{"backlog", issueWant{Status: "todo"}, "", false},
		{"backlog", issueWant{Status: "todo", Note: "closed"}, "", true},
		{"in_review", issueWant{Status: "in_review"}, "", false},
		{"in_review", issueWant{Status: "done", Ref: "x"}, "", true},
		{"done", issueWant{Status: "in_progress"}, "", false},
		{"canceled", issueWant{Status: "done"}, "", false},
		{"duplicate", issueWant{Status: "in_review"}, "", false},
		{"in_review", issueWant{Status: "todo", Note: "closed"}, "in_review", true}, // the sync's own in review, for a draft closed unmerged
		{"in_review", issueWant{Status: "in_progress"}, "in_review", true},
		{"in_review", issueWant{Status: "in_review"}, "in_review", false},
		{"done", issueWant{Status: "in_review"}, "done", true},
		{"done", issueWant{Status: "in_review"}, "", true}, // an early done set by hand
		{"done", issueWant{Status: "todo", Note: "closed"}, "", false},
		{"in_progress", issueWant{Status: "in_progress", Note: "Waits on Alice"}, "", true}, // a wait note on an issue set in progress by hand
		{"in_progress", issueWant{Status: "in_progress"}, "", false},                        // a note set by hand stays
		{"in_progress", issueWant{Status: "in_progress"}, "in_progress", true},              // the sync clears its own wait note
	} {
		if got := issueMayMove(c.state, c.w, c.wrote); got != c.ok {
			t.Errorf("%s to %+v: %v", c.state, c.w, got)
		}
	}
}

func TestIssueSyncRestartAndAbandonedDraft(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	if err := s.update(ctx, "issue-m-1", newTask("x"), &TaskEvent{Text: "started"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.linkPR(ctx, "issue-m-1", cloudRepo, 10); err != nil {
		t.Fatal(err)
	}
	if err := s.update(ctx, "issue-m-1", func(t *Task) { t.StatusLine = "handed on" }, &TaskEvent{Text: "done", Kind: eventDone}, ""); err != nil {
		t.Fatal(err)
	}
	api := &fakeIssues{state: map[string]string{"m:1": "in_progress"}}
	if err := (&issueSyncer{st: s, api: api}).sync(ctx); err != nil || len(api.sets) != 1 || api.sets[0] != "m:1 in_review  " {
		t.Fatalf("draft handed on: %q %v", api.sets, err)
	}
	api.sets = nil
	if err := (&issueSyncer{st: s, api: api}).sync(ctx); err != nil || len(api.sets) != 0 {
		t.Fatalf("after a restart: sets %q %v", api.sets, err)
	}
	// the draft is closed unmerged: the sync set in review itself, so it may take the issue back to todo
	if err := s.savePR(ctx, prRow{Repo: cloudRepo, Number: 10, State: "closed", Step: "building"}); err != nil {
		t.Fatal(err)
	}
	if err := (&issueSyncer{st: s, api: api}).sync(ctx); err != nil || len(api.sets) != 1 || api.sets[0] != "m:1 todo  handed on" {
		t.Fatalf("draft closed unmerged: %q %v", api.sets, err)
	}
}

// A task's declared wait shows on its in-progress issue while the wait lasts, and an empty note clears it after.
func TestIssueSyncWaitNote(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	if err := s.update(ctx, "issue-m-1", newTask("x"), &TaskEvent{Text: "started"}, ""); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Hour)
	if err := s.setWait(ctx, "issue-m-1", until, "Alice's answer on the price"); err != nil {
		t.Fatal(err)
	}
	api := &fakeIssues{state: map[string]string{"m:1": "todo"}}
	y := &issueSyncer{st: s, api: api}
	if err := y.sync(ctx); err != nil || fmt.Sprint(api.sets) != "[m:1 in_progress  Waits on Alice's answer on the price]" {
		t.Fatalf("waiting: %q %v", api.sets, err)
	}
	if err := s.setWait(ctx, "issue-m-1", time.Now().Add(-time.Minute), "Alice's answer on the price"); err != nil {
		t.Fatal(err)
	}
	api.sets = nil
	if err := y.sync(ctx); err != nil || fmt.Sprint(api.sets) != "[m:1 in_progress  ]" {
		t.Fatalf("wait over: %q %v", api.sets, err)
	}
}

// An early done and a live fix behind a switch not on for everyone both go back to in review, but a done set by hand
// on a fix behind an explicit-grant switch at internal stays.
func TestIssueSyncEarlyDone(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	for _, c := range []struct {
		task string
		pr   int
		step string
	}{{"issue-m-1", 10, "testing"}, {"issue-f-2", 20, "deployed"}, {"issue-m-3", 30, "deployed"}, {"issue-m-5", 50, "deployed"}, {"issue-m-6", 60, "deployed"}} {
		if err := s.update(ctx, c.task, newTask(c.task), &TaskEvent{Text: "done", Kind: eventDone}, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.linkPR(ctx, c.task, cloudRepo, c.pr); err != nil {
			t.Fatal(err)
		}
		if err := s.savePR(ctx, prRow{Repo: cloudRepo, Number: c.pr, State: "merged", Step: c.step}); err != nil {
			t.Fatal(err)
		}
	}
	api := &fakeIssues{state: map[string]string{"m:1": "done", "f:2": "in_review", "m:3": "in_review", "m:5": "done", "m:6": "in_progress"}}
	y := &issueSyncer{st: s, api: api}
	if err := y.sync(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"m:1 in_review  Set back from done: the sync keeps done once every linked PR is live.",
		"f:2 done https://github.com/" + cloudRepo + "/pull/20 ",
		"m:3 done https://github.com/" + cloudRepo + "/pull/30 ",
		"m:6 done https://github.com/" + cloudRepo + "/pull/60 ",
	}
	slices.Sort(api.sets)
	slices.Sort(want)
	if !slices.Equal(api.sets, want) {
		t.Fatalf("sets\n%q\nwant\n%q", api.sets, want)
	}
	// a done set by hand again while the fix still waits is set back once more, though the want is unchanged
	api.sets, api.state["m:1"] = nil, "done"
	if err := y.sync(ctx); err != nil || len(api.sets) != 1 || !strings.HasPrefix(api.sets[0], "m:1 in_review  Set back from done") {
		t.Fatalf("done set again by hand: %q %v", api.sets, err)
	}
	// a worker whose fix is live sets done while its task stays open (a customer reply, say): the sync keeps it
	if err := s.update(ctx, "issue-m-4", newTask("issue-m-4"), &TaskEvent{Text: "Waits on the customer reply card"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.linkPR(ctx, "issue-m-4", cloudRepo, 40); err != nil {
		t.Fatal(err)
	}
	if err := s.savePR(ctx, prRow{Repo: cloudRepo, Number: 40, State: "merged", Step: "deployed"}); err != nil {
		t.Fatal(err)
	}
	api.sets, api.state["m:4"] = nil, "done"
	if err := y.sync(ctx); err != nil || len(api.sets) != 0 {
		t.Fatalf("a live fix set done by its worker: %q %v", api.sets, err)
	}
	// a merged pull request in a repo whose deploys the tracker cannot see keeps a done set by hand, but never sets done
	if err := s.update(ctx, "issue-m-7", newTask("issue-m-7"), &TaskEvent{Text: "done", Kind: eventDone}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.linkPR(ctx, "issue-m-7", "your-org/infra", 70); err != nil {
		t.Fatal(err)
	}
	if err := s.savePR(ctx, prRow{Repo: "your-org/infra", Number: 70, State: "merged", Step: "testing"}); err != nil {
		t.Fatal(err)
	}
	api.sets, api.state["m:7"] = nil, "in_review"
	if err := y.sync(ctx); err != nil || len(api.sets) != 0 {
		t.Fatalf("unseen deploy set done by the sync: %q %v", api.sets, err)
	}
	api.state["m:7"] = "done"
	if err := y.sync(ctx); err != nil || len(api.sets) != 0 {
		t.Fatalf("unseen deploy set done by hand: %q %v", api.sets, err)
	}
}
