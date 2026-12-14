package frontdesk

import (
	"context"
	"strings"
	"testing"
	"time"
)

// An [ask: ...] line in a desk reply makes no card, so a person may never see the question: the chat
// drops the line, and the desk is told once, in the reply's thread, to post the question with frontdesk-service ask.
func TestAskLineInADeskReplyIsDroppedAndTheDeskTold(t *testing.T) {
	ctx := context.Background()
	s, st, _, _ := structuralFixture(t)
	now := time.Now()
	var said []string
	for i, reply := range []string{
		"[task: launch]\nThe export fix passed CI (#10). Merge it?\n[ask: Merge #10? | 1: Merge (recommended) | 2: Not yet]",
		"[task: launch]\nNo question here, only [ask: words] inside a line.",
		"[task: launch]\nTo be edited.",
	} {
		id, err := st.addSay(ctx, primaryAdminLogin, reply, now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		said = append(said, id)
	}
	sync := func() {
		t.Helper()
		for range 2 { // a second pass tells nothing again
			if err := s.syncDeskChat(ctx, primaryAdminLogin); err != nil {
				t.Fatal(err)
			}
		}
	}
	sync()
	// after a restart, replies written before it are edited to carry ask lines: each edit is read as a reply is (chat_tidy.go
	// applyTidy) and told by when it was made, the reply already told about once included
	s.typedSince = now.Add(30 * time.Second)
	for id, words := range map[string]string{
		said[2]: "Edited, no question in the words.\n[ask: Ship it? | Ship | Hold]",
		said[0]: "Merge it now?\n[ask: Merge now? | Merge | Hold]",
	} {
		if err := st.tidyItem(ctx, primaryAdminLogin, "launch", id, &words, now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	sync()
	for _, it := range s.deskChat(ctx, primaryAdminLogin) {
		if strings.Contains(it.Text, "\n[ask:") || strings.HasPrefix(it.Text, "[ask:") {
			t.Errorf("the chat shows an ask line: %q", it.Text)
		}
		if strings.Contains(it.Text, "No question here") && !strings.Contains(it.Text, "[ask: words]") {
			t.Errorf("words inside a line were dropped: %q", it.Text)
		}
	}
	var told []InboxLine
	for _, l := range st.inbox(ctx, primaryAdminLogin) {
		if l.Sender == askLineSender {
			told = append(told, l)
		}
	}
	all := ""
	for _, l := range told {
		all += l.Text
	}
	if len(told) != 3 || told[0].Task != "launch" || !strings.Contains(told[0].Text, "frontdesk-service ask") ||
		!strings.Contains(all, "Merge #10?") || !strings.Contains(all, "Ship it?") || !strings.Contains(all, "Merge now?") {
		t.Fatalf("told: %+v", told)
	}
	if wordCounts(askLineSender) || !systemSenders[askLineSender] {
		t.Error("the note must be a system line whose words never count")
	}
}

func TestCutAskLines(t *testing.T) {
	for _, c := range []struct{ in, text, asks string }{
		{"Merge it?\n[ask: Merge #10? | Merge | Not yet]", "Merge it?", "[ask: Merge #10? | Merge | Not yet]"},
		{"[ask: First? | a | b]\nWords.\n  [ask: Second? | c]  \nMore.", "Words.\nMore.", "[ask: First? | a | b]\n[ask: Second? | c]"},
		{"Only [ask: inside] a line.", "Only [ask: inside] a line.", ""},
		{"No ask.", "No ask.", ""},
		{"Hard break  \n[ask: q]\n", "Hard break  ", "[ask: q]"},
	} {
		text, asks := cutAskLines(c.in)
		if text != c.text || asks != c.asks {
			t.Errorf("%q: got %q, %q", c.in, text, asks)
		}
	}
}
