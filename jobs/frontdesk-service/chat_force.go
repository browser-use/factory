package frontdesk

import (
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Every reply in a thread. The main chat holds only a person's brand-new messages until the desk
// answers them; then the message and the answer sit in a thread:
//   - a reply tagged with a task whose thread lives on another desk links that thread to this desk too (linkThread) and
//     goes there;
//   - a turn a person's main-chat message started takes that message into the thread of the turn's first tagged reply;
//     a turn answered with an [area: …] tag and no task leaves it in General, unfiled, with that answer; any other turn
//     takes it into a new thread named from the message (autoThread), created as `desk … new` creates one: a task asked
//     by this desk, filed like `desk … mv`, so `desk <desk> mv <n> general` undoes it and holds;
//   - any other untagged reply joins the thread of the person's newest message before it (lastThread).
// The person's words are never changed, only moved. None of these rules moves a [quiet] reply: the page draws none of
// them, and a check-in must not bring an unrelated thread back to the bottom. A mid-turn worker or card line cannot move a person's turn into its thread.

// forceFrom is when replies began to be forced into threads: the chat before it stays where it was.
var forceFrom = time.Date(2026, 11, 17, 13, 0, 0, 0, ist)

const deskThreadSchema = `
CREATE TABLE IF NOT EXISTS desk_threads (
	desk TEXT NOT NULL,
	task TEXT NOT NULL,
	PRIMARY KEY (desk, task)
);`

// linkThread gives task (an id or alias) a thread on desk as well as on its asker's, and returns its id; "" when no such
// task exists.
func (s *store) linkThread(ctx context.Context, desk, task string) (string, error) {
	id, err := s.taskIDStrict(ctx, task)
	if err != nil || id == "" {
		return "", err
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	_, err = s.writer.ExecContext(ctx, "INSERT OR IGNORE INTO desk_threads (desk, task) VALUES (?, ?)", desk, id)
	return id, err
}

// linkedThread says whether task id's thread was linked to desk by a reply there.
func (s *store) linkedThread(ctx context.Context, desk, id string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM desk_threads WHERE desk = ? AND task = ?", desk, id).Scan(&n)
	return n > 0, err
}

// isPerson says whether an item is a person's own message: not a service, Codex or GitHub line.
func isPerson(it Item) bool {
	return it.Role == "user" && it.Crosstalk == nil && it.Sender != deskLinesSender && it.Sender != "local-codex" && !systemSenders[it.Sender]
}

// quietDeskReply checks the parsed flag and supports raw reply bodies, including tags still being written.
func quietDeskReply(it Item) bool {
	switch {
	case it.Quiet:
		return true
	case it.Running:
		return quietSoFar(it.Text, true)
	default:
		tags, _ := splitReplyTags(it.Text)
		return strings.Contains(tags, "[quiet]")
	}
}

// forceThreads files every person's main-chat message the desk has answered (since forceFrom) into a thread: the thread
// of the turn's first tagged reply, a thread one of the turn's other messages was typed in, General when an answer has
// an [area: …] tag, or a new one named from the message. A turn decides once it has ended, unless a reply already named
// its task; a turn that ended saying nothing leaves the message in General. It runs after resolveTasks and before applyFiled, which then
// places the messages; joinAskedTurns takes the turn's untagged replies after them.
func (s *server) forceThreads(ctx context.Context, x *desk, items []Item) {
	if s.cfg.store == nil {
		return
	}
	s.forcing.Lock()
	defer s.forcing.Unlock()
	filed, err := s.cfg.store.filedItems(ctx, x.id)
	if err != nil {
		return
	}
	byID := make(map[string]Item, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}
	type turn struct {
		asked                []string
		tagged               string
		answered, open, area bool
	}
	var order []string
	turns := map[string]*turn{}
	for i := len(items) - 1; i >= 0; i-- { // oldest first: a turn's first tagged reply decides
		it := items[i]
		if it.Role != "front-desk" || it.Said || len(it.asked) == 0 {
			continue
		}
		t := turns[it.asked[0]]
		if t == nil {
			t = &turn{}
			turns[it.asked[0]] = t
			order = append(order, it.asked[0])
		}
		for _, id := range it.asked { // a turn split by a worker's line may gather more messages in its later replies
			if !slices.Contains(t.asked, id) {
				t.asked = append(t.asked, id)
			}
		}
		t.open = it.Running || it.part // oldest first, so the turn's newest item says whether it has ended
		switch {
		case quietDeskReply(it):
		case it.tagged && it.Task != "":
			t.answered = true
			if t.tagged == "" {
				t.tagged = it.Task
			}
		case it.Running || it.part:
			// words before the turn's end are progress; only a task tag decides a turn before it ends.
			// an [area: …] tag in it still keeps the turn in General
			t.area = t.area || it.Area != ""
		case strings.TrimSpace(it.Text) == "" && len(it.Media) == 0 && it.SetsState == "":
			// a turn that ended saying nothing answers nothing: the message stays in General
		default:
			t.answered = true
			t.area = t.area || it.Area != ""
		}
	}
	for _, key := range order {
		t := turns[key]
		if !t.answered || t.open && t.tagged == "" {
			continue
		}
		var move []Item
		target := t.tagged
		for _, id := range t.asked {
			m, ok := byID[id]
			if !ok || !isPerson(m) {
				continue
			}
			task, wasFiled := filed[id]
			if !wasFiled {
				task = m.Task
			}
			switch {
			case task != "" && target == "":
				target = task // a message typed in a thread takes the turn's main-chat ones with it
			case task == "" && !wasFiled && !m.At.Before(forceFrom):
				move = append(move, m)
			}
		}
		if len(move) == 0 || target == "" && t.area { // an area answer leaves it in General, unfiled: a later task tag still wins
			continue
		}
		if target == "" {
			if target, err = s.autoThread(ctx, x.id, move[0]); err != nil {
				slog.Error(fmt.Sprintf("thread for %s on desk %s: %v", move[0].ID, x.id, err))
				continue
			}
		}
		ids := make([]string, len(move))
		for i, m := range move {
			ids[i] = m.ID
		}
		if err := s.cfg.store.fileUnfiled(ctx, x.id, ids, target); err != nil {
			slog.Error(fmt.Sprintf("filing %v on desk %s: %v", ids, x.id, err))
		}
	}
}

// autoThread creates the thread a person's main-chat message starts, as `desk … new` does: a task asked by the desk at the
// message's time, named from its first words. A chat answer needs no worker, so the task is done at once; its thread
// shows what the desk's replies set (thread_state.go). Its id comes from the message, so a second read finds the same
// task.
func (s *server) autoThread(ctx context.Context, desk string, m Item) (string, error) {
	st := s.cfg.store
	id := autoThreadID(desk, m)
	title := firstWords(m.Text, 60)
	if strings.TrimSpace(title) == "" {
		title = "Chat"
	}
	created, err := st.createTask(ctx, id, title, &TaskEvent{At: m.At, Text: "Answered in the chat", Kind: eventDone}) // at the message's time, before any reply's
	if err != nil {
		return "", err
	}
	if !created { // made by an earlier read that failed to file, or someone else's: never taken over
		on, err := taskOnDesk(ctx, st, id, desk)
		if err != nil {
			return "", err
		}
		if on == "" {
			return "", fmt.Errorf("task %s exists and is not this desk's", id)
		}
		return id, nil
	}
	if err := st.setAsker(ctx, id, desk); err != nil {
		return "", err
	}
	return id, st.setAsked(ctx, id, m.At, false)
}

// autoThreadID is a new thread's task id: the message's first words and 48 bits of a hash of the desk and the message id.
func autoThreadID(desk string, m Item) string {
	var words []string
	for _, w := range strings.FieldsFunc(strings.ToLower(m.Text), func(r rune) bool {
		return r >= unicode.MaxASCII || !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(words) == 4 || len(strings.Join(append(words, w), "-")) > 40 {
			break
		}
		words = append(words, w)
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(desk + "/" + m.ID))
	slug := strings.Join(words, "-")
	if slug == "" {
		slug = "chat"
	}
	return fmt.Sprintf("%s-%012x", slug, h.Sum64()&0xffffffffffff) // 48 bits: two messages of a desk never share one
}

// lastThread puts each untagged desk reply still in the main chat (since forceFrom) into the thread of the person's
// newest message before it, unless the desk put it there itself (desk say general, a filing, an [area: …] tag). A message the person keeps
// in General (moved back there), or one the desk has not answered yet, keeps the replies after it there too: a check-in
// that does not answer a message never decides its thread (the desk's answer does).
func lastThread(items []Item) {
	last := "" // the thread of the person's newest message so far, read oldest first
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		switch {
		case isPerson(it):
			last = it.Task
		case it.Role == "front-desk" && it.Task == "" && !it.tagged && it.Area == "" && !it.Said && !it.At.Before(forceFrom) && !quietDeskReply(it):
			items[i].Task = last
		}
	}
}

// createTask creates a task with its first event only when no task or alias has its id yet, in one write: a task made
// in between is never taken over. It says whether it created one.
func (s *store) createTask(ctx context.Context, id, title string, ev *TaskEvent) (bool, error) {
	s.writing.Lock()
	defer s.writing.Unlock()
	switch had, err := s.taskIDStrict(ctx, id); {
	case err != nil:
		return false, err
	case had != "":
		return false, nil
	}
	return true, s.updateLocked(ctx, id, func(t *Task) { t.Title = title }, ev, "")
}

// fileUnfiled files items into task's thread ("" is General) unless they were filed since they were read: a desk's own
// move, made meanwhile, wins.
func (s *store) fileUnfiled(ctx context.Context, desk string, items []string, task string) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	return s.inTx(ctx, func(tx *sql.Tx) error {
		for _, item := range items {
			if _, err := tx.ExecContext(ctx, `INSERT INTO thread_files (desk, item, task) VALUES (?, ?, ?)
				ON CONFLICT (desk, item) DO NOTHING`, desk, item, task); err != nil {
				return err
			}
		}
		return nil
	})
}
