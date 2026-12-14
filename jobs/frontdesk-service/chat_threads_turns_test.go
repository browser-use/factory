package frontdesk

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A new main-chat question does not inherit the task of an unrelated card or peer message.
func TestAMainChatTurnStaysInTheMainChat(t *testing.T) {
	at := time.Date(2026, 11, 17, 2, 13, 0, 0, ist)
	const (
		asked  = "msg_sample_list"
		thread = "msg_thread"
		card   = "desk-line-answered-1"
	)
	inbox := []InboxLine{
		{ID: asked, At: at, Sender: "bob", Text: "List the postcards in the sample pack."},
		{ID: thread, At: at, Sender: "bob", Text: "go", Task: "inv"},
		{ID: card, At: at, Sender: deskLinesSender, Text: "card answered · print-moon-card · Moon postcard · approved by bob · " + cardPage + "1.1"},
	}
	person := pageLine(t, asked, 1, "bob", inbox[0].Text)
	inThread := pageLine(t, thread, 1, "bob", "go\n\nThread: inv (typed in that task's thread: pass it to the task's worker, and answer with a [task: inv] reply)")
	cardLine := pageLine(t, card, 2, deskLinesSender, inbox[2].Text)
	factoryMain := jl(t, map[string]any{"type": "attachment", "uuid": "q1", "timestamp": ts(4), "attachment": map[string]any{"type": "queued_command", "commandMode": "prompt",
		"prompt": "<cross-session-message from=\"x\" from-name=\"Factory main\">\nplease get his approval for example PR #7\n</cross-session-message>",
		"origin": map[string]any{"kind": "peer", "name": "Factory main", "body": "please get his approval for example PR #7"}}})
	scheduled := jl(t, map[string]any{"type": "user", "uuid": "sched", "timestamp": ts(3), "promptSource": "system", "message": map[string]any{"role": "user", "content": "scheduled check"}})
	compact := jl(t, map[string]any{"type": "user", "uuid": "compact", "timestamp": ts(3), "isCompactSummary": true, "message": map[string]any{"role": "user", "content": "summary"}})
	for _, c := range []struct {
		name  string
		lines []string
		want  map[string]string // reply id -> its thread
	}{
		{"a card answered, then an untagged reply", []string{person, cardLine, say(t, "r", 5, "Here is the list.")}, map[string]string{"r": ""}},
		{"Factory main's message absorbed mid-turn", []string{person, toolCall(t, "t1", 3, "Bash"), factoryMain, say(t, "r", 5, "Here is the list.")}, map[string]string{"r": ""}},
		{"Factory main's message after the desk wrote", []string{person, say(t, "r0", 3, "Reading the DM."), factoryMain, say(t, "r", 5, "Here is the list.")}, map[string]string{"r0": "", "r": ""}},
		{"a tag wins", []string{person, cardLine, say(t, "r", 5, "[task: card-list] Here is the list.")}, map[string]string{"r": "card-list"}},
		{"a thread's message keeps its turn", []string{inThread, cardLine, factoryMain, say(t, "r", 5, "Passed on.")}, map[string]string{"r": "inv"}},
		{"a card line alone", []string{cardLine, say(t, "r", 5, "Noted.")}, map[string]string{"r": "print-moon-card"}},
		{"Factory main alone", []string{factoryMain, say(t, "r", 5, "On it.")}, map[string]string{"r": "print-moon-card"}},
		// once the desk ended the person's turn, a later turn is the later line's own (Codex review)
		{"answered, then a scheduled check, then Factory main", []string{inThread, ended(t, "r0", 2, "Passed on."), scheduled, peer(t, "p", 4, "Factory main", "done"), say(t, "r", 5, "Noted.")},
			map[string]string{"r0": "inv", "r": "print-moon-card"}},
		{"answered, then compaction, then Factory main", []string{inThread, ended(t, "r0", 2, "Passed on."), compact, peer(t, "p", 4, "Factory main", "done"), say(t, "r", 5, "Noted.")},
			map[string]string{"r0": "inv", "r": "print-moon-card"}},
		{"answered, then Factory main queued", []string{inThread, ended(t, "r0", 2, "Passed on."), factoryMain, say(t, "r", 5, "Noted.")},
			map[string]string{"r0": "inv", "r": "print-moon-card"}},
	} {
		path := writeLines(t, filepath.Join(t.TempDir(), "a.jsonl"), c.lines...)
		items := buildConversation([]string{path}, inbox, nil, "bob", false)
		joinAskedTurns(items)
		joinWorkerTurns(items, func(s string) string { return map[string]string{"Factory main": "print-moon-card"}[s] })
		seen := 0
		for _, it := range items {
			if want, ok := c.want[it.ID]; ok {
				seen++
				if it.Task != want {
					t.Errorf("%s: reply %s in thread %q, want %q", c.name, it.ID, it.Task, want)
				}
			}
		}
		if seen != len(c.want) {
			t.Errorf("%s: found %d of the replies %v in %+v", c.name, seen, c.want, items)
		}
	}
}

// A permanent session is no task's worker, even when a task names it as its session: Factory main's message about one
// task must not take a reply into another task's thread, also by the resumed-worker name fallback (Codex review).
func TestWorkerTasksLeaveOutPermanentSessions(t *testing.T) {
	e, st := deskCards(t)
	if _, err := st.writer.Exec("UPDATE tasks SET session = 'Factory main' WHERE id = 'factory-task'"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if got := e.srv.workerTasks(ctx, &desk{id: primaryAdminLogin})("Factory main"); got != "factory-task" {
		t.Fatalf("without the watchdog list, Factory main -> %q", got)
	}
	e.srv.cfg.watchdogPath = filepath.Join(t.TempDir(), "watchdog")
	if err := os.WriteFile(e.srv.cfg.watchdogPath, []byte("SESSIONS=\"Front desk|a\nFactory main|b\nfactory-task-2|c\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tasks := e.srv.workerTasks(ctx, &desk{id: primaryAdminLogin})
	for name, want := range map[string]string{"Factory main": "", "factory-task-2": "", "factory-task": "factory-task", "factory-task-3": "factory-task"} {
		if got := tasks(name); got != want {
			t.Errorf("%s -> %q, want %q", name, got, want)
		}
	}
}

// ended is a desk reply that ends its turn, as Claude records it.
func ended(t *testing.T, id string, sec int, text string) string {
	t.Helper()
	return jl(t, map[string]any{"type": "assistant", "uuid": id, "timestamp": ts(sec),
		"message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": text}}}})
}
