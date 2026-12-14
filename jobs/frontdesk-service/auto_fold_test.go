package frontdesk

import (
	"path/filepath"
	"testing"
	"time"
)

// An automatic event and the desk's reply fold together; person messages, replies to them, and notifications stand alone.
func TestAutomaticEventsFoldWithTheirRepliesByStructure(t *testing.T) {
	at := func(sec int) time.Time { return time.Date(2026, 12, 6, 5, 0, sec, 0, time.UTC) }
	inbox := []InboxLine{
		{ID: "m1", At: at(1), Sender: "admin", Text: "status?"},
		{ID: "c1", At: at(10), Sender: "local-codex", Text: "[From Codex crosstalk:mvp061-part-001] cancelled"},
		{ID: "c2", At: at(20), Sender: "local-codex", Text: "[From Codex crosstalk:mvp061-part-002] cancelled"},
		{ID: "c3", At: at(30), Sender: "local-codex", Text: "[From Codex crosstalk:mvp061-part-003] finished"},
		{ID: "k1", At: at(40), Sender: deskLinesSender, Text: "report posted · x · y"},
		{ID: "g1", At: at(50), Sender: githubSender, Text: "github · PR merged"},
	}
	path := filepath.Join(t.TempDir(), "a.jsonl")
	writeLines(t, path,
		pageLine(t, "m1", 1, "admin", "status?"), ended(t, "r1", 5, "All green."),
		pageLine(t, "c1", 10, "local-codex", inbox[1].Text), ended(t, "rc1", 12, "​"),
		pageLine(t, "c2", 20, "local-codex", inbox[2].Text), ended(t, "rc2", 22, "Codex cancelled part 2 because the run was stopped; nothing to do."),
		pageLine(t, "c3", 30, "local-codex", inbox[3].Text), ended(t, "rc3", 32, "[notify]\nPart 3 is done: the build is ready."),
		pageLine(t, "k1", 40, deskLinesSender, inbox[4].Text), ended(t, "rk1", 42, "Noted."),
		pageLine(t, "g1", 50, githubSender, inbox[5].Text), ended(t, "rg1", 52, "[quiet]"))
	got := map[string]Item{}
	for _, it := range buildChat([]string{path}, inbox, nil, "admin", false, true) {
		got[it.ID] = it
	}
	for id, auto := range map[string]bool{
		"m1": false, "r1": false, // a person's message and the reply to it
		"c1": true, "rc1": true, // an empty reply folds with its line
		"c2": true, "rc2": true, // so does a long one
		"c3": true, "rc3": false, // [notify] puts the reply before the person
		"k1": true, "rk1": true, "g1": true, "rg1": true,
	} {
		it, ok := got[id]
		if !ok {
			t.Errorf("%s is not in the chat", id)
			continue
		}
		if it.Auto != auto {
			t.Errorf("%s (%s %q): auto %v, want %v", id, it.Sender, it.Text, it.Auto, auto)
		}
	}
	if got["rc3"].Text != "Part 3 is done: the build is ready." || got["rg1"].Text != "" || !got["rg1"].Quiet {
		t.Fatalf("control tags are metadata, not words: notify=%+v quiet=%+v", got["rc3"], got["rg1"])
	}
}
