package frontdesk

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// A side chat's messages are kept here, so a page opened again (a refresh, another browser) shows the side chats its
// person left open with what was said in them. Each fork's messages
// are the person's and the finished replies, in order; a reply still running is read from sideChatStream.
const sideMessageSchema = `
CREATE TABLE IF NOT EXISTS side_messages (
	fork  TEXT NOT NULL,
	seq   INTEGER NOT NULL,
	role  TEXT NOT NULL,
	text  TEXT NOT NULL,
	steps TEXT NOT NULL DEFAULT '[]',
	files TEXT NOT NULL DEFAULT '[]',
	failed INTEGER NOT NULL DEFAULT 0,
	at    TEXT NOT NULL,
	PRIMARY KEY (fork, seq)
);`

// sideHistoryMax is how many messages of one side chat a page gets back: the newest ones.
const sideHistoryMax = 200

// SideMessage is one message of a side chat as the page shows it.
type SideMessage struct {
	Role   string     `json:"role"`
	Text   string     `json:"text"`
	Steps  []Step     `json:"steps,omitempty"`
	Files  []FileInfo `json:"files,omitempty"`
	At     time.Time  `json:"at"`
	Failed bool       `json:"failed,omitempty"`
}

func (s *store) addSideMessage(ctx context.Context, fork string, m SideMessage) error {
	steps, err := json.Marshal(m.Steps)
	if err != nil {
		return err
	}
	files, err := json.Marshal(m.Files)
	if err != nil {
		return err
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	_, err = s.writer.ExecContext(ctx, `INSERT INTO side_messages (fork, seq, role, text, steps, files, failed, at)
		VALUES (?, (SELECT COALESCE(MAX(seq), 0) + 1 FROM side_messages WHERE fork = ?), ?, ?, ?, ?, ?, ?)`,
		fork, fork, m.Role, m.Text, string(steps), string(files), m.Failed, m.At.UTC().Format(time.RFC3339Nano))
	return err
}

func (s *store) sideMessages(ctx context.Context, fork string) ([]SideMessage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT role, text, steps, files, failed, at FROM (
		SELECT * FROM side_messages WHERE fork = ? ORDER BY seq DESC LIMIT ?) ORDER BY seq`, fork, sideHistoryMax)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []SideMessage{}
	for rows.Next() {
		var m SideMessage
		var steps, files, at string
		if err := rows.Scan(&m.Role, &m.Text, &steps, &files, &m.Failed, &at); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(steps), &m.Steps)
		_ = json.Unmarshal([]byte(files), &m.Files)
		m.At, _ = time.Parse(time.RFC3339Nano, at)
		out = append(out, m)
	}
	return out, rows.Err()
}

// sideChatHistory is a side chat's messages and whether a reply is running, which the page then follows on the stream.
func (s *server) sideChatHistory(w http.ResponseWriter, r *http.Request) {
	chat := r.PathValue("chat")
	if !sideChatID.MatchString(chat) {
		fail(w, 400, "chat must be a UUID")
		return
	}
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	x, ok := s.resolveDesk(w, who, r.URL.Query().Get("desk"))
	if !ok {
		return
	}
	if s.cfg.store == nil {
		fail(w, 503, "no store")
		return
	}
	fork := sideForkID(x.id, chat)
	// running is read first: a reply is kept before it reads as finished, so a finished one is in the messages read after;
	// one still running here may finish before they are read, and the page then keeps it once (side-chats.ts)
	running := false
	if t := s.sides.turn(fork); t != nil {
		running = t.encode().running()
	}
	messages, err := s.cfg.store.sideMessages(r.Context(), fork)
	if err != nil {
		fail(w, 503, "could not read the side chat")
		return
	}
	respond(w, 200, map[string]any{"messages": messages, "running": running})
}

// finished is the reply as it is kept: what the page shows when it ends, failed as it will read.
func (t *sideTurn) finished(failed bool, now time.Time) SideMessage {
	var r SideReply
	_ = json.Unmarshal(t.encode(), &r)
	return SideMessage{Role: "assistant", Text: r.Text, Steps: r.Steps, At: now, Failed: r.Failed || failed}
}
