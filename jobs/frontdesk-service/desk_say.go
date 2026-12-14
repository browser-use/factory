package frontdesk

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"time"
)

// Said replies: a turn with news on several tasks sends one small message to each thread instead
// of one reply about everything. `desk <desk> say <thread> "<words>"` saves a desk reply here; the chat shows it as a
// reply of the desk, read through the transcript's own reply parse (sayItem), so it threads, notifies ([notify]) and
// can be tidied like any reply the desk wrote in its turn.
const deskSaySchema = `
CREATE TABLE IF NOT EXISTS desk_says (
	id TEXT PRIMARY KEY,
	desk TEXT NOT NULL,
	at TEXT NOT NULL,
	text TEXT NOT NULL, -- the reply as written, its [task: ...] tag first
	answers TEXT NOT NULL DEFAULT '' -- the spoken message a voice lookup's reply answers (voice_lookup.go), '' for a said reply
);
CREATE INDEX IF NOT EXISTS desk_says_desk ON desk_says (desk, at);`

func (s *store) addSay(ctx context.Context, desk, text string, at time.Time) (string, error) {
	id := newID()
	return id, s.addSayWithID(ctx, id, desk, text, at)
}

func (s *store) addSayWithID(ctx context.Context, id, desk, text string, at time.Time) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	_, err := s.writer.ExecContext(ctx, "INSERT INTO desk_says (id, desk, at, text) VALUES (?, ?, ?, ?) ON CONFLICT (id) DO NOTHING",
		id, desk, at.UTC().Format(time.RFC3339Nano), text)
	return err
}

// migrateDeskSayAnswers adds the answers column to a desk_says table made before it. Two processes opening the store at
// once may both add it: the one that finds it there already is fine.
func migrateDeskSayAnswers(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, "ALTER TABLE desk_says ADD COLUMN answers TEXT NOT NULL DEFAULT ''")
	if err != nil && strings.Contains(err.Error(), "duplicate column name") {
		return nil
	}
	return err
}

// addLookupReply saves a voice lookup's answer as the desk's reply to the spoken message it answers, and returns its id.
func (s *store) addLookupReply(ctx context.Context, desk, message, text string, at time.Time) (string, error) {
	s.writing.Lock()
	defer s.writing.Unlock()
	id := newID()
	_, err := s.writer.ExecContext(ctx, "INSERT INTO desk_says (id, desk, at, text, answers) VALUES (?, ?, ?, ?, ?)",
		id, desk, at.UTC().Format(time.RFC3339Nano), text, message)
	return id, err
}

// removeLookupReply takes back a lookup's reply whose message was never delivered.
func (s *store) removeLookupReply(ctx context.Context, id string) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	_, err := s.writer.ExecContext(ctx, "DELETE FROM desk_says WHERE id = ? AND answers != ''", id)
	return err
}

