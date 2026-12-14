package frontdesk

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"
)

// Factory main and Internal dashboard hear GitHub as lines in their inbox files, which the inboxes channel hands them, instead
// of polling every 10 minutes: the cloud merges and release steps Admin's desk gets, and the
// steps of their own pull requests. A line is appended, then its id recorded: a failed append is tried again on the next look, and
// only a crash between the two can repeat one.

const (
	factoryMainSession = "Factory main"
	dashboardSession   = "Internal dashboard"
	dashboardLabel     = "area:internal-dashboard"
)

const sessionLineSchema = `
CREATE TABLE IF NOT EXISTS session_lines (
	id      TEXT PRIMARY KEY, -- the event and the session: a line is appended at most once
	session TEXT NOT NULL,
	at      TEXT NOT NULL
);`

// githubLine is one line of a session's inbox file.
type githubLine struct {
	At   string `json:"at"`
	Kind string `json:"kind"` // always github
	Text string `json:"text"`
	URL  string `json:"url,omitempty"`
	PR   string `json:"pr,omitempty"` // owner/repo#n, on a line about the session's own pull request
}

type sessionInboxes struct {
	st    *store
	files map[string]string // session name -> its inbox file
	now   func() time.Time
	mu    sync.Mutex
}

func newSessionInboxes(st *store, home string) *sessionInboxes {
	state := filepath.Join(home, ".local", "state")
	return &sessionInboxes{st: st, now: time.Now, files: map[string]string{
		factoryMainSession: filepath.Join(state, "factory-main", "inbox.jsonl"),
		dashboardSession:   filepath.Join(state, "approvals", "inbox.jsonl"),
	}}
}

// tell appends a line to a session's inbox unless the event was told to it already, and reports only a failed append, which a
// caller may retry. A nil receiver tells nothing.
func (b *sessionInboxes) tell(ctx context.Context, session, event string, l githubLine) error {
	if b == nil || b.files[session] == "" {
		return nil
	}
	b.mu.Lock() // the tracker and the github lines tell from their own goroutines
	defer b.mu.Unlock()
	id, now := session+" "+event, b.now()
	var told int
	if err := b.st.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM session_lines WHERE id = ?", id).Scan(&told); err != nil || told > 0 {
		if err != nil {
			slog.Error(fmt.Sprintf("session lines: %s %s: %v", session, event, err))
		}
		return nil
	}
	l.At, l.Kind, l.Text = now.In(ist).Format(time.RFC3339), "github", "github · "+l.Text
	if err := appendJSONLine(b.files[session], l); err != nil {
		return fmt.Errorf("session lines: %s %s: %w", session, event, err)
	}
	if _, err := b.st.writer.ExecContext(ctx, "INSERT INTO session_lines (id, session, at) VALUES (?, ?, ?) ON CONFLICT (id) DO NOTHING",
		id, session, now.UTC().Format(time.RFC3339)); err != nil {
		// told, but not recorded: the line may come again, which beats losing it
		slog.Error(fmt.Sprintf("session lines: %s %s: %v", session, event, err))
	}
	return nil
}

// prSession is the session a linked pull request belongs to, or "": Factory main for a task that is its own, else Internal
// dashboard for its task's area or its label.
func (s *store) prSession(ctx context.Context, taskID string, p pull) (string, error) {
	var session, area string
	err := s.db.QueryRowContext(ctx, `SELECT t.session, COALESCE(a.area, '') FROM tasks t LEFT JOIN task_area a ON a.task_id = t.id
		WHERE t.id = ?`, taskID).Scan(&session, &area)
	switch {
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return "", err
	case session == factoryMainSession:
		return factoryMainSession, nil
	case area == dashboardSession || p.Labeled(dashboardLabel):
		return dashboardSession, nil
	}
	return "", nil
}
