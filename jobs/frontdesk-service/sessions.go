package frontdesk

import (
	"context"
	"errors"
	"os"
	"sort"
	"strings"
	"time"
)

// noSession is the row for unfinished tasks that no session is on.
const noSession = "No session"

// sessionRows is the Status page worked out from what is running, so no session has to keep a row up to date: one row per
// permanent session, per live worker or desk, and per session that still has an unfinished task, with each such task and what
// it is doing now, and whether it waits on a person. A permanent session unseen for goneAfter is broken, except an on-demand
// one, and so is a row whose unfinished task nobody is on; rows are stale when the session list has not been read for a
// minute. Before the first read of the session list it returns nil.
func (s *store) sessionRows(ctx context.Context, permanent, onDemand map[string]bool, now time.Time) ([]StatusRow, error) {
	snap, err := s.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	s.liveMu.Lock()
	f := s.facts
	lines := make(map[string]string, len(s.sessionLines))
	for k, v := range s.sessionLines {
		lines[k] = v
	}
	var seen map[string]time.Time
	if f != nil {
		seen = make(map[string]time.Time, len(f.seen))
		for k, v := range f.seen {
			seen[k] = v
		}
	}
	s.liveMu.Unlock()
	if f == nil {
		return nil, nil
	}
	open := map[string][]Task{} // unfinished tasks by session, stopped ones included, so no unfinished task leaves the page
	for _, t := range snap.Tasks {
		if t.State != "done" && t.State != "cancelled" {
			name := t.Session
			if name == "" {
				name = noSession
			}
			open[name] = append(open[name], t)
		}
	}
	names := map[string]bool{}
	for name := range permanent {
		names[name] = true
	}
	for name, a := range f.sessions {
		if name != "" && (a.PID > 0 || liveSession(a)) && (isDesk(name) || a.Kind == "background") {
			names[name] = true
		}
	}
	for name := range open {
		names[name] = true
	}
	stale := now.Sub(f.now) > time.Minute
	carded, err := s.openCardTasks(ctx, "")
	if err != nil {
		return nil, err
	}
	spells, err := s.silenceSpells(ctx)
	if err != nil {
		return nil, err
	}
	rows := []StatusRow{}
	for name := range names {
		a, known := f.sessions[name]
		last, wasSeen := seen[name]
		// running while it has a process (a permanent session waiting for work is listed done and idle), or was seen
		// within goneAfter (a session restarting briefly is not gone)
		live := known && a.PID > 0 || wasSeen && f.now.Sub(last) < goneAfter
		row := statusRowOf(name, open[name], f.now, stale, carded, spells)
		if len(open[name]) == 0 && lines[name] != "" {
			row.Item = "No open task: " + lines[name] // what it is doing now, without reopening a finished task
		}
		switch {
		case !live && onDemand[name] && !row.stopped:
			row.Item = "Stopped while idle; a sender wakes it with frontdesk-service wake. " + row.Item
		case !live && permanent[name] && !onDemand[name]:
			row.Health = "broken"
			row.Item = "Not running; the watchdog restarts it within 5 minutes. " + row.Item
		case row.Health == "needs_person":
		case !live && row.stopped, name == noSession:
			row.Health = "broken" // unfinished, and nothing is working on it
		case known && liveSession(a) && threadOf(a) == "working":
			row.Health = "working"
		}
		rows = append(rows, row.StatusRow)
	}
	sort.Slice(rows, func(i, j int) bool {
		if permanent[rows[i].Area] != permanent[rows[j].Area] {
			return permanent[rows[i].Area]
		}
		return rows[i].Area < rows[j].Area
	})
	return rows, nil
}

// sessionRow is a row while it is worked out: stopped says one of its tasks has nobody on it.
type sessionRow struct {
	StatusRow
	stopped bool
}

// statusRowOf is one session's row before its health is known: its unfinished tasks, each with its Now line, and the first card.
func statusRowOf(name string, tasks []Task, updated time.Time, stale bool, carded map[string]bool, spells map[string]silenceSpell) sessionRow {
	row := sessionRow{StatusRow: StatusRow{Area: name, Updated: updated, Stale: stale, Health: "idle", Item: "No open task"}}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })
	var items []string
	for _, t := range tasks {
		item := t.Title
		switch {
		case t.State == "stopped":
			item, row.stopped = "Stopped: "+t.Title, true
		case t.StatusLine != "" && t.StatusLine != stoppedLine:
			item += ": " + t.StatusLine
		}
		if t.Why != "" {
			item += " (" + t.Why + ")"
		} else if silenceHandedOff(t, spells[t.ID]) {
			item += " (" + silenceTell + ")"
		}
		items = append(items, item)
		if carded[t.ID] && row.Health != "needs_person" {
			row.Health, row.Needs = "needs_person", "card open: "+t.Title
		}
	}
	if len(items) > 0 {
		row.Item = strings.Join(items, "; ")
	}
	return row
}

func silenceHandedOff(task Task, spell silenceSpell) bool {
	if spell.step == silenceHandedToMain && spell.since != "" {
		earliest := parseTime(spell.since).Add(45 * time.Minute)
		for _, event := range task.Events {
			if event.Text == silenceTell && !event.At.Before(earliest) {
				return true
			}
		}
	}
	return false
}

// statusFromSessions is the page's status read from the sessions. ok is false only before the first read of the session
// list; an error means it cannot be worked out now, and the hand-kept file is never served instead once the sessions were read.
func (s *store) statusFromSessions(ctx context.Context, watchdog string, now time.Time) (Status, bool, error) {
	s.liveMu.Lock()
	read := s.facts != nil
	s.liveMu.Unlock()
	if !read {
		return Status{}, false, nil
	}
	permanent, onDemand, err := watchdogSessions(watchdog)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Status{}, true, err
	}
	rows, err := s.sessionRows(ctx, permanent, onDemand, now)
	if err != nil {
		return Status{}, true, err
	}
	if rows == nil {
		return Status{}, false, nil
	}
	return Status{AsOf: now, Rows: rows}, true, nil
}
