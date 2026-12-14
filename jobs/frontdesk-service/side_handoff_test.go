package frontdesk

import (
	"context"
	"strings"
	"testing"
	"time"
)

// waitInbox waits for a desk's inbox to hold n lines, as a handoff lands just after the reply ends.
func waitInbox(t *testing.T, cfg config, desk string, n int) []InboxLine {
	t.Helper()
	for range 100 {
		if in := cfg.store.inbox(context.Background(), desk); len(in) >= n {
			return in
		}
		time.Sleep(20 * time.Millisecond)
	}
	return cfg.store.inbox(context.Background(), desk)
}

// A reply that ends with [handoff] puts the message it answers, same sender and words, into its own desk's inbox, where
// the ledger accepts it; the page never shows the line, and a reply without it hands over nothing.
func TestSideHandoffCarriesTheSendersWord(t *testing.T) {
	stubClaude(t, `printf '%s\n' '{"type":"result","result":"Front desk records it.\n[handoff]","is_error":false}'`)
	_, cfg := fixture(t)
	h := newServer(cfg).handler()
	sideDesk(t, cfg, "live-session")
	if w := sidePost(t, h, "admin", testChat, "go, approve the release", nil); w.Code != 202 {
		t.Fatalf("post = %d %s", w.Code, w.Body)
	}
	if r, _ := sideRead(t, h, testChat); r.Text != "Front desk records it." {
		t.Errorf("page shows %q", r.Text)
	}
	inbox := waitInbox(t, cfg, "admin", 1)
	if len(inbox) != 1 || inbox[0].Side == nil || inbox[0].Side.Chat != testChat || inbox[0].Sender != "admin" || inbox[0].Text != "go, approve the release" {
		t.Fatalf("inbox = %+v", inbox)
	}
	said, err := approvingMessage(context.Background(), cfg.store, inbox[0].ID)
	if err != nil || said.Text != "go, approve the release" {
		t.Fatalf("ledger reads %+v, %v", said, err)
	}
	if text := withFiles(inbox[0]); !strings.HasPrefix(text, "go, approve the release\n\nHanded over from a side chat (11111111)") {
		t.Errorf("desk sees %q", text)
	}
}

func TestSideReplyWithoutHandoffStaysInTheSideChat(t *testing.T) {
	stubClaude(t, sideAnswer)
	_, cfg := fixture(t)
	h := newServer(cfg).handler()
	sideDesk(t, cfg, "live-session")
	if w := sidePost(t, h, "admin", testChat, "go", nil); w.Code != 202 {
		t.Fatalf("post = %d %s", w.Code, w.Body)
	}
	sideRead(t, h, testChat)
	time.Sleep(200 * time.Millisecond)
	if in := cfg.store.inbox(context.Background(), "admin"); len(in) != 0 {
		t.Errorf("inbox = %+v", in)
	}
}

// A side chat that still writes an [ask: ...] line shows no such line: its waits are cards.
func TestSideReplyDropsAskLines(t *testing.T) {
	stubClaude(t, `printf '%s\n' '{"type":"result","result":"Two ways.\n[ask: Which? | Yes | No]","is_error":false}'`)
	_, cfg := fixture(t)
	h := newServer(cfg).handler()
	sideDesk(t, cfg, "live-session")
	if w := sidePost(t, h, "admin", testChat, "which?", nil); w.Code != 202 {
		t.Fatalf("post = %d %s", w.Code, w.Body)
	}
	if r, _ := sideRead(t, h, testChat); r.Text != "Two ways." {
		t.Errorf("page shows %q", r.Text)
	}
}

// Only a closing [handoff] line hands over; one quoted mid-reply is text.
func TestHandoffLineOnlyClosesAReply(t *testing.T) {
	for text, want := range map[string]bool{
		"Done.\n[handoff]":                  true,
		"Done.\n  [handoff]  \n":            true,
		"[handoff]":                         true,
		"quoted:\n[handoff]\nnot a handoff": false,
		"Done. [handoff]":                   false,
	} {
		if got := handoffLine.MatchString(text); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}

// A test login's word never counts, so its side chat is not told otherwise.
func TestSideChatRoleSaysWhoseWordCounts(t *testing.T) {
	if !strings.Contains(sideChatRole("admin"), "count as their own word") {
		t.Error("Admin's side chat does not act on his word")
	}
	if strings.Contains(sideChatRole("local-codex"), "count as their own word") {
		t.Error("local-codex's words count")
	}
}
