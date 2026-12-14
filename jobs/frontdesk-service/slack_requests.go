package frontdesk

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	sharedtext "github.com/browser-use/factory/jobs/frontdesk-service/lib/text"
)

// Slack requests: an admin who tags the factory bot in Slack, in any channel or thread, is asking the factory for
// something, so the Slack feed marks that line with the admin's desk and it reaches that desk as their request, with its link,
// the message and the thread's first message, and gets one short reply in its thread. It is a request, never an approval:
// its sender is no person (wordCounts), so it can't back a ledger line. The Slack session leaves these lines to the desk.

const (
	slackRequestSender = "slack-request"
	slackRequestRunes  = 1500 // the thread's first message is cut to this
	slackRequestAck    = "Got it: it's on your Front desk now."
)

// slackAdmins is each admin's Slack user id and their desk.
var slackAdmins = configuredSlackAdmins()

type slackRequests struct {
	st     *store
	now    func() time.Time
	parent func(ctx context.Context, channel, thread string) (user, text string, err error) // the thread's first message
	post   func(ctx context.Context, channel, thread, text string) (string, error)          // as the factory bot
}

func newSlackRequests(st *store) *slackRequests {
	read, bot := slackConfig.NewReader(), slackConfig.NewBotReader()
	return &slackRequests{st: st, now: time.Now,
		parent: func(ctx context.Context, channel, thread string) (string, string, error) {
			p := url.Values{"channel": {channel}, "ts": {thread}, "limit": {"1"}}
			data, err := read.Call(ctx, "conversations.replies", p)
			if err != nil { // a channel or DM only the bot is in
				data, err = bot.Call(ctx, "conversations.replies", p)
			}
			if err != nil {
				return "", "", err
			}
			msgs, _ := data["messages"].([]any)
			if len(msgs) == 0 {
				return "", "", fmt.Errorf("no message %s in %s", thread, channel)
			}
			m, _ := msgs[0].(map[string]any)
			who := jstr(m, "username")
			if id := jstr(m, "user"); id != "" {
				who = id
				if u, err := read.Call(ctx, "users.info", url.Values{"user": {id}}); err == nil {
					user, _ := u["user"].(map[string]any)
					who = cmp.Or(jstr(user, "real_name"), id)
				}
			}
			return who, jstr(m, "text"), nil
		},
		post: func(ctx context.Context, channel, thread, text string) (string, error) {
			return botPost(ctx, channel, text, thread, false)
		},
	}
}

// heard hands each admin's tag of the bot to their desk; a line the desk has already is skipped, so a look done again neither
// repeats it nor replies twice. Only a failed save is returned, which leaves the look to be done again. A reply that fails (a
// shared channel refuses the bot) is told to the desk instead.
func (r *slackRequests) heard(ctx context.Context, lines []slackLine) error {
	if r == nil {
		return nil
	}
	for _, l := range lines {
		if l.Desk == "" {
			continue
		}
		id := fixedID("slack-request-" + l.ChannelID + "/" + l.TS)
		if _, had, err := r.st.findMessage(ctx, id); err != nil || had {
			if err != nil {
				return fmt.Errorf("slack request %s: %w", l.Link, err)
			}
			continue
		}
		text := fmt.Sprintf("Slack request from %s in #%s (a request, not an approval): %s\nLink: %s", l.User, l.Channel, l.Text, l.Link)
		if l.Thread != "" {
			who, parent, err := r.parent(ctx, l.ChannelID, l.Thread)
			if err != nil { // never holds the feed: the desk reads the thread at the link
				text += fmt.Sprintf("\nThread's first message: not read (%v); read it at the link.", err)
			} else {
				text += fmt.Sprintf("\nThread's first message, from %s: %s", who, sharedtext.FirstRunes(strings.TrimSpace(parent), slackRequestRunes))
			}
		}
		added, err := r.st.addNewMessage(ctx, l.Desk, InboxLine{ID: id, At: r.now().In(ist),
			Sender: slackRequestSender, Text: text})
		if err != nil {
			return fmt.Errorf("slack request %s: %w", l.Link, err)
		}
		if !added {
			continue
		}
		if _, err := r.post(ctx, l.ChannelID, cmp.Or(l.Thread, l.TS), slackRequestAck); err != nil {
			slog.Error(fmt.Sprintf("slack request %s: reply: %v", l.Link, err))
			if err := r.st.addMessage(ctx, l.Desk, InboxLine{ID: fixedID("slack-request-reply-" + l.ChannelID + "/" + l.TS), At: r.now().In(ist),
				Sender: slackRequestSender, Text: fmt.Sprintf("The factory bot's \"got it\" reply to %s did not go out: %v", l.Link, err)}); err != nil {
				slog.Error(fmt.Sprintf("slack request %s: %v", l.Link, err))
			}
		}
	}
	return nil
}
