package frontdesk

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	sharedtext "github.com/browser-use/factory/jobs/frontdesk-service/lib/text"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/slack"
)

// Teammates hear about their cards on Slack: one thread a day per teammate, from the factory bot, on
// their wall (a DM when they have none). Its first message tags them; each card that comes to their desk is one short reply
// with its title and link, in the factory bot's voice (skill writing), cards still open from the last five days included. Admin's own desk, test desks and customer channels never get one.

const teammateThreadSchema = `
CREATE TABLE IF NOT EXISTS teammate_threads (
	desk TEXT NOT NULL,
	day  TEXT NOT NULL,            -- the IST date
	at   TEXT NOT NULL,
	channel TEXT NOT NULL DEFAULT '', -- where the thread is; '' while its first message posts, and for good if that failed
	ts   TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (desk, day)
);
CREATE TABLE IF NOT EXISTS teammate_told (
	card TEXT NOT NULL,
	desk TEXT NOT NULL,
	at   TEXT NOT NULL,
	PRIMARY KEY (card, desk)
);`

// teammateWalls is each teammate's own channel, by desk id (a delegate's lowercased name); anyone else gets a DM.
var teammateWalls = configMap("FRONTDESK_SLACK_DESK_CHANNELS")

const (
	teammateLookback  = 5 * 24 * time.Hour // older open cards are not told
	teammateThreadTop = "here's what needs you today."
)

// slackSay is the factory bot's Slack: a message posted to a channel, a user (a DM) or a thread, and a user's id by email.
type slackSay struct {
	post func(ctx context.Context, channel, text, thread string) (slackMessage, error)
	user func(ctx context.Context, email string) (string, error)
}

var factoryBotSay = slackSay{
	post: func(ctx context.Context, channel, text, thread string) (slackMessage, error) {
		return slackConfig.SendMessage(ctx, factoryBotAPI, "bot", channel, mrkdwn(text), thread, false, false)
	},
	user: slackUserID,
}

// tellTeammates checks for new cards every minute.
func (s *server) tellTeammates(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		s.tellTeammatesOnce(context.WithoutCancel(ctx), time.Now())
	}
}

// tellTeammatesOnce tells each teammate the open cards on their desk they have not heard of.
func (s *server) tellTeammatesOnce(ctx context.Context, now time.Time) {
	if s.cfg.store == nil || s.cfg.slack.post == nil {
		return
	}
	open := s.openApprovals(ctx)
	for _, d := range s.desks.all() {
		email := s.desks.emailOf(d.id)
		if d.isPrimaryAdmin() || s.desks.ownerOf(d.id) != d.id || !wordCounts(email) {
			continue
		}
		if err := s.tellTeammate(ctx, d.id, email, open, now); err != nil {
			slog.Error(fmt.Sprintf("teammate thread %s: %v", d.id, err))
		}
	}
}

// teammateCards is the open cards on a teammate's desk or their further desks, not handed to someone else, and those handed
// over to them, from the last five days.
func (s *server) teammateCards(ctx context.Context, id, email string, open []Approval, now time.Time) ([]Approval, error) {
	var out []Approval
	for _, a := range open {
		// a card handed over is its teammate's alone, not its desk owner's any more (share.go)
		mine := s.cfg.store.ownerOf(a.Desk) == id
		if len(a.SharedWith) > 0 {
			mine = sharedAmong(a.SharedWith, email)
		}
		if now.Sub(a.At) > teammateLookback || !mine {
			continue
		}
		var told int
		if err := s.cfg.store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM teammate_told WHERE card = ? AND desk = ?", a.ID, id).Scan(&told); err != nil {
			return nil, err
		}
		if told == 0 {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(a, b Approval) int { return a.At.Compare(b.At) })
	return out, nil
}

