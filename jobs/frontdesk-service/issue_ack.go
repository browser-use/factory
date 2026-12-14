package frontdesk

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// Issue acks let teammates who report something see that it was received,
// picked up and finished. The Slack feed hands each line here; the Slack session files the report as a Factory issue whose
// summary or notes carry the message's link, and that link is how a message finds its issue.
//   - In our own channels, a teammate's message aimed at Admin or the factory bot gets 👀 from the bot at once, then, when its
//     issue is filed, "On it: m:<n>, a worker is looking into it." in its thread, then ✅ and "Fixed and live: <link>" in
//     the thread when the issue is done (its PR deployed).
//   - A teammate's DM to Admin is answered by the factory bot in a DM to the teammate (it can't post in Admin's DM): on
//     it, then the done line. Nothing is ever sent as Admin here.
// A message no issue names within ackFileWithin needed no issue (thanks, a status question answered in its thread), so it
// gets nothing more.

const (
	ackFileWithin  = time.Hour
	ackIssuesEvery = time.Minute // the whole issues list is read at most this often
	ackSeenEmoji   = "eyes"
	ackDoneEmoji   = "white_check_mark"
)

const issueAckSchema = `
CREATE TABLE IF NOT EXISTS issue_acks (
	channel_id TEXT NOT NULL,
	ts         TEXT NOT NULL,
	kind       TEXT NOT NULL,                 -- internal or dm
	channel    TEXT NOT NULL,
	thread     TEXT NOT NULL,                 -- the thread replies go in: the message's parent, or the message itself
	user_id    TEXT NOT NULL,
	user       TEXT NOT NULL,
	link       TEXT NOT NULL,
	seen       INTEGER NOT NULL DEFAULT 0,    -- 👀 added (internal only)
	state      TEXT NOT NULL DEFAULT 'waiting', -- waiting for an issue a worker has, onit, live, dropped
	issue      TEXT NOT NULL DEFAULT '',
	outcome    TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (channel_id, ts)
);`

// ackIssue is the part of a Factory issue the acks read.
type ackIssue struct {
	ID      string  `json:"id"`
	Title   string  `json:"title"`
	Summary string  `json:"summary"`
	Notes   *string `json:"notes"`
	State   string  `json:"state"`
	PRURL   *string `json:"pr_url"`
}

func (i ackIssue) names(key string) bool {
	return namesKey(i.Summary, key) || i.Notes != nil && namesKey(*i.Notes, key)
}

// namesKey is whether text holds key as a whole link part: not followed by another digit of a longer ts.
func namesKey(text, key string) bool {
	for at := strings.Index(text, key); at >= 0; {
		end := at + len(key)
		if end == len(text) || text[end] < '0' || text[end] > '9' {
			return true
		}
		next := strings.Index(text[end:], key)
		if next < 0 {
			return false
		}
		at = end + next
	}
	return false
}

// done is what the done line points at: the PR that fixed it, else the issue.
func (i ackIssue) done() string {
	if i.PRURL != nil && *i.PRURL != "" {
		return *i.PRURL
	}
	return i.ID
}

type issueAcks struct {
	st         *store
	now        func() time.Time
	switchPath string
	ours       func(ctx context.Context, user string) (bool, error)
	issues     func(ctx context.Context) ([]ackIssue, error)
	react      func(ctx context.Context, channel, ts, emoji string) error
	post       func(ctx context.Context, channel, thread, text string) (string, error) // as the factory bot
	mu         sync.Mutex
	read       time.Time // the last read of the issues
}

func newIssueAcks(st *store, now func() time.Time, switchPath string, ours func(context.Context, string) (bool, error), api dashboardIssues) *issueAcks {
	return &issueAcks{st: st, now: now, switchPath: switchPath, ours: ours,
		issues: api.list,
		react: func(ctx context.Context, channel, ts, emoji string) error {
			return slackConfig.React(ctx, factoryBotAPI, channel, ts, emoji)
		},
		post: func(ctx context.Context, channel, thread, text string) (string, error) {
			return botPost(ctx, channel, text, thread, false)
		},
	}
}

// list is every Factory issue, closed ones included.
func (d dashboardIssues) list(ctx context.Context) ([]ackIssue, error) {
	var out []ackIssue
	for offset := 0; ; offset += issuesPage {
		page, err := d.page(ctx, "all", offset)
		if err != nil {
			return nil, err
		}
		for _, item := range page {
			out = append(out, ackIssue{ID: item.ID, Title: item.Title, Summary: issueValue(item.Summary), Notes: item.Notes, State: item.State, PRURL: item.PRURL})
		}
		if len(page) < issuesPage {
			return out, nil
		}
	}
}

