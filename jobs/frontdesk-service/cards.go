package frontdesk

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// cards is one record per card posted for Admin: what was posted, when, and how it was answered. It is the only record: every
// reader uses it and every writer writes it.
const cardSchema = `
CREATE TABLE IF NOT EXISTS cards (
	ts          TEXT PRIMARY KEY, -- the Slack post
	task        TEXT NOT NULL,    -- the task or feature name it was posted under, as given; not every card has a task
	title       TEXT NOT NULL DEFAULT '',
	kind        TEXT NOT NULL,    -- approval for new posts
	posted_at   TEXT NOT NULL,
	answered_at TEXT NOT NULL DEFAULT '',
	answer      TEXT NOT NULL DEFAULT '', -- approved, changes, cancelled, done, backlogged, replaced and so on
	answered_by TEXT NOT NULL DEFAULT ''
);
-- task_closed (store.go) looks up each task's later cards by this, instead of reading every card once per closed task
CREATE INDEX IF NOT EXISTS cards_by_task ON cards(task, posted_at);`

type cardWrite struct {
	Action     string `json:"action"` // posted or answered
	Task       string `json:"task"`
	Title      string `json:"title"`
	Kind       string `json:"kind"`
	Answer     string `json:"answer"`
	By         string `json:"by"`
	Sender     string `json:"sender"` // who answered, as the dashboard backend verified them; empty when nobody did, such as a replacement
	Choice     string `json:"choice"` // the number picked, for a choice
	Post       string `json:"post"`   // the posted card's whole line, as JSON
	chatAnswer string
}

// migrateCardPosts adds the column that holds each card's whole post; repair fills it from the posts file before any reader runs.
func migrateCardPosts(ctx context.Context, db *sql.DB) error {
	return inTx(ctx, db, func(tx *sql.Tx) error {
		var version, has int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version >= 3 {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_table_info('cards') WHERE name = 'post'").Scan(&has); err != nil {
			return err
		}
		if has == 0 {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE cards ADD COLUMN post TEXT NOT NULL DEFAULT ''"); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, "PRAGMA user_version = 3")
		return err
	})
}

// migrateCardSender adds who answered each card and the choice they picked. Answers from before it have neither; the page
// then reads them from the ledger line that names the card, or says who answered was not recorded.
func migrateCardSender(ctx context.Context, db *sql.DB) error {
	return inTx(ctx, db, func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version >= 4 {
			return err
		}
		for _, col := range []string{"sender", "choice"} {
			var has int
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_table_info('cards') WHERE name = ?", col).Scan(&has); err != nil {
				return err
			}
			if has == 0 {
				if _, err := tx.ExecContext(ctx, "ALTER TABLE cards ADD COLUMN "+col+" TEXT NOT NULL DEFAULT ''"); err != nil {
					return err
				}
			}
		}
		_, err := tx.ExecContext(ctx, "PRAGMA user_version = 4")
		return err
	})
}

// cardPosts is every posted card, oldest first. A card moved from the old asks has no post, and is no card to show.
func cardPosts(ctx context.Context, q dbReader) ([]postLine, error) {
	rows, err := q.QueryContext(ctx, "SELECT post FROM cards WHERE post != '' ORDER BY CAST(ts AS REAL), ts")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []postLine{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var p postLine
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			slog.Error(fmt.Sprintf("card post: %v", err)) // one bad record must not hide the others
			continue
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// cardPost is one posted card.
func (s *store) cardPost(ctx context.Context, ts string) (postLine, bool, error) {
	var raw string
	switch err := s.db.QueryRowContext(ctx, "SELECT post FROM cards WHERE ts = ? AND post != ''", ts).Scan(&raw); {
	case errors.Is(err, sql.ErrNoRows):
		return postLine{}, false, nil
	case err != nil:
		return postLine{}, false, err
	}
	var p postLine
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return postLine{}, false, err
	}
	return p, true, nil
}

// cardPostedAt is when the card's record was written, or zero when it has none.
func (s *store) cardPostedAt(ctx context.Context, ts string) (time.Time, error) {
	var at string
	err := s.db.QueryRowContext(ctx, "SELECT posted_at FROM cards WHERE ts = ?", ts).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	return parseTime(at), err
}

func (s *store) cardClosure(ctx context.Context, ts string) (kind, by string, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT answer, answered_by FROM cards WHERE ts = ? AND answered_at != ''", ts).Scan(&kind, &by)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return kind, by, err
}

func (s *store) saveStepUpURL(ctx context.Context, ts, link string) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	if _, err := s.writer.ExecContext(ctx, `UPDATE cards SET post = json_set(post, '$.step_up', ?) WHERE ts = ? AND answered_at = ''`, link, ts); err != nil {
		return err
	}
	s.cardsChanged()
	return nil
}

