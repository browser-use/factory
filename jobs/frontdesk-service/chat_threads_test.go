package frontdesk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestSplitTask(t *testing.T) {
	for _, c := range []struct{ in, task, rest string }{
		{"[task: comet-icon]\nReproduced it.", "comet-icon", "Reproduced it."},
		{"[task:gallery-export]   \nDone.", "gallery-export", "Done."},
		{"[task: comet-icon]", "", "[task: comet-icon]"}, // nothing after the tag: kept as written
		{"Started [task: x]\nnot first", "", "Started [task: x]\nnot first"},
		{"[task: Bad Id]\ntext", "", "[task: Bad Id]\ntext"},
		{"plain", "", "plain"},
	} {
		if task, _, rest := splitTask(c.in); task != c.task || rest != c.rest {
			t.Errorf("splitTask(%q) = %q, %q; want %q, %q", c.in, task, rest, c.task, c.rest)
		}
	}
}

// Items run newest first, as built: the oldest item of a task is its thread's first message and the only one the main
// chat keeps, with the count, time and people of the rest, where the thread's newest item is: a new reply brings an old
// thread back to the bottom of the chat.
func TestMainChatKeepsEachThreadsFirstMessage(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2000, 1, 1, 9, m, 0, 0, ist) }
	items := []Item{
		{ID: "r4", At: at(40), Sender: frontDesk, Task: "inv", Received: []Received{{Kind: "message", Name: "comet-icon"}}},
		{ID: "p3", At: at(35), Sender: "bob", Task: "inv"},
		{ID: "m2", At: at(30), Sender: "bob"},
		{ID: "c2", At: at(20), Sender: deskLinesSender, Task: "inv"},
		{ID: "s2", At: at(15), Sender: frontDesk, Task: "csv"},
		{ID: "s1", At: at(13), Sender: frontDesk, Task: "inv"},
		{ID: "m1", At: at(12), Sender: "bob"},
	}
	main := mainChat(items)
	var ids []string
	for _, it := range main {
		ids = append(ids, it.ID)
	}
	if strings.Join(ids, " ") != "s1 m2 s2 m1" {
		t.Fatalf("main chat = %v", ids)
	}
	inv, csv := main[0].Thread, main[2].Thread
	if inv == nil || inv.Replies != 2 || !inv.LastAt.Equal(at(40)) || strings.Join(inv.People, ",") != "comet-icon,bob" {
		t.Errorf("inv thread = %+v", inv)
	}
	if csv == nil || csv.Replies != 0 || !csv.LastAt.IsZero() || len(csv.People) != 0 {
		t.Errorf("csv thread = %+v", csv)
	}
	if main[1].Thread != nil || main[3].Thread != nil {
		t.Error("a plain message got a thread")
	}
	thread := taskThread(items, "inv")
	if len(thread) != 4 || thread[0].ID != "r4" || thread[3].ID != "s1" {
		t.Errorf("thread = %+v", thread)
	}
	if got := taskThread(items, "nope"); got == nil || len(got) != 0 {
		t.Errorf("unknown thread = %#v", got)
	}
}

// A thread's newest result with files rides on its row in the main chat; a report without files, an older one and a card
// line don't.
func TestThreadRowCarriesItsNewestResult(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2000, 1, 2, 9, m, 0, 0, ist) }
	items := []Item{
		{ID: "n", At: at(50), Sender: deskLinesSender, Task: "demo", Text: "report posted · demo · Notes only · \nNo files."},
		{ID: "s", At: at(48), Sender: deskLinesSender, Task: "demo", Text: "report posted · demo · Plan · API/UI · \nA title with a slash, no files."},
		{ID: "l", At: at(46), Sender: deskLinesSender, Task: "demo", Text: "report posted · demo · Plan · API/UI · abc/video\nAn old title with \" · \": the page reads API/UI as its files."},
		{ID: "c", At: at(45), Sender: deskLinesSender, Task: "demo", Text: "card posted · demo · Pick one · https://x/factory?card=1.1"},
		{ID: "v", At: at(40), Sender: deskLinesSender, Task: "demo", Text: "report posted · demo · Demo video · abc/video\n27 s demo."},
		{ID: "i", At: at(30), Sender: deskLinesSender, Task: "demo", Text: "files posted · demo · Shots · def/image"},
		{ID: "s", At: at(10), Sender: frontDesk, Task: "demo", Text: "Started."},
		{ID: "o", At: at(5), Sender: frontDesk, Task: "other", Text: "Started."},
	}
	main := mainChat(items)
	if len(main) != 2 {
		t.Fatalf("main chat = %+v", main)
	}
	if r := main[0].Thread.Result; r == nil || r.ID != "v" || !r.At.Equal(at(40)) || r.Text != "report posted · demo · Demo video · abc/video" {
		t.Errorf("demo result = %+v", r)
	}
	if main[1].Thread.Result != nil {
		t.Errorf("a thread with no result got one: %+v", main[1].Thread.Result)
	}
}

