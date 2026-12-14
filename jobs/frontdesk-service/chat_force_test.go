package frontdesk

import (
	"context"
	"strings"
	"testing"
	"time"
)

// An answered message and its reply move into a thread.
func TestEveryReplyGoesIntoAThread(t *testing.T) {
	e, st := deskCards(t)
	ctx := context.Background()
	lena := &desk{id: "lena.w"}
	at := forceFrom.Add(time.Hour)
	question := Item{ID: "m", Role: "user", Sender: "lena", At: at, Text: "What's the state of the gallery exports?"}
	reply := func(text string, tagged string) Item {
		return Item{ID: "r", Role: "front-desk", Sender: "front-desk", At: at.Add(time.Minute), Text: text, Task: tagged, tagged: tagged != "", asked: []string{"m"}}
	}
	place := func(items ...Item) map[string]string {
		e.srv.placeItems(ctx, lena, items)
		got := map[string]string{}
		for _, it := range items {
			got[it.ID] = it.Task
		}
		return got
	}
	tasks := func() int {
		var n int
		if err := st.db.QueryRow("SELECT COUNT(*) FROM tasks").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := tasks()

	// still thinking: the question waits in the main chat
	running := reply("", "")
	running.Running = true
	if got := place(question, running); got["m"] != "" || tasks() != before {
		t.Fatalf("a turn with no words yet moved the question: %v", got)
	}
	// a quiet reply files nothing
	if got := place(reply("[quiet]\nnothing new", ""), question); got["m"] != "" || got["r"] != "" || tasks() != before {
		t.Fatalf("a quiet reply moved: %v", got)
	}

	// an untagged answer: a new thread named from the question, with the question and the answer
	got := place(reply("They're fixed.", ""), question)
	id := autoThreadID("lena.w", question)
	if got["m"] != id || got["r"] != id || tasks() != before+1 {
		t.Fatalf("untagged answer: %v, want both in %s (%d tasks, had %d)", got, id, tasks(), before)
	}
	task, err := st.task(ctx, id)
	if err != nil || task.Title != question.Text || task.State != "done" || st.askerOf(ctx, id) != "lena.w" {
		t.Fatalf("new thread's task: %+v, %v, asker %q", task, err, st.askerOf(ctx, id))
	}
	if on, _ := taskOnDesk(ctx, st, id, "lena.w"); on != id {
		t.Fatal("the new thread is not on the desk")
	}
	if got := place(reply("They're fixed.", ""), question); got["m"] != id || tasks() != before+1 {
		t.Fatalf("a second read: %v, %d tasks", got, tasks())
	}
	// moved back to General by the desk: it stays there, with its answer
	if err := st.fileItems(ctx, "lena.w", []string{"m"}, ""); err != nil {
		t.Fatal(err)
	}
	if got := place(reply("They're fixed.", ""), question); got["m"] != "" || got["r"] != "" || tasks() != before+1 {
		t.Fatalf("after the undo: %v", got)
	}
}

// A tagged answer takes the question into the tagged thread; a tag naming another desk's task gives that task a thread
// here and takes both there.
func TestATaggedAnswerTakesTheQuestionAlong(t *testing.T) {
	for _, c := range []struct{ name, tag string }{{"own task", "lena-task"}, {"another desk's task", "moe-task"}} {
		e, _ := deskCards(t)
		at := forceFrom.Add(time.Hour)
		items := []Item{
			{ID: "r", Role: "front-desk", At: at.Add(time.Minute), Text: "Passed on.", Task: c.tag, tagged: true, asked: []string{"m"}},
			{ID: "m", Role: "user", Sender: "lena", At: at, Text: "Any news?"},
		}
		e.srv.placeItems(context.Background(), &desk{id: "lena.w"}, items)
		if items[0].Task != c.tag || items[1].Task != c.tag {
			t.Errorf("%s: reply in %q, question in %q", c.name, items[0].Task, items[1].Task)
		}
	}
}

// A card line or a worker's message that reached a person's turn never takes it into its thread; the
// person's question gets its own. A turn no person started joins the person's newest thread; history stays as it was.
func TestOtherRepliesJoinThePersonsLastThread(t *testing.T) {
	e, _ := deskCards(t)
	ctx := context.Background()
	lena := &desk{id: "lena.w"}
	at := forceFrom.Add(time.Hour)
	card := Item{ID: "c", Role: "user", Sender: deskLinesSender, At: at, Task: "lena-task", Text: "card answered · lena-task · ..."}
	question := Item{ID: "m", Role: "user", Sender: "lena", At: at, Text: "Make me a list of the sample drawings."}
	items := []Item{
		{ID: "r", Role: "front-desk", At: at.Add(time.Minute), Text: "Here is the list.", asked: []string{"m", "c"}},
		card, question,
	}
	e.srv.placeItems(ctx, lena, items)
	if id := autoThreadID("lena.w", question); items[0].Task != id || items[2].Task != id {
		t.Errorf("a card line took the person's turn: reply %q, question %q", items[0].Task, items[2].Task)
	}

	factoryMain := []Received{{Kind: "message", Name: "Factory main"}}
	items = []Item{
		{ID: "q", Role: "front-desk", At: at.Add(3 * time.Minute), Text: "checked", Quiet: true},
		{ID: "f", Role: "front-desk", At: at.Add(2 * time.Minute), Text: "Factory main says it shipped.", Received: factoryMain},
		{ID: "t", Role: "user", Sender: "lena", At: at.Add(time.Minute), Text: "go", Task: "lena-task"},
		{ID: "old", Role: "front-desk", At: forceFrom.Add(-time.Hour), Text: "From before.", Received: factoryMain},
		{ID: "o", Role: "user", Sender: "lena", At: forceFrom.Add(-2 * time.Hour), Text: "go", Task: "lena-task"},
	}
	e.srv.placeItems(ctx, lena, items)
	for id, want := range map[string]string{"q": "", "f": "lena-task", "old": ""} {
		for _, it := range items {
			if it.ID == id && it.Task != want {
				t.Errorf("%s: in %q, want %q", id, it.Task, want)
			}
		}
	}
}

func TestAutoThreadID(t *testing.T) {
	for text, want := range map[string]string{
		"What's the state of the gallery exports?": "what-s-the-state-",
		"🙂":         "chat-",
		"Fix that.": "fix-that-",
		"supercalifragilisticexpialidocious-and-more-words-here": "supercalifragilisticexpialidocious-and-",
	} {
		got := autoThreadID("bob", Item{ID: "msg_1", Text: text})
		if len(got) != len(want)+12 || got[:len(want)] != want || !newTaskID.MatchString(got) {
			t.Errorf("%q -> %q, want %q + 12 hex", text, got, want)
		}
	}
	if autoThreadID("bob", Item{ID: "a", Text: "x"}) == autoThreadID("bob", Item{ID: "b", Text: "x"}) {
		t.Error("two messages, one id")
	}
}

// Codex review: a turn split by a worker's line gathers a second message in its later reply; both are filed. A reply
// still being written with a whole tag for another desk's task takes the question there at once, never into a new thread.
func TestSplitAndRunningTurns(t *testing.T) {
	e, _ := deskCards(t)
	ctx := context.Background()
	at := forceFrom.Add(time.Hour)
	items := []Item{
		{ID: "r2", Role: "front-desk", At: at.Add(3 * time.Minute), Text: "And the second.", asked: []string{"m", "n"}},
		{ID: "n", Role: "user", Sender: "lena", At: at.Add(2 * time.Minute), Text: "Also this."},
		{ID: "r1", Role: "front-desk", At: at.Add(time.Minute), Text: "First.", asked: []string{"m"}},
		{ID: "m", Role: "user", Sender: "lena", At: at, Text: "Two questions."},
	}
	e.srv.placeItems(ctx, &desk{id: "lena.w"}, items)
	id := autoThreadID("lena.w", items[3])
	for _, it := range items {
		if it.Task != id {
			t.Errorf("%s in %q, want %q", it.ID, it.Task, id)
		}
	}
	items = []Item{
		{ID: "r", Role: "front-desk", At: at.Add(time.Minute), Text: "Passed", Task: "moe-task", tagged: true, Running: true, asked: []string{"q"}},
		{ID: "q", Role: "user", Sender: "lena", At: at, Text: "News on moe's task?"},
	}
	e.srv.placeItems(ctx, &desk{id: "lena.w"}, items)
	if items[0].Task != "moe-task" || items[1].Task != "moe-task" {
		t.Errorf("running tagged reply: %q, question %q", items[0].Task, items[1].Task)
	}
}

// Codex review: a desk's own move made after a read saw the message unfiled wins over the automatic filing, and an id
// someone else created meanwhile is never taken over.
func TestAutoFilingNeverOverwrites(t *testing.T) {
	_, st := deskCards(t)
	ctx := context.Background()
	if err := st.fileItems(ctx, "lena.w", []string{"m"}, "lena-task"); err != nil {
		t.Fatal(err)
	}
	if err := st.fileUnfiled(ctx, "lena.w", []string{"m", "k"}, "auto"); err != nil {
		t.Fatal(err)
	}
	filed, _ := st.filedItems(ctx, "lena.w")
	if filed["m"] != "lena-task" || filed["k"] != "auto" {
		t.Errorf("filings: %v", filed)
	}
	if created, err := st.createTask(ctx, "moe-task", "taken", nil); created || err != nil {
		t.Errorf("createTask over moe-task: %v, %v", created, err)
	}
	if task, _ := st.task(ctx, "moe-task"); task.Title == "taken" {
		t.Error("moe-task was taken over")
	}
}

// Codex review: a thread linked by a reply lets the desk read and answer in it, never rename or close the task.
func TestALinkedThreadCannotChangeTheTask(t *testing.T) {
	_, st := deskCards(t)
	ctx := context.Background()
	if _, err := st.linkThread(ctx, "lena.w", "moe-task"); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	v := &deskView{st: st, out: &out, items: func(string) ([]Item, error) { return nil, nil },
		tasks: func() ([]taskView, error) { return []taskView{{ID: "moe-task", State: "running"}}, nil },
		write: func(string, taskWrite) error { t.Fatal("wrote another desk's task"); return nil }}
	for _, args := range [][]string{{"lena.w", "moe-task", "title", "Mine now"}, {"lena.w", "moe-task", "done"}} {
		if err := v.run(ctx, args); err == nil || !strings.Contains(err.Error(), "another desk") {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// A message explicitly kept in General stays visible with its answer.
func TestGeneralConversationsStayInTheMainChat(t *testing.T) {
	ctx := context.Background()
	at := forceFrom.Add(time.Hour)
	question := func() Item {
		return Item{ID: "m", Role: "user", Sender: "admin", At: at, Text: "How is the release going?"}
	}
	answer := func(text string) Item {
		it := Item{ID: "r", Role: "front-desk", Sender: "front-desk", At: at.Add(time.Minute), asked: []string{"m"}}
		replyText(&it, text)
		return it
	}
	tasks := func(t *testing.T, st *store) int {
		t.Helper()
		var n int
		if err := st.db.QueryRow("SELECT COUNT(*) FROM tasks").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	visible := func(t *testing.T, items []Item) {
		t.Helper()
		shown := map[string]bool{}
		for _, it := range mainChat(chatView(items, "")) {
			if it.Thread == nil {
				shown[it.ID] = true
			}
		}
		if !shown["m"] || !shown["r"] {
			t.Errorf("the conversation is not in the main chat on its own: %v", shown)
		}
	}

	t.Run("area answer", func(t *testing.T) {
		e, st := deskCards(t)
		before := tasks(t, st)
		items := []Item{answer("[area: Front desk]\n[state: done]\nIt is rolling out."), question()}
		e.srv.placeItems(ctx, &desk{id: "admin"}, items)
		if items[0].Task != "" || items[1].Task != "" || tasks(t, st) != before {
			t.Fatalf("an area answer moved the conversation: reply %q, question %q, %d tasks (had %d)", items[0].Task, items[1].Task, tasks(t, st), before)
		}
		if filed, _ := st.filedItems(ctx, "admin"); len(filed) != 0 {
			t.Fatalf("an area answer filed something: %v", filed)
		}
		visible(t, items)
		// a later untagged reply on the same turn does not take it away either
		more := answer("Still going.")
		more.ID, more.At = "r2", at.Add(2*time.Minute)
		items = []Item{more, answer("[area: Front desk]\n[state: done]\nIt is rolling out."), question()}
		e.srv.placeItems(ctx, &desk{id: "admin"}, items)
		if items[0].Task != "" || items[1].Task != "" || items[2].Task != "" || tasks(t, st) != before {
			t.Fatalf("a later untagged reply moved it: %q, %q, question %q", items[0].Task, items[1].Task, items[2].Task)
		}
	})

	t.Run("mv general sticks", func(t *testing.T) {
		f := newDeskViewFixture(t)
		f.chat = []Item{{ID: "m", Role: "user", Sender: "lena.w", At: at, Text: "How is the release going?"}}
		f.must("lena.w", "mv", "1", "general")
		f.chat = append([]Item{{ID: "r", Role: "front-desk", Sender: frontDesk, At: at.Add(time.Minute), Text: "It is rolling out.", asked: []string{"m"}}}, f.chat...)
		items := append([]Item(nil), f.chat...)
		f.srv.placeItems(ctx, &desk{id: "lena.w"}, items)
		if items[0].Task != "" || items[1].Task != "" {
			t.Fatalf("mv general did not hold: reply %q, question %q", items[0].Task, items[1].Task)
		}
		visible(t, items)
	})

	t.Run("unfinished area tag waits", func(t *testing.T) {
		e, st := deskCards(t)
		before := tasks(t, st)
		for _, text := range []string{"[area: Fro", "[area: Front desk]", "[area: Front desk]\n"} {
			running := answer(text)
			running.Running = true
			items := []Item{running, question()}
			e.srv.placeItems(ctx, &desk{id: "admin"}, items)
			if items[1].Task != "" || tasks(t, st) != before {
				t.Fatalf("%q: a running area tag moved the question to %q", text, items[1].Task)
			}
		}
	})

	t.Run("mv into its own thread sticks", func(t *testing.T) {
		f := newDeskViewFixture(t)
		f.must("lena.w", "lena-task", "mv", "2", "lena-task") // u3, in lena-task by its tag
		if filed, _ := f.st.filedItems(ctx, "lena.w"); filed["u3"] != "lena-task" {
			t.Fatalf("filings %v, want u3 filed in lena-task", filed)
		}
	})

	t.Run("task answer", func(t *testing.T) {
		e, _ := deskCards(t)
		items := []Item{answer("[task: lena-task]\nOn it."), question()}
		e.srv.placeItems(ctx, &desk{id: "lena.w"}, items)
		if items[0].Task != "lena-task" || items[1].Task != "lena-task" {
			t.Fatalf("a task answer stayed out of its thread: reply %q, question %q", items[0].Task, items[1].Task)
		}
	})

	// Codex review: a turn's later task tag still takes the question; an area answer never joins the thread of a person's
	// message in between.
	t.Run("later task tag", func(t *testing.T) {
		e, _ := deskCards(t)
		first := answer("[area: Front desk]\nLooking.")
		first.Running = true
		e.srv.placeItems(ctx, &desk{id: "lena.w"}, []Item{first, question()})
		later := answer("[task: lena-task]\nOn it.")
		later.ID, later.At = "r2", at.Add(2*time.Minute)
		done := answer("[area: Front desk]\nLooking.")
		items := []Item{later, done, question()}
		e.srv.placeItems(ctx, &desk{id: "lena.w"}, items)
		if items[0].Task != "lena-task" || items[2].Task != "lena-task" {
			t.Fatalf("task reply %q, question %q, want both in lena-task", items[0].Task, items[2].Task)
		}
	})
	t.Run("area answer after a thread message", func(t *testing.T) {
		e, _ := deskCards(t)
		between := Item{ID: "x", Role: "user", Sender: "lena.w", At: at.Add(30 * time.Second), Text: "go", Task: "lena-task"}
		items := []Item{answer("[area: Front desk]\nIt is rolling out."), between, question()}
		e.srv.placeItems(ctx, &desk{id: "lena.w"}, items)
		if items[0].Task != "" || items[2].Task != "" {
			t.Fatalf("area reply %q, question %q, want both in General", items[0].Task, items[2].Task)
		}
	})
}
