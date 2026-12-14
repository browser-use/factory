package frontdesk

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// turnVerdict is the end-of-turn check's answer for a session: block names the task the worker left without an outcome.
type turnVerdict struct {
	Block  bool   `json:"block"`
	Task   string `json:"task,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// turnTimeout bounds how long the check can hold up the end of a turn; a full read takes about 40 ms.
const turnTimeout = 3 * time.Second

const turnReason = "Before you end your turn: your task %[1]s is not finished, and it has no open card and no declared wait. Choose a card, timer or done before you end your turn. Need a person: first check " + priorAnswers + " Only if there is none, post one card with ~/.local/bin/frontdesk-service ask. Waiting on a timer (for example, to check CI again): ~/.local/bin/frontdesk-service wait %[1]s --until \"<HH:MM IST [d Mon]>\" --what \"<what you wait for>\", and make no schedule of your own, so that during a long wait your idle session can be stopped to free memory; the wait's end resumes it. Finished: ~/.local/bin/frontdesk-service done %[1]s --note \"<what was delivered>\"."

// turnCheck decides whether the session may end its turn: a worker whose unfinished task has no open card and no wait that
// is still running must give it one first. Desks and the permanent sessions are never stopped; nor is a session with no task.
func (s *store) turnCheck(ctx context.Context, session string, now time.Time) (turnVerdict, error) {
	if isDesk(session) {
		return turnVerdict{}, nil
	}
	permanent, err := permanentSessions(s.watchdog)
	if err != nil {
		return turnVerdict{}, err
	}
	if permanent[session] {
		return turnVerdict{}, nil
	}
	if s.cards == nil {
		return turnVerdict{}, fmt.Errorf("cards unavailable")
	}
	snap, err := s.snapshot(ctx)
	if err != nil {
		return turnVerdict{}, err
	}
	carded, err := s.cards()
	if err != nil {
		return turnVerdict{}, err
	}
	for _, t := range snap.Tasks {
		if t.Session != session || t.State == "done" || t.State == "cancelled" || t.State == "stopped" {
			continue
		}
		open, err := s.hasOutcome(ctx, t.ID, carded[t.ID], now)
		if err != nil {
			return turnVerdict{}, err
		}
		if open {
			continue
		}
		return turnVerdict{Block: true, Task: t.ID, Reason: fmt.Sprintf(turnReason, t.ID)}, nil
	}
	return turnVerdict{}, nil
}

// hasOutcome is whether the task has an open card, in the files or in its card records, or a wait still running. A read
// that fails is an error, never "none": a worker is not stopped over a card it already has.
func (s *store) hasOutcome(ctx context.Context, id string, carded bool, now time.Time) (bool, error) {
	if carded {
		return true, nil
	}
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM cards WHERE task = ? AND answered_at = ''", id).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return true, nil
	}
	var until string
	switch err := s.db.QueryRowContext(ctx, "SELECT until FROM task_waits WHERE task_id = ?", id).Scan(&until); {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, err
	}
	t, err := time.Parse(time.RFC3339, until)
	if err != nil {
		return false, err
	}
	return now.Before(t), nil
}

// runTurnCheckCommand is `frontdesk-service turn-check`, the workers' Stop hook. It reads the hook's input, finds the
// session's name and blocks the end of the turn once when its task has no outcome; the turn that follows a block always
// ends (stop_hook_active). Any failure lets the turn end: the check never traps a session.
func runTurnCheckCommand(socket, sessionsDir string, in io.Reader, out io.Writer) {
	var hook struct {
		SessionID      string `json:"session_id"`
		StopHookActive bool   `json:"stop_hook_active"`
	}
	if err := json.NewDecoder(io.LimitReader(in, 1<<20)).Decode(&hook); err != nil || hook.StopHookActive || hook.SessionID == "" {
		return
	}
	name := namedSession(sessionsDir, hook.SessionID)
	if name == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
	defer cancel()
	raw, err := getAdminCtx(ctx, socket, "turn-check/"+url.PathEscape(name))
	if err != nil {
		slog.Error(fmt.Sprintf("turn-check %s: %v", name, err))
		return
	}
	var v turnVerdict
	if json.Unmarshal(raw, &v) != nil || !v.Block {
		return
	}
	_ = json.NewEncoder(out).Encode(map[string]string{"decision": "block", "reason": v.Reason}) //nolint:errchkjson // Strings only; a failed block-decision write is ignored, as before.
}

// namedSession is the name of the running session with this id, from its record in ~/.claude/sessions.
func namedSession(dir, id string) string {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, p := range paths {
		raw, err := os.ReadFile(p) //nolint:gosec // The session record paths come from the configured sessions directory.
		if err != nil {
			continue
		}
		var rec struct {
			SessionID string `json:"sessionId"`
			Name      string `json:"name"`
		}
		if json.Unmarshal(raw, &rec) == nil && rec.SessionID == id {
			return rec.Name
		}
	}
	return ""
}

// getAdminCtx is the body of a GET of a path of the admin socket, bounded by ctx.
func getAdminCtx(ctx context.Context, socket, path string) ([]byte, error) {
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://admin/"+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}