// The service's card and file lines join their task's thread; a person's thread reply keeps its task; anything else
// stays in the main chat.
func TestDeskLinesAndThreadRepliesJoinTheirThread(t *testing.T) {
	at := time.Date(2000, 1, 1, 9, 0, 0, 0, ist)
	inbox := []InboxLine{
		{ID: "a", At: at, Sender: deskLinesSender, Text: "card posted · comet-icon · Fix approach · https://x/factory?card=1.1"},
		{ID: "b", At: at.Add(time.Minute), Sender: deskLinesSender, Text: "card answered · comet-icon · Fix approach · approved by admin · https://x"},
		{ID: "c", At: at.Add(2 * time.Minute), Sender: deskLinesSender, Text: "files posted · gallery-export · Result · abc/image"},
		{ID: "d", At: at.Add(3 * time.Minute), Sender: deskLinesSender, Text: "worker waiting · gallery-export · Export · session x is blocked"},
		{ID: "e", At: at.Add(4 * time.Minute), Sender: "bob", Text: "does it change the toolbar?", Task: "comet-icon"},
		{ID: "f", At: at.Add(5 * time.Minute), Sender: "bob", Text: "card posted · comet-icon · typed by a person"},
		{ID: "g", At: at.Add(6 * time.Minute), Sender: deskLinesSender, Text: "something else · comet-icon · x"},
	}
	want := map[string]string{"a": "comet-icon", "b": "comet-icon", "c": "gallery-export", "d": "gallery-export", "e": "comet-icon", "f": "", "g": ""}
	for _, it := range buildConversation(nil, inbox, nil, "bob", false) {
		if it.Task != want[it.ID] {
			t.Errorf("%s: task %q, want %q", it.ID, it.Task, want[it.ID])
		}
	}
}

func TestAThreadReplyIsForATaskOfThatDesk(t *testing.T) {
	e, st := deskCards(t)
	if _, err := st.writer.Exec("INSERT INTO aliases (alias, task_id) VALUES ('lena-alias', 'lena-task')"); err != nil {
		t.Fatal(err)
	}
	send := func(sender, desk, task, extra string) int {
		body := `{"sender":"` + sender + `","desk":"` + desk + `","text":"is it done?"` + extra + `}`
		return e.call("POST", "/messages?task="+url.QueryEscape(task), body).Code
	}
	for _, c := range []struct {
		sender, desk, task, extra string
		want                      int
	}{
		{lena, "", "lena-task", "", 202},
		{lena, "", "moe-task", "", 404},     // another desk's task
		{lena, "", "factory-task", "", 404}, // Admin's
		{lena, "", "no-such-task", "", 404},
		{lena, "", "Bad Task", "", 400},
		{lena, "", "lena-task", `,"ref":{"card":"1.1"}`, 400},
		{"admin", "lena.w", "lena-task", "", 202}, // Admin writes on any desk
		{"admin", "", "factory-task", "", 202},
		{"admin", "", "lena-task", "", 404}, // a thread lives on its asker's desk only
		{lena, "", "lena-alias", "", 202},   // stored under the task's own id
	} {
		if got := send(c.sender, c.desk, c.task, c.extra); got != c.want {
			t.Errorf("%s on %q in %q: %d, want %d", c.sender, c.desk, c.task, got, c.want)
		}
	}
	var replies []InboxLine
	for _, l := range st.inbox(context.Background(), "lena.w") {
		if l.Task != "" {
			replies = append(replies, l)
		}
	}
	if len(replies) != 3 || replies[0].Task != "lena-task" || replies[0].Sender != lena || replies[2].Task != "lena-task" {
		t.Fatalf("lena's desk holds %+v", replies)
	}
	if got := withFiles(replies[0]); !strings.HasPrefix(got, "is it done?\n\nThread: lena-task (") || !strings.Contains(got, "[task: lena-task]") {
		t.Errorf("the desk reads %q", got)
	}
}

