package frontdesk

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// A conversation is a task no worker session was ever attached to, as a person's message outside a task starts one
// (chat_force.go autoThread). Nobody works on it but the desk, so the service marks it done itself, when the desk's
// newest tagged reply in it
//   - says done;
//   - says needs-you and its last card closed after it; or
//   - is no newer than the desk's reply that handed it to a worker: the reply's turn started the worker's task, or the
//     reply to a message said in it is tagged with the worker's task, which carries on.
//
// It also ends after a day without a message.
// It stays open while it has an open card or a person's message the desk has not finished answering, and when someone
// reopened it after all that. A card posted later reopens it (closedView).

const conversationDone = "Conversation finished"
const conversationQuiet = 24 * time.Hour

// startedLine is what `frontdesk-service start` prints once it started a task's worker.
var startedLine = regexp.MustCompile(`(?m)^started ([a-z0-9][a-z0-9._-]*)$`)

// startedBy is the tasks whose workers a tool call started, from its output.
func startedBy(c *ToolCall, output string) []string {
	if c.Name != "Bash" || !strings.Contains(c.Input, "frontdesk-service start") {
		return nil
	}
	var ids []string
	for _, m := range startedLine.FindAllStringSubmatch(output, -1) {
		ids = append(ids, m[1])
	}
	return ids
}

// conversation is what a desk's chat says about one open conversation.
type conversation struct {
	state  string    // what its newest tagged desk reply set
	tagged time.Time // when that reply came
	handed time.Time // when the desk's newest reply that handed it to a worker came
	last   time.Time // when the newest item in the thread came
	asked  Item      // the person's newest message in it
	busy   bool      // a message is queued, or a reply is being written
}

