package frontdesk

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"slices"
	"strings"
	"time"
)

// Tidying: a desk hides its own replies in a task's thread, or replaces one's text, so the thread keeps one living status
// instead of a run of updates. Only the desk's own replies: never the person's messages, the service's lines or the files a
// worker posted. Nothing is deleted: a hidden reply and a replaced reply's earlier words fold into "Earlier (N)" on the page,
// and an undo takes back the newest change of a reply.
const threadTidySchema = `
CREATE TABLE IF NOT EXISTS thread_tidy (
	id INTEGER PRIMARY KEY,
	desk TEXT NOT NULL,
	item TEXT NOT NULL,
	task TEXT NOT NULL, -- the thread it was tidied in: the change holds there only
	text TEXT, -- NULL hides the item, otherwise its new words
	at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS thread_tidy_desk ON thread_tidy (desk, item);`

const tidyUsage = `usage: frontdesk-service tidy -desk <desk> -task <task> -hide <item id>...
       frontdesk-service tidy -desk <desk> -task <task> -replace <item id> -text "<new words>"
       frontdesk-service tidy -desk <desk> -undo <item id>...
       frontdesk-service tidy -desk <desk> -task <task> -list
Hides the desk's own replies in a task's thread, or replaces one's words (a living status), and prints how to undo it;
-undo takes back an item's newest change; -list prints the thread (id, time, sender, whether the desk may tidy it, first
words). Hidden replies and earlier words stay on the page under "Earlier (N)". The person's messages, the service's lines
and a worker's files can't be tidied.`

// maxTidyText bounds a replacement, as the page bounds a message.
const maxTidyText = 16 << 10

// tidyable says why the desk may not tidy an item of its chat, or "" when it may: only its own finished replies, and a
// hide never takes away files it sent.
func tidyable(it Item, hide bool) string {
	switch {
	case it.Role != "front-desk" || it.Sender == deskLinesSender:
		return "not the desk's own reply"
	case it.Running:
		return "still being written"
	case hide && len(it.Media) > 0:
		return "carries files; replace its words instead"
	}
	return ""
}

func runTidyCommand(ctx context.Context, st *store, args []string, out io.Writer, items func(desk string) ([]Item, error), now time.Time) error {
	fs := flag.NewFlagSet("tidy", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	deskID, task, text := fs.String("desk", "", ""), fs.String("task", "", ""), fs.String("text", "", "")
	hide, replace, undo, listing := fs.Bool("hide", false, ""), fs.String("replace", "", ""), fs.Bool("undo", false, ""), fs.Bool("list", false, "")
	err := fs.Parse(args)
	modes := 0
	for _, on := range []bool{*hide, *replace != "", *undo, *listing} {
		if on {
			modes++
		}
	}
	ids := fs.Args()
	switch {
	case err != nil || !deskName.MatchString(*deskID) || modes != 1,
		*undo != (*task == ""), // every mode but -undo names the thread
		(*hide || *undo) != (len(ids) > 0),
		(*replace != "") != (strings.TrimSpace(*text) != ""):
		return errors.New(tidyUsage)
	}
	if *replace != "" {
		ids = []string{*replace}
	}
	for _, id := range ids {
		if !itemID.MatchString(id) {
			return fmt.Errorf("%q is not a chat item id; nothing was changed", id)
		}
	}
	if len(*text) > maxTidyText {
		return fmt.Errorf("the new words are over %d bytes; nothing was changed", maxTidyText)
	}
	if *undo {
		for _, id := range ids {
			was, err := st.untidy(ctx, *deskID, id)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "%s: %s\n", id, was)
		}
		return nil
	}
	id, err := st.taskIDStrict(ctx, *task) // an alias names its task's thread
	if err != nil {
		return err
	}
	if id == "" {
		return fmt.Errorf("no task %s", *task)
	}
	*task = id
	all, err := items(*deskID)
	if err != nil {
		return err
	}
	thread := taskThread(all, *task)
	if *listing {
		enc := json.NewEncoder(out)
		enc.SetEscapeHTML(false)
		for _, it := range thread {
			why := tidyable(it, false)
			if err := enc.Encode(struct {
				ID     string    `json:"id"`
				At     time.Time `json:"at"`
				Sender string    `json:"sender"`
				Tidy   string    `json:"tidy"`
				Hidden bool      `json:"hidden,omitempty"`
				Edited bool      `json:"edited,omitempty"`
				Text   string    `json:"text"`
			}{it.ID, it.At, it.Sender, cmp.Or(why, "yes"), it.Hidden, len(it.Earlier) > 0, firstWords(it.Text, 120)}); err != nil {
				return err
			}
		}
		return nil
	}
	for _, id := range ids { // every item is checked before any change
		i := slices.IndexFunc(thread, func(it Item) bool { return it.ID == id })
		if i < 0 {
			return fmt.Errorf("%s is not in the %s thread on desk %s; nothing was changed", id, *task, *deskID)
		}
		if slices.IndexFunc(thread[i+1:], func(it Item) bool { return it.ID == id }) >= 0 {
			return fmt.Errorf("%s names more than one item of the thread; nothing was changed", id)
		}
		if why := tidyable(thread[i], *hide); why != "" {
			return fmt.Errorf("%s: %s; nothing was changed", id, why)
		}
	}
	var words *string
	if *replace != "" {
		words = text
	}
	for _, id := range ids {
		if err := st.tidyItem(ctx, *deskID, *task, id, words, now); err != nil {
			return err
		}
		what := "hidden under Earlier"
		if words != nil {
			what = "words replaced; the earlier words are under Earlier"
		}
		_, _ = fmt.Fprintf(out, "%s: %s; undo: frontdesk-service tidy -desk %s -undo %s\n", id, what, *deskID, id)
	}
	return nil
}

