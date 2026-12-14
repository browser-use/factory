package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	stallEvery = 5 * time.Minute

	cardEvent      = "Stuck task: Admin told in the task thread"
	batchCardEvent = "Stuck task: Admin told in the stalls thread"
	oldCardEvent   = "Stuck task: to-do card posted for Admin" // the same event as written before the message replaced the to-do card
)

// priorAnswers sends a worker to the answers it already has before it posts a card, so it never re-asks a decision or revokes an
// approval that is still in scope (AGENTS.md, Who has authority).
const priorAnswers = "your task's answered cards (`~/.local/bin/frontdesk-service cards -all`, the cards whose task field names your task or its feature; `~/.local/bin/frontdesk-service chat <its id>` shows a card's chat) and the unspent " +
	"approvals for its feature (`~/.local/bin/frontdesk-service ledger match --scope '{\"kind\":\"feature\",\"feature\":\"<feature>\"}'`, " +
	"adding `\"card\":\"<its id>\"` for a card an admin shared with a teammate, whose answer matches only with its card). " +
	"Act on an answer that still covers this step; never re-ask it or revoke it."

var untilForm = regexp.MustCompile(`^(\d{1,2}):(\d{2})(?:\s*IST)?(?:\s+(\d{1,2})\s+([A-Za-z]{3})[A-Za-z]*(?:\s+(\d{4}))?)?$`)

// parseUntil reads "HH:MM", "HH:MM IST", "HH:MM IST d Mon [yyyy]" or an RFC 3339 time, in IST. A time without a date is
// the next time the clock reads it after now.
func parseUntil(text string, now time.Time) (time.Time, error) {
	text = strings.TrimSpace(text)
	if t, err := time.Parse(time.RFC3339, text); err == nil {
		return t, nil
	}
	m := untilForm.FindStringSubmatch(text)
	if m == nil {
		return time.Time{}, fmt.Errorf("until must look like 02:00, 02:00 IST 6 Nov or an RFC 3339 time, got %q", text)
	}
	h, _ := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	if h > 23 || min > 59 {
		return time.Time{}, fmt.Errorf("until %q is not a clock time", text)
	}
	at := now.In(ist)
	if m[3] == "" {
		t := time.Date(at.Year(), at.Month(), at.Day(), h, min, 0, 0, ist)
		if !t.After(at) {
			t = t.AddDate(0, 0, 1)
		}
		return t, nil
	}
	day, _ := strconv.Atoi(m[3])
	month := 0
	for i := time.January; i <= time.December; i++ {
		if strings.EqualFold(i.String()[:3], m[4]) {
			month = int(i)
		}
	}
	year := at.Year()
	if m[5] != "" {
		year, _ = strconv.Atoi(m[5])
	}
	if month == 0 || day < 1 || day > 31 {
		return time.Time{}, fmt.Errorf("until %q has no valid date", text)
	}
	t := time.Date(year, time.Month(month), day, h, min, 0, 0, ist)
	if t.Day() != day { // time.Date rolls 31 Nov over to 1 Dec
		return time.Time{}, fmt.Errorf("until %q has no such date", text)
	}
	if m[5] == "" && t.Before(at.AddDate(0, 0, -1)) {
		t = t.AddDate(1, 0, 0)
	}
	return t, nil
}

const waitSchema = `
CREATE TABLE IF NOT EXISTS task_waits (
	task_id TEXT PRIMARY KEY REFERENCES tasks(id),
	until   TEXT NOT NULL, -- RFC 3339
	what    TEXT NOT NULL
);`

func (s *store) setWait(ctx context.Context, id string, until time.Time, what string) error {
	if _, err := s.task(ctx, id); err != nil {
		return errNoTask
	}
	if _, err := s.writer.ExecContext(ctx, `INSERT INTO task_waits (task_id, until, what) VALUES (?, ?, ?)
		ON CONFLICT(task_id) DO UPDATE SET until = excluded.until, what = excluded.what`, id, until.Format(time.RFC3339), what); err != nil {
		return err
	}
	return s.update(ctx, id, nil, &TaskEvent{Text: "Waiting until " + until.In(ist).Format("15:04 IST 2 Jan") + ": " + what}, "")
}

// waitUntil is when the declared wait of the task ends; the zero time when it has none.
func (s *store) waitUntil(ctx context.Context, id string) time.Time {
	var v string
	if s.db.QueryRowContext(ctx, "SELECT until FROM task_waits WHERE task_id = ?", id).Scan(&v) != nil {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339, v)
	return t
}