// closeConversations marks done the desk's conversations that have ended. items is its chat, oldest first.
func (s *server) closeConversations(ctx context.Context, desk string, items []Item) error {
	st := s.cfg.store
	ids, err := st.openConversations(ctx, desk)
	if err != nil || len(ids) == 0 {
		return err
	}
	workers, err := st.workerStarts(ctx)
	if err != nil {
		return err
	}
	threads := make(map[string]*conversation, len(ids))
	for _, id := range ids {
		threads[id] = &conversation{}
	}
	seen, saidIn, answered := map[string]bool{}, map[string]string{}, map[string]bool{}
	for _, it := range items {
		seen[it.ID] = true
		if c := threads[it.Task]; c != nil && it.At.After(c.last) {
			c.last = it.At
		}
		if isPerson(it) {
			saidIn[it.ID] = it.Task
			if c := threads[it.Task]; c != nil {
				c.asked, c.busy = it, c.busy || it.Queued
			}
		}
		if it.Role == "front-desk" && !it.Running {
			for _, id := range it.asked {
				answered[id] = true
			}
		}
	}
	for _, it := range items {
		if it.Role != "front-desk" {
			continue
		}
		from := askedIn(it, saidIn)
		if it.Running {
			for _, id := range []string{it.Task, from} {
				if c := threads[id]; c != nil {
					c.busy = true
				}
			}
			continue
		}
		c, handed := threads[it.Task], false
		if c != nil {
			if it.SetsState != "" {
				c.state, c.tagged = it.SetsState, it.At
			}
		} else if c = threads[from]; c != nil {
			// a reply that relays a session's message may be about that message alone
			_, worker := workers[it.Task]
			handed = it.tagged && worker && !relays(it)
		}
		if c == nil {
			continue
		}
		for _, id := range it.Started {
			// an output that only quotes an earlier start names a worker started before the message
			handed = handed || parseTime(workers[id]).After(c.asked.At)
		}
		if handed {
			c.handed = it.At
		}
	}
	var errs []error
	for id, c := range threads {
		if c.busy || c.asked.ID != "" && !answered[c.asked.ID] {
			continue
		}
		if err := st.closeConversation(ctx, desk, id, c, seen); err != nil {
			errs = append(errs, fmt.Errorf("close conversation %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// askedIn is the thread the people's messages that started a reply's turn were all said in, "" when there is no such one.
func askedIn(it Item, saidIn map[string]string) string {
	task, found := "", false
	for _, id := range it.asked {
		in, person := saidIn[id]
		if !person {
			continue
		}
		if found && in != task {
			return ""
		}
		task, found = in, true
	}
	return task
}

func relays(it Item) bool {
	for _, r := range it.Received {
		if r.Kind == "message" {
			return true
		}
	}
	return false
}

// isConversation is the SQL that says a task t is a conversation.
const isConversation = `t.session = '' AND NOT EXISTS (SELECT 1 FROM events w WHERE w.task_id = t.id AND w.text LIKE '` + workerStarted + `%')`

// openConversations is the conversations of a desk that are not closed.
func (s *store) openConversations(ctx context.Context, desk string) ([]string, error) {
	return s.strings(ctx, `SELECT t.id FROM tasks t LEFT JOIN task_askers a ON a.task_id = t.id
		WHERE `+isConversation+` AND COALESCE(NULLIF(a.asker, ''), ?) = ?
		AND t.id NOT IN (SELECT task_id FROM task_closed)`, primaryAdminLogin, desk)
}

// workerStarts is the tasks that have, or had, a worker session, each with when its worker was last started ("" for a
// session attached otherwise).
func (s *store) workerStarts(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, COALESCE(MAX(w.at), '') FROM tasks t
		LEFT JOIN events w ON w.task_id = t.id AND w.text LIKE '`+workerStarted+`%'
		GROUP BY t.id HAVING t.session != '' OR MAX(w.at) IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var id, at string
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

func (s *store) strings(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// closeConversation marks a conversation done when it has ended, unless a card is open on it, a worker took it up, someone
// reopened it since, or a message typed in it is not among the seen ones (it came since, or the chat could not be read).
func (s *store) closeConversation(ctx context.Context, desk, id string, c *conversation, seen map[string]bool) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	now := s.now()      // before the checks: a message that comes meanwhile is later than the close
	var ended time.Time // a later reopening counts
	switch {
	case !c.handed.IsZero() && !c.handed.Before(c.tagged):
		ended = c.handed
	case c.state == "done":
		ended = c.tagged
	case c.state == "needs-you":
		at, err := s.strings(ctx, `SELECT COALESCE(MAX(k.answered_at), '') FROM cards k LEFT JOIN aliases a ON a.alias = k.task
			WHERE k.post != '' AND COALESCE(a.task_id, k.task) = ?`, id)
		if err != nil {
			return err
		}
		if !parseTime(at[0]).After(c.tagged) {
			return nil // the question has no card yet, or never had one
		}
		ended = c.tagged
	case !c.last.IsZero() && now.Sub(c.last) >= conversationQuiet:
		ended = c.last
	default:
		return nil
	}
	typed, err := s.messagesWhere(ctx, "desk = ? AND json_extract(line, '$.task') = ?", desk, id)
	if err != nil {
		return err
	}
	for _, m := range typed {
		if !seen[m.ID] && !systemSenders[m.Sender] {
			return nil
		}
	}
	ok, err := s.strings(ctx, `SELECT t.id FROM tasks t WHERE t.id = ? AND `+isConversation+`
		AND t.id NOT IN (SELECT task_id FROM task_closed)
		AND NOT EXISTS (SELECT 1 FROM cards k LEFT JOIN aliases a ON a.alias = k.task
			WHERE k.post != '' AND k.answered_at = '' AND COALESCE(a.task_id, k.task) = t.id)
		AND NOT EXISTS (SELECT 1 FROM events e WHERE e.task_id = t.id AND e.kind = '' AND e.at > ?)`, id, ended.UTC().Format(timeFormat))
	if err != nil || len(ok) == 0 {
		return err
	}
	return s.updateLocked(ctx, id, nil, &TaskEvent{At: now, Text: conversationDone, Kind: eventDone}, "")
}