func (s *store) tidyItem(ctx context.Context, desk, task, item string, text *string, at time.Time) error {
	return s.tidyItems(ctx, desk, task, []string{item}, text, at)
}

// untidy drops an item's newest change and says what it was.
func (s *store) untidy(ctx context.Context, desk, item string) (string, error) {
	s.writing.Lock()
	defer s.writing.Unlock()
	var id int64
	var text sql.NullString
	err := s.db.QueryRowContext(ctx, "SELECT id, text FROM thread_tidy WHERE desk = ? AND item = ? ORDER BY id DESC LIMIT 1",
		desk, item).Scan(&id, &text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%s has no change to undo on desk %s", item, desk)
	}
	if err != nil {
		return "", err
	}
	if _, err := s.writer.ExecContext(ctx, "DELETE FROM thread_tidy WHERE id = ?", id); err != nil {
		return "", err
	}
	if text.Valid {
		return "replacement undone", nil
	}
	return "shown again", nil
}

type tidyChange struct {
	task string
	text *string
	at   time.Time
}

// tidied is each tidied item of a desk and its changes, oldest first.
func (s *store) tidied(ctx context.Context, desk string) (map[string][]tidyChange, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT item, task, text, at FROM thread_tidy WHERE desk = ? ORDER BY id", desk)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]tidyChange{}
	for rows.Next() {
		var item, task, at string
		var text sql.NullString
		if err := rows.Scan(&item, &task, &text, &at); err != nil {
			return nil, err
		}
		c := tidyChange{task: task}
		c.at, _ = time.Parse(time.RFC3339Nano, at)
		if text.Valid {
			c.text = &text.String
		}
		out[item] = append(out[item], c)
	}
	return out, rows.Err()
}

// tidyMark changes whenever a desk's tidying does, for the page's cheap change check.
func (s *store) tidyMark(ctx context.Context, desk string) string {
	var all string
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(group_concat(id || ':' || item || ':' || task || ':' || at || ':' || COALESCE('=' || text, '-'), ';'), '')
		FROM (SELECT * FROM thread_tidy WHERE desk = ? ORDER BY id)`, desk).Scan(&all); err != nil {
		return "tidy=?"
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(all))
	return fmt.Sprintf("tidy=%x", h.Sum64())
}

// applyTidy hides or rewrites the desk's tidied replies, keeping every earlier text: a replace shows again a hidden reply.
// Only the desk's own replies change, whatever the table holds, and only in the thread they were tidied in, so it runs
// after every rule that places an item.
func (s *server) applyTidy(ctx context.Context, x *desk, items []Item) {
	if s.cfg.store == nil {
		return
	}
	changes, err := s.cfg.store.tidied(ctx, x.id)
	if err != nil || len(changes) == 0 {
		return
	}
	for i, it := range items {
		cs := changes[it.ID]
		if len(cs) == 0 || tidyable(it, false) != "" {
			continue
		}
		for _, c := range cs {
			if c.task != it.Task { // only in the thread it was tidied in: an id seen elsewhere, or a reply filed away, is untouched
				continue
			}
			if c.text == nil {
				items[i].Hidden = len(items[i].Media) == 0
				items[i].Linked, items[i].Views = nil, nil // they were in the words tidied away
				continue
			}
			items[i].Earlier = append(items[i].Earlier, items[i].Text)
			state, text := splitState(*c.text) // a new [state: ...] sets the thread's; without one the reply keeps what it set
			items[i].SetsState = cmp.Or(state, items[i].SetsState)
			items[i].Hidden, items[i].EditedAt = false, c.at.In(ist)
			items[i].readReplyBody(text)
		}
	}
}