func TestTheThreadViewStaysOnTheViewersDesk(t *testing.T) {
	e, _ := deskCards(t)
	if w := e.call("POST", "/messages?task=lena-task", `{"sender":"`+lena+`","text":"in the thread"}`); w.Code != 202 {
		t.Fatal(w.Code, w.Body)
	}
	read := func(as, desk, task string) (Conversation, int) {
		q := url.Values{"as": {as}, "task": {task}}
		if desk != "" {
			q.Set("desk", desk)
		}
		w := e.call("GET", "/conversation?"+q.Encode(), "")
		var c Conversation
		json.Unmarshal(w.Body.Bytes(), &c)
		return c, w.Code
	}
	// the fixture's two card lines (oldest first), then the reply
	if c, code := read(lena, "", "lena-task"); code != 200 || len(c.Items) != 3 || c.Items[0].Text != "in the thread" || c.Items[0].Task != "lena-task" || c.Items[2].Sender != deskLinesSender {
		t.Errorf("lena's thread: %d %+v", code, c.Items)
	}
	if c, _ := e.conversation(lena, ""); len(c.Items) != 1 || c.Items[0].Task != "lena-task" || c.Items[0].Thread == nil || c.Items[0].Thread.Replies != 0 || c.Items[0].Text != "in the thread" {
		t.Errorf("lena's main chat: %+v", c.Items) // only the thread's first message: her reply, as the card lines are updates
	}
	if _, code := read(moe, "lena.w", "lena-task"); code != 403 {
		t.Errorf("moe read lena's thread: %d", code)
	}
	if w := e.call("GET", "/conversation?"+url.Values{"as": {lena}, "task": {"lena-task"}, "page_size": {"1000"}}.Encode(), ""); w.Code != 200 {
		t.Errorf("a whole thread in one read: %d", w.Code)
	}
	if w := e.call("GET", "/conversation?"+url.Values{"as": {lena}, "page_size": {"1000"}}.Encode(), ""); w.Code != 400 {
		t.Errorf("the main chat keeps its page limit: %d", w.Code)
	}
	if _, code := read(lena, "", "Bad Task"); code != 400 {
		t.Errorf("a bad task name: %d", code)
	}
	if c, code := read(moe, "", "lena-task"); code != 200 || len(c.Items) != 0 {
		t.Errorf("moe's own desk has no lena-task thread: %d %+v", code, c.Items)
	}
}

// A quiet reply stays quiet behind a task tag, and a tag still being written shows nothing until it lands.
func TestATaskTagHidesNothingItShouldNot(t *testing.T) {
	for _, c := range []struct {
		text    string
		running bool
		quiet   bool
	}{
		{"[task: inv]\n[quiet]\nignored", false, true},
		{"[task: inv]\n[qui", true, true},
		{"[task: in", true, true},
		{"[ta", true, true},
		{"[task: inv]\nReproduced.", true, false},
		{"Reproduced.", true, false},
		// the page also hides replies that begin with the tag
		{"[quiet] Example PR #7 added a comet icon.", false, true},
		{"[area: x] [notify] [quiet] Nothing new.", false, true},
		{"Reproduced. [quiet]", false, false},
		{"[quietly] done", false, false},
	} {
		if got := quietSoFar(c.text, c.running); got != c.quiet {
			t.Errorf("quietSoFar(%q, %v) = %v", c.text, c.running, got)
		}
	}
	for text, want := range map[string]bool{"[task: in": true, "[": true, "[task: inv]\n": true, "[task: inv]\nhi": false, "[area: x]": true, "[area: x]\nhi": false, "": false} {
		if unfinishedTaskTag(text) != want {
			t.Errorf("unfinishedTaskTag(%q) != %v", text, want)
		}
	}
}

