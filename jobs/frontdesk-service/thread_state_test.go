package frontdesk

import (
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"
)

// A desk reply sets its thread's state with a [state: ...] tag among its opening tags, which the chat no longer shows;
// any other tag value, or a tag after the words begin, sets nothing and stays in the words.
func TestSplitState(t *testing.T) {
	for _, c := range []struct{ text, state, rest string }{
		{"[state: needs-you]\nPick one.", "needs-you", "Pick one."},
		{"[state: working] Building it.", "working", "Building it."},
		{"[state:loop]\nNightly run fine.", "loop", "Nightly run fine."},
		{"[state: done] [notify]\nLive.", "done", "[notify]\nLive."},
		{"[notify] [state: Done]\nLive.", "done", "[notify] Live."},
		{"[state: waiting:Carol]\nHanded over.", "waiting:Carol", "Handed over."},
		{"[state: waiting: Alice Z ]\nAsked him.", "waiting:Alice Z", "Asked him."},
		{"[task: x]\n[state: working]\nOn it.", "working", "[task: x]\nOn it."},
		{"[state: working] [task: x] On it.", "working", "[task: x] On it."},
		{"[state: blocked]\nHmm.", "", "[state: blocked]\nHmm."},
		{"[state: waiting:]\nHmm.", "", "[state: waiting:]\nHmm."},
		{"Merged. [state: done]", "", "Merged. [state: done]"},
		{"Merged.\n[state: done]", "", "Merged.\n[state: done]"},
		{"No tags here.", "", "No tags here."},
	} {
		state, rest := splitState(c.text)
		if state != c.state || rest != c.rest {
			t.Errorf("splitState(%q) = %q, %q; want %q, %q", c.text, state, rest, c.state, c.rest)
		}
	}
	// read as a reply: the state comes off before the task tag is read, in either order
	var it Item
	replyText(&it, "[state: waiting:Carol] [task: proxy-fix]\nHanded to Carol.")
	if it.SetsState != "waiting:Carol" || it.Task != "proxy-fix" || it.Text != "Handed to Carol." {
		t.Errorf("reply read as %+v", it)
	}
}

// The thread shows the state its newest tagged desk reply set, whatever came after it: untagged replies, card answers
// and the service's own lines change nothing; a person's message after it makes it working (TestPersonsMessageMakesTheThreadWorking).
func TestThreadStateLatestWins(t *testing.T) {
	at := func(m int) time.Time { return time.Unix(int64(m)*60, 0).UTC() }
	desk := func(task string, m int, text string) Item {
		it := Item{ID: task + "-d" + text, Role: "front-desk", Sender: frontDesk, Task: task, At: at(m)}
		replyText(&it, text)
		it.Task = task
		return it
	}
	person := func(task string, m int, text string) Item {
		return Item{ID: task + "-p" + text, Role: "user", Sender: "bob", Task: task, Text: text, At: at(m)}
	}
	line := func(task string, m int, text string) Item {
		return Item{ID: task + "-l" + text, Role: "user", Sender: deskLinesSender, Task: task, Text: text, At: at(m)}
	}
	items := []Item{ // newest first
		line("a", 8, "card answered · a · Ship it · approved by bob"),
		desk("a", 7, "Still on it, no tag."),
		desk("a", 6, "[state: needs-you]\nShip it?\n[ask: 1 | 2]"),
		desk("a", 5, "[state: working]\nBuilding."),
		person("a", 4, "Fix it"),
		line("b", 9, "worker waiting · b · session b is blocked with no card open"),
		line("b", 8, "card posted · b · Approve"),
		desk("b", 7, "[state: done]\nLive."),
		desk("b", 6, "[state: waiting:Carol]\nWith Carol."),
		person("b", 5, "Fix the proxy"),
		desk("c", 3, "[state: working]\nRunning the test myself."),
		desk("c", 2, "[state: loop]\nDaily loop."),
		person("c", 1, "Run it daily"),
	}
	out := mainChat(items)
	got := map[string]string{}
	for _, it := range out {
		if it.Thread != nil {
			got[it.Task] = it.Thread.State
		}
	}
	if want := map[string]string{"a": "needs-you", "b": "done", "c": "working"}; !maps.Equal(got, want) {
		t.Fatalf("states = %v, want %v", got, want)
	}
	// even a running reply sets it once its tag is written, and the newest of all wins
	items = append([]Item{{ID: "r", Role: "front-desk", Task: "c", Running: true, SetsState: "loop", At: at(10)}}, items...)
	for _, it := range mainChat(items) {
		if it.Task == "c" && it.Thread != nil && it.Thread.State != "loop" {
			t.Fatalf("c = %q after a newer running reply set loop", it.Thread.State)
		}
	}
}

