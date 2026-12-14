package frontdesk

import (
	"bytes"
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type deskViewFixture struct {
	t      *testing.T
	v      *deskView
	st     *store
	srv    *server
	chat   []Item // newest first, before filing and tidying
	writes []string
}

// newDeskViewFixture is desk lena.w with a main chat and the lena-task thread; moe-task lives on moe's desk.
func newDeskViewFixture(t *testing.T) *deskViewFixture {
	e, st := deskCards(t)
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, ist)
	f := &deskViewFixture{t: t, st: st, srv: e.srv}
	f.chat = []Item{
		{ID: "r5", Role: "front-desk", Sender: frontDesk, Task: "lena-task", Text: "[task: lena-task] [notify] Merged.", At: at.Add(9 * time.Minute)},
		{ID: "card", Role: "user", Sender: deskLinesSender, Task: "lena-task", Text: "card posted · lena-task · Check", At: at.Add(8 * time.Minute)},
		{ID: "r4", Role: "front-desk", Sender: frontDesk, Task: "lena-task", Text: "Building.", At: at.Add(7 * time.Minute)},
		{ID: "u3", Role: "user", Sender: "lena.w", Task: "lena-task", Text: "please fix the button", At: at.Add(6 * time.Minute)},
		{ID: "r2", Role: "front-desk", Sender: frontDesk, Task: "lena-task", Text: "Started.", At: at.Add(5 * time.Minute)},
		{ID: "m4", Role: "front-desk", Sender: frontDesk, Text: "Sure, looking.", At: at.Add(4 * time.Minute)},
		{ID: "m3", Role: "user", Sender: "lena.w", Text: "a long request about the export page " + strings.Repeat("words ", 40), At: at.Add(3 * time.Minute)},
		{ID: "m2", Role: "front-desk", Sender: frontDesk, Text: "Hi Lena.", At: at.Add(2 * time.Minute)},
		{ID: "m1", Role: "user", Sender: "lena.w", Text: "hi", At: at.Add(time.Minute)},
	}
	ctx := context.Background()
	f.v = &deskView{
		st: st,
		items: func(string) ([]Item, error) {
			x := &desk{id: "lena.w"}
			items := e.srv.withSays(ctx, x, append([]Item(nil), f.chat...))
			e.srv.resolveTasks(ctx, x, items)
			e.srv.applyFiled(ctx, x, items)
			e.srv.applyTidy(ctx, x, items)
			return items, nil
		},
		tasks: func() ([]taskView, error) {
			return []taskView{{ID: "lena-task", Title: "Fix the button", State: "running", Thread: "working", Asker: "lena.w"}, {ID: "lena-export", Title: "Export page", State: "running", Asker: "lena.w"}}, nil
		},
		write: func(id string, w taskWrite) error {
			s := id
			if w.Title != nil {
				s += " title=" + *w.Title
			}
			if w.Asker != nil {
				s += " asker=" + *w.Asker
				st.update(ctx, id, newTask(*w.Title), nil, "")
				if err := st.setAsker(ctx, id, *w.Asker); err != nil {
					t.Fatal(err)
				}
			}
			if w.State != nil {
				s += " state=" + *w.State
			}
			f.writes = append(f.writes, s)
			return nil
		},
		now: at.Add(10 * time.Minute),
	}
	return f
}

func (f *deskViewFixture) run(args ...string) (string, error) {
	var out bytes.Buffer
	f.v.out = &out
	err := f.v.run(context.Background(), args)
	return out.String(), err
}

func (f *deskViewFixture) must(args ...string) string {
	f.t.Helper()
	out, err := f.run(args...)
	if err != nil {
		f.t.Fatalf("%v: %v", args, err)
	}
	return out
}

