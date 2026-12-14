package frontdesk

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

const silenceSchema = `
CREATE TABLE IF NOT EXISTS task_silence (
	task_id TEXT PRIMARY KEY,
	since   TEXT NOT NULL,
	step    INTEGER NOT NULL DEFAULT 0
);`

const (
	silenceNone = iota
	silenceWoken
	silenceRestarted
	silenceHandedToMain
)

const (
	silenceChecksPerPass = 3

	silenceWake    = "Silent 15 min: worker woken"
	silenceRestart = "Silent 30 min: worker restarted from its notes"
	silenceTell    = "Silent 45 min: handed to Factory main"
)

type silenceSpell struct {
	since string
	step  int
}

func (s *store) silenceSpells(ctx context.Context) (map[string]silenceSpell, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT task_id, since, step FROM task_silence`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	spells := map[string]silenceSpell{}
	for rows.Next() {
		var id string
		var spell silenceSpell
		if err := rows.Scan(&id, &spell.since, &spell.step); err != nil {
			return nil, err
		}
		spells[id] = spell
	}
	return spells, rows.Err()
}

func protectedSession(name string, permanent map[string]bool) bool {
	return isDesk(name) || permanent[name]
}

// liveWorkers is which sessions can take a message now, by name.
func liveWorkers(agents []agent) map[string]bool {
	live := map[string]bool{}
	for _, ag := range agents {
		live[ag.Name] = live[ag.Name] || liveSession(ag)
	}
	return live
}

func (w *stallWatch) silencePass(ctx context.Context, agents []agent, now time.Time) error {
	if _, err := w.st.loadLiveFacts(ctx, agents); err != nil {
		return err
	}
	snap, err := w.st.snapshot(ctx)
	if err != nil {
		return err
	}
	return w.checkSilence(ctx, snap.Tasks, agents, now)
}

func (w *stallWatch) checkSilence(ctx context.Context, tasks []Task, agents []agent, now time.Time) error {
	permanent, err := permanentSessions(w.watchdog)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	spells, err := w.st.silenceSpells(ctx)
	if err != nil {
		return err
	}
	last, err := w.st.silenceHistory(ctx)
	if err != nil {
		return err
	}
	w.st.liveMu.Lock()
	var activity map[string]time.Time
	if w.st.facts != nil {
		activity = w.st.facts.activity
	}
	w.st.liveMu.Unlock()
	live := liveWorkers(agents)
	sessions := newestAgents(agents)
	tasks = slices.Clone(tasks)
	slices.SortStableFunc(tasks, func(left, right Task) int {
		return cmp.Compare(spells[left.ID].since, spells[right.ID].since)
	})
	budget := silenceChecksPerPass
	var errs []error
	for _, task := range tasks {
		if task.closed != "" || task.Session == "" || protectedSession(task.Session, permanent) || task.Why != "" || task.waitUntil.After(now) {
			continue
		}
		if protectedSession(task.ID, permanent) {
			continue
		}
		spell := spells[task.ID]
		delete(spells, task.ID)
		lastFact := laterTime(last[task.ID], laterTime(task.waitUntil, activity[task.Session]))
		lastFact = laterTime(lastFact, latestCIEvent(task.Events))
		if err := w.silenceStep(ctx, task, spell, sessions[task.Session], live[task.Session], lastFact, now, &budget); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", task.ID, err))
		}
	}
	for id := range spells {
		if _, err := w.st.writer.ExecContext(ctx, `DELETE FROM task_silence WHERE task_id = ?`, id); err != nil {
			errs = append(errs, fmt.Errorf("end spell for %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

func (s *store) silenceHistory(ctx context.Context) (map[string]time.Time, error) {
	last := map[string]time.Time{}
	if _, err := s.openCardOwnersForTask(ctx, "", "", last); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT COALESCE(a.task_id, c.task), MAX(c.answered_at)
		FROM cards c LEFT JOIN aliases a ON a.alias = c.task WHERE c.answered_at != ''
		GROUP BY COALESCE(a.task_id, c.task)`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, at string
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		last[id] = laterTime(last[id], parseTime(at))
	}
	return last, rows.Err()
}

func laterTime(left, right time.Time) time.Time {
	if right.After(left) {
		return right
	}
	return left
}

func latestCIEvent(events []TaskEvent) time.Time {
	for _, event := range events {
		switch {
		case strings.HasPrefix(event.Text, "Checks passed on #"), strings.HasPrefix(event.Text, "Checks failed on #"),
			strings.HasPrefix(event.Text, "Deployed: "), strings.HasPrefix(event.Text, "Merged and deployed"),
			event.Text == "Merged and in the shared checkout":
			return event.At
		case strings.HasSuffix(event.ref, ":merged"):
			if key, kind, ok := eventPR(event.ref); ok && kind == "merged" && (prRow{Repo: key.repo, State: "merged"}).finished() {
				return event.At
			}
		}
	}
	return time.Time{}
}