// kind is how a heard line is acknowledged, or "" if its author or channel can't be told.
func (a *issueAcks) kind(ctx context.Context, l slackLine) string {
	if l.Kind != "slack" || l.UserID == "" || l.GroupDM || strings.HasPrefix(l.Channel, "mpdm-") || l.Desk != "" { // an admin's request: slack_requests.go
		return ""
	}
	ours, err := a.ours(ctx, l.UserID)
	switch {
	case err != nil:
		return ""
	case l.Channel == "dm" && ours:
		return "dm"
	case l.Shared == nil || l.Channel == "dm":
		return ""
	case !*l.Shared && ours && (l.Aimed || l.Bot) && !strings.HasPrefix(l.Channel, "c-"):
		return "internal"
	}
	return ""
}

// heard keeps the lines that may become issues; an error leaves the feed's look to be done again.
func (a *issueAcks) heard(ctx context.Context, lines []slackLine) error {
	if a == nil {
		return nil
	}
	for _, l := range lines {
		kind := a.kind(ctx, l)
		if kind == "" {
			continue
		}
		thread := l.Thread
		if thread == "" {
			thread = l.TS
		}
		if _, err := a.st.writer.ExecContext(ctx, `INSERT INTO issue_acks (channel_id, ts, kind, channel, thread, user_id, user, link)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, l.ChannelID, l.TS, kind, l.Channel, thread, l.UserID, l.User, l.Link); err != nil {
			return fmt.Errorf("issue acks: %w", err)
		}
	}
	return nil
}

type ackRow struct {
	ChannelID, TS, Kind, Channel, Thread, UserID, User, Link, State, Issue string
	Seen                                                                   bool
}

// key is the part of a message's link an issue names it by: archives/<channel>/p<ts digits>.
func (r ackRow) key() string {
	return "archives/" + r.ChannelID + "/p" + strings.Replace(r.TS, ".", "", 1)
}

func (a *issueAcks) follow(ctx context.Context) {
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if err := a.tick(ctx); err != nil {
			slog.Error("issue acks: " + err.Error())
		}
	}
}

func (a *issueAcks) rows(ctx context.Context) ([]ackRow, error) {
	rows, err := a.st.db.QueryContext(ctx, `SELECT channel_id, ts, kind, channel, thread, user_id, user, link, state, issue, seen
		FROM issue_acks WHERE kind IN ('internal', 'dm') AND state IN ('waiting', 'onit') ORDER BY ts`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ackRow
	for rows.Next() {
		var r ackRow
		if err := rows.Scan(&r.ChannelID, &r.TS, &r.Kind, &r.Channel, &r.Thread, &r.UserID, &r.User, &r.Link, &r.State, &r.Issue, &r.Seen); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// tick adds 👀 to new internal messages, then, with the issues read once, moves each message on. Off, it does nothing.
func (a *issueAcks) tick(ctx context.Context) error {
	if factoryOff(a.switchPath) {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	rows, err := a.rows(ctx)
	if err != nil || len(rows) == 0 {
		return err
	}
	for _, r := range rows {
		if r.Kind == "internal" && !r.Seen {
			if err := a.react(ctx, r.ChannelID, r.TS, ackSeenEmoji); err != nil {
				slog.Error(fmt.Sprintf("issue acks %s: %v", r.Link, err)) // the bot may not be in the channel: the reply still goes
			}
			if err := a.update(ctx, r, "seen = 1"); err != nil {
				return err
			}
		}
	}
	if a.now().Sub(a.read) < ackIssuesEvery {
		return nil
	}
	a.read = a.now() // a failed read waits its minute too
	issues, err := a.issues(ctx)
	if err != nil {
		return err
	}
	byID := map[string]ackIssue{}
	for _, i := range issues {
		byID[i.ID] = i
	}
	for _, r := range rows {
		if err := a.move(ctx, r, issues, byID); err != nil {
			slog.Error(fmt.Sprintf("issue acks %s: %v", r.Link, err))
		}
	}
	return nil
}

func (a *issueAcks) move(ctx context.Context, r ackRow, issues []ackIssue, byID map[string]ackIssue) error {
	i, ok := byID[r.Issue]
	if r.State == "waiting" {
		if !ok {
			key := r.key()
			for _, c := range issues {
				if c.names(key) {
					i, ok = c, true
					break
				}
			}
		}
		switch {
		case !ok && a.now().Sub(time.Unix(int64(tsFloat(r.TS)), 0)) > ackFileWithin:
			return a.update(ctx, r, "state = 'dropped', outcome = 'no issue named it'")
		case !ok:
			return nil
		case r.Issue != i.ID:
			if err := a.update(ctx, r, "issue = ?", i.ID); err != nil { // found: followed by id from now on
				return err
			}
			r.Issue = i.ID
		}
	}
	switch {
	case !ok || i.State == "canceled" || i.State == "duplicate":
		return a.update(ctx, r, "state = 'dropped', outcome = ?", "issue "+r.Issue+" "+i.State)
	case i.State == "done":
		if live, err := a.deployed(ctx, i.ID); err != nil || !live {
			return err // done by hand, or the sync has not seen its PRs deployed: no "live" yet
		}
		return a.live(ctx, r, i)
	case r.State == "waiting" && (i.State == "in_progress" || i.State == "in_review"):
		return a.onIt(ctx, r, i)
	}
	return nil
}

// deployed is whether the issue sync found every PR of the issue's tasks deployed and the tasks closed (issuesync.go),
// so a done set by hand never reads as live.
func (a *issueAcks) deployed(ctx context.Context, issue string) (bool, error) {
	var status string
	err := a.st.db.QueryRowContext(ctx, "SELECT status FROM issue_sync WHERE issue = ?", issue).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return status == "done", err
}

// onIt tells the reporter the issue is filed. The row moves on before the post, so a stop in between never posts twice.
func (a *issueAcks) onIt(ctx context.Context, r ackRow, i ackIssue) error {
	if err := a.update(ctx, r, "state = 'onit', issue = ?", i.ID); err != nil {
		return err
	}
	var err error
	switch r.Kind {
	case "internal":
		_, err = a.post(ctx, r.ChannelID, r.Thread, "On it: "+i.ID+", a worker is looking into it.")
	case "dm":
		_, err = a.post(ctx, r.UserID, "", fmt.Sprintf("Factory here: got your message to Admin about %s; on it (%s).", shapeQuote(topic(i.Title)), i.ID))
	}
	if err != nil {
		a.tellDesk(ctx, r, "onit", fmt.Sprintf("The factory bot's \"on it\" for %s (%s) may not have gone out: %v", r.Link, i.ID, err))
	}
	return nil
}

// live tells the reporter the fix is deployed, once: the row moves on first.
func (a *issueAcks) live(ctx context.Context, r ackRow, i ackIssue) error {
	if err := a.update(ctx, r, "state = 'live'"); err != nil {
		return err
	}
	var err error
	switch r.Kind {
	case "internal":
		if rerr := a.react(ctx, r.ChannelID, r.TS, ackDoneEmoji); rerr != nil {
			slog.Error(fmt.Sprintf("issue acks %s: %v", r.Link, rerr))
		}
		_, err = a.post(ctx, r.ChannelID, r.Thread, "Fixed and live: "+i.done())
	case "dm":
		_, err = a.post(ctx, r.UserID, "", fmt.Sprintf("Factory here: %s is fixed and live: %s", shapeQuote(topic(i.Title)), i.done()))
	}
	if err != nil {
		a.tellDesk(ctx, r, "live", fmt.Sprintf("The factory bot's \"fixed and live\" for %s (%s) may not have gone out: %v", r.Link, i.ID, err))
	}
	return nil
}

func (a *issueAcks) update(ctx context.Context, r ackRow, set string, args ...any) error {
	_, err := a.st.writer.ExecContext(ctx, "UPDATE issue_acks SET "+set+" WHERE channel_id = ? AND ts = ?", append(args, r.ChannelID, r.TS)...) //nolint:gosec // set is a constant of the callers above.
	return err
}

func (a *issueAcks) tellDesk(ctx context.Context, r ackRow, event, text string) {
	l := InboxLine{ID: fixedID("issue-ack-" + event + "-" + r.ChannelID + "/" + r.TS), At: a.now().In(ist), Sender: "factory", Text: text}
	if err := a.st.addMessage(ctx, primaryAdminLogin, l); err != nil {
		slog.Error("issue acks: " + err.Error())
	}
}

// topic is an issue's title inside a sentence.
func topic(title string) string {
	return strings.TrimSuffix(strings.TrimSpace(title), ".")
}