func TestDeskViewReadsWhatThePageShows(t *testing.T) {
	f := newDeskViewFixture(t)
	main := f.must("lena.w")
	for _, want := range []string{
		"main chat (4 of 4 shown messages):",
		"1 09:01 lena.w: hi",
		"4 09:04 desk: Sure, looking.",
		"lena-task · needs-you · 3 repl · Fix the button · desk: Merged.", // its open cards make it wait on Lena
	} {
		if !strings.Contains(main, want) {
			t.Errorf("main view lacks %q:\n%s", want, main)
		}
	}
	if strings.Contains(main, "Building") {
		t.Errorf("main view shows another desk's or a thread's messages:\n%s", main)
	}
	if line := strings.Split(main, "\n")[3]; len([]rune(line)) > 110 {
		t.Errorf("a main-chat line is not one short line: %q", line)
	}
	thread := f.must("lena.w", "lena-task", "-n", "2")
	for _, want := range []string{
		"lena-task · needs-you · Fix the button · 1 updates",
		"thread (2 of 4 shown messages):",
		"3 09:07 desk: Building.",
		"5 09:09 desk: Merged.", // the opening tags dropped, as on the page; number 4 is the folded card line
	} {
		if !strings.Contains(thread, want) {
			t.Errorf("thread view lacks %q:\n%s", want, thread)
		}
	}
	if full := f.must("lena.w", "-full", "-n", "1", "lena-task"); !strings.Contains(full, "\n    Merged.") {
		t.Errorf("-full prints the whole message: %s", full)
	}
	for _, args := range [][]string{{}, {"lena.w", "moe-task"}, {"lena.w", "nope"}, {"lena.w", "-n", "0"}, {"lena.w", "-x"}, {"Bad Desk"}} {
		if _, err := f.run(args...); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}

// A view's numbers count from its oldest message, so a message arriving between the read and the edit changes nothing.
func TestDeskViewNumbersStayWhileMessagesArrive(t *testing.T) {
	f := newDeskViewFixture(t)
	if !strings.Contains(f.must("lena.w", "lena-task"), "3 09:07 desk: Building.") {
		t.Fatal("number 3 is not Building.")
	}
	f.chat = append([]Item{
		{ID: "r9", Role: "front-desk", Sender: frontDesk, Task: "lena-task", Text: "On it.", At: f.v.now.Add(time.Second)},
		{ID: "u9", Role: "user", Sender: "lena.w", Task: "lena-task", Text: "and one more", At: f.v.now},
	}, f.chat...)
	f.must("lena.w", "lena-task", "edit", "3", "Built and merged.")
	out := f.must("lena.w", "lena-task")
	if !strings.Contains(out, "3 09:07 desk (edited): Built and merged.") || !strings.Contains(out, "7 09:10 desk: On it.") {
		t.Fatalf("the edit missed its message:\n%s", out)
	}
	// hiding keeps the numbers too: the hidden reply keeps its place, folded under Earlier
	f.must("lena.w", "lena-task", "rm", "1")
	out = f.must("lena.w", "lena-task")
	if strings.Contains(out, "Started.") || !strings.Contains(out, "3 09:07") || !strings.Contains(out, "Earlier (2)") {
		t.Fatalf("rm shifted the numbers or kept the reply:\n%s", out)
	}
	if _, err := f.st.untidy(context.Background(), "lena.w", "r2"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.must("lena.w", "lena-task"), "Earlier (1)") {
		t.Fatal("undo did not bring the reply back")
	}
}

// edit and rm take only the desk's own replies in a thread of its own; every refusal changes nothing.
func TestDeskViewEditsOnlyItsOwnReplies(t *testing.T) {
	f := newDeskViewFixture(t)
	f.chat = append([]Item{{ID: "run", Role: "front-desk", Sender: frontDesk, Task: "lena-task", Running: true, At: f.v.now}}, f.chat...)
	ctx := context.Background()
	mark, files := f.st.tidyMark(ctx, "lena.w"), f.st.fileMark(ctx, "lena.w")
	for _, args := range [][]string{
		{"lena.w", "lena-task", "edit", "2", "I never said that"}, // the person's message
		{"lena.w", "lena-task", "rm", "2"},
		{"lena.w", "lena-task", "edit", "4", "x"}, // the service's card line
		{"lena.w", "lena-task", "rm", "6"},        // still being written
		{"lena.w", "lena-task", "rm", "3", "2"},   // all or nothing
		{"lena.w", "lena-task", "rm", "3", "r4"},
		{"lena.w", "lena-task", "rm", "99"},
		{"lena.w", "lena-task", "edit", "3", " "},
		{"lena.w", "lena-task", "edit", "3", strings.Repeat("x", maxTidyText+1)},
		{"lena.w", "edit", "4", "main chat"}, // the main chat shows every message as it came
		{"lena.w", "rm", "2"},
		{"lena.w", "title", "x"},
		{"lena.w", "done"},
		{"lena.w", "moe-task", "rm", "1"}, // another desk's thread
		{"lena.w", "mv", "1", "moe-task"},
		{"lena.w", "mv", "1", "nope"},
		{"lena.w", "new", "lena-task", "Taken", "3"},
		{"lena.w", "new", "Bad Id", "Title", "3"},
		{"lena.w", "new", "fresh", " ", "3"},
		{"lena.w", "new", "fresh", "Title", "9"},
	} {
		if out, err := f.run(args...); err == nil {
			t.Errorf("%v: no error: %s", args, out)
		}
	}
	if f.st.tidyMark(ctx, "lena.w") != mark || f.st.fileMark(ctx, "lena.w") != files || len(f.writes) != 0 {
		t.Fatalf("a refused edit changed something: %v", f.writes)
	}
}

// The main flow: a long request in the main chat becomes a task, the person's message moves into
// its thread unchanged, and an undo puts it back.
func TestDeskViewMovesTheRequestIntoANewTask(t *testing.T) {
	f := newDeskViewFixture(t)
	out := f.must("lena.w", "new", "lena-export", "Export page", "3")
	if !strings.Contains(out, "task lena-export created") || !strings.Contains(out, "m3 -> lena-export") {
		t.Fatal(out)
	}
	if want := "lena-export title=Export page asker=lena.w"; len(f.writes) != 1 || f.writes[0] != want {
		t.Fatalf("writes %v, want %q", f.writes, want)
	}
	main := f.must("lena.w")
	if strings.Contains(main, "3 09:03") || !strings.Contains(main, "lena-export · ") {
		t.Fatalf("the request is still in the main chat, or its thread is missing:\n%s", main)
	}
	thread := f.must("lena.w", "lena-export", "-full")
	if !strings.Contains(thread, "1 09:03 lena.w: \n    a long request about the export page words") {
		t.Fatalf("the person's words did not move unchanged:\n%s", thread)
	}
	// a reply moves too, and mv by id works as by number
	f.must("lena.w", "mv", "m4", "lena-export")
	if !strings.Contains(f.must("lena.w", "lena-export"), "2 09:04 desk: Sure, looking.") {
		t.Fatal("the reply did not move")
	}
	var buf bytes.Buffer
	if err := runFileCommand(context.Background(), f.st, []string{"-desk", "lena.w", "-undo", "m3", "m4"}, &buf, f.v.items); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.must("lena.w"), "3 09:03 lena.w: a long request") {
		t.Fatal("undo did not put the request back")
	}
}

