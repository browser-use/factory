package frontdesk

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// pageLine is a dashboard message as the desk's transcript holds it: the channel's line with its sender and id.
func pageLine(t *testing.T, id string, sec int, sender, text string) string {
	t.Helper()
	return jl(t, map[string]any{"type": "user", "uuid": "u-" + id, "timestamp": ts(sec), "isMeta": true, "promptSource": "system",
		"origin":  map[string]any{"kind": "channel", "server": "plugin:frontdesk:frontdesk"},
		"message": map[string]any{"role": "user", "content": `<channel source="plugin:frontdesk:frontdesk" sender="` + sender + `" id="` + id + `">` + "\n" + text + "\n</channel>"}})
}

func toolCall(t *testing.T, id string, sec int, name string) string {
	t.Helper()
	return jl(t, map[string]any{"type": "assistant", "uuid": id, "timestamp": ts(sec),
		"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "call-" + id, "name": name, "input": map[string]any{}}}}})
}

func TestSplitTaskTakesCardTags(t *testing.T) {
	for _, c := range []struct{ in, task, card, rest string }{
		{"[card: credits-error-clarity] No, it doesn't add a check.", "", "credits-error-clarity", "No, it doesn't add a check."},
		{"[card: credits-error-clarity]\n\n**What it means:**", "", "credits-error-clarity", "\n**What it means:**"},
		{"[card: 946684901.000001]\nDone.", "", "946684901.000001", "Done."},
		{"[task: inv] Reproduced it.", "inv", "", "Reproduced it."},
		{"[card: x]\r\n[quiet]\r\nsecret", "", "x", "[quiet]\r\nsecret"},
		{"[card: x]", "", "", "[card: x]"},
	} {
		if task, card, rest := splitTask(c.in); task != c.task || card != c.card || rest != c.rest {
			t.Errorf("splitTask(%q) = %q, %q, %q", c.in, task, card, rest)
		}
	}
	if !quietSoFar("[card: x]\r\n[quiet]\r\nsecret", false) {
		t.Error("a quiet reply behind a CRLF card tag shows")
	}
	for text, want := range map[string]bool{"[card: x": true, "[ca": true, "[card: x]": true, "[task: inv] Reproduced": false, "[card: x] No": false} {
		if unfinishedTaskTag(text) != want {
			t.Errorf("unfinishedTaskTag(%q) != %v", text, want)
		}
	}
}

// A turn started by a thread message stays there through tool calls and the final reply.
func TestATurnStartedInAThreadStaysThere(t *testing.T) {
	for _, c := range []struct{ id, task, text, reply string }{
		{"msg_sample_one", "print-moon-card", "I printed one sheet.",
			"[task: print-moon-card] Thanks. I've passed it on."},
		{"msg_sample_two", "file-comet-art",
			"Use the blue comet on the front and print one proof before the full batch.",
			"[task: file-comet-art] Your go-ahead is recorded."},
	} {
		delivered := c.text + "\n\nThread: " + c.task + " (typed in that task's thread: pass it to the task's worker, and answer with a [task: " + c.task + "] reply)"
		inbox := []InboxLine{{ID: c.id, At: time.Date(2026, 11, 4, 7, 0, 1, 0, time.UTC), Sender: "bob", Text: c.text, Task: c.task}}
		path := filepath.Join(t.TempDir(), "a.jsonl")
		running := writeLines(t, path, pageLine(t, c.id, 1, "bob", delivered), toolCall(t, "t1", 3, "Bash"), toolCall(t, "t2", 5, "SendMessage"))
		for _, busy := range []bool{true, false} {
			if !busy {
				writeLines(t, path, pageLine(t, c.id, 1, "bob", delivered), toolCall(t, "t1", 3, "Bash"), toolCall(t, "t2", 5, "SendMessage"), say(t, "r", 9, c.reply))
			}
			items := buildConversation([]string{running}, inbox, nil, "bob", busy)
			joinAskedTurns(items)
			for _, it := range mainChat(items) {
				if it.Role == "front-desk" && it.Thread == nil {
					t.Errorf("%s (running %v): the desk's turn is in the main chat: %+v", c.task, busy, it)
				}
			}
			if got := taskThread(items, c.task); len(got) != 2 || got[0].Role != "front-desk" || got[1].ID != c.id {
				t.Errorf("%s (running %v): thread = %+v", c.task, busy, got)
			}
		}
	}
}

// A desk turn joins a thread only when every page message that started it was said there; a card's chat counts as its
// task's thread (its delivery stores the task), a card reference typed in the main chat does not.
func TestJoinAskedTurns(t *testing.T) {
	items := []Item{
		{ID: "r5", Role: "front-desk", asked: []string{"m5"}, Received: []Received{{Kind: "message", Name: "w"}}}, // his thread wins over a worker
		{ID: "r4", Role: "front-desk", asked: []string{"m3", "m4"}},
		{ID: "r3", Role: "front-desk", asked: []string{"m2", "m3"}},
		{ID: "r2", Role: "front-desk", Task: "other", asked: []string{"m1"}},
		{ID: "r1", Role: "front-desk", asked: []string{"m1"}},
		{ID: "r0", Role: "front-desk", asked: []string{"m0"}},
		{ID: "m5", Role: "user", Task: "inv"},
		{ID: "m4", Role: "user"},
		{ID: "m3", Role: "user", Task: "inv"},
		{ID: "m2", Role: "user", Task: "inv"},
		{ID: "m1", Role: "user", Task: "csv"},
		{ID: "m0", Role: "user"},
	}
	joinAskedTurns(items)
	want := map[string]string{"r5": "inv", "r3": "inv", "r2": "other", "r1": "csv"}
	for _, it := range items {
		if it.Role == "front-desk" && it.Task != want[it.ID] {
			t.Errorf("%s: task %q, want %q", it.ID, it.Task, want[it.ID])
		}
	}
	at := time.Date(2026, 11, 15, 9, 0, 0, 0, ist)
	inbox := []InboxLine{
		{ID: "chat", At: at, Sender: "bob", Text: "roll it out", Task: "customer-checkins", Ref: &CardRef{Card: "1.1", Task: "customer-checkins", Chat: true}},
		{ID: "ref", At: at, Sender: "bob", Text: "what does it mean?", Ref: &CardRef{Card: "2.2", Task: "credits-error-clarity", Title: "Credits"}},
	}
	for _, it := range buildConversation(nil, inbox, nil, "bob", false) {
		if w := map[string]string{"chat": "customer-checkins", "ref": ""}[it.ID]; it.Task != w {
			t.Errorf("%s: task %q, want %q", it.ID, it.Task, w)
		}
		if it.ID == "ref" && it.Ref.Task != "credits-error-clarity" {
			t.Errorf("a card reference names its task for Reply in thread: %+v", it.Ref)
		}
	}
}

// A [task: ...] or [card: ...] reply joins the thread of its task, named by the task or the card, on the desk that asked
// for it; a reference names that thread only there too.
func TestCardTagsJoinTheCardsThread(t *testing.T) {
	e, st := deskCards(t)
	items := []Item{
		{ID: "a", Role: "front-desk", card: "lena-task"},
		{ID: "b", Role: "front-desk", card: "1.1"},
		{ID: "c", Role: "front-desk", card: "2.2", At: forceFrom}, // moe's card: links moe's thread to lena's desk
		{ID: "d", Role: "front-desk", card: "no-such"},            // no task: main chat
		{ID: "e", Role: "front-desk", card: "factory-task", At: forceFrom},
		{ID: "f", Role: "front-desk", card: "lena-alias"},
		{ID: "g", Role: "user", Ref: &ItemRef{Card: "1.1", Task: "lena-alias"}},
		{ID: "h", Role: "user", Ref: &ItemRef{Card: "2.2", Task: "moe-task"}},
		{ID: "i", Role: "front-desk", Task: "moe-task", At: forceFrom}, // [task:] naming another desk's task: its thread, linked here
		{ID: "j", Role: "front-desk", Task: "lena-alias"},              // under the task's own id
	}
	if _, err := st.writer.Exec("INSERT INTO aliases (alias, task_id) VALUES ('lena-alias', 'lena-task')"); err != nil {
		t.Fatal(err)
	}
	e.srv.resolveTasks(context.Background(), &desk{id: "lena.w"}, items)
	// another desk's task gets a thread here too (chat_force.go); a running reply links nothing
	want := map[string]string{"a": "lena-task", "b": "lena-task", "c": "moe-task", "e": "factory-task", "f": "lena-task", "i": "moe-task", "j": "lena-task"}
	for _, it := range items {
		if it.Task != want[it.ID] {
			t.Errorf("%s: task %q, want %q", it.ID, it.Task, want[it.ID])
		}
	}
	if items[6].Ref.Task != "lena-task" || items[7].Ref.Task != "moe-task" {
		t.Errorf("references: %+v, %+v", items[6].Ref, items[7].Ref)
	}
}

// file files any item of a desk's chat into a thread of that desk or General, prints how to undo it, and undoes it.
func TestFileCommand(t *testing.T) {
	e, st := deskCards(t)
	ctx := context.Background()
	var lenas []string
	for _, l := range st.inbox(ctx, "lena.w") {
		lenas = append(lenas, l.ID)
	}
	if len(lenas) == 0 {
		t.Fatal("no message on lena's desk")
	}
	// the desk's chat as the running service lists it: lena's message, a reply, and an item of General
	noList := func(string) ([]Item, error) {
		return []Item{{ID: "turn-7", Task: "lena-task"}, {ID: lenas[0]}, {ID: "g1", Text: "loose"}}, nil
	}
	var out bytes.Buffer
	mark := st.fileMark(ctx, "lena.w")
	if err := runFileCommand(ctx, st, []string{"-desk", "lena.w", "-task", "lena-task", lenas[0], "turn-7"}, &out, noList); err != nil {
		t.Fatal(err)
	}
	want := lenas[0] + ": unfiled -> lena-task; undo: frontdesk-service file -desk lena.w -undo " + lenas[0] + "\n" +
		"turn-7: unfiled -> lena-task; undo: frontdesk-service file -desk lena.w -undo turn-7\n"
	if got := out.String(); got != want {
		t.Errorf("printed %q", got)
	}
	if st.fileMark(ctx, "lena.w") == mark {
		t.Error("an open chat would not see the filing: the mark did not change")
	}
	// the command's own reader (it cannot call the service) sees the desk's messages, with the filing applied
	here := e.srv.deskChat(ctx, "lena.w")
	if i := slices.IndexFunc(here, func(it Item) bool { return it.ID == lenas[0] }); i < 0 || here[i].Task != "lena-task" {
		t.Errorf("read here: %+v", here)
	}
	items := []Item{{ID: lenas[0], Role: "user"}, {ID: "turn-7", Role: "front-desk", Task: "moe-task"}, {ID: "other", Role: "front-desk"}}
	e.srv.applyFiled(ctx, &desk{id: "lena.w"}, items)
	if items[0].Task != "lena-task" || items[1].Task != "lena-task" || !items[1].tagged || items[2].Task != "" {
		t.Errorf("applied: %+v", items)
	}
	out.Reset()
	if err := runFileCommand(ctx, st, []string{"-desk", "lena.w", "-task", "general", "turn-7"}, &out, noList); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.HasPrefix(got, "turn-7: lena-task -> general;") {
		t.Errorf("printed %q", got)
	}
	items = []Item{{ID: "turn-7", Role: "front-desk", Task: "moe-task"}}
	e.srv.applyFiled(ctx, &desk{id: "lena.w"}, items)
	if items[0].Task != "" {
		t.Errorf("filed in General, the item is in %q", items[0].Task)
	}
	for _, args := range [][]string{
		{"-desk", "lena.w", "-task", "moe-task", lenas[0]},           // another desk's thread
		{"-desk", "lena.w", "-task", "lena-task"},                    // no item
		{"-task", "lena-task", lenas[0]},                             // no desk
		{"-desk", "lena.w", lenas[0]},                                // neither -task nor -undo
		{"-desk", "lena.w", "-task", "lena-task", "-undo", lenas[0]}, // both
		{"-desk", "lena.w", "-task", "lena-task", "bad id"},          // not an item id
		{"-desk", "lena.w", "-list", lenas[0]},                       // -list takes no items
		{"-desk", "lena.w", "-task", "general", "not-on-desk"},       // not in the desk's chat
	} {
		if err := runFileCommand(ctx, st, args, &out, noList); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
	out.Reset()
	if err := runFileCommand(ctx, st, []string{"-desk", "lena.w", "-undo", lenas[0], "turn-7"}, &out, noList); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != lenas[0]+": back where the service put it (was filed in lena-task)\nturn-7: back where the service put it (was filed in general)\n" {
		t.Errorf("printed %q", got)
	}
	if filed, _ := st.filedItems(ctx, "lena.w"); len(filed) != 0 || st.fileMark(ctx, "lena.w") != mark {
		t.Errorf("after undo: %v", filed)
	}
	out.Reset()
	list := func(desk string) ([]Item, error) { // -list prints General only
		return []Item{{ID: "t1", Task: "lena-task"}, {ID: "m1", At: time.Unix(0, 0).UTC(), Sender: desk, Text: "a  long\nline"}}, nil
	}
	if err := runFileCommand(ctx, st, []string{"-desk", "lena.w", "-list"}, &out, list); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != `{"id":"m1","at":"1970-01-01T00:00:00Z","sender":"lena.w","text":"a long line"}`+"\n" {
		t.Errorf("listed %q", got)
	}
}

// A reply whose tag names a thread not on this desk stays in the main chat: no turn rule moves it into another thread.
func TestATagForAnotherDesksTaskLinksItsThread(t *testing.T) {
	e, st := deskCards(t)
	ctx := context.Background()
	items := []Item{
		{ID: "w", Role: "front-desk", Task: "moe", tagged: true, At: forceFrom}, // no task moe: an untagged reply
		{ID: "r", Role: "front-desk", Task: "moe-task", tagged: true, At: forceFrom, Running: true, asked: []string{"m"}, Received: []Received{{Kind: "message", Name: "lena-task"}}},
		{ID: "n", Role: "front-desk", Task: "no-such", tagged: true, At: forceFrom},
		{ID: "m", Role: "user", Task: "lena-task"},
		{ID: "h", Role: "front-desk", Task: "moe-task", tagged: true}, // from before forceFrom: stays where it was
	}
	e.srv.resolveTasks(ctx, &desk{id: "lena.w"}, items)
	joinAskedTurns(items)
	joinWorkerTurns(items, func(string) string { return "lena-task" })
	if items[0].Task != "" || items[0].tagged || items[1].Task != "moe-task" || items[2].Task != "" || items[2].tagged || items[4].Task != "" {
		t.Errorf("threads: %+v", items)
	}
	for task, want := range map[string]string{"moe-task": "moe-task", "moe": "", "no-such": ""} {
		if got, err := taskOnDesk(ctx, st, task, "lena.w"); err != nil || got != want {
			t.Errorf("%s on lena's desk: %q, %v", task, got, err)
		}
	}
	old := []Item{{ID: "o", Role: "front-desk", Task: "lena-task", tagged: true}, {ID: "p", Role: "front-desk", Task: "no-such", tagged: true}}
	e.srv.resolveTasks(ctx, &desk{id: "moe"}, old)
	if old[0].Task != "" || !old[0].tagged || !old[1].tagged {
		t.Errorf("a reply from before forceFrom moved or lost its tag (cubic review): %+v", old)
	}
	if got, _ := taskOnDesk(ctx, st, "lena-task", "moe"); got != "" {
		t.Errorf("a reply from before forceFrom linked lena's task to moe's desk")
	}
	if got, _ := taskOnDesk(ctx, st, "lena-task", "moe"); got != "" {
		t.Errorf("a link on lena's desk gave moe a thread: %q", got)
	}
}