// cardAnswerRecords is how each answered card was closed, and when.
func (s *store) cardAnswerRecords(ctx context.Context) (map[string]answerLine, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT ts, answer, answered_at, answered_by, sender, choice FROM cards WHERE answered_at != ''")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]answerLine{}
	for rows.Next() {
		var l answerLine
		var at string
		if err := rows.Scan(&l.TS, &l.Kind, &at, &l.By, &l.Sender, &l.Choice); err != nil {
			return nil, err
		}
		if t := parseTime(at); !t.IsZero() {
			l.At = float64(t.UnixMicro()) / 1e6
		}
		out[l.TS] = l
	}
	return out, rows.Err()
}

// openPost is an open card and the time it was posted.
type openPost struct {
	postLine
	since string
}

// openPosts is the open cards of a task, aliases resolved, oldest first.
func (s *store) openPosts(ctx context.Context, task string) ([]openPost, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.post, c.posted_at FROM cards c
		LEFT JOIN aliases a ON a.alias = c.task
		WHERE c.post != '' AND c.answered_at = '' AND COALESCE(a.task_id, c.task) = ? ORDER BY c.posted_at`, task)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []openPost
	for rows.Next() {
		var raw string
		var p openPost
		if err := rows.Scan(&raw, &p.since); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &p.postLine); err != nil {
			slog.Error(fmt.Sprintf("card post: %v", err)) // one bad record must not hide the others
			continue
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// openCardPost is a posted card that has not been answered.
func (s *store) openCardPost(ctx context.Context, ts string) (postLine, error) {
	var raw string
	var p postLine
	if err := s.db.QueryRowContext(ctx, "SELECT post FROM cards WHERE ts = ? AND post != '' AND answered_at = ''", ts).Scan(&raw); err != nil {
		return p, err
	}
	return p, json.Unmarshal([]byte(raw), &p)
}

// replaceQuietly: a card that replaces cards whose question was first posted less than this before, too soon for its
// person to have acted on it, is listed without a push; the reminders push it on their schedule. The time counts from the
// first card of a chain of replacements, so replacing a card every few minutes never keeps its person from hearing.
const replaceQuietly = 10 * time.Minute

// replacesFreshCard is whether the card replaces a chain of cards whose first one was posted less than replaceQuietly
// before this card's post. A card in the chain whose post time is unknown counts as old, so the card is pushed.
func (s *store) replacesFreshCard(ctx context.Context, ts string) bool {
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE older(ts) AS (
			SELECT ts FROM cards WHERE answer = 'replaced' AND answered_by = ?1
			UNION SELECT c.ts FROM cards c JOIN older o ON c.answered_by = o.ts WHERE c.answer = 'replaced')
		SELECT ts = ?1, posted_at FROM cards WHERE ts IN (SELECT ts FROM older) OR ts = ?1`, ts)
	if err != nil {
		slog.Error(fmt.Sprintf("replaced cards of %s: %v", ts, err))
		return false
	}
	defer func() { _ = rows.Close() }()
	var posted, first time.Time
	older := 0
	for rows.Next() {
		var self bool
		var at string
		if err := rows.Scan(&self, &at); err != nil {
			return false
		}
		t, err := parseStored(at)
		if err != nil {
			return false
		}
		if self {
			posted = t
			continue
		}
		older++
		if first.IsZero() || t.Before(first) {
			first = t
		}
	}
	return rows.Err() == nil && older > 0 && !posted.IsZero() && posted.Sub(first) < replaceQuietly
}

// openCardsOf is the task's open decision cards, aliases resolved, which a new post replaces by default.
func (s *store) openCardsOf(ctx context.Context, task string) ([]string, error) {
	open, err := s.openPosts(ctx, cmp.Or(s.taskID(ctx, task), task))
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, p := range open {
		if !p.isTodo() {
			out = append(out, p.TS)
		}
	}
	return out, nil
}

// recordCard writes one card's posting or its answer. A card is posted once; only its first answer counts, as on the page.
// The task's desk is then told of the post and the answer (desklines.go). A failure to tell is logged and never fails the
// card, which is the record; the next write of the same card tells what is missing.
func (s *store) recordCard(ctx context.Context, ts string, c cardWrite, now time.Time) error {
	if err := s.writeCard(ctx, ts, c, now); err != nil {
		return err
	}
	if err := s.tellCard(ctx, ts); err != nil {
		slog.Error(fmt.Sprintf("card %s: %v", ts, err))
	}
	return nil
}

// writeCard saves the post or the answer at now, or at the time it takes the write lock when now is zero.
func (s *store) writeCard(ctx context.Context, ts string, c cardWrite, now time.Time) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	if now.IsZero() {
		now = time.Now()
	}
	if err := writeCardRow(ctx, s.writer, ts, c, now); err != nil {
		return err
	}
	s.cardsChanged()
	return nil
}

type dbWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func writeCardRow(ctx context.Context, db dbWriter, ts string, c cardWrite, now time.Time) error {
	if !slackTS.MatchString(ts) {
		return errors.New("not a post")
	}
	at := now.UTC().Format(timeFormat)
	switch c.Action {
	case "posted":
		if strings.TrimSpace(c.Task) == "" {
			return errors.New("a posted card needs a task")
		}
		// an answer can arrive first, while ask is still writing: the post then fills in its row
		_, err := db.ExecContext(ctx, `INSERT INTO cards (ts, task, title, kind, posted_at) VALUES (?, ?, ?, 'approval', ?)
			ON CONFLICT(ts) DO UPDATE SET task = excluded.task, title = excluded.title, kind = excluded.kind, posted_at = excluded.posted_at
			WHERE cards.posted_at = ''`, ts, c.Task, c.Title, at)
		if err != nil || c.Post == "" {
			return err
		}
		_, err = db.ExecContext(ctx, "UPDATE cards SET post = ? WHERE ts = ? AND post = ''", c.Post, ts)
		return err
	case "answered":
		if strings.TrimSpace(c.Answer) == "" {
			return errors.New("an answer needs its kind")
		}
		// an answer for a card with no row yet is kept all the same; its post fills the row in
		var chatAnswer any
		if c.chatAnswer != "" {
			chatAnswer = c.chatAnswer
		}
		_, err := db.ExecContext(ctx, `INSERT INTO cards (ts, task, kind, posted_at, answered_at, answer, answered_by, sender, choice, chat_answer) VALUES (?, '', '', '', ?, ?, ?, ?, ?, ?)
			ON CONFLICT(ts) DO UPDATE SET answered_at = excluded.answered_at, answer = excluded.answer, answered_by = excluded.answered_by,
				sender = excluded.sender, choice = excluded.choice, chat_answer = excluded.chat_answer
			WHERE cards.answered_at = ''`, ts, at, c.Answer, c.By, c.Sender, c.Choice, chatAnswer)
		return err
	}
	return errors.New("action must be posted or answered")
}

// openCardTasks is the tasks with an open card for the desk, or for anyone when desk is "".
func (s *store) openCardTasks(ctx context.Context, desk string) (map[string]bool, error) {
	open := map[string]bool{}
	if s == nil {
		return open, nil
	}
	owners, err := s.openCardOwners(ctx, desk)
	for task := range owners {
		open[task] = true
	}
	return open, err
}

func (s *store) openCardOwners(ctx context.Context, desk string) (map[string]string, error) {
	return s.openCardOwnersForTask(ctx, desk, "", nil)
}

func (s *store) openCardOwnersForTask(ctx context.Context, desk, taskID string, lastAnswered map[string]time.Time) (map[string]string, error) {
	open := map[string]string{}
	rows, err := s.db.QueryContext(ctx, `SELECT COALESCE(a.task_id, c.task), COALESCE(t.asker, ''), c.post FROM cards c
		LEFT JOIN aliases a ON a.alias = c.task
		LEFT JOIN task_askers t ON t.task_id = COALESCE(a.task_id, c.task)
		WHERE c.post != '' AND c.answered_at = '' AND (?1 = '' OR COALESCE(
			CASE WHEN json_valid(c.post) THEN NULLIF(json_extract(c.post, '$.desk'), '') END, NULLIF(t.asker, ''), ?2) = ?1)
			AND (?3 = '' OR COALESCE(a.task_id, c.task) = ?3)
		ORDER BY c.posted_at DESC, c.ts`, desk, primaryAdminLogin, taskID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	type regularCard struct {
		task, asker string
		post        postLine
	}
	var regular []regularCard
	for rows.Next() {
		var task, asker, raw string
		if err := rows.Scan(&task, &asker, &raw); err != nil {
			return nil, err
		}
		var post postLine
		if err := json.Unmarshal([]byte(raw), &post); err != nil || post.TS == "" {
			continue
		}
		if post.Desk != "" {
			if open[task] == "" {
				open[task] = s.ownerOf(post.Desk)
			}
		} else {
			regular = append(regular, regularCard{task, asker, post})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(regular) != 0 {
		ledger, err := readLedger(ctx, s.db)
		if err != nil {
			return nil, err
		}
		for _, card := range regular {
			if lastAnswered == nil && open[card.task] != "" {
				continue
			}
			owner := s.ownerOf(card.asker)
			answer, closed := ledgerAnswers(ledger, card.post, func(_, sender string) bool {
				own, ok := deskIDOf(sender)
				return ok && owner == own
			})
			if closed && lastAnswered != nil {
				lastAnswered[card.task] = laterTime(lastAnswered[card.task], parseTime(answer.At))
			}
			if !closed && open[card.task] == "" {
				if owner == "" {
					owner = primaryAdminLogin
				}
				open[card.task] = owner
			}
		}
	}
	return open, nil
}
