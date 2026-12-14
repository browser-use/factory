package frontdesk

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Answered conversation threads close without intervention.
func TestConversationsCloseThemselves(t *testing.T) {
	ctx := context.Background()
	base := time.Now().Add(-time.Hour)
	at := func(m int) time.Time { return base.Add(time.Duration(m) * time.Minute) }
	person := func(id string, m int) Item {
		return Item{ID: id, Role: "user", Sender: "admin", Task: "chat", Text: "Fix it", At: at(m)}
	}
	reply := func(task string, m int, state string, asked ...string) Item {
		return Item{ID: "r", Role: "front-desk", Task: task, tagged: true, SetsState: state, At: at(m), asked: asked}
	}
	with := func(it Item, change func(*Item)) Item { change(&it); return it }
	type card struct{ posted, answered int } // answered 0: open
	ask := person("m", 1)
	quiet := Item{ID: "q", Role: "front-desk", Task: "chat", Quiet: true, At: at(5), asked: []string{"m2"}}
	started := func(it Item) Item { return with(it, func(it *Item) { it.Started = []string{"worker"} }) }
	for _, c := range []struct {
		name  string
		items []Item // oldest first
		cards []card
		setup func(t *testing.T, st *store)
		done  bool
	}{
		{"done", []Item{ask, reply("chat", 2, "done", "m")}, nil, nil, true},
		{"done, said without a message", []Item{reply("chat", 2, "done")}, nil, nil, true},
		{"done, its card answered", []Item{ask, reply("chat", 2, "done", "m")}, []card{{3, 4}}, nil, true},
		{"done, a card open", []Item{ask, reply("chat", 2, "done", "m")}, []card{{3, 4}, {3, 0}}, nil, false},
		{"done, then the person wrote", []Item{ask, reply("chat", 2, "done", "m"), person("m2", 3)}, nil, nil, false},
		{"done, a message queued before it", []Item{ask, with(person("m2", 2), func(it *Item) { it.Queued = true }), reply("chat", 3, "done", "m")}, nil, nil, false},
		{"done, a message released before it and not answered yet", []Item{ask, person("m2", 2), reply("chat", 3, "done", "m")}, nil, nil, false},
		{"done, the next reply being written", []Item{ask, reply("chat", 2, "done", "m"), {ID: "r2", Role: "front-desk", Task: "chat", Running: true, At: at(3)}}, nil, nil, false},
		{"done, reopened since", []Item{ask, reply("chat", 2, "done", "m")}, nil, func(t *testing.T, st *store) {
			t.Helper()
			if err := st.update(ctx, "chat", nil, &TaskEvent{At: at(3), Text: "Reopened"}, ""); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"done, a worker's session attached", []Item{ask, reply("chat", 2, "done", "m")}, nil, func(t *testing.T, st *store) {
			t.Helper()
			if err := st.update(ctx, "chat", func(k *Task) { k.Session = "chat" }, nil, ""); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"done, a worker's session attached once", []Item{ask, reply("chat", 2, "done", "m")}, nil, func(t *testing.T, st *store) {
			t.Helper()
			if err := st.update(ctx, "chat", nil, &TaskEvent{At: at(0), Text: workerStarted + "brief.md"}, ""); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"done, another desk's thread", []Item{ask, reply("chat", 2, "done", "m")}, nil, func(t *testing.T, st *store) {
			t.Helper()
			if err := st.setAsker(ctx, "chat", "lena.w"); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"needs you, its card closed", []Item{ask, reply("chat", 2, "needs-you", "m")}, []card{{3, 4}}, nil, true},
		{"needs you, one of two cards closed", []Item{ask, reply("chat", 2, "needs-you", "m")}, []card{{3, 4}, {3, 0}}, nil, false},
		{"needs you, no card", []Item{ask, reply("chat", 2, "needs-you", "m")}, nil, nil, false},
		{"needs you again, only the earlier card closed", []Item{ask, reply("chat", 5, "needs-you", "m")}, []card{{2, 3}}, nil, false},
		{"needs you, answered and the desk has not replied", []Item{ask, reply("chat", 2, "needs-you", "m"), person("m2", 4)}, []card{{3, 4}}, nil, false},
		{"needs you, answered and a quiet reply", []Item{ask, reply("chat", 2, "needs-you", "m"), person("m2", 4), quiet}, []card{{3, 4}}, nil, true},
		{"needs you, reopened before its card closed", []Item{ask, reply("chat", 2, "needs-you", "m")}, []card{{3, 4}}, func(t *testing.T, st *store) {
			t.Helper()
			if err := st.update(ctx, "chat", nil, &TaskEvent{At: at(3), Text: "Reopened"}, ""); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"done, a message came since the chat was read", []Item{ask, reply("chat", 2, "done", "m")}, nil, func(t *testing.T, st *store) {
			t.Helper()
			if err := st.addMessage(ctx, primaryAdminLogin, InboxLine{ID: "m2", At: at(3), Sender: "admin", Text: "And this?", Task: "chat"}); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"done, an unreadable card open", []Item{ask, reply("chat", 2, "done", "m")}, nil, func(t *testing.T, st *store) {
			t.Helper()
			if err := st.recordCard(ctx, "7.1", cardWrite{Action: "posted", Task: "chat", Kind: "ask", Post: "{"}, at(3)); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"done, the desk said so beside its turn's quiet reply", []Item{ask, reply("chat", 2, "done"), {ID: "q", Role: "front-desk", Quiet: true, At: at(3), asked: []string{"m"}}}, nil, nil, true},
		{"working", []Item{ask, reply("chat", 2, "working", "m")}, []card{{3, 4}}, nil, false},
		{"waiting on someone", []Item{ask, reply("chat", 2, "waiting:Carol", "m")}, []card{{3, 4}}, nil, false},
		{"untagged", []Item{ask, reply("chat", 2, "", "m")}, nil, nil, false},
		{"its reply started a worker", []Item{ask, started(reply("chat", 2, "working", "m"))}, nil, nil, true},
		{"its reply quotes the start of an earlier worker", []Item{person("m", 2), started(reply("chat", 3, "working", "m"))}, nil, nil, false},
		{"its reply started a worker, a card open", []Item{ask, started(reply("chat", 2, "working", "m"))}, []card{{3, 0}}, nil, false},
		{"its reply started a worker, a newer reply goes on", []Item{ask, started(reply("chat", 2, "working", "m")), reply("chat", 3, "working")}, nil, nil, false},
		{"the reply to it is in a worker's task", []Item{ask, reply("worker", 2, "working", "m")}, nil, nil, true},
		{"the reply to it is in another conversation", []Item{ask, reply("chat2", 2, "working", "m")}, nil, nil, false},
		{"a reply to it in a worker's task and a newer one in it", []Item{ask, reply("worker", 2, "working", "m"), reply("chat", 3, "working", "m")}, nil, nil, false},
		{"the reply in a worker's task relays a session", []Item{ask, with(reply("worker", 2, "done", "m"), func(it *Item) { it.Received = []Received{{Kind: "message"}} })}, nil, nil, false},
		{"the reply in a worker's task answers two threads", []Item{ask, {ID: "n", Role: "user", Sender: "admin", Task: "chat2", At: at(1)}, reply("worker", 2, "working", "m", "n")}, nil, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			st := testStore(t)
			s := newServer(config{store: st, answers: &answers{dir: dir, st: st}, login: primaryAdminLogin})
			for id, session := range map[string]string{"chat": "", "chat2": "", "worker": "worker"} {
				if err := st.update(ctx, id, func(k *Task) { k.Title, k.Session = id, session }, nil, ""); err != nil {
					t.Fatal(err)
				}
			}
			if err := st.update(ctx, "worker", nil, &TaskEvent{At: at(1).Add(time.Second), Text: workerStarted + "brief.md"}, ""); err != nil {
				t.Fatal(err)
			}
			if err := st.update(ctx, "chat", nil, &TaskEvent{At: at(0), Text: "Answered in the chat", Kind: eventDone}, ""); err != nil {
				t.Fatal(err)
			}
			if err := st.update(ctx, "chat", nil, &TaskEvent{At: at(0).Add(time.Second), Text: "Reopened"}, ""); err != nil {
				t.Fatal(err)
			}
			for i, k := range c.cards {
				p := postLine{TS: string(rune('1'+i)) + ".1", Feature: "chat", Task: "chat", Title: "Ship it?"}
				raw, err := json.Marshal(p)
				if err != nil {
					t.Fatal(err)
				}
				if err := st.recordCard(ctx, p.TS, cardWrite{Action: "posted", Task: "chat", Title: p.Title, Kind: "ask", Post: string(raw)}, at(k.posted)); err != nil {
					t.Fatal(err)
				}
				if k.answered > 0 {
					if err := st.recordCard(ctx, p.TS, cardWrite{Action: "answered", Answer: "resolved", By: "desk"}, at(k.answered)); err != nil {
						t.Fatal(err)
					}
				}
			}
			if c.setup != nil {
				c.setup(t, st)
			}
			for range 2 { // a second pass changes nothing
				if err := s.closeConversations(ctx, primaryAdminLogin, c.items); err != nil {
					t.Fatal(err)
				}
			}
			closed, err := st.strings(ctx, "SELECT text FROM events WHERE task_id = 'chat' AND text = ?", conversationDone)
			if err != nil {
				t.Fatal(err)
			}
			task, err := st.task(ctx, "chat")
			if err != nil {
				t.Fatal(err)
			}
			if want := map[bool]int{true: 1}[c.done]; len(closed) != want || (task.State == "done") != c.done {
				t.Fatalf("closed %d times, state %q; want done %t", len(closed), task.State, c.done)
			}
			if other, err := st.task(ctx, "worker"); err != nil || other.State == "done" {
				t.Fatalf("the worker's task: %q, %v", other.State, err)
			}
		})
	}
}

func TestQuietConversationClosesAfterItsNewestItem(t *testing.T) {
	ctx := t.Context()
	st := testStore(t)
	s := newServer(config{store: st})
	last := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	now := last.Add(conversationQuiet - time.Second)
	st.clock = func() time.Time { return now }
	if err := st.update(ctx, "chat", newTask("Chat"), nil, ""); err != nil {
		t.Fatal(err)
	}
	items := []Item{
		{ID: "reply", Role: "front-desk", Task: "chat", At: last.Add(-time.Hour)},
		{ID: "note", Role: "system", Task: "chat", At: last},
	}
	for _, wantClosed := range []bool{false, true} {
		if err := s.closeConversations(ctx, primaryAdminLogin, items); err != nil {
			t.Fatal(err)
		}
		task, err := st.task(ctx, "chat")
		if err != nil || (task.State == "done") != wantClosed {
			t.Fatalf("state %q at %s, err %v; want closed %v", task.State, now, err, wantClosed)
		}
		now = now.Add(time.Second)
	}
}

// The desk's chat closes a conversation as it changes, and a card posted later reopens it.
func TestADoneReplyClosesItsConversation(t *testing.T) {
	ctx := context.Background()
	s, st, _, _ := structuralFixture(t)
	state := func() string {
		t.Helper()
		if err := s.syncDeskChat(ctx, primaryAdminLogin); err != nil {
			t.Fatal(err)
		}
		task, err := st.task(ctx, "launch")
		if err != nil {
			t.Fatal(err)
		}
		return task.State
	}
	if _, err := st.addSay(ctx, primaryAdminLogin, "[task: launch]\n[state: working]\nChecking.", time.Now().Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := state(); got == "done" {
		t.Fatal("a working reply closed its conversation")
	}
	if _, err := st.addSay(ctx, primaryAdminLogin, "[task: launch]\n[state: done]\nIt is live.", time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != "done" {
		t.Fatalf("after a done reply: %q", got)
	}
	if err := st.recordCard(ctx, "9.1", cardWrite{Action: "posted", Task: "launch", Kind: "ask", Post: `{"ts":"9.1","feature":"launch","task":"launch","needs":true,"title":"Ship it?"}`}, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := state(); got == "done" {
		t.Fatal("a card posted later did not reopen it")
	}
}

// A reply's turn says which workers it started: from its own calls, also before a line that split it, and from no other turn.
func TestTurnStartsAreItsOwn(t *testing.T) {
	result := func(sec int, call, output string) string {
		return jl(t, map[string]any{"type": "user", "uuid": "res" + call, "timestamp": ts(sec),
			"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "call-" + call, "content": output}}}})
	}
	started := func(tool, command string) string {
		return jl(t, map[string]any{"type": "assistant", "uuid": "t1", "timestamp": ts(2),
			"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "call-t1", "name": tool, "input": map[string]any{"command": command}}}}})
	}
	inbox := []InboxLine{{ID: "msg_1", At: time.Now(), Sender: "bob", Text: "go"}}
	person := pageLine(t, "msg_1", 1, "bob", "go")
	split := jl(t, map[string]any{"type": "attachment", "uuid": "q1", "timestamp": ts(4), "attachment": map[string]any{"type": "queued_command", "commandMode": "prompt",
		"prompt": "<cross-session-message from=\"x\" from-name=\"Factory main\">\nnoted\n</cross-session-message>",
		"origin": map[string]any{"kind": "peer", "name": "Factory main", "body": "noted"}}})
	scheduled := jl(t, map[string]any{"type": "user", "uuid": "sched", "timestamp": ts(5), "promptSource": "system", "message": map[string]any{"role": "user", "content": "scheduled check"}})
	for _, c := range []struct {
		name  string
		lines []string
		want  []string
	}{
		{"its own", []string{person, started("Bash", "frontdesk-service start go-cleanup"), result(3, "t1", "brief written\nstarted go-cleanup\n"), say(t, "r", 6, "On it.")}, []string{"go-cleanup"}},
		{"before a split", []string{person, started("Bash", "frontdesk-service start go-cleanup"), result(3, "t1", "started go-cleanup"), split, say(t, "r", 6, "On it.")}, []string{"go-cleanup"}},
		{"an earlier turn's", []string{person, started("Bash", "frontdesk-service start go-cleanup"), result(3, "t1", "started go-cleanup"), ended(t, "r0", 4, "On it."), scheduled, say(t, "r", 6, "Nothing new.")}, nil},
		{"words that are no start", []string{person, started("Bash", "frontdesk-service start go-cleanup"), result(3, "t1", "it started go-cleanup"), say(t, "r", 6, "On it.")}, nil},
		{"another tool's output", []string{person, started("Read", "frontdesk-service start go-cleanup"), result(3, "t1", "started go-cleanup"), say(t, "r", 6, "On it.")}, nil},
		{"another command's output", []string{person, started("Bash", "cat notes.md"), result(3, "t1", "started go-cleanup"), say(t, "r", 6, "On it.")}, nil},
	} {
		path := writeLines(t, filepath.Join(t.TempDir(), "a.jsonl"), c.lines...)
		found := false
		for _, it := range buildConversation([]string{path}, inbox, nil, "bob", false) {
			if it.ID == "r" {
				found = true
				if !slices.Equal(it.Started, c.want) {
					t.Errorf("%s: started %v, want %v", c.name, it.Started, c.want)
				}
				// the page reads the same list to show the started tasks under the reply
				raw, err := json.Marshal(it)
				if err != nil {
					t.Fatal(err)
				}
				var sent struct {
					Started []string `json:"started"`
				}
				if err := json.Unmarshal(raw, &sent); err != nil || !slices.Equal(sent.Started, c.want) {
					t.Errorf("%s: sent started %v (%v), want %v", c.name, sent.Started, err, c.want)
				}
			}
		}
		if !found {
			t.Errorf("%s: no reply", c.name)
		}
	}
}