// says is a desk's said replies and voice lookups' replies, newest first, as chat items.
func (s *store) says(ctx context.Context, desk string) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, at, text, answers FROM desk_says WHERE desk = ? ORDER BY at DESC, id DESC", desk)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Item
	for rows.Next() {
		var id, at, text, answers string
		if err := rows.Scan(&id, &at, &text, &answers); err != nil {
			return nil, err
		}
		t, _ := time.Parse(time.RFC3339Nano, at)
		it := sayItem(id, t.In(ist), text)
		if answers != "" {
			// a lookup's reply answers its spoken message, as a reply of the desk's own turn does
			it.Answers, it.Said = answers, false
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// sayItem is a said reply as the chat shows it: a finished reply of the desk, its tags read as a transcript reply's are.
func sayItem(id string, at time.Time, text string) Item {
	it := Item{ID: id, At: at, Sender: frontDesk, Role: "front-desk", Said: true}
	replyText(&it, text)
	return it
}

// sayMark changes whenever a desk's said replies do, for the page's cheap change check.
func (s *store) sayMark(ctx context.Context, desk string) string {
	var all string
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(group_concat(id, ';'), '') FROM (SELECT id FROM desk_says WHERE desk = ? ORDER BY at, id)",
		desk).Scan(&all); err != nil {
		return "says=?"
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(all))
	return fmt.Sprintf("says=%x", h.Sum64())
}

// withSays puts a desk's said replies into its chat (newest first), each before the first item older than it; the chat's
// own order, which keeps queued messages last, is left as it is.
func (s *server) withSays(ctx context.Context, x *desk, items []Item) []Item {
	if s.cfg.store == nil {
		return items
	}
	said, err := s.cfg.store.says(ctx, x.id)
	if err != nil {
		return items
	}
	for _, it := range slices.Backward(said) { // oldest first, so a newer one lands before an older one at the same place
		i := slices.IndexFunc(items, func(o Item) bool { return !o.At.After(it.At) && !o.Queued }) // a later one of the same time lands first, as says lists them
		if i < 0 {
			i = len(items)
		}
		items = slices.Insert(items, i, it)
	}
	return items
}

// say posts a desk reply into a thread (or General), or with new first creates the task whose thread it opens.
func (v *deskView) say(ctx context.Context, desk string, args []string) error {
	var task, text string
	switch {
	case len(args) == 4 && args[0] == "new":
		id, title := args[1], strings.TrimSpace(args[2])
		if err := v.checkNew(ctx, id, title); err != nil {
			return err
		}
		text, err := v.prepareSay(desk, args[3])
		if err != nil {
			return err
		}
		at := v.now.Format(time.RFC3339Nano)
		if err := v.write(id, taskWrite{Title: &title, Asker: &desk, Asked: &at, Create: true}); err != nil {
			return err
		}
		said, err := v.st.addSay(ctx, desk, "[task: "+id+"]\n"+text, v.now)
		if err != nil { // a thread with nothing in it is no use: take the task back
			cancelled := "cancelled"
			if err2 := v.write(id, taskWrite{State: &cancelled}); err2 != nil {
				return fmt.Errorf("%w; task %s was created but not cancelled: %w", err, id, err2)
			}
			return fmt.Errorf("%w; task %s was created and is cancelled again", err, id)
		}
		_, _ = fmt.Fprintf(v.out, "task %s created with its thread on desk %s; undo: frontdesk-service task %s -state cancelled\n", id, desk, id)
		_, _ = fmt.Fprintf(v.out, "said in %s as %s; hide: frontdesk-service desk %s %s rm %s\n", id, said, desk, id, said)
		return nil
	case len(args) == 2:
		to, err := v.destination(ctx, desk, args[0])
		if err != nil {
			return err
		}
		text, err = v.prepareSay(desk, args[1])
		if err != nil {
			return err
		}
		task = to
	default:
		return errors.New(deskViewUsage)
	}
	if task != "" {
		text = "[task: " + task + "]\n" + text
	}
	id, err := v.st.addSay(ctx, desk, text, v.now)
	if err != nil {
		return err
	}
	if task == "" { // the main chat hides nothing: there the reply can only be moved into a thread
		_, _ = fmt.Fprintf(v.out, "said in general as %s; move: frontdesk-service desk %s mv %s <task>\n", id, desk, id)
		return nil
	}
	_, _ = fmt.Fprintf(v.out, "said in %s as %s; hide: frontdesk-service desk %s %s rm %s\n", task, id, desk, task, id)
	return nil
}

func (v *deskView) prepareSay(desk, text string) (string, error) {
	switch {
	case strings.TrimSpace(text) == "":
		return "", errors.New("say needs words")
	case strings.Contains(openingTags.FindString(strings.TrimLeft(text, " \t\r\n")), "["+"task:") ||
		strings.Contains(openingTags.FindString(strings.TrimLeft(text, " \t\r\n")), "["+"card:") ||
		strings.Contains(openingTags.FindString(strings.TrimLeft(text, " \t\r\n")), "["+"area:"):
		return "", errors.New("say names the thread itself: leave out the [task: ...], [card: ...] or [area: ...] tag")
	case askLines.MatchString(text): // an ask line makes no card, so a person may never see the question
		return "", errors.New("an [ask: ...] line in say makes no card and nothing was said: post the question with frontdesk-service ask")
	case len(text) > maxText:
		return v.attach(desk, text)
	}
	return text, nil
}
