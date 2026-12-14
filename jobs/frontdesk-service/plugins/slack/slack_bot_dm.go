package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	sharedtext "github.com/browser-use/factory/jobs/frontdesk-service/lib/text"
)

const slackBotDMDays = 30 // a reply under an older message is not heard

// botDMs is the messages people posted since floor in the bot's DMs and group DMs, that were not sent. A failed read of one
// conversation doesn't stop the others; the error is returned with what was read, so the look keeps its cursor and reads again.
func (f *Feed) botDMs(ctx context.Context, floor float64, sent map[string]bool) ([]Line, error) {
	convs, err := f.botPages(ctx, "users.conversations", "channels", url.Values{"types": {"im,mpim"}, "exclude_archived": {"true"}, "limit": {"200"}})
	if err != nil {
		return nil, err
	}
	asked := f.askedBy(ctx)
	var out []Line
	var errs []error
	for _, ch := range convs {
		heard, err := f.botDMMessages(ctx, jstr(ch, "id"), floor)
		if err != nil {
			errs = append(errs, err)
		}
		cid := jstr(ch, "id")
		mpim, _ := ch["is_mpim"].(bool)
		name := "bot-dm"
		if mpim {
			name = "bot-group-dm"
		}
		for _, m := range heard {
			ts, user := jstr(m, "ts"), jstr(m, "user")
			text := dmText(m)
			if f.cfg.isBotPost(m) || user == "" || text == "" || sent[cid+"/"+ts] {
				continue
			}
			sent[cid+"/"+ts] = true // a reply also sent to the conversation comes from history and from its thread
			thread := jstr(m, "thread_ts")
			if thread == ts {
				thread = ""
			}
			out = append(out, Line{At: f.now().In(f.cfg.Location).Format(time.RFC3339), Kind: "slack", Channel: name, ChannelID: cid, TS: ts,
				Thread: thread, User: f.name(ctx, user, jstr(m, "username")), UserID: user, Bot: true, GroupDM: mpim, Shared: shared(ch),
				Text: sharedtext.FirstRunes(text, slackFeedRunes), Link: f.cfg.slackPermalink(cid, ts, thread), AskedBy: f.sessionName(ctx, asked.of(cid, ts, thread)),
				Desk: f.cfg.adminTag(user, text)})
		}
	}
	if len(errs) > 0 {
		slog.Error("slack feed: bot DMs: " + errors.Join(errs...).Error())
	}
	return out, errors.Join(errs...)
}

// botDMMessages is one conversation's messages newer than floor, thread replies included.
func (f *Feed) botDMMessages(ctx context.Context, cid string, floor float64) ([]map[string]any, error) {
	msgs, err := f.botPages(ctx, "conversations.history", "messages", url.Values{"channel": {cid},
		"oldest": {strconv.FormatFloat(floor-slackBotDMDays*86400, 'f', 6, 64)}, "limit": {"200"}})
	if errors.Is(err, errChannelGone) { // a closed DM
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var heard []map[string]any
	for _, m := range msgs {
		if tsFloat(jstr(m, "ts")) > floor {
			heard = append(heard, m)
		}
		if tsFloat(jstr(m, "latest_reply")) <= floor {
			continue
		}
		replies, err := f.botPages(ctx, "conversations.replies", "messages", url.Values{"channel": {cid}, "ts": {jstr(m, "ts")},
			"oldest": {strconv.FormatFloat(floor, 'f', 6, 64)}, "limit": {"200"}})
		if err != nil { // never a closed DM: the history read above worked, so the cursor stays and it is read again
			return heard, fmt.Errorf("replies of %s/%s: %w", cid, jstr(m, "ts"), err)
		}
		for _, r := range replies {
			if jstr(r, "ts") != jstr(m, "ts") && tsFloat(jstr(r, "ts")) > floor {
				heard = append(heard, r)
			}
		}
	}
	return heard, nil
}

// dmText is what a person wrote: the text, or the names of the files they shared; "" for joins, edits and other events.
func dmText(m map[string]any) string {
	switch jstr(m, "subtype") {
	case "", "thread_broadcast", "file_share":
	default:
		return ""
	}
	if t := jstr(m, "text"); t != "" {
		return t
	}
	var names []string
	for _, x := range anySlice(m["files"]) {
		names = append(names, jstr(mapOf(x), "name"))
	}
	if len(names) == 0 {
		return ""
	}
	return "(shared files: " + strings.Join(names, ", ") + ")"
}

// botAsks is the bot's recorded posts, by conversation, with the session that posted each.
type botAsks map[string][]Sent

// askedBy reads the sent log (sent.jsonl beside the inbox) for the bot's posts.
func (f *Feed) askedBy(ctx context.Context) botAsks {
	asks := botAsks{}
	data, _ := f.cfg.Host.ReadState(ctx, "sent.jsonl")
	for _, raw := range slackFileLines(data) {
		var l Sent
		if json.Unmarshal(raw, &l) == nil && l.Action == "post" && l.As == "bot" && l.TS != "" {
			asks[l.Channel] = append(asks[l.Channel], l)
		}
	}
	return asks
}

// of is the session that asked what a message answers: in a thread, the one that posted its parent, else the one of the bot's
// latest reply before it there; outside a thread, the one of the bot's latest top-level post before it. "" when that post's
// session isn't recorded (a backfilled post) or the log doesn't say.
func (a botAsks) of(cid, ts, thread string) string {
	var by string
	var at float64
	for _, l := range a[cid] {
		t := tsFloat(l.TS)
		if thread != "" && l.TS == thread {
			return l.Session
		}
		if l.Thread == thread && t < tsFloat(ts) && t > at {
			by, at = l.Session, t
		}
	}
	return by
}

// sessionName is a Claude session's name from its job folder, or its id when that has none.
func (f *Feed) sessionName(ctx context.Context, id string) string {
	if len(id) < 8 {
		return id
	}
	name, err := f.cfg.Host.SessionName(ctx, id[:8])
	if err != nil || name == "" {
		return id
	}
	return name
}