// A thread's updates (the service's own lines) neither start it when it has a message nor count as replies; a thread of
// updates alone starts at its oldest update.
func TestUpdatesAreNotAThreadsMessages(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2000, 1, 1, 9, m, 0, 0, ist) }
	items := []Item{
		{ID: "u3", At: at(50), Sender: deskLinesSender, Task: "link", Text: "worker waiting · link · x"},
		{ID: "f1", At: at(45), Sender: deskLinesSender, Task: "link", Text: "files posted · link · Result · a/image"},
		{ID: "r2", At: at(40), Sender: frontDesk, Task: "link", Received: []Received{{Kind: "message", Name: "link-worker"}}},
		{ID: "u2", At: at(30), Sender: deskLinesSender, Task: "link"},
		{ID: "r1", At: at(20), Sender: frontDesk, Task: "link"},
		{ID: "u1", At: at(10), Sender: deskLinesSender, Task: "link"},
		{ID: "w2", At: at(9), Sender: deskLinesSender, Task: "wait"},
		{ID: "w1", At: at(8), Sender: deskLinesSender, Task: "wait"},
	}
	main := mainChat(items)
	if len(main) != 2 || main[0].ID != "r1" || main[1].ID != "w1" {
		t.Fatalf("main chat = %+v", main)
	}
	if th := main[0].Thread; th.Replies != 2 || !th.LastAt.Equal(at(45)) || strings.Join(th.People, ",") != "factory-cards,link-worker" {
		t.Errorf("link thread = %+v", th)
	}
	if th := main[1].Thread; th.Replies != 0 || len(th.People) != 0 {
		t.Errorf("updates-only thread = %+v", th)
	}
	if got := taskThread(items, "link"); len(got) != 6 {
		t.Errorf("the thread itself keeps its updates: %d items", len(got))
	}
}

// A desk reply to one worker's message joins that worker's thread; a tagged reply, a turn several sessions reached and
// a turn that a notice started keep where they are.
func TestAWorkersTurnJoinsItsThread(t *testing.T) {
	msg := func(name string) Received { return Received{Kind: "message", Name: name} }
	items := []Item{
		{ID: "a", Role: "front-desk", Received: []Received{msg("link-2"), {Kind: "notice"}, msg("link-2")}},
		{ID: "b", Role: "front-desk", Task: "other", Received: []Received{msg("link-2")}},
		{ID: "c", Role: "front-desk", Received: []Received{msg("link-2"), msg("csv")}},
		{ID: "d", Role: "front-desk", Received: []Received{{Kind: "notice"}, msg("link-2")}},
		{ID: "e", Role: "front-desk"},
		{ID: "f", Role: "user", Sender: "bob"},
		{ID: "g", Role: "front-desk", Received: []Received{msg("someone-elses")}},
	}
	joinWorkerTurns(items, func(s string) string { return map[string]string{"link-2": "link"}[s] })
	want := map[string]string{"a": "link", "b": "other"}
	for _, it := range items {
		if it.Task != want[it.ID] {
			t.Errorf("%s: task %q, want %q", it.ID, it.Task, want[it.ID])
		}
	}
}