// A thread no reply ever tagged falls back on its task alone: working while the task is open (running, blocked or
// stopped), done once it is done or cancelled, or when no task is known. A tagged thread ignores its task, but
// for a conversation closed after its newest reply and message.
func TestThreadStateFallback(t *testing.T) {
	at := func(m int) time.Time { return time.Unix(int64(m)*60, 0).UTC() }
	for _, c := range []struct {
		name string
		t    *taskView
		info *ThreadInfo
		want string
	}{
		{"open task", &taskView{State: "running"}, &ThreadInfo{}, "working"},
		{"stopped task", &taskView{State: "stopped"}, &ThreadInfo{}, "working"},
		{"blocked task", &taskView{State: "blocked"}, &ThreadInfo{}, "working"},
		{"done task", &taskView{State: "done"}, &ThreadInfo{}, "done"},
		{"cancelled task", &taskView{State: "cancelled"}, &ThreadInfo{}, "done"},
		{"no task", nil, &ThreadInfo{}, "done"},
		{"no summary", &taskView{State: "running"}, nil, "working"},
		{"worker's task, needs you without a card", &taskView{Session: "x", State: "running"}, &ThreadInfo{State: "needs-you"}, "working"},
		{"worker's task done, needs you without a card", &taskView{Session: "x", State: "done", ClosedAt: at(9)}, &ThreadInfo{State: "needs-you"}, "working"},
		{"conversation, needs you without a card", &taskView{State: "stopped"}, &ThreadInfo{State: "needs-you"}, "needs-you"},
		{"conversation closed after its reply", &taskView{State: "done", ClosedAt: at(3)}, &ThreadInfo{State: "working", taggedAt: at(2), personAt: at(1)}, "done"},
		{"conversation, a newer reply since it closed", &taskView{State: "done", ClosedAt: at(3)}, &ThreadInfo{State: "loop", taggedAt: at(4)}, "loop"},
		{"conversation, the person wrote since it closed", &taskView{State: "done", ClosedAt: at(3)}, &ThreadInfo{State: "working", taggedAt: at(2), personAt: at(4)}, "working"},
		{"conversation, a person wait", &taskView{State: "stopped"}, &ThreadInfo{State: "waiting:admin"}, "working"},
		{"tagged done, task open", &taskView{State: "running"}, &ThreadInfo{State: "done"}, "done"},
	} {
		if got := threadState(c.t, c.info); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Each of the page's filters counts from the main page: needs-you, working, waiting on someone (with the name), loops
// in threads, done and the loose messages in counts.
func TestMainPageFilters(t *testing.T) {
	desk := func(task, text string) Item {
		it := Item{ID: task, Role: "front-desk", Sender: frontDesk}
		replyText(&it, text)
		it.Task = task
		return it
	}
	items := []Item{
		desk("ask", "[state: needs-you]\nPick one."),
		desk("build", "[state: working]\nBuilding."),
		desk("carol", "[state: waiting:Carol]\nWith Carol."),
		desk("nightly", "[state: loop]\nRan fine."),
		desk("shipped", "[state: done]\nLive."),
		{ID: "old-open", Role: "user", Sender: "bob", Task: "old-open", Text: "Untagged and open"},
		{ID: "old-done", Role: "user", Sender: "bob", Task: "old-done", Text: "Untagged and done"},
		{ID: "loose", Role: "user", Sender: "bob", Text: "How is it going?"},
	}
	tasks := []Task{{ID: "build", State: "done"}, {ID: "old-open", State: "running"}, {ID: "old-done", State: "done"}}
	page := mainPage(items, false, 0, 20, tasks, true, nil)
	want := map[string]string{"ask": "working", "build": "working", "carol": "waiting:Carol", "nightly": "loop", "old-open": "working"}
	if !maps.Equal(page.Threads, want) {
		t.Fatalf("threads = %v, want %v", page.Threads, want)
	}
	if page.Counts == nil || *page.Counts != (ChatCounts{Done: 2, Uncategorized: 1}) {
		t.Fatalf("counts = %+v, want 2 done and 1 uncategorized", page.Counts)
	}
}

// The one chronological list (view=all) carries the same task states and counts, so the page's filters work on it.
func TestAllPageCarriesTheFilterStates(t *testing.T) {
	it := Item{ID: "nightly", Role: "front-desk", Sender: frontDesk}
	replyText(&it, "[state: loop]\nRan fine.")
	it.Task = "nightly"
	items := []Item{it, {ID: "loose", Role: "user", Sender: "bob", Text: "How is it going?"}}
	page := allPage(items, false, 0, 20, nil, true)
	if !maps.Equal(page.Threads, map[string]string{"nightly": "loop"}) || page.Counts == nil || len(page.Items) != 2 {
		t.Fatalf("all page = threads %v counts %+v items %d", page.Threads, page.Counts, len(page.Items))
	}
	if page := allPage(items, false, 0, 20, nil, false); page.Threads != nil || page.Counts != nil {
		t.Fatalf("unread tasks: threads %v counts %+v, want none", page.Threads, page.Counts)
	}
}

// An edited reply sets the state its new words tag, and keeps what it set when they tag none; the tag never shows.
func TestEditedReplySetsItsNewState(t *testing.T) {
	f := newDeskViewFixture(t)
	state := func() (string, string) {
		items, _ := f.v.items("lena.w")
		var state, text string
		for _, it := range mainChat(items) {
			if it.Task == "lena-task" && it.Thread != nil {
				state = it.Thread.State
			}
		}
		for _, r := range taskThread(items, "lena-task") {
			if r.Said {
				text = r.Text
			}
		}
		return state, text
	}
	f.must("lena.w", "say", "lena-task", "[state: working] Building the fix.")
	if s, text := state(); s != "working" || text != "Building the fix." {
		t.Fatalf("said: %q, %q", s, text)
	}
	thread := f.must("lena.w", "lena-task")
	i := strings.Index(thread, " desk: Building the fix.")
	n := thread[strings.LastIndex(thread[:i], "\n")+1 : i]
	n = n[:strings.Index(n, " ")]
	f.must("lena.w", "lena-task", "edit", n, "[state: done] Live.")
	if s, text := state(); s != "done" || text != "Live." {
		t.Fatalf("after the edit: %q, %q", s, text)
	}
	f.must("lena.w", "lena-task", "edit", n, "Live for everyone.")
	if s, text := state(); s != "done" || text != "Live for everyone." {
		t.Fatalf("after an untagged edit: %q, %q", s, text)
	}
}

// A quiet reply stays quiet behind a state tag.
func TestStateTaggedQuietReply(t *testing.T) {
	if !quietSoFar("[state: working]\n[quiet]\nNothing new.", false) || !quietSoFar("[quiet]\n[state: working]\nNothing new.", false) {
		t.Fatal("a state tag broke the quiet reply")
	}
}

// A person's message in a thread shows it Working at once, until the desk's next tagged reply sets its state again; a
// card answer, a service line or Local Codex does not, and a thread no reply has tagged keeps its fallback.
func TestPersonsMessageMakesTheThreadWorking(t *testing.T) {
	at := func(m int) time.Time { return time.Unix(int64(m)*60, 0).UTC() }
	desk := func(task string, m int, text string) Item {
		it := Item{ID: fmt.Sprintf("%s-d%d", task, m), Role: "front-desk", Sender: frontDesk, At: at(m)}
		replyText(&it, text)
		it.Task = task
		return it
	}
	from := func(sender, task string, m int, text string) Item {
		return Item{ID: fmt.Sprintf("%s-%s%d", task, sender, m), Role: "user", Sender: sender, Task: task, Text: text, At: at(m)}
	}
	items := []Item{ // newest first
		from("bob", "asked", 3, "Go with 2"),
		desk("asked", 2, "[state: needs-you]\nPick one.\n[ask: 1 | 2]"),
		from("bob", "asked", 1, "Fix it"),
		{ID: "queued", Role: "user", Sender: "bob", Task: "queued", Text: "One more thing", At: at(3), Queued: true},
		desk("queued", 2, "[state: done]\nLive."),
		from("bob", "queued", 1, "Fix it"),
		desk("answered", 4, "[state: done]\nDone as asked."),
		from("bob", "answered", 3, "Also the footer"),
		desk("answered", 2, "[state: done]\nLive."),
		from(deskLinesSender, "carded", 4, "card answered · carded · Ship it · approved by bob"),
		from("local-codex", "carded", 3, "Checked on his Mac."),
		desk("carded", 2, "[state: needs-you]\nShip it?"),
		from("bob", "carded", 1, "Ship it"),
		// a message still queued sits first whatever its time: the desk's later tagged reply wins
		{ID: "late", Role: "user", Sender: "bob", Task: "late", Text: "Queued early", At: at(2), Queued: true},
		desk("late", 3, "[state: needs-you]\nPick one."),
		from("bob", "late", 1, "Fix it"),
		from("bob", "untagged", 3, "Any news?"),
		desk("untagged", 2, "Done."),
		from("bob", "untagged", 1, "Fix it"),
	}
	got := map[string]string{}
	for _, it := range mainChat(items) {
		if it.Thread != nil {
			got[it.Task] = it.Thread.State
		}
	}
	want := map[string]string{"asked": "working", "queued": "working", "answered": "done", "carded": "needs-you", "late": "needs-you", "untagged": ""}
	if !maps.Equal(got, want) {
		t.Fatalf("states = %v, want %v", got, want)
	}
}

// An open card makes a thread wait on its person even when no reply tagged it.
func TestAnUntaggedThreadWithAnOpenCardNeedsYou(t *testing.T) {
	if got := threadState(&taskView{ID: "x", State: "running"}, &ThreadInfo{card: true}); got != "needs-you" {
		t.Fatalf("untagged thread with an open card: %q", got)
	}
}
