package frontdesk

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTypedPick(t *testing.T) {
	two := postLine{Choices: [][2]string{{"1", "Yes, write that proposal now"}, {"2", "No, search Bob's desk for it"}}}
	ship := postLine{Choices: [][2]string{{"1", "Send now"}, {"2", "Send tomorrow"}}}
	for _, c := range []struct {
		name, text, choice string
		p                  postLine
		ok                 bool
	}{
		{"number", "2", "2", two, true},
		{"number with a dot", " 2. ", "2", two, true},
		{"words", "1: yes, write that proposal now", "1", two, true},
		{"label", "YES, write that  proposal now!", "1", two, true},
		{"first word", "yes", "1", two, true},
		{"first word of two options", "send", "", ship, false},
		{"whole label of two alike", "send tomorrow", "2", ship, true},
		{"the first word and more", "Yes, but not before Monday", "", two, false},
		{"the miss's own words name no option", "Exactly, we need to make Py the default", "", two, false},
		{"no such number", "3", "", two, false},
		{"ok with two options", "ok", "", two, false},
		{"nothing typed", "  ", "", two, false},
		{"only option: go", "Go", "1", postLine{Choices: [][2]string{{"1", "Ship it"}}}, true},
		{"approve card: ok", "ok", "", postLine{}, true},
		{"approve card: its label", "approve", "", postLine{}, true},
		{"approve card: its own button", "roll out to everybody", "", postLine{ApproveLabel: "Roll out to everybody"}, true},
		{"approve card: no", "no", "", postLine{}, false},
		{"approve card: nothing typed", "", "", postLine{}, false},
	} {
		choice, ok := c.p.typedPick(c.text)
		if ok != c.ok || ok && choice != c.choice {
			t.Errorf("%s: %q, %t", c.name, choice, ok)
		}
	}
}

// structuralFixture is a desk with the task launch, and a way to post cards to it and to type in its chat.
func structuralFixture(t *testing.T) (s *server, st *store, post func(p postLine, kind string), say func(sender, task, text string, ref *CardRef)) {
	return structuralFixtureWithRegistrations(t, DefaultPlugins())
}

func structuralFixtureWithRegistrations(t *testing.T, registrations []Registration) (s *server, st *store, post func(p postLine, kind string), say func(sender, task, text string, ref *CardRef)) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st = testStoreWithRegistrations(t, registrations)
	st.blobs = dirBlobs(dir)
	s = newServer(config{store: st, answers: &answers{dir: dir, st: st}, login: primaryAdminLogin, docsDir: "../..", key: "k"})
	if err := st.update(ctx, "launch", newTask("Launch"), nil, ""); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour)
	post = func(p postLine, kind string) {
		t.Helper()
		at = at.Add(time.Second)
		if p.Feature == "" {
			p.Feature = "launch"
		}
		p.Task = "launch"
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.recordCard(ctx, p.TS, cardWrite{Action: "posted", Task: "launch", Title: p.Title, Kind: kind, Post: string(raw)}, at); err != nil {
			t.Fatal(err)
		}
	}
	say = func(sender, task, text string, ref *CardRef) {
		t.Helper()
		at = at.Add(time.Second)
		if err := st.addMessage(ctx, primaryAdminLogin, InboxLine{ID: newID(), At: at, Sender: sender, Task: task, Text: text, Ref: ref}); err != nil {
			t.Fatal(err)
		}
		for range 2 { // a second pass changes nothing
			if err := s.syncDeskChat(ctx, primaryAdminLogin); err != nil {
				t.Fatal(err)
			}
		}
	}
	return s, st, post, say
}

