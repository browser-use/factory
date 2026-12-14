package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	sharedtext "github.com/browser-use/factory/jobs/frontdesk-service/lib/text"
)

const (
	slackFeedOverlap = 600     // seconds a look reaches back past the cursor
	slackFeedPages   = 10      // at most 1,000 messages a look, a long catch-up included
	slackFeedRunes   = 4000    // a line's text is cut to this
	slackFeedTail    = 1 << 20 // the end of the inbox read for what was sent: days of lines, far more than one overlap
	// slackFeedFailures is how many looks in a row fail before the alert is raised: a lone failed look (a proxy blip) loses
	// nothing, since the next one starts from the same cursor.
	slackFeedFailures = 5
)

// Line is one line of the Slack session's inbox file.
type Line struct {
	At        string `json:"at"`
	Kind      string `json:"kind"` // always slack
	Channel   string `json:"channel"`
	ChannelID string `json:"channel_id"`
	TS        string `json:"ts"`
	Thread    string `json:"thread_ts,omitempty"` // the parent's ts, for a reply in a thread
	User      string `json:"user"`
	UserID    string `json:"user_id"`
	Aimed     bool   `json:"aimed"`              // a DM, a group DM or a tag of the configured reader
	Bot       bool   `json:"bot,omitempty"`      // a tag of the factory bot, which the Slack session answers as itself
	Shared    *bool  `json:"shared,omitempty"`   // a Slack Connect channel: people outside the company read it; absent when Slack did not say
	GroupDM   bool   `json:"group_dm,omitempty"` // a group DM, which may hold people from outside
	Text      string `json:"text"`
	Link      string `json:"link"`
	AskedBy   string `json:"asked_by,omitempty"` // in the bot's DMs: the session that posted the bot message this answers
	Desk      string `json:"desk,omitempty"`     // an admin's tag of the factory bot: their request, which this desk has; the Slack session leaves it
}

// Feed polls Slack and appends new messages to its inbox.
type Feed struct {
	cfg       Config
	options   FeedOptions
	read, bot *Reader // Slack reads, as the configured reader and as the factory bot, with the read allow-list and rate-limit waits
	now       func() time.Time
	names     map[string]string // user id -> name, for the life of the service
}

// Follow looks once a minute until ctx ends; each look starts from the same cursor after a failed one, and slackFeedFailures
// failed looks in a row raise the Front desk alert. While the factory switch is off it neither reads nor touches the alert.
func (f *Feed) Follow(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		f.Tick(ctx)
	}
}

// Tick makes one scheduled look, unless the configured switch is off.
func (f *Feed) Tick(ctx context.Context) {
	if f.options.Off != nil && f.options.Off() {
		return
	}
	err := f.look(ctx)
	if err != nil {
		slog.Error("slack feed: " + err.Error())
	}
	f.setStatus(ctx, err)
}

// look appends the new messages to the inbox, oldest first, then moves the cursor.
func (f *Feed) look(ctx context.Context) error {
	at := f.now()
	start := float64(at.UnixMicro()) / 1e6
	raw, err := f.cfg.Host.ReadState(ctx, "cursor")
	if errors.Is(err, os.ErrNotExist) { // the first look only starts the cursor
		return f.writeFile(ctx, "cursor", strconv.FormatFloat(start, 'f', 6, 64))
	}
	if err != nil {
		return err
	}
	cursor, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
	if err != nil {
		return fmt.Errorf("cursor: %w", err)
	}
	sent, err := f.sent(ctx)
	if err != nil {
		return err
	}
	var batch Batch
	var confirm func(context.Context) error
	if f.options.Collect != nil {
		batch, confirm, err = f.options.Collect(ctx, at, cursor-slackFeedOverlap, sent)
	} else {
		batch, err = f.collect(ctx, cursor-slackFeedOverlap, sent)
	}
	if err != nil {
		return err
	}
	if f.options.Heard != nil { // before the inbox, which marks lines as sent: a failure here leaves the look to be done again
		if err := f.options.Heard(ctx, batch.Lines); err != nil {
			return err
		}
	}
	if confirm != nil {
		if err := confirm(ctx); err != nil {
			return err
		}
	}
	for _, l := range batch.Lines {
		if err := f.cfg.Host.AppendState(ctx, "inbox.jsonl", l); err != nil {
			return err // the lines before it are in the inbox, so the next look skips them
		}
	}
	if batch.Partial != "" { // the cursor stays, so the DMs are read again
		return errors.New(batch.Partial)
	}
	return f.writeFile(ctx, "cursor", strconv.FormatFloat(start, 'f', 6, 64))
}

type Batch struct {
	Lines   []Line `json:"lines"`
	Partial string `json:"partial,omitempty"`
}

