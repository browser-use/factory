package frontdesk

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Every message a desk receives is a row of messages, in the order saved: the desk's inbox, which the channel delivers from
// in order (channel.go) and the page shows (main.go). delivered is set once the channel took it, or refused it; resolved
// once Front desk marked it no longer waiting on Admin (`frontdesk-service resolve`).
const messageSchema = `
CREATE TABLE IF NOT EXISTS messages (
	n         INTEGER PRIMARY KEY AUTOINCREMENT,
	desk      TEXT NOT NULL, -- the desk's id: admin for Admin's own
	id        TEXT NOT NULL UNIQUE,
	line      TEXT NOT NULL, -- the InboxLine as saved
	delivered INTEGER NOT NULL DEFAULT 0,
	resolved  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS messages_by_desk ON messages(desk, n);`

// addMessage saves a line to a desk's inbox. A line whose id is saved already is the same message, so it is kept once.
func (s *store) addMessage(ctx context.Context, desk string, l InboxLine) error {
	return insertMessage(ctx, s.writer, desk, l)
}

// addNewMessage is addMessage that also says whether the line is new, rather than saved already.
func (s *store) addNewMessage(ctx context.Context, desk string, l InboxLine) (bool, error) {
	res, err := saveMessage(ctx, s.writer, desk, l)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func insertMessage(ctx context.Context, db dbWriter, desk string, l InboxLine) error {
	_, err := saveMessage(ctx, db, desk, l)
	return err
}

func saveMessage(ctx context.Context, db dbWriter, desk string, l InboxLine) (sql.Result, error) {
	if l.Said.IsZero() {
		l.Said = l.At
	}
	raw, err := json.Marshal(l)
	if err != nil {
		return nil, err
	}
	return db.ExecContext(ctx, "INSERT INTO messages (desk, id, line) VALUES (?, ?, ?) ON CONFLICT (id) DO NOTHING", desk, l.ID, string(raw))
}

// storedMessage is one row of messages.
type storedMessage struct {
	InboxLine
	Desk      string
	Delivered bool
	Resolved  bool
}

// messagesWhere is the rows that match where, oldest first.
func (s *store) messagesWhere(ctx context.Context, where string, args ...any) ([]storedMessage, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT desk, line, delivered, resolved FROM messages WHERE "+where+" ORDER BY n", args...) //nolint:gosec // where is a constant of the callers below.
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []storedMessage
	for rows.Next() {
		var m storedMessage
		var line string
		if err := rows.Scan(&m.Desk, &line, &m.Delivered, &m.Resolved); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(line), &m.InboxLine); err != nil {
			return nil, fmt.Errorf("message row of desk %s: %w", m.Desk, err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// inbox is a desk's messages, oldest first; a read that fails is logged and reads as none, as a missing file did.
func (s *store) inbox(ctx context.Context, desk string) []InboxLine {
	rows, err := s.messagesWhere(ctx, "desk = ?", desk)
	if err != nil {
		slog.Error(fmt.Sprintf("read the inbox of %s: %v", desk, err))
	}
	out := make([]InboxLine, 0, len(rows))
	for _, m := range rows {
		out = append(out, m.InboxLine)
	}
	return out
}

// undelivered is a desk's messages the channel has not taken yet, oldest first.
func (s *store) undelivered(ctx context.Context, desk string) ([]InboxLine, error) {
	rows, err := s.messagesWhere(ctx, "desk = ? AND delivered = 0", desk)
	out := make([]InboxLine, 0, len(rows))
	for _, m := range rows {
		out = append(out, m.InboxLine)
	}
	return out, err
}

func (s *store) markDelivered(ctx context.Context, id string) error {
	_, err := s.writer.ExecContext(ctx, "UPDATE messages SET delivered = 1 WHERE id = ?", id)
	return err
}

// release takes the queued mark off a message about to go to the channel and gives it the time it goes, so it sorts
// after the turn it waited for; from then on it can't be edited or deleted. With first, only the desk's first waiting
// message is released, so a move made since the queue was read is kept. ok is false when it is not (or no longer) that.
func (s *store) release(ctx context.Context, id string, at time.Time, first bool) (InboxLine, bool, error) {
	stamp, err := json.Marshal(at)
	if err != nil {
		return InboxLine{}, false, err
	}
	// a line saved before Said existed keeps its first time as Said, which the release would otherwise lose
	res, err := s.writer.ExecContext(ctx, `UPDATE messages SET line = json_set(json_remove(line, '$.queued'), '$.at', json(?),
		'$.said', COALESCE(json_extract(line, '$.said'), json_extract(line, '$.at')))
		WHERE id = ? AND delivered = 0 AND json_extract(line, '$.queued') AND (NOT ? OR n = (SELECT MIN(w.n) FROM messages w
			WHERE w.desk = messages.desk AND w.delivered = 0 AND json_extract(w.line, '$.queued')))`, string(stamp), id, first)
	if err != nil {
		return InboxLine{}, false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return InboxLine{}, false, err
	}
	m, ok, err := s.findMessage(ctx, id)
	return m.InboxLine, ok, err
}

// requeue puts the queued mark back on a released message the channel did not take.
func (s *store) requeue(ctx context.Context, id string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE messages SET line = json_set(line, '$.queued', json('true')) WHERE id = ? AND delivered = 0`, id)
	return err
}

// editQueued changes the text of, or with remove deletes, a sender's message that is still queued. ok is false when there
// is no such message waiting: it has gone to Front desk, or it is someone else's.
func (s *store) editQueued(ctx context.Context, desk, sender, id, text string, remove bool) (bool, error) {
	const which = ` WHERE desk = ? AND id = ? AND delivered = 0 AND json_extract(line, '$.queued') AND json_extract(line, '$.sender') = ?`
	var res sql.Result
	var err error
	if remove {
		res, err = s.writer.ExecContext(ctx, "DELETE FROM messages"+which, desk, id, sender)
	} else {
		// new words are said now
		said, merr := json.Marshal(time.Now().In(ist))
		if merr != nil {
			return false, merr
		}
		res, err = s.writer.ExecContext(ctx, "UPDATE messages SET line = json_set(line, '$.text', ?, '$.said', json(?))"+which, text, string(said), desk, id, sender)
	}
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// steerQueued takes the queued mark off a sender's waiting message, so it goes now like any other (Steer on the page).
func (s *store) steerQueued(ctx context.Context, desk, sender, id string, at time.Time) (bool, error) {
	if m, ok, err := s.findMessage(ctx, id); err != nil || !ok || m.Desk != desk || m.Sender != sender {
		return false, err
	}
	_, ok, err := s.release(ctx, id, at, false)
	return ok, err
}

// moveQueued swaps a sender's waiting message with the one before (up) or after it among the desk's waiting messages,
// which go in that order. ok is false when it is not waiting, or has no waiting neighbour of the same sender that way.
func (s *store) moveQueued(ctx context.Context, desk, sender, id string, up bool) (bool, error) {
	moved := false
	err := writeLocked(ctx, s.writer, func(tx *sql.Conn) error {
		queue, err := waiting(ctx, tx, desk)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(queue, func(r waitingRow) bool { return r.id == id })
		j := i + 1
		if up {
			j = i - 1
		}
		if i < 0 || j < 0 || j >= len(queue) {
			return nil
		}
		var a, b InboxLine
		if err := errors.Join(json.Unmarshal([]byte(queue[i].line), &a), json.Unmarshal([]byte(queue[j].line), &b)); err != nil {
			return err
		}
		if a.Sender != sender || b.Sender != sender {
			return nil
		}
		// the rows keep their places and trade contents; ids are unique, so one goes through a free id first
		for _, set := range [][]any{{"swap:" + queue[i].id, queue[i].line, queue[i].n}, {queue[i].id, queue[i].line, queue[j].n}, {queue[j].id, queue[j].line, queue[i].n}} {
			if _, err := tx.ExecContext(ctx, "UPDATE messages SET id = ?, line = ? WHERE n = ?", set...); err != nil {
				return err
			}
		}
		moved = true
		return nil
	})
	return moved, err
}

type waitingRow struct {
	n        int64
	id, line string
}

// waiting is a desk's queued messages, in the order they go.
func waiting(ctx context.Context, tx *sql.Conn, desk string) ([]waitingRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT n, id, line FROM messages WHERE desk = ? AND delivered = 0 AND json_extract(line, '$.queued') ORDER BY n`, desk)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []waitingRow
	for rows.Next() {
		var r waitingRow
		if err := rows.Scan(&r.n, &r.id, &r.line); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// resolvedIDs is the ids of a desk's messages Front desk has marked as no longer waiting on Admin.
func (s *store) resolvedIDs(ctx context.Context, desk string) map[string]bool {
	rows, err := s.messagesWhere(ctx, "desk = ? AND resolved = 1", desk)
	if err != nil {
		slog.Error(fmt.Sprintf("read the resolved messages of %s: %v", desk, err))
	}
	ids := map[string]bool{}
	for _, m := range rows {
		ids[m.ID] = true
	}
	return ids
}

// resolveMessage marks a message as no longer waiting on Admin.
func (s *store) resolveMessage(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, "UPDATE messages SET resolved = 1 WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(fmt.Errorf("no message %s in any desk's inbox", id), err)
	}
	return nil
}

// findMessage is the message with this id, and the desk it is in.
func (s *store) findMessage(ctx context.Context, id string) (storedMessage, bool, error) {
	rows, err := s.messagesWhere(ctx, "id = ?", id)
	if err != nil || len(rows) == 0 {
		return storedMessage{}, false, err
	}
	return rows[0], true, nil
}

// inboxMark changes whenever a desk's inbox gains a message, one is resolved, a queued one is edited, deleted or sent, or
// a thread reply sets its task, for the page's cheap change check.
func (s *store) inboxMark(ctx context.Context, desk string) string {
	var n, last, resolved int64
	var waiting string
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(n), 0), COALESCE(SUM(resolved), 0),
		COALESCE(group_concat(CASE WHEN json_extract(line, '$.queued') THEN line END), '') ||
		COALESCE(group_concat(n || ':' || json_extract(line, '$.task')), '') FROM messages WHERE desk = ?`, desk).Scan(&n, &last, &resolved, &waiting); err != nil {
		return "inbox=?"
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(waiting))
	return fmt.Sprintf("inbox=%d:%d:%d:%x", n, last, resolved, h.Sum64())
}

// importMessages copies the inbox files of every desk (state/inbox.jsonl for Admin's, state/desks/<id>/inbox.jsonl for a
// teammate's) into messages once, while the table is empty, with what their delivered and resolved files said. Each line
// is kept exactly as written; a line with no id was never read and is left out. A table with rows reads no file, and the
// copy holds the write lock from its check to its last row (records.go).
func importMessages(ctx context.Context, db *sql.DB, state string) error {
	var n int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM messages").Scan(&n); err != nil || n > 0 {
		return err
	}
	dirs := map[string]string{primaryAdminLogin: state}
	paths, err := filepath.Glob(filepath.Join(state, "desks", "*", "inbox.jsonl"))
	if err != nil {
		return err
	}
	for _, p := range paths {
		dirs[filepath.Base(filepath.Dir(p))] = filepath.Dir(p)
	}
	return writeLocked(ctx, db, func(tx *sql.Conn) error {
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM messages").Scan(&n); err != nil || n > 0 {
			return err
		}
		for desk, dir := range dirs {
			delivered, resolved := idsIn(filepath.Join(dir, "delivered.jsonl")), idsIn(filepath.Join(dir, "resolved.jsonl"))
			raw, err := os.ReadFile(filepath.Join(dir, "inbox.jsonl")) //nolint:gosec // The inbox path is under the operator's front-desk state.
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			for line := range bytes.SplitSeq(raw, []byte("\n")) {
				var l InboxLine
				if json.Unmarshal(line, &l) != nil || l.ID == "" {
					continue
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO messages (desk, id, line, delivered, resolved) VALUES (?, ?, ?, ?, ?)
					ON CONFLICT (id) DO NOTHING`, desk, l.ID, string(line), delivered[l.ID], resolved[l.ID]); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// idsIn is the ids named by the {"id": ...} lines of a file; a missing file names none.
func idsIn(path string) map[string]bool {
	ids := map[string]bool{}
	readJSONL(path, func(raw []byte) {
		var l struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &l) == nil && l.ID != "" {
			ids[l.ID] = true
		}
	})
	return ids
}

// runMessagesCommand is `frontdesk-service messages` and `frontdesk-service resolve`, Front desk's reads of its inbox and its
// mark that a message no longer waits on Admin. They open tasks.db themselves, so they need no running service.
func runMessagesCommand(ctx context.Context, st *store, cmd string, args []string, out io.Writer) error {
	usage := errors.New(`usage: frontdesk-service messages [-desk <id>] [-last <n>] [-id <message id>]
       frontdesk-service resolve <message id>`)
	if cmd == "resolve" {
		if len(args) != 1 {
			return usage
		}
		return st.resolveMessage(ctx, args[0])
	}
	fs := flag.NewFlagSet("messages", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	desk, last, id := fs.String("desk", "", ""), fs.Int("last", 20, ""), fs.String("id", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *last < 0 {
		return usage
	}
	var rows []storedMessage
	var err error
	switch {
	case *id != "":
		var m storedMessage
		var ok bool
		if m, ok, err = st.findMessage(ctx, *id); err == nil && !ok {
			err = fmt.Errorf("no message %s in any desk's inbox", *id)
		}
		rows = []storedMessage{m}
	case *desk != "":
		rows, err = st.messagesWhere(ctx, "desk = ?", *desk)
	default:
		rows, err = st.messagesWhere(ctx, "1")
	}
	if err != nil {
		return err
	}
	if *id == "" && len(rows) > *last {
		rows = rows[len(rows)-*last:]
	}
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	for _, m := range rows {
		if err := enc.Encode(struct {
			InboxLine
			Desk      string `json:"desk"`
			Delivered bool   `json:"delivered"`
			Resolved  bool   `json:"resolved"`
		}{m.InboxLine, m.Desk, m.Delivered, m.Resolved}); err != nil {
			return err
		}
	}
	return nil
}
