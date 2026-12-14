package frontdesk

import (
	"context"
	"encoding/json"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Every stored desk message appears in the chronological view regardless of sender or thread.
func TestEveryStoredDeskMessageIsInTheMainChat(t *testing.T) {
	e := deskFixture(t)
	if w := e.post(lena, "", "hi"); w.Code != 202 {
		t.Fatal(w.Code, w.Body)
	}
	st := e.srv.cfg.store
	at := time.Now().In(ist)
	for i, sender := range []string{githubSender, "Review worker", deskLinesSender, lena} {
		l := InboxLine{ID: "stored-" + strconv.Itoa(i), At: at.Add(time.Duration(i) * time.Second), Sender: sender, Text: "a line from " + sender}
		if sender == lena {
			l.Task = "lena-task" // typed in a thread
		}
		if err := st.addMessage(context.Background(), "lena.w", l); err != nil {
			t.Fatal(err)
		}
	}
	stored := st.inbox(context.Background(), "lena.w")
	if len(stored) < 5 {
		t.Fatalf("stored %d lines", len(stored))
	}
	w := e.call("GET", "/conversation?"+url.Values{"as": {lena}, "view": {"all"}, "page_size": {strconv.Itoa(maxPageSize)}}.Encode(), "")
	var c Conversation
	if err := json.Unmarshal(w.Body.Bytes(), &c); w.Code != 200 || err != nil {
		t.Fatal(w.Code, w.Body, err)
	}
	shown := map[string]bool{}
	for _, it := range c.Items {
		shown[it.ID] = true
	}
	for _, l := range stored {
		if !shown[l.ID] {
			t.Errorf("stored message %s from %s is not in the main chat", l.ID, l.Sender)
		}
	}
	if c.Total != len(c.Items) {
		t.Errorf("total %d, items %d", c.Total, len(c.Items))
	}
	for _, path := range []string{"/conversation?", "/conversation/stream?"} {
		for _, q := range []url.Values{{"as": {lena}, "view": {"threads"}}, {"as": {lena}, "view": {"all"}, "task": {"lena-task"}}, {"as": {lena}, "view": {"all"}, "filter": {"waiting"}}} {
			if w := e.call("GET", path+q.Encode(), ""); w.Code != 400 {
				t.Errorf("%s%v: %d", path, q, w.Code)
			}
		}
	}
}

// A desk reply carries the id of the person's message it answers; a turn only service lines started answers nobody's,
// and service reminders are not a person's words.
func TestARepliesNameThePersonsMessageTheyAnswer(t *testing.T) {
	at := func(sec int) time.Time { return time.Date(2026, 11, 4, 7, 0, sec, 0, time.UTC) }
	inbox := []InboxLine{
		{ID: "m1", At: at(1), Sender: "bob", Text: "is it live?"},
		{ID: "c1", At: at(2), Sender: deskLinesSender, Text: "Codex has not answered"},
		{ID: "m2", At: at(20), Sender: "bob", Text: "and the docs?"},
		{ID: "g1", At: at(40), Sender: githubSender, Text: "PR merged"},
	}
	path := filepath.Join(t.TempDir(), "a.jsonl")
	writeLines(t, path,
		pageLine(t, "m1", 1, "bob", "is it live?"), pageLine(t, "c1", 2, deskLinesSender, "Codex has not answered"), ended(t, "r1", 5, "Yes."),
		pageLine(t, "c2", 10, deskLinesSender, "still nothing"), ended(t, "r2", 12, "Asked Codex again."),
		pageLine(t, "m2", 20, "bob", "and the docs?"), ended(t, "r3", 25, "Not yet."),
		pageLine(t, "g1", 40, githubSender, "PR merged"), ended(t, "r4", 42, "[quiet]"))
	inbox = append(inbox, InboxLine{ID: "c2", At: at(10), Sender: deskLinesSender, Text: "still nothing"})
	items := buildChat([]string{path}, inbox, nil, "bob", false, true)
	got := map[string]Item{}
	for _, it := range items {
		got[it.ID] = it
	}
	for id, want := range map[string]string{"r1": "m1", "r2": "", "r3": "m2", "r4": ""} {
		if it, ok := got[id]; !ok || it.Answers != want {
			t.Errorf("%s answers %q, want %q (%+v)", id, it.Answers, want, it)
		}
	}
	if isPerson(got["c1"]) {
		t.Error("a service reminder counts as a person's message")
	}
	if _, ok := got["g1"]; !ok {
		t.Error("the GitHub line is left out of the full list")
	}
	threaded := buildChat([]string{path}, inbox, nil, "bob", false, false)
	for _, it := range threaded {
		if it.ID == "g1" || it.ID == "r4" {
			t.Errorf("the threaded chat shows %s", it.ID)
		}
	}
}

// A desk reply carries a Codex line's request only when that line alone reached its turn: a wrong link is worse than none.
func TestAReplyToOneCodexLineLinksToItsTurn(t *testing.T) {
	at := time.Date(2026, 11, 4, 7, 0, 0, 0, time.UTC)
	ref := CrosstalkRef{Agent: "cyprus-codex", Message: "m_ask"}
	inbox := []InboxLine{
		{ID: "c1", At: at, Sender: "Review worker", Text: "[From Codex cyprus:noop] done", Crosstalk: &ref},
		{ID: "c2", At: at, Sender: "Review worker", Text: "[From Codex cyprus:other] done", Crosstalk: &CrosstalkRef{Agent: "cyprus-codex", Message: "m_other"}},
		{ID: "old", At: at, Sender: "Review worker", Text: "a line that answers no request"},
		{ID: "m1", At: at, Sender: login, Text: "is it done?"},
		{ID: "follow", At: at, Sender: deskLinesSender, Text: "Codex has not answered"},
	}
	codex := pageLine(t, "c1", 1, "Review worker", inbox[0].Text)
	reply := ended(t, "r", 8, "It is done.")
	queued := func(origin map[string]any, prompt string) string {
		return jl(t, map[string]any{"type": "attachment", "uuid": "q1", "timestamp": ts(4), "attachment": map[string]any{"type": "queued_command",
			"commandMode": "prompt", "prompt": prompt, "origin": origin}})
	}
	systemLine := func(sender string) string { return pageLine(t, "s1", 2, sender, "PR merged") }
	channel := func(sender, id string) string {
		return `<channel source="plugin:frontdesk:frontdesk" sender="` + sender + `" id="` + id + `">` + "\nwords\n</channel>"
	}
	scheduled := jl(t, map[string]any{"type": "user", "uuid": "sched", "timestamp": ts(3), "promptSource": "system",
		"message": map[string]any{"role": "user", "content": "scheduled check"}})
	compact := jl(t, map[string]any{"type": "user", "uuid": "compact", "timestamp": ts(3), "isCompactSummary": true,
		"message": map[string]any{"role": "user", "content": "summary"}})
	toolResult := jl(t, map[string]any{"type": "user", "uuid": "tr", "timestamp": ts(4),
		"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "call-t1", "content": "ok"}}}})
	for _, c := range []struct {
		name  string
		lines []string
		busy  bool
		want  map[string]string // reply id -> the request it links to
	}{
		{"the line alone", []string{codex, reply}, false, map[string]string{"r": "m_ask"}},
		{"with steps", []string{codex, toolCall(t, "t1", 3, "Bash"), toolResult, reply}, false, map[string]string{"r": "m_ask"}},
		{"a compaction in the turn", []string{codex, toolCall(t, "t1", 2, "Bash"), compact, reply}, false, map[string]string{"r": "m_ask"}},
		{"a tagged reply", []string{codex, ended(t, "r", 8, "[task: noop]\n[state: done]\nIt is done.")}, false, map[string]string{"r": "m_ask"}},
		{"an earlier turn of another sort", []string{pageLine(t, "m1", 0, login, "is it done?"), ended(t, "p", 1, "Asking."), codex, reply}, false, map[string]string{"p": "", "r": "m_ask"}},
		{"a turn after a GitHub line's", []string{systemLine(githubSender), ended(t, "p", 3, "Merged."), pageLine(t, "c1", 4, "Review worker", "x"), reply}, false, map[string]string{"p": "", "r": "m_ask"}},
		{"two Codex turns", []string{codex, ended(t, "a", 2, "One."), pageLine(t, "c2", 3, "Review worker", "x"), reply}, false, map[string]string{"a": "m_ask", "r": "m_other"}},

		{"a line that answers no request", []string{pageLine(t, "old", 1, "Review worker", "x"), reply}, false, map[string]string{"r": ""}},
		{"a line the desk does not hold", []string{pageLine(t, "gone", 1, "Review worker", "x"), reply}, false, map[string]string{"r": ""}},
		{"a person's message", []string{pageLine(t, "m1", 1, login, "is it done?"), reply}, false, map[string]string{"r": ""}},
		{"a person's message in the turn", []string{codex, queued(nil, channel(login, "m1")), reply}, false, map[string]string{"r": ""}},
		{"two Codex lines", []string{codex, pageLine(t, "c2", 2, "Review worker", "x"), reply}, false, map[string]string{"r": ""}},
		{"a person's message in the turn, as its channel sends it", []string{codex, queued(map[string]any{"kind": "channel"}, channel(login, "m1")), reply}, false, map[string]string{"r": ""}},
		{"a message between two turns", []string{ended(t, "p", 0, "Hi."), queued(map[string]any{"kind": "channel"}, channel(login, "m1")), pageLine(t, "c1", 5, "Review worker", "x"), reply}, false, map[string]string{"r": ""}},
		{"a message after the turn ended", []string{codex, reply, queued(map[string]any{"kind": "channel"}, channel(login, "m1"))}, true, map[string]string{"r": ""}},
		{"text put into the turn", []string{codex, jl(t, map[string]any{"type": "user", "uuid": "i1", "timestamp": ts(4), "message": map[string]any{"role": "user", "content": "more"}}), reply}, false, map[string]string{"r": ""}},
		{"a turn that stopped halfway", []string{ended(t, "p", 0, "Hi."), codex, say(t, "r", 8, "It is")}, false, map[string]string{"r": ""}},
		{"two Codex lines, one queued", []string{codex, queued(nil, channel("Review worker", "c2")), reply}, false, map[string]string{"r": ""}},
		{"a follow-up line", []string{codex, pageLine(t, "follow", 2, deskLinesSender, "x"), reply}, false, map[string]string{"r": ""}},
		{"a GitHub line", []string{codex, systemLine(githubSender), reply}, false, map[string]string{"r": ""}},
		{"a GitHub line in the turn", []string{codex, queued(nil, channel(githubSender, "s1")), reply}, false, map[string]string{"r": ""}},
		{"a notice in the turn", []string{codex, queued(nil, "<task-notification><summary>done</summary></task-notification>"), reply}, false, map[string]string{"r": ""}},
		{"a session's message", []string{codex, peer(t, "p1", 2, "worker", "hi"), reply}, false, map[string]string{"r": ""}},
		{"a scheduled prompt", []string{codex, scheduled, reply}, false, map[string]string{"r": ""}},
		{"a turn split in two replies", []string{codex, say(t, "a", 2, "Looking."), queued(map[string]any{"kind": "peer", "name": "worker", "body": "hi"}, "hi"), reply}, false, map[string]string{"a": "", "r": ""}},
		{"a turn split by a line the chat leaves out", []string{codex, say(t, "a", 2, "Looking."), pageLine(t, "s1", 3, githubSender, "PR merged"), ended(t, "r", 8, "[quiet]")}, false, map[string]string{"a": ""}},
		{"a turn split by a compaction", []string{codex, say(t, "a", 2, "Looking."), compact, reply}, false, map[string]string{"a": "", "r": ""}},
		{"a line that came twice", []string{codex, ended(t, "a", 2, "Done."), strings.ReplaceAll(codex, "u-c1", "u-c1-again"), reply}, false, map[string]string{"a": "", "r": ""}},
		{"a quiet reply", []string{codex, ended(t, "r", 8, "[quiet] Nothing new.")}, false, map[string]string{"r": ""}},
		{"a reply still being written", []string{ended(t, "p", 0, "Hi."), codex, say(t, "r", 8, "It is")}, true, map[string]string{"r": ""}},
		{"a reply to the turn after it", []string{codex, ended(t, "a", 2, "[quiet]"), pageLine(t, "m1", 3, login, "and?"), reply}, false, map[string]string{"r": ""}},
	} {
		for _, all := range []bool{true, false} {
			path := writeLines(t, filepath.Join(t.TempDir(), "a.jsonl"), c.lines...)
			got := map[string]Item{}
			for _, it := range buildChat([]string{path}, inbox, nil, login, c.busy, all) {
				got[it.ID] = it
			}
			for id, want := range c.want {
				var target CrosstalkRef
				if want != "" {
					target = CrosstalkRef{Agent: "cyprus-codex", Message: want}
				}
				it, ok := got[id]
				if c.name == "a message after the turn ended" && it.Running {
					t.Errorf("%s: reply %s runs", c.name, id)
				}
				if !ok {
					t.Errorf("%s: reply %s is not shown", c.name, id)
				} else if link := it.Crosstalk; (link == nil) != (want == "") || link != nil && *link != target {
					t.Errorf("%s (all %v): reply %s links to %v, want %q", c.name, all, id, link, want)
				}
			}
			if c1 := got["c1"]; c1.Crosstalk == nil || *c1.Crosstalk != ref {
				t.Errorf("%s: the Codex line links to %v", c.name, c1.Crosstalk)
			}
		}
	}
	// what desk say posted belongs to no turn
	items := []Item{{ID: "c1", Sender: "Review worker", Crosstalk: &ref}, {ID: "s", Role: "front-desk", Said: true, Text: "Done.", asked: []string{"c1"}}}
	if setCrosstalk(items); items[1].Crosstalk != nil {
		t.Error("a said reply links to a turn")
	}
}