func (s *store) resetSilence(ctx context.Context, id string, since time.Time) error {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO task_silence(task_id, since) VALUES (?, ?)
		ON CONFLICT(task_id) DO UPDATE SET since = excluded.since, step = 0`, id, since.UTC().Format(timeFormat))
	return err
}

func (w *stallWatch) silenceStep(ctx context.Context, task Task, spell silenceSpell, session agent, live bool, lastFact, now time.Time, budget *int) error {
	if spell.since == "" && lastFact.IsZero() {
		lastFact = now
	}
	since := parseTime(spell.since)
	if spell.since == "" || lastFact.After(since) {
		if err := w.st.resetSilence(ctx, task.ID, lastFact); err != nil {
			return err
		}
		since, spell = lastFact, silenceSpell{since: lastFact.UTC().Format(timeFormat)}
	}
	age := now.Sub(since)
	var event string
	var next int
	var act func() error
	switch {
	case spell.step == silenceNone && age >= 15*time.Minute:
		event, next = silenceWake, silenceWoken
		act = func() error {
			text := fmt.Sprintf("Resume %[1]s, or post the card you're waiting on (frontdesk-service ask), or declare a timer (frontdesk-service wait %[1]s --until ... --what ...), or finish (frontdesk-service done %[1]s --note ...).", task.ID)
			session := task.Session
			if !live {
				result, err := w.revive(ctx, task)
				if err != nil {
					return err
				}
				if result != "worker resumed" {
					session = task.ID
				}
			}
			return w.nudge(ctx, session, text)
		}
	case spell.step == silenceWoken && age >= 30*time.Minute:
		event, next = silenceRestart, silenceRestarted
		act = func() error { return w.startSilent(ctx, task) }
	case spell.step == silenceRestarted && age >= 45*time.Minute:
		event, next = silenceTell, silenceHandedToMain
		act = func() error { return w.tellSilent(task.ID, now) }
	default:
		return nil
	}
	if *budget == 0 {
		return nil
	}
	*budget--
	fresh, err := w.st.task(ctx, task.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	blocked := errors.Is(err, sql.ErrNoRows) || fresh.closed != "" || fresh.Session != task.Session
	if !blocked {
		var latest time.Time
		blocked, latest, err = w.st.freshSilenceFacts(ctx, fresh, session, now)
		if err != nil {
			return err
		}
		if !blocked && latest.After(since) {
			return w.st.resetSilence(ctx, task.ID, latest)
		}
	}
	if blocked {
		_, err := w.st.writer.ExecContext(ctx, `DELETE FROM task_silence WHERE task_id = ?`, task.ID)
		return err
	}
	task = fresh
	// Actions are deliberately at-least-once: run the action before recording its step.
	if err := act(); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	ref := fmt.Sprintf("silence:%s:%s:%d", task.ID, spell.since, next)
	if err := w.st.update(ctx, task.ID, nil, &TaskEvent{At: now, Text: event, Kind: eventNote}, ref); err != nil {
		return err
	}
	_, err = w.st.writer.ExecContext(ctx, `UPDATE task_silence SET step = ? WHERE task_id = ?`, next, task.ID)
	return err
}

func (s *store) freshSilenceFacts(ctx context.Context, task Task, session agent, now time.Time) (bool, time.Time, error) {
	if task.waitingCI || task.waitUntil.After(now) {
		return true, time.Time{}, nil
	}
	lastFacts := map[string]time.Time{}
	owners, err := s.openCardOwnersForTask(ctx, "", task.ID, lastFacts)
	_, openCard := owners[task.ID]
	if err != nil || openCard {
		return openCard, time.Time{}, err
	}
	var answered string
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(answered_at), '')
		FROM cards WHERE task IN (SELECT ?1 UNION ALL SELECT alias FROM aliases WHERE task_id = ?1)`, task.ID).Scan(&answered); err != nil {
		return false, time.Time{}, err
	}
	var activity time.Time
	if s.projects != "" && session.SessionID != "" {
		_, activity = sessionTranscript(s.projects, session.SessionID)
	}
	last := laterTime(lastFacts[task.ID], parseTime(answered))
	last = laterTime(last, latestCIEvent(task.Events))
	return activity.After(now.Add(-buildingAfter)), laterTime(last, laterTime(task.waitUntil, activity)), nil
}

func tellSilent(path, id string, now time.Time) error {
	line, err := json.Marshal(map[string]string{"kind": "silent", "task": id, "text": "Task " + id + " has had no progress fact for 45 minutes.", "at": now.Format(time.RFC3339)})
	if err != nil {
		return err
	}
	return appendLine(path, line)
}