func (f *Feed) collect(ctx context.Context, floor float64, sent map[string]bool) (Batch, error) {
	lines, err := f.search(ctx, floor, sent)
	if err != nil {
		return Batch{}, err
	}
	for _, line := range lines {
		sent[line.ChannelID+"/"+line.TS] = true
	}
	tags, err := f.botTags(ctx, floor, sent)
	if err != nil {
		return Batch{}, err
	}
	lines = append(lines, tags...)
	dms, partial := f.botDMs(ctx, floor, sent)
	lines = append(lines, dms...)
	sortLines(lines)
	batch := Batch{Lines: lines}
	if partial != nil {
		batch.Partial = partial.Error()
	}
	return batch, nil
}

// sent is every message in the end of the inbox, as "<channel id>/<ts>". A failed append can leave the file without its last
// newline; sent ends that line first, so the inboxes plugin hands it over, and a torn one does not parse, so it is sent again.
func (f *Feed) sent(ctx context.Context) (map[string]bool, error) {
	raw, err := f.cfg.Host.ReadStateTail(ctx, "inbox.jsonl", slackFeedTail)
	if err != nil {
		return nil, err
	}
	sent := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		var l Line
		if json.Unmarshal([]byte(line), &l) == nil && l.TS != "" {
			sent[l.ChannelID+"/"+l.TS] = true
		}
	}
	return sent, nil
}

// search is the messages newer than floor that the session hears and that were not sent, oldest first.
func (f *Feed) search(ctx context.Context, floor float64, sent map[string]bool) ([]Line, error) {
	day := time.Unix(int64(floor)-86400, 0).UTC().Format("2006-01-02") // after: is a whole day, and excludes it
	var out []Line
	for page := 1; page <= slackFeedPages; page++ {
		data, err := f.read.Call(ctx, "search.messages", url.Values{"query": {"after:" + day}, "count": {"100"},
			"page": {strconv.Itoa(page)}, "sort": {"timestamp"}, "sort_dir": {"desc"}})
		if err != nil {
			return nil, err
		}
		found, _ := data["messages"].(map[string]any)
		matches, _ := found["matches"].([]any)
		older := false
		for _, x := range matches {
			m, _ := x.(map[string]any)
			ch, _ := m["channel"].(map[string]any)
			ts, cid := jstr(m, "ts"), jstr(ch, "id")
			if tsFloat(ts) <= floor {
				older = true
				continue
			}
			if sent[cid+"/"+ts] {
				continue
			}
			if l, ok := f.line(ctx, m, ch); ok {
				out = append(out, l)
			}
		}
		paging, _ := found["paging"].(map[string]any)
		if older || float64(page) >= jnum(paging, "pages") {
			break
		}
	}
	return out, nil
}

// botTags is the tags of the factory bot that other bots or an admin posted since floor in the channels the bot is in, read as
// the bot, that were not sent; a reply sent also to the channel keeps its thread. Other people's tags come from search, and so
// do an admin's that search found (sent by then), so this adds only an admin's in a channel the reader is not in. Every page is read:
// floor bounds them, and a long catch-up costs only more reads.
func (f *Feed) botTags(ctx context.Context, floor float64, sent map[string]bool) ([]Line, error) {
	channels, err := f.botPages(ctx, "users.conversations", "channels", url.Values{"types": {"public_channel,private_channel"},
		"exclude_archived": {"true"}, "limit": {"200"}})
	if err != nil {
		return nil, err
	}
	var out []Line
	for _, ch := range channels {
		cid := jstr(ch, "id")
		msgs, err := f.botPages(ctx, "conversations.history", "messages", url.Values{"channel": {cid},
			"oldest": {strconv.FormatFloat(floor, 'f', 6, 64)}, "limit": {"200"}})
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			ts := jstr(m, "ts")
			if jstr(m, "bot_id") == "" && f.cfg.Admins[jstr(m, "user")] == "" || f.cfg.isBotPost(m) || sent[cid+"/"+ts] || !strings.Contains(jstr(m, "text"), "<@"+f.cfg.BotUser+">") {
				continue
			}
			thread := jstr(m, "thread_ts")
			if thread == ts {
				thread = ""
			}
			m["permalink"] = f.cfg.slackPermalink(cid, ts, thread)
			if jstr(m, "username") == "" {
				m["username"] = jstr(mapOf(m["bot_profile"]), "name")
			}
			if l, ok := f.line(ctx, m, ch); ok {
				out = append(out, l)
			}
		}
	}
	return out, nil
}

// botPages is every item under key of a paged read as the bot.
func (f *Feed) botPages(ctx context.Context, method, key string, p url.Values) ([]map[string]any, error) {
	var out []map[string]any
	for {
		data, err := f.bot.Call(ctx, method, p)
		if err != nil {
			return nil, err
		}
		for _, x := range anySlice(data[key]) {
			out = append(out, mapOf(x))
		}
		cursor := jstr(mapOf(data["response_metadata"]), "next_cursor")
		if cursor == "" {
			return out, nil
		}
		p.Set("cursor", cursor)
	}
}

