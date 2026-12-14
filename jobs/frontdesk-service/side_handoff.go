package frontdesk

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"time"
)

// A side-chat message is its sender's word, as verified by the dashboard, like one typed in the main chat. What only the
// desk may do with it (record an approval, answer a card) the side chat hands over by ending its reply with a [handoff]
// line. The service then puts the message that started that reply, same sender and words, into the desk's inbox, where
// `ledger add --message <id>` finds it. Only the service knows which message a reply answers, so a side chat can hand over
// nothing but the message it is answering, and only to its own desk; it adds no words of its own.

// handoffLine is the reply's closing [handoff] line, which the page never shows; one anywhere else is only text.
var handoffLine = regexp.MustCompile(`(?:^|\n)[ \t]*\[handoff\]\s*$`)

// SideHandoff marks an inbox line that a side chat handed over.
type SideHandoff struct {
	Chat       string    `json:"chat"`
	Transcript string    `json:"transcript,omitempty"` // the side chat's own record of what it did
	Files      []FileRef `json:"files,omitempty"`      // the message's attachments, kept on this VM only
}

// handOver puts the side-chat message l into desk x's inbox, once.
func (s *server) handOver(ctx context.Context, x *desk, chat, fork string, l InboxLine) bool {
	l.Side = &SideHandoff{Chat: chat, Files: l.Files}
	if found, _ := filepath.Glob(filepath.Join(s.cfg.projectsDir, "*", fork+".jsonl")); len(found) > 0 {
		l.Side.Transcript = found[0]
	}
	l.Files = nil // the page serves only files stored in the bucket, which side-chat files are not
	if err := s.deliver(ctx, x, l); err != nil {
		slog.Error(fmt.Sprintf("side chat: hand %s to desk %s: %v", l.ID, x.id, err))
		return false
	}
	s.wake(x, false, time.Now())
	return true
}