// A worker is matched to its task by its session or the task's id, and only on the desk that asked for the task.
func TestWorkerTasksStayOnTheAskersDesk(t *testing.T) {
	e, st := deskCards(t)
	if _, err := st.writer.Exec("UPDATE tasks SET session = 'lena-task-2' WHERE id = 'lena-task'"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	lenas := e.srv.workerTasks(ctx, &desk{id: "lena.w"})
	for name, want := range map[string]string{"lena-task-2": "lena-task", "lena-task-7": "lena-task", "lena-task": "lena-task", "moe-task": "", "factory-task": "", "nobody": ""} {
		if got := lenas(name); got != want {
			t.Errorf("on lena's desk %s -> %q, want %q", name, got, want)
		}
	}
	if got := e.srv.workerTasks(ctx, &desk{id: primaryAdminLogin})("factory-task"); got != "factory-task" {
		t.Errorf("on Admin's desk factory-task -> %q", got)
	}
}

// An active chat rebuilds its page on every message: the tasks its thread states fall back on are read once per
// labelInputsAge, not once per page.
func TestThreadInputsAreReadOncePerAge(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	s := &server{cfg: config{store: st}}
	first, ok := s.threadInputs(ctx)
	if !ok {
		t.Fatal("tasks were not read")
	}
	st.update(ctx, "added-later", newTask("Added later"), nil, "")
	for range 4 {
		if got, _ := s.threadInputs(ctx); len(got) != len(first) {
			t.Fatalf("tasks read again within the age: %d, then %d", len(first), len(got))
		}
	}
	s.labels.at = s.labels.at.Add(-labelInputsAge)
	if got, _ := s.threadInputs(ctx); len(got) != len(first)+1 {
		t.Fatalf("tasks not read again after the age: %d, then %d", len(first), len(got))
	}
}

// A desk whose threads are all done sends an empty map, so the page knows none needs the person; without the tasks the
// map is left out and the page shows its threads as working.
func TestMainPageSendsAKnownEmptyThreadMap(t *testing.T) {
	items := []Item{{ID: "a", Task: "t", Role: "user", Sender: "bob", Text: "Fix it"}}
	done := []Task{{ID: "t", State: "done", Thread: "finished"}}
	for _, c := range []struct {
		ok   bool
		want string
	}{{true, `"threads":{}`}, {false, ""}} {
		raw, err := json.Marshal(mainPage(items, false, 0, 20, done, c.ok, nil))
		if err != nil {
			t.Fatal(err)
		}
		has := strings.Contains(string(raw), `"threads"`)
		if c.want != "" && !strings.Contains(string(raw), c.want) || c.want == "" && has {
			t.Fatalf("ok=%v: %s", c.ok, raw)
		}
	}
}

// The page's filters count every done thread and every message in no thread, loaded or not; a quiet check-in and a
// tidied reply are no rows, and without the tasks nothing is counted.
func TestMainPageCountsDoneThreadsAndLooseMessages(t *testing.T) {
	items := []Item{
		{ID: "a", Task: "open", Role: "user", Sender: "bob", Text: "Fix it"},
		{ID: "b", Task: "finished", Role: "user", Sender: "bob", Text: "Ship it"},
		{ID: "c", Role: "user", Sender: "bob", Text: "How is it going?"},
		{ID: "d", Role: "front-desk", Text: "Nothing new.", Quiet: true},
		{ID: "e", Role: "front-desk", Text: "Two tasks are running."},
		{ID: "f", Role: "front-desk", Text: "old", Hidden: true},
		{ID: "g", Role: "user", Sender: "bob", Text: "[quiet]\nPlease check this"},
	}
	tasks := []Task{{ID: "open", State: "running", Thread: "working"}, {ID: "finished", State: "done", Thread: "finished"}}
	page := mainPage(items, false, 0, 1, tasks, true, nil)
	if page.Counts == nil || *page.Counts != (ChatCounts{Done: 1, Uncategorized: 3}) {
		t.Fatalf("counts = %+v, want 1 done and 3 uncategorized", page.Counts)
	}
	if page := mainPage(items, false, 0, 1, tasks, false, nil); page.Counts != nil {
		t.Fatalf("counts without the tasks = %+v, want none", page.Counts)
	}
}

// A filtered read is a whole page of the rows the filter keeps, however many other messages lie between them, and
// reading on from Next until the chat ends gives every row the filter's count says it holds.
func TestFilteredPagesAreFullAndAddUpToTheCounts(t *testing.T) {
	desk := func(id, text string) Item {
		it := Item{ID: id, Role: "front-desk", Sender: frontDesk}
		replyText(&it, text)
		it.Task = id
		return it
	}
	var items []Item
	for i := range 45 {
		ask := desk(fmt.Sprintf("ask-%d", i), "[state: working]\nPick one.")
		ask.openCard = true
		items = append(items,
			ask,
			Item{ID: fmt.Sprintf("q-%d", i), Role: "front-desk", Text: "Nothing new.", Quiet: true},
			Item{ID: fmt.Sprintf("m-%d", i), Role: "user", Sender: "bob", Text: "How is it going?"})
		if i%2 == 0 {
			items = append(items, desk(fmt.Sprintf("done-%d", i), "[state: done]\nLive."))
		}
	}
	for _, c := range []struct {
		filter []string
		want   func(p Conversation) int
	}{
		{[]string{"waiting"}, func(p Conversation) int { return len(p.Threads) }},
		{[]string{"done"}, func(p Conversation) int { return p.Counts.Done }},
		{[]string{"uncategorized"}, func(p Conversation) int { return p.Counts.Uncategorized }},
		{[]string{"waiting", "done"}, func(p Conversation) int { return len(p.Threads) + p.Counts.Done }},
	} {
		filter := map[string]bool{}
		for _, f := range c.filter {
			filter[f] = true
		}
		var rows []Item
		offset, reads := 0, 0
		var first Conversation
		for {
			p := mainPage(items, false, offset, 20, nil, true, filter)
			if reads == 0 {
				first = p
			}
			reads++
			for _, it := range p.Items {
				if !filter[rowFilter(it)] {
					t.Fatalf("%v: page holds %s (%s)", c.filter, it.ID, rowFilter(it))
				}
			}
			rows = append(rows, p.Items...)
			if *p.Next >= p.Total {
				break
			}
			if len(p.Items) != 20 {
				t.Fatalf("%v: read %d holds %d rows, want a full page", c.filter, reads, len(p.Items))
			}
			offset = *p.Next
		}
		if want := c.want(first); len(rows) != want || want <= 20 {
			t.Fatalf("%v: %d rows after reading all, count says %d", c.filter, len(rows), want)
		}
		seen := map[string]bool{}
		for _, it := range rows {
			if seen[it.ID] {
				t.Fatalf("%v: %s read twice", c.filter, it.ID)
			}
			seen[it.ID] = true
		}
	}
	// without a filter the cursor advances by one page
	if p := mainPage(items, false, 0, 20, nil, true, nil); len(p.Items) != 20 || p.Next == nil || *p.Next != 20 {
		t.Fatalf("unfiltered page: %d items, next %v", len(p.Items), p.Next)
	}
}

// A read of the main chat takes the page's filters: an unknown one is refused, and a filtered page says where the next
// one starts.
func TestConversationTakesTheFilters(t *testing.T) {
	e, _ := deskCards(t)
	if w := e.call("POST", "/messages?task=lena-task", `{"sender":"`+lena+`","text":"in the thread"}`); w.Code != 202 {
		t.Fatal(w.Code, w.Body)
	}
	read := func(filter string) (Conversation, int) {
		w := e.call("GET", "/conversation?"+url.Values{"as": {lena}, "filter": {filter}}.Encode(), "")
		var c Conversation
		json.Unmarshal(w.Body.Bytes(), &c)
		return c, w.Code
	}
	if c, code := read("waiting,done"); code != 200 || len(c.Items) != 1 || c.Next == nil || *c.Next != c.Total {
		t.Errorf("waiting and done (lena-task has open cards): %d %+v next %v", code, c.Items, c.Next)
	}
	if c, code := read("uncategorized"); code != 200 || len(c.Items) != 0 {
		t.Errorf("uncategorized: %d %+v", code, c.Items)
	}
	if c, code := read(""); code != 200 || len(c.Items) != 0 {
		t.Errorf("no filter on: %d %+v", code, c.Items)
	}
	if _, code := read("waiting,nope"); code != 400 {
		t.Errorf("an unknown filter: %d", code)
	}
	// a teammate's desk before their first message says where its (empty) next page starts too
	w := e.call("GET", "/conversation?"+url.Values{"as": {"nina.k@staff.example.com"}, "filter": {"waiting"}}.Encode(), "")
	var c Conversation
	json.Unmarshal(w.Body.Bytes(), &c)
	if w.Code != 200 || len(c.Items) != 0 || c.Next == nil || *c.Next != 0 {
		t.Errorf("an empty desk: %d %s", w.Code, w.Body)
	}
}