func TestDeskViewTitlesAndFinishesItsThreads(t *testing.T) {
	f := newDeskViewFixture(t)
	if out := f.must("lena.w", "lena-task", "title", "Fix the export button"); !strings.Contains(out, `title 'Fix the button'`) {
		t.Errorf("title prints no undo: %s", out)
	}
	if out := f.must("lena.w", "lena-task", "done"); !strings.Contains(out, "undo: frontdesk-service task lena-task -state running") {
		t.Errorf("done prints no undo: %s", out)
	}
	tasks := f.v.tasks
	f.v.tasks = func() ([]taskView, error) { // the done task can't be done again: its undo would reopen it
		return []taskView{{ID: "lena-task", Title: "Fix the button", State: "done", Asker: "lena.w"}}, nil
	}
	if _, err := f.run("lena.w", "lena-task", "done"); err == nil {
		t.Error("done on a done task: no error")
	}
	f.v.tasks = tasks
	want := []string{"lena-task title=Fix the export button", "lena-task state=done"}
	if strings.Join(f.writes, "|") != strings.Join(want, "|") {
		t.Fatalf("writes %v, want %v", f.writes, want)
	}
}

// A create never takes over a task made since its check, by id or by alias (the admin socket refuses it).
func TestDeskViewCreateRefusesAnExistingTask(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	st.update(ctx, "moe-task", newTask("Moe's"), nil, "")
	if err := st.setAsker(ctx, "moe-task", "moe"); err != nil {
		t.Fatal(err)
	}
	h := adminHandler(adminTestKey, st, nil, nil, nil, nil)
	post := func(id, body string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/tasks/"+id, strings.NewReader(body)))
		return w.Code
	}
	if code := post("moe-task", `{"title":"Lena's","asker":"lena.w","create":true}`); code != 409 {
		t.Fatalf("create over an existing task: %d", code)
	}
	if asker, _ := st.askerOfStrict(ctx, "moe-task"); asker != "moe" {
		t.Fatalf("the refused create changed the asker to %q", asker)
	}
	if _, err := st.writer.Exec("INSERT INTO aliases (alias, task_id) VALUES ('moe-old', 'moe-task')"); err != nil {
		t.Fatal(err)
	}
	if code := post("moe-old", `{"title":"Lena's","asker":"lena.w","create":true}`); code != 409 {
		t.Fatalf("create over an alias: %d", code)
	}
	if asker, _ := st.askerOfStrict(ctx, "moe-task"); asker != "moe" {
		t.Fatalf("the refused create by alias changed the asker to %q", asker)
	}
	// a refused create leaves no task behind
	for id, body := range map[string]string{
		"no-title":  `{"asker":"lena.w","create":true}`,
		"blank":     `{"title":"  ","asker":"lena.w","create":true}`,
		"bad-asked": `{"title":"T","asker":"lena.w","asked":"yesterday","create":true}`,
		"bad-asker": `{"title":"T","asker":"Lena W","create":true}`,
		"bad-state": `{"title":"T","state":"paused","create":true}`,
	} {
		if code := post(id, body); code != 400 {
			t.Errorf("%s: %d", id, code)
		}
		if had, _ := st.taskIDStrict(ctx, id); had != "" {
			t.Errorf("%s: the refused create left task %s", id, had)
		}
	}
	// a create that also sets a state: stateEvent reads the missing task as a zero Task
	for _, state := range []string{"running", "done"} {
		id := "with-" + state
		if code := post(id, `{"title":"T","asker":"lena.w","state":"`+state+`","create":true}`); code != 200 {
			t.Fatalf("create with state %s: %d", state, code)
		}
		if task, err := st.task(ctx, id); err != nil || state == "done" && task.State != "done" {
			t.Errorf("create with state %s: %+v, %v", state, task, err)
		}
	}
	if code := post("fresh", `{"title":"Fresh","asker":"lena.w","create":true}`); code != 200 {
		t.Fatalf("create of a new task: %d", code)
	}
	if asker, _ := st.askerOfStrict(ctx, "fresh"); asker != "lena.w" {
		t.Fatalf("the new task's asker is %q", asker)
	}
}

