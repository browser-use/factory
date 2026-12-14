package frontdesk

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// A turn should stay unfiled until a reply identifies its task, even if a peer message or partial answer arrives first.
func TestATurnDecidesItsThreadOnlyOnceAnswered(t *testing.T) {
	ctx := context.Background()
	base := forceFrom.Add(24 * time.Hour)
	at := func(sec int) string { return base.Add(time.Duration(sec) * time.Second).Format(time.RFC3339Nano) }
	question := InboxLine{ID: "msg_q", At: base, Sender: "lena.w", Text: "Which color goes on the first label?"}
	asked := jl(t, map[string]any{"type": "user", "uuid": "c1", "timestamp": at(0), "origin": map[string]any{"kind": "channel"},
		"message": map[string]any{"role": "user", "content": "<channel source=\"plugin:frontdesk:frontdesk\" sender=\"lena.w\" " +
			"id=\"msg_q\">\nWhich color goes on the first label?\n</channel>"}})
	tool := func(id string, sec int) string {
		return jl(t, map[string]any{"type": "assistant", "uuid": id, "timestamp": at(sec), "message": map[string]any{"role": "assistant",
			"content": []any{map[string]any{"type": "tool_use", "id": "tu" + id, "name": "Bash", "input": map[string]any{"command": "true"}}}}})
	}
	session := jl(t, map[string]any{"type": "attachment", "uuid": "q1", "timestamp": at(2), "attachment": map[string]any{
		"type": "queued_command", "commandMode": "prompt", "origin": map[string]any{"kind": "peer", "name": "sticker-layout"},
		"prompt": "<cross-session-message from=\"x\" from-name=\"sticker-layout\">\nWait for the sample sheet.\n</cross-session-message>"}})
	text := func(id string, sec int, s string, end bool) string {
		m := map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": s}}}
		if end {
			m["stop_reason"] = "end_turn"
		}
		return jl(t, map[string]any{"type": "assistant", "uuid": id, "timestamp": at(sec), "message": m})
	}
	place := func(t *testing.T, e *deskEnv, busy bool, lines ...string) []Item {
		t.Helper()
		path := writeLines(t, filepath.Join(t.TempDir(), "a.jsonl"), lines...)
		items := buildConversation([]string{path}, []InboxLine{question}, nil, login, busy)
		e.srv.placeItems(ctx, &desk{id: "lena.w"}, items)
		return items
	}
	where := func(t *testing.T, st *store) (string, bool) {
		t.Helper()
		filed, err := st.filedItems(ctx, "lena.w")
		if err != nil {
			t.Fatal(err)
		}
		task, ok := filed["msg_q"]
		return task, ok
	}
	answer := "Use blue for the first label."
	tagged := "[task: lena-task]\n[state: waiting:sample-sheet]\n" + answer

	t.Run("split by a session's message", func(t *testing.T) {
		e, st := deskCards(t)
		for _, busy := range []bool{true, false} { // the page may read the turn between two of its steps as idle
			place(t, e, busy, asked, tool("a1", 1), session, tool("a2", 3))
			if task, ok := where(t, st); ok {
				t.Fatalf("busy %v: the split turn's empty part filed the question in %q before any answer", busy, task)
			}
		}
		place(t, e, false, asked, tool("a1", 1), session, tool("a2", 3), text("a3", 110, tagged, true))
		if task, _ := where(t, st); task != "lena-task" {
			t.Fatalf("question filed in %q, want lena-task, the thread its answer named", task)
		}
	})

	t.Run("untagged words while running", func(t *testing.T) {
		e, st := deskCards(t)
		place(t, e, true, asked, tool("a1", 4), text("a2", 37, "Checking the sticker palette.", false), tool("a3", 40))
		if task, ok := where(t, st); ok {
			t.Fatalf("a running turn's first words filed the question in %q", task)
		}
		place(t, e, false, asked, tool("a1", 4), text("a2", 37, "Checking the sticker palette.", false), tool("a3", 40),
			text("a4", 60, tagged, true))
		if task, _ := where(t, st); task != "lena-task" {
			t.Fatalf("question filed in %q, want lena-task", task)
		}
	})

	// Codex review: a split-off part with words in it, read while the page saw the turn as idle, decides nothing either.
	t.Run("split part with progress words, read as idle", func(t *testing.T) {
		e, st := deskCards(t)
		place(t, e, false, asked, text("a1", 1, "Looking at the image.", false), session, tool("a2", 3))
		if task, ok := where(t, st); ok {
			t.Fatalf("progress words filed the question in %q before the turn ended", task)
		}
		place(t, e, false, asked, text("a1", 1, "Looking at the image.", false), session, tool("a2", 3), text("a3", 30, tagged, true))
		if task, _ := where(t, st); task != "lena-task" {
			t.Fatalf("question filed in %q, want lena-task", task)
		}
	})

	// cubic review: an [area: …] tag in a split-off part still keeps the turn in General after an untagged final answer.
	t.Run("area tag in a split part", func(t *testing.T) {
		e, st := deskCards(t)
		place(t, e, false, asked, text("a1", 1, "[area: Front desk]\nLooking.", false), session, tool("a2", 3),
			text("a3", 30, answer, true))
		if task, ok := where(t, st); ok {
			t.Fatalf("an area answer's turn filed the question in %q", task)
		}
	})

	t.Run("state-only answer still threads", func(t *testing.T) {
		e, st := deskCards(t)
		place(t, e, false, asked, tool("a1", 1), text("a2", 20, "[state: done]", true))
		if task, _ := where(t, st); task == "" || task == "lena-task" {
			t.Fatalf("question filed in %q, want its own new thread", task)
		}
	})

	t.Run("finished untagged answer still threads", func(t *testing.T) {
		e, st := deskCards(t)
		place(t, e, false, asked, tool("a1", 1), text("a2", 20, answer, true))
		if task, _ := where(t, st); task == "" || task == "lena-task" {
			t.Fatalf("question filed in %q, want its own new thread", task)
		}
	})

	t.Run("split turn with an untagged second half threads", func(t *testing.T) {
		e, st := deskCards(t)
		place(t, e, false, asked, tool("a1", 1), session, tool("a2", 3), text("a3", 30, answer, true))
		if task, _ := where(t, st); task == "" || task == "lena-task" {
			t.Fatalf("question filed in %q, want its own new thread", task)
		}
	})

	// The desk said nothing to it, so it stays in General, visible, until an answer or a mv places it.
	t.Run("a turn that ends with nothing", func(t *testing.T) {
		e, st := deskCards(t)
		place(t, e, false, asked, tool("a1", 1), session, tool("a2", 3), jl(t, map[string]any{"type": "assistant", "uuid": "a3",
			"timestamp": at(5), "message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{}}}))
		if task, ok := where(t, st); ok {
			t.Fatalf("a turn that said nothing filed the question in %q", task)
		}
	})
}