func (s *server) tellTeammate(ctx context.Context, id, email string, open []Approval, now time.Time) error {
	cards, err := s.teammateCards(ctx, id, email, open, now)
	if err != nil || len(cards) == 0 {
		return err
	}
	channel, ts, err := s.teammateThread(ctx, id, email, now)
	if err != nil || ts == "" {
		return err
	}
	// a card is marked told before its reply posts: an error may still mean Slack took it, so it is never sent twice
	for _, a := range cards {
		if _, err := s.cfg.store.writer.ExecContext(ctx, "INSERT OR IGNORE INTO teammate_told (card, desk, at) VALUES (?, ?, ?)", a.ID, id, now.UTC().Format(timeFormat)); err != nil {
			return err
		}
		if _, err := s.cfg.slack.post(ctx, channel, teammateReply(a), ts); err != nil {
			return err
		}
	}
	return nil
}

// teammateReply is one card's title and link.
func teammateReply(a Approval) string {
	first, _, _ := strings.Cut(strings.TrimSpace(a.Text), "\n")
	title := sharedtext.OneLine(sharedtext.Plain(cmp.Or(a.Title, first, a.Feature, "A card")), 20)
	return shapeQuote(title) + " is waiting on you: " + cardPage + a.ID
}

// teammateThread is the channel and ts of the teammate's thread today, posting its first message when there is none.
func (s *server) teammateThread(ctx context.Context, id, email string, now time.Time) (channel, ts string, err error) {
	return s.cfg.store.todaysThread(ctx, s.cfg.slack, id, now, func() (string, string, error) {
		user, err := s.cfg.slack.user(ctx, email)
		return user, user, err
	})
}

// threadMu keeps a person's thread of the day from being started by the card loop and the delegation outbox at once.
var threadMu sync.Mutex

// todaysThread is a person's thread today. When there is none it posts the first message, tagging the user who() names, on
// their wall or else to that DM. The day is marked before the post: one that failed leaves the day without a thread
// (ts ""), and is never posted twice.
func (s *store) todaysThread(ctx context.Context, say slackSay, id string, now time.Time, who func() (user, dm string, err error)) (channel, ts string, err error) {
	threadMu.Lock()
	defer threadMu.Unlock()
	day := now.In(ist).Format(time.DateOnly)
	err = s.db.QueryRowContext(ctx, "SELECT channel, ts FROM teammate_threads WHERE desk = ? AND day = ?", id, day).Scan(&channel, &ts)
	if !errors.Is(err, sql.ErrNoRows) {
		return channel, ts, err
	}
	user, dm, err := who()
	if err != nil {
		return "", "", fmt.Errorf("no Slack user to tag: %w", err)
	}
	if _, err := s.writer.ExecContext(ctx, "INSERT INTO teammate_threads (desk, day, at) VALUES (?, ?, ?)", id, day, now.UTC().Format(timeFormat)); err != nil {
		return "", "", err
	}
	m, err := say.post(ctx, cmp.Or(teammateWalls[id], dm), "<@"+user+"> "+teammateThreadTop, "")
	if err != nil {
		return "", "", fmt.Errorf("today's first message (not retried): %w", err)
	}
	_, err = s.writer.ExecContext(ctx, "UPDATE teammate_threads SET channel = ?, ts = ? WHERE desk = ? AND day = ?", m.Channel, m.TS, id, day)
	return m.Channel, m.TS, err
}

// threadPost posts a delegation message to the person's thread today: a reply under that day's first message, or a message of
// its own when the day has no thread.
func (s *store) threadPost(ctx context.Context, say slackSay, person, user, to, text string, now time.Time) (string, error) {
	id := strings.ToLower(person)
	channel, ts, err := s.todaysThread(ctx, say, id, now, func() (string, string, error) { return user, to, nil })
	if err != nil {
		slog.Error(fmt.Sprintf("teammate thread %s: %v", id, err))
	}
	if ts == "" {
		channel = to
	}
	m, err := say.post(ctx, channel, text, ts)
	return m.Link, err
}

// slackUserID is the factory bot's lookup of a Slack user by email.
func slackUserID(ctx context.Context, email string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, factoryBotAPI+"users.lookupByEmail?"+url.Values{"email": {email}}.Encode(), nil)
	if err != nil {
		return "", err
	}
	var found struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if err := slackDo(req, &found); err != nil {
		return "", fmt.Errorf("users.lookupByEmail: %w", err)
	}
	if !slack.ValidChannel(found.User.ID) {
		return "", errors.New("no Slack user for that email")
	}
	return found.User.ID, nil
}