// sortLines puts lines oldest first.
func sortLines(lines []Line) {
	slices.SortStableFunc(lines, func(a, b Line) int {
		switch x, y := tsFloat(a.TS), tsFloat(b.TS); {
		case x < y:
			return -1
		case x > y:
			return 1
		}
		return 0
	})
}

// line is a search match as an inbox line; false for one the session does not hear.
func (f *Feed) line(ctx context.Context, m, ch map[string]any) (Line, bool) {
	user, text, cid, name := jstr(m, "user"), jstr(m, "text"), jstr(ch, "id"), jstr(ch, "name")
	is := func(k string) bool { b, _ := ch[k].(bool); return b }
	bot := strings.Contains(text, "<@"+f.cfg.BotUser+">")
	desk := f.cfg.adminTag(user, text)
	if text == "" || user == f.cfg.ReaderUser && desk == "" || user == f.cfg.BotUser {
		return Line{}, false
	}
	aimed := is("is_im") || is("is_mpim") || strings.Contains(text, "<@"+f.cfg.ReaderUser+">")
	if !aimed && !bot && !is("is_private") && !is("is_shared") && !is("is_ext_shared") && !strings.HasPrefix(name, "c-") && f.cfg.AlwaysChannels[cid] == "" {
		return Line{}, false
	}
	if is("is_im") {
		name = "dm"
	}
	return Line{At: f.now().In(f.cfg.Location).Format(time.RFC3339), Kind: "slack", Channel: name, ChannelID: cid, TS: jstr(m, "ts"),
		Thread: permalinkThread(jstr(m, "permalink")), User: f.name(ctx, user, jstr(m, "username")), UserID: user, Aimed: aimed, Bot: bot, GroupDM: is("is_mpim"),
		Shared: shared(ch), Text: sharedtext.FirstRunes(text, slackFeedRunes), Link: jstr(m, "permalink"), Desk: desk}, true
}

// adminTag is the desk of the admin who wrote text, when it tags the factory bot: their request; "" otherwise.
func (c Config) adminTag(user, text string) string {
	if !strings.Contains(text, "<@"+c.BotUser+">") {
		return ""
	}
	return c.Admins[user]
}

// shared is whether people outside the company read the channel, or nil when the search result lacks either flag: unknown is
// never reported as not shared.
func shared(ch map[string]any) *bool {
	a, okA := ch["is_shared"].(bool)
	b, okB := ch["is_ext_shared"].(bool)
	if !okA || !okB {
		return nil
	}
	v := a || b
	return &v
}

// name is a user's real name, read once per user while the service runs; fallback when Slack has none.
func (f *Feed) name(ctx context.Context, id, fallback string) string {
	if id == "" { // a webhook's post carries only its own name
		return fallback
	}
	if n, ok := f.names[id]; ok {
		return n
	}
	n := fallback
	if data, err := f.read.Call(ctx, "users.info", url.Values{"user": {id}}); err == nil {
		u, _ := data["user"].(map[string]any)
		if r := jstr(u, "real_name"); r != "" {
			n = r
		}
		f.names[id] = n
	}
	if n == "" {
		return id
	}
	return n
}

func (f *Feed) writeFile(ctx context.Context, name, content string) error {
	return f.cfg.Host.WriteState(ctx, name, []byte(content))
}

// setStatus raises the Front desk alert slack-feed:look once slackFeedFailures looks in a row have failed (raising dedupes) and
// marks last-ok on a good one, which the alert's check reads, so it closes after good looks. The count of failed looks is kept
// in the file failed-looks, so a restart doesn't start it again.
func (f *Feed) setStatus(ctx context.Context, err error) {
	if err == nil {
		_ = f.cfg.Host.RemoveState(ctx, "failed-looks")
		if werr := f.writeFile(ctx, "last-ok", ""); werr != nil {
			slog.Error("slack feed: last-ok: " + werr.Error())
		}
		return
	}
	_ = f.cfg.Host.RemoveState(ctx, "last-ok")
	raw, _ := f.cfg.Host.ReadState(ctx, "failed-looks")
	failed, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	failed++
	if werr := f.writeFile(ctx, "failed-looks", strconv.Itoa(failed)+"\n"); werr != nil {
		slog.Error("slack feed: failed-looks: " + werr.Error())
		failed = slackFeedFailures // a count that can't be kept never holds the alert back
	}
	if f.options.Failed != nil && failed >= slackFeedFailures {
		if aerr := f.options.Failed(ctx, "last-ok", err); aerr != nil {
			slog.Error("slack feed: alert: " + aerr.Error())
		}
	}
}
