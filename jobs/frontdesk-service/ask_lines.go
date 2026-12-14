package frontdesk

import (
	"context"
	"regexp"
	"strings"
	"time"
)

// Ask lines: an [ask: ...] line in a desk reply makes no card, so a question only the chat
// shows is easily missed. replyText takes every line that starts with [ask: out of a desk reply, so the chat shows no
// such question, and syncDeskChat tells the desk once, in the reply's thread, to post it with frontdesk-service ask, whose
// card a person sees. desk say refuses such a line outright (checkSay).

// askLineSender sends that note: a system line (systemSenders) and never a person, so its words never count.
const askLineSender = "factory-asks"

// askLines matches each line that starts with [ask:, with its line break.
var askLines = regexp.MustCompile(`(?m)^[ \t]*\[ask:.*(?:\n|$)`)

// cutAskLines takes the ask lines out of a reply's text and returns them, one per line. Every reply is read on each parse,
// so text with no ask line costs one substring search.
func cutAskLines(text string) (rest, asks string) {
	if !strings.Contains(text, "[ask:") {
		return text, ""
	}
	var cut []string
	rest = askLines.ReplaceAllStringFunc(text, func(line string) string {
		cut = append(cut, strings.TrimSpace(line))
		return ""
	})
	if cut == nil {
		return text, ""
	}
	return strings.TrimRight(rest, "\r\n"), strings.Join(cut, "\n") // the line break before a closing ask line, nothing more
}

// tellAskLines tells the desk, once per reply and once per edit of it, that its ask lines were taken out and how to ask instead.
func (s *server) tellAskLines(ctx context.Context, desk string, it Item) error {
	text := "Your reply " + it.ID + " had an [ask: ...] line, which makes no card, so the chat does not show it:\n" + it.asks +
		"\nIf it still needs an answer, post it with frontdesk-service ask (skill front-desk, Cards and answers)."
	return s.cfg.store.addMessage(ctx, desk, InboxLine{ID: fixedID("ask-line-" + it.ID + "@" + it.EditedAt.Format(time.RFC3339Nano)), At: time.Now().In(ist), Sender: askLineSender,
		Task: it.Task, Text: text})
}