func cardAnswer(t *testing.T, st *store, ts string) answerLine {
	t.Helper()
	records, err := st.cardAnswerRecords(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return records[ts]
}

func TestDeskAskLinesAndTheirButtonsAreOnlyChat(t *testing.T) {
	ctx := context.Background()
	s, st, post, _ := structuralFixture(t)
	post(postLine{TS: "8.1", Title: "Ship the export fix?", Choices: [][2]string{{"1", "Merge"}, {"2", "Wait"}}}, "ask")
	now := time.Now()
	for _, reply := range []string{
		"[task: launch]\nThe export fix passed CI (#10).\n[ask: Merge the export fix #10? | 1: Merge (recommended) | 2: Not yet]",
		"[task: launch]\nA newer export fix passed CI (#11).\n[ask: Merge the newer export fix #11? | 1: Merge (recommended) | 2: Not yet]",
	} {
		if _, err := st.addSay(ctx, primaryAdminLogin, reply, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.addMessage(ctx, primaryAdminLogin, InboxLine{ID: newID(), At: now.Add(time.Second), Sender: primaryAdminLogin, Task: "launch", Text: "Merge", ChatOnly: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.syncDeskChat(ctx, primaryAdminLogin); err != nil {
		t.Fatal(err)
	}
	if posts, err := cardPosts(ctx, st.db); err != nil || len(posts) != 1 || posts[0].TS != "8.1" {
		t.Fatalf("posts: %+v, %v", posts, err)
	}
	if got := cardAnswer(t, st, "8.1"); got.Kind != "" {
		t.Fatalf("chat closed the card: %+v", got)
	}
}

// A typed answer closes a legacy needs card as a press does, and only when it names one open card.
func TestTypedAnswerClosesNeedsCard(t *testing.T) {
	ctx := context.Background()
	s, st, post, say := structuralFixture(t)
	choices := [][2]string{{"1", "Ship now"}, {"2", "Wait for Monday"}}

	// typed before the card and read after it: never its answer
	if err := st.addMessage(ctx, primaryAdminLogin, InboxLine{ID: newID(), At: time.Now().Add(-time.Hour), Sender: primaryAdminLogin, Task: "launch", Text: "2"}); err != nil {
		t.Fatal(err)
	}
	post(postLine{TS: "10.1", Needs: true, Title: "Ship the pricing page?", Choices: choices}, "ask")
	if err := s.syncDeskChat(ctx, primaryAdminLogin); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ sender, task, text string }{
		{"lena.w@staff.example.com", "launch", "2"},     // neither the owner nor an admin
		{"admin-test@staff.example.com", "launch", "2"}, // a test sender
		{deskLinesSender, "launch", "2"},
		{primaryAdminLogin, "", "2"},                      // the main chat, about no task
		{primaryAdminLogin, "launch", "2, but next week"}, // not an option
	} {
		say(c.sender, c.task, c.text, nil)
		if got := cardAnswer(t, st, "10.1"); got.Kind != "" {
			t.Fatalf("%+v closed the card: %+v", c, got)
		}
	}
	say(primaryAdminLogin, "launch", "wait", nil)
	if got := cardAnswer(t, st, "10.1"); got.Kind != "approved" || got.Choice != "2" || got.Sender != primaryAdminLogin {
		t.Fatalf("typed choice: %+v", got)
	}
	ledger := st.ledgerLines(ctx)
	if len(ledger) != 1 || ledger[0].SlackTS != "10.1" || ledger[0].Sender != primaryAdminLogin || ledger[0].Scope.Choice != "2" {
		t.Fatalf("ledger of a typed choice: %+v", ledger)
	}

	// two open cards the words fit: neither closes, also once one is gone; a card reference names one
	post(postLine{TS: "10.2", Needs: true, Title: "Merge the fix?"}, "ask")
	post(postLine{TS: "10.3", Needs: true, Title: "Merge the other fix?"}, "ask")
	say(secondaryAdminFixture, "launch", "Yes", nil)
	if a, b := cardAnswer(t, st, "10.2"), cardAnswer(t, st, "10.3"); a.Kind+b.Kind != "" {
		t.Fatalf("ambiguous words closed a card: %+v, %+v", a, b)
	}
	say(secondaryAdminFixture, "", "Yes", &CardRef{Card: "10.2", Task: "launch", Chat: true})
	if got := cardAnswer(t, st, "10.2"); got.Kind != "" {
		t.Fatalf("a card's own chat approved it: %+v", got)
	}
	say(secondaryAdminFixture, "", "Yes", &CardRef{Card: "10.2", Task: "launch"})
	if a, b := cardAnswer(t, st, "10.2"), cardAnswer(t, st, "10.3"); a.Kind != "approved" || a.Sender != secondaryAdminFixture || b.Kind != "" {
		t.Fatalf("words that refer to a card: %+v, %+v", a, b)
	}
	if err := s.syncDeskChat(ctx, primaryAdminLogin); err != nil {
		t.Fatal(err)
	}
	if got := cardAnswer(t, st, "10.3"); got.Kind != "" {
		t.Fatalf("older ambiguous words closed the card left: %+v", got)
	}
	say(primaryAdminLogin, "launch", "ok", nil)
	if got := cardAnswer(t, st, "10.3"); got.Kind != "approved" {
		t.Fatalf("typed ok: %+v", got)
	}
	if ledger = st.ledgerLines(ctx); len(ledger) != 3 {
		t.Fatalf("ledger: %+v", ledger)
	}
}

func TestTypedAnswerLeavesNewCardOpen(t *testing.T) {
	_, st, post, say := structuralFixture(t)
	post(postLine{TS: "20.7", Title: "Build it?"}, "approval")
	say(primaryAdminLogin, "launch", "yes", nil)
	if got := cardAnswer(t, st, "20.7"); got.Kind != "" || len(st.ledgerLines(t.Context())) != 0 {
		t.Fatalf("typed words answered a new card: %+v", got)
	}
}

// Cards that only their own buttons answer, and a message the desk filed into the thread, stay open.
func TestTypedAnswerLeavesButtonCardsOpen(t *testing.T) {
	ctx := context.Background()
	s, st, post, say := structuralFixture(t)
	for ts, p := range map[string]postLine{
		"20.5": {Needs: true, Todo: true}, // a to-do takes Done
	} {
		p.TS = ts
		kind := "ask"
		if p.Todo {
			kind = "todo"
		}
		post(p, kind)
		say(primaryAdminLogin, "", "yes", &CardRef{Card: ts, Task: "launch"})
		if got := cardAnswer(t, st, ts); got.Kind != "" {
			t.Fatalf("typed words answered %s: %+v", ts, got)
		}
	}
	for _, ts := range []string{"20.1", "20.2", "20.3"} {
		if err := s.cfg.answers.closeCard(ctx, ts, "resolved", "desk", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	say(primaryAdminLogin, "", "approve", nil)
	inbox := st.inbox(ctx, primaryAdminLogin)
	filed := inbox[len(inbox)-1].ID
	post(postLine{TS: "20.6", Needs: true, Title: "Merge the fix?"}, "ask")
	say(primaryAdminLogin, "", "go", nil)
	inbox = st.inbox(ctx, primaryAdminLogin)
	for _, id := range []string{filed, inbox[len(inbox)-1].ID} {
		if _, err := st.fileItem(ctx, primaryAdminLogin, id, "launch", false); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.syncDeskChat(ctx, primaryAdminLogin); err != nil {
		t.Fatal(err)
	}
	if got := cardAnswer(t, st, "20.6"); got.Kind != "" || len(st.ledgerLines(ctx)) != 0 {
		t.Fatalf("a message the desk filed approved a card: %+v", got)
	}
}

// A task closed as done or cancelled closes its to-dos; any other card stays open and its desk is told.
func TestClosedTaskClosesItsQuestions(t *testing.T) {
	ctx := context.Background()
	for _, state := range []string{"done", "cancelled"} {
		t.Run(state, func(t *testing.T) {
			s, st, post, _ := structuralFixture(t)
			post(postLine{TS: "30.1", Todo: true, Title: "Check the page"}, "todo")
			post(postLine{TS: "30.2", Title: "Merge the fix?"}, "ask")
			post(postLine{TS: "30.3", Title: "Pick a mock-up", Choices: [][2]string{{"1", "A"}, {"2", "B"}}}, "approval")
			h := adminHandler(adminTestKey, st, nil, nil, s.cfg.answers, nil)
			write := func(body string) {
				t.Helper()
				w := httptest.NewRecorder()
				r := httptest.NewRequest("POST", "/tasks/launch", strings.NewReader(body))
				if h.ServeHTTP(w, r); w.Code != 200 {
					t.Fatalf("%s: %d %s", body, w.Code, w.Body)
				}
			}
			write(`{"state":"running"}`)
			if got := cardAnswer(t, st, "30.1"); got.Kind != "" {
				t.Fatalf("a running task closed its to-do: %+v", got)
			}
			for range 2 {
				write(`{"state":"` + state + `"}`)
			}
			for ts, want := range map[string]string{"30.1": "resolved", "30.2": "", "30.3": ""} {
				if got := cardAnswer(t, st, ts); got.Kind != want || got.Sender != "" {
					t.Errorf("card %s: %+v, want %q", ts, got, want)
				}
			}
			told := 0
			for _, l := range st.inbox(ctx, primaryAdminLogin) {
				if strings.HasPrefix(l.Text, "cards left open · launch · ") {
					told++
					if l.Sender != deskLinesSender || deskLineTask.FindStringSubmatch(l.Text) == nil || !strings.Contains(l.Text, "30.2") || !strings.Contains(l.Text, "30.3") || strings.Contains(l.Text, "30.1") {
						t.Errorf("line: %+v", l)
					}
				}
			}
			if told != 1 || len(st.ledgerLines(ctx)) != 0 {
				t.Fatalf("told %d times", told)
			}
		})
	}
}

// Admin's desk gets a hidden check line at most once an hour, when it is free, also across a restart: when a task he asked
// for finished or a card was answered since the last one (listed in the line), and otherwise every deskCheckFull.
func TestHourlyDeskCheck(t *testing.T) {
	ctx := context.Background()
	e := deskFixture(t)
	var last string
	checks := func() (n int) {
		t.Helper()
		for _, l := range e.cfg.store.inbox(ctx, primaryAdminLogin) {
			if l.Sender == deskCheckSender {
				n++
				if !strings.HasPrefix(l.Text, deskCheckText) {
					t.Fatalf("line: %q", l.Text)
				}
				last = l.Text
			}
		}
		return n
	}
	start := time.Now().In(ist) // the line's own time is the record of the last check
	wakes := 0
	e.srv.cfg.notify = func() { wakes++ }
	fire := func(at time.Time, want int) {
		t.Helper()
		if err := e.srv.fireSchedules(ctx, at); err != nil {
			t.Fatal(err)
		}
		if got := checks(); got != want {
			t.Fatalf("at %s: %d checks, want %d", at, got, want)
		}
	}
	fire(start, 1)
	fire(start.Add(time.Minute), 1)
	if wakes != 1 {
		t.Fatalf("woken %d times in one hour", wakes)
	}
	e.srv.deskChecked = "" // a restart
	fire(start.Add(2*time.Minute), 1)
	fire(start.Add(time.Hour), 1) // nothing happened
	if err := e.cfg.store.update(ctx, "fixed-it", newTask("Fix the thing"), &TaskEvent{Text: "done", Kind: eventDone}, ""); err != nil {
		t.Fatal(err)
	}
	fire(start.Add(2*time.Hour), 2)
	if !strings.Contains(last, "finished: fixed-it | Fix the thing") {
		t.Fatalf("the line does not list the finished task: %q", last)
	}
	fire(start.AddDate(0, 0, 8), 3) // past deskCheckFull, with nothing listed
	if wordCounts(deskCheckSender) || !systemSenders[deskCheckSender] {
		t.Fatal("the check line has authority or shows in the chat")
	}
	busy := `{"pid":` + strconv.Itoa(os.Getpid()) + `,"name":"` + frontDesk + `","status":"busy"}`
	if err := os.MkdirAll(e.cfg.sessionsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.cfg.sessionsDir, "1.json"), []byte(busy), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, is := frontDeskState(e.cfg.sessionsDir, frontDesk); !is {
		t.Fatal("fixture: the desk is not busy")
	}
	fire(start.AddDate(0, 0, 9), 3)
	if err := os.Remove(filepath.Join(e.cfg.sessionsDir, "1.json")); err != nil {
		t.Fatal(err)
	}
	fire(start.AddDate(0, 0, 9).Add(5*time.Minute), 4)
}