// waitWhat is what the declared wait of the task is for; "" when it has none.
func (s *store) waitWhat(ctx context.Context, id string) string {
	var v string
	_ = s.db.QueryRowContext(ctx, "SELECT what FROM task_waits WHERE task_id = ?", id).Scan(&v)
	return v
}

type stallWatch struct {
	st          *store
	watchdog    string
	off         func() bool
	nudge       func(context.Context, string, string) error
	revive      func(context.Context, Task) (string, error)
	startSilent func(context.Context, Task) error
	tellSilent  func(string, time.Time) error
	readAgents  func(context.Context) ([]agent, error)
	nextPass    time.Time
}

func newStallWatch(st *store, home, socket string) *stallWatch {
	inbox := filepath.Join(home, ".local", "state", "factory-main", "inbox.jsonl")
	w := &stallWatch{
		st:       st,
		watchdog: filepath.Join(home, "factory-live", "jobs", "watchdog", "watchdog"),
		off:      func() bool { return factoryOff(filepath.Join(home, "factory-notes", "factory-switch.json")) },
		nudge: func(ctx context.Context, session, text string) error {
			return sendToSession(ctx, filepath.Join(home, "software-factory"), session, text)
		},
		revive:     func(ctx context.Context, task Task) (string, error) { return reviveWorker(ctx, socket, home, task) },
		tellSilent: func(id string, now time.Time) error { return tellSilent(inbox, id, now) },
		readAgents: readAgentsNow,
	}
	w.startSilent = func(ctx context.Context, task Task) error {
		stopOld := func() error {
			permanent, err := permanentSessions(w.watchdog)
			if err != nil {
				return err
			}
			agents, err := w.readAgents(ctx)
			if err != nil {
				return err
			}
			for _, ag := range agents {
				if !protectedSession(ag.Name, permanent) && matchesWorker(ag.Name, task.ID, task.Session) && workerAlive(ag) {
					if err := stopClaudeSession(ctx, ag.ID); err != nil {
						return err
					}
				}
			}
			return nil
		}
		//nolint:contextcheck // The start command owns its launch timeout.
		_, err := restartWorkerFromNotes(socket, home, task, stopOld)
		return err
	}
	return w
}

// sendToSession puts text into a running session the way one session writes to another: a one-shot Haiku session that
// calls SendMessage. The page delivers to desks only, so this is the one route into a worker.
func sendToSession(ctx context.Context, dir, session, text string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	prompt := fmt.Sprintf("Call the SendMessage tool once, with to=%q and as message exactly the text between the markers, unchanged. Then say SENT if it succeeded, or FAILED if not.\n<message>\n%s\n</message>", session, text)
	cmd := exec.CommandContext(ctx, "claude", "-p", "--model", "haiku", "--no-session-persistence", "--permission-mode", "bypassPermissions", "--output-format", "json", prompt) //nolint:gosec // The prompt comes from saved worker state and the executable and flags are fixed.
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var run claudeRun
	if json.Unmarshal(out, &run) == nil {
		run.Record(llmCallsPath, "haiku-send")
	}
	if err != nil {
		return fmt.Errorf("send to %s: %w: %s", session, err, trimTo(stderr.String()+string(out), 300))
	}
	// a clean exit is not a sent message: the caller retries what this refuses
	if run.IsError || !strings.Contains(run.Result, "SENT") || strings.Contains(run.Result, "FAILED") {
		return fmt.Errorf("send to %s: %s", session, trimTo(run.Result, 300))
	}
	return nil
}

func (w *stallWatch) follow(ctx context.Context, starter *issueStarter) {
	tickAt := time.Now()
	tick := time.NewTicker(issueSyncEvery)
	defer tick.Stop()
	for {
		w.tick(ctx, tickAt, starter, readAgents)
		select {
		case <-ctx.Done():
			return
		case tickAt = <-tick.C:
		}
	}
}

func (w *stallWatch) tick(ctx context.Context, now time.Time, starter *issueStarter, read func(context.Context) ([]agent, error)) {
	if w.off() {
		return
	}
	stallPass := !now.Before(w.nextPass)
	if stallPass {
		w.nextPass = now.Add(stallEvery)
		agents, err := read(ctx)
		if err == nil {
			if err := w.silencePass(ctx, agents, now); err != nil {
				slog.Error("silence ladder", "err", err)
			}
		}
	}
	if err := starter.collect(ctx); err != nil && !errors.Is(err, errLocalIssuesDisabled) {
		slog.Warn("issue start", "err", err)
	}
}

func stallReportEvent(text string) bool {
	return text == cardEvent || text == batchCardEvent || text == oldCardEvent
}