// A multi-item rm or mv that fails part way changes nothing.
func TestDeskViewBatchesAreAllOrNothing(t *testing.T) {
	f := newDeskViewFixture(t)
	ctx := context.Background()
	for _, trig := range []string{
		`CREATE TRIGGER fail_tidy BEFORE INSERT ON thread_tidy WHEN NEW.item = 'r4' BEGIN SELECT RAISE(ABORT, 'boom'); END`,
		`CREATE TRIGGER fail_file BEFORE INSERT ON thread_files WHEN NEW.item = 'm2' BEGIN SELECT RAISE(ABORT, 'boom'); END`,
	} {
		if _, err := f.st.writer.ExecContext(ctx, trig); err != nil {
			t.Fatal(err)
		}
	}
	mark, files := f.st.tidyMark(ctx, "lena.w"), f.st.fileMark(ctx, "lena.w")
	if _, err := f.run("lena.w", "lena-task", "rm", "1", "3"); err == nil {
		t.Fatal("rm did not fail")
	}
	if _, err := f.run("lena.w", "mv", "1", "2", "lena-task"); err == nil {
		t.Fatal("mv did not fail")
	}
	// a new task whose move fails is cancelled again
	if _, err := f.run("lena.w", "new", "fresh", "Fresh", "2"); err == nil || !strings.Contains(err.Error(), "cancelled again") {
		t.Fatalf("new did not take its task back: %v", err)
	}
	if want := "fresh title=Fresh asker=lena.w|fresh state=cancelled"; strings.Join(f.writes, "|") != want {
		t.Fatalf("writes %v, want %s", f.writes, want)
	}
	if f.st.tidyMark(ctx, "lena.w") != mark || f.st.fileMark(ctx, "lena.w") != files {
		t.Fatal("a failed batch left part of its changes")
	}
}

// A queued message keeps its number when a later update joins its thread, and the main chat shows a service line filed
// into it, as the page does; a new task can't take a name the view reads as a verb.
func TestDeskViewNumbersByTimeAndShowsGeneralUpdates(t *testing.T) {
	f := newDeskViewFixture(t)
	at := f.v.now
	// the chat puts a queued message after later ones
	f.chat = append([]Item{{ID: "q", Role: "user", Sender: "lena.w", Task: "lena-task", Text: "queued ask", Queued: true, At: at}}, f.chat...)
	if !strings.Contains(f.must("lena.w", "lena-task"), "6 09:10 lena.w (queued): queued ask") {
		t.Fatal("q is not number 6")
	}
	f.chat = append([]Item{f.chat[0], {ID: "up", Role: "user", Sender: deskLinesSender, Task: "lena-task", Text: "worker waiting · lena-task · x", At: at.Add(time.Minute)}}, f.chat[1:]...)
	if !strings.Contains(f.must("lena.w", "lena-task"), "6 09:10 lena.w (queued): queued ask") {
		t.Fatal("a later update shifted q's number")
	}
	f.must("lena.w", "lena-task", "mv", "4", "general") // the card line
	if !strings.Contains(f.must("lena.w"), "5 09:08 service: card posted") {
		t.Fatalf("the main chat hides the service line filed into it:\n%s", f.must("lena.w"))
	}
	for _, id := range []string{"done", "mv", "general"} {
		if _, err := f.run("lena.w", "new", id, "A task", "1"); err == nil {
			t.Errorf("new %s: no error", id)
		}
	}
}

func TestDeskAdminVerbsAreNotViews(t *testing.T) {
	for _, args := range [][]string{{"add"}, {"schedule"}, {"progress"}, {"skill"}, {"remove"}} {
		if isDeskView(args) {
			t.Errorf("isDeskView(%q) = true, want the admin command", args)
		}
	}
	if !isDeskView([]string{"bob"}) {
		t.Error("isDeskView([bob]) = false, want a view")
	}
}
