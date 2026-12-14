package frontdesk

import (
	"context"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

const leadTimeDays = 7

// LeadTimes is GET /live/lead-times: how long the tasks that went live in the last week took from Admin's ask, worked out when
// read from the history already kept. Stages holds each stage's seconds over all those tasks, in the order they happen.
type LeadTimes struct {
	Days          int         `json:"days"`
	Tasks         int         `json:"tasks"`
	MedianSeconds int64       `json:"median_seconds"`
	P90Seconds    int64       `json:"p90_seconds"`
	Stages        []StageTime `json:"stages"`
}

var leadStages = []string{"pick_up", "build", "review", "staging", "release", "waiting"}

// milestones are the moments between stages; zero when the task's history has none. Started and opened are the first of their
// kind, and merged, tested and live the last, so a task with several PRs is live when its last one is.
type milestones struct{ started, opened, merged, tested, live time.Time }

// note takes one event from after the ask into the milestones.
func (m *milestones) note(at time.Time, text string) {
	last := func(t *time.Time) {
		if at.After(*t) {
			*t = at
		}
	}
	switch {
	case strings.HasPrefix(text, "PR opened: "):
		if m.opened.IsZero() || at.Before(m.opened) {
			m.opened = at
		}
	case strings.HasPrefix(text, "PR merged: "):
		last(&m.merged)
	case strings.HasPrefix(text, "Verified on staging"):
		last(&m.tested)
	case strings.HasPrefix(text, "Deployed: "), strings.HasPrefix(text, "Merged and deployed"), strings.HasPrefix(text, "Merged and in the shared checkout"):
		last(&m.live)
	}
}

// leadStagesOf splits the time from the ask to live by leadStages. A missing milestone gives its stage no time: no PR puts all
// the work in build, and no staging check after the last merge (the dashboard deploys on merge) puts merge to live in staging.
// Time an ask of Admin's was open counts as waiting and not in the stage it fell in.
func leadStagesOf(asked time.Time, m milestones, waits []wait) [6]time.Duration {
	end := m.live
	next := func(t, fallback, prev time.Time) time.Time {
		if t.IsZero() || t.After(end) {
			t = fallback
		}
		if t.Before(prev) {
			return prev
		}
		return t
	}
	started := next(m.started, asked, asked)
	opened := next(m.opened, end, started)
	merged := next(m.merged, end, opened)
	tested := next(m.tested, end, merged)
	if !m.tested.After(merged) && !m.tested.Equal(merged) {
		tested = end
	}
	spans := joinWaits(waits, asked, end)
	var out [6]time.Duration
	for i, stage := range [][2]time.Time{{asked, started}, {started, opened}, {opened, merged}, {merged, tested}, {tested, end}} {
		out[i] = stage[1].Sub(stage[0])
		for _, w := range spans {
			from, to := stage[0], stage[1]
			if w.Opened.After(from) {
				from = w.Opened
			}
			if w.Closed.Before(to) {
				to = w.Closed
			}
			if to.After(from) {
				out[i] -= to.Sub(from)
				out[5] += to.Sub(from)
			}
		}
	}
	return out
}

// joinWaits clips the asks to the period and joins those that overlap, so time with two open asks counts once. An ask still open
// runs to the end of the period.
func joinWaits(waits []wait, from, to time.Time) []wait {
	waits = slices.Clone(waits)
	sort.Slice(waits, func(i, j int) bool { return waits[i].Opened.Before(waits[j].Opened) })
	var out []wait
	for _, w := range waits {
		if w.Closed.IsZero() || w.Closed.After(to) {
			w.Closed = to
		}
		if w.Opened.Before(from) {
			w.Opened = from
		}
		if !w.Closed.After(w.Opened) {
			continue
		}
		if n := len(out); n > 0 && !w.Opened.After(out[n-1].Closed) {
			if w.Closed.After(out[n-1].Closed) {
				out[n-1].Closed = w.Closed
			}
			continue
		}
		out = append(out, w)
	}
	return out
}

// percentile is the nearest-rank percentile of sorted values, 0 with none.
func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[int(math.Ceil(p/100*float64(len(sorted))))-1]
}

// leadTimes totals the done tasks that keep accepts and that went live after their ask, in the last week.
func (s *store) leadTimes(ctx context.Context, keep func(Task) bool) (LeadTimes, error) {
	snap, err := s.snapshot(ctx)
	if err != nil {
		return LeadTimes{}, err
	}
	asked, firstLine, waits := map[string]time.Time{}, map[string]time.Time{}, map[string][]wait{}
	read := func(query string, each func(id, a, b string)) error {
		rows, err := s.db.QueryContext(ctx, query)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id, a, b string
			if err := rows.Scan(&id, &a, &b); err != nil {
				return err
			}
			each(id, a, b)
		}
		return rows.Err()
	}
	if err := read("SELECT task_id, asked_at, '' FROM task_timing WHERE asked_at != ''", func(id, a, _ string) { asked[id] = parseTime(a) }); err != nil {
		return LeadTimes{}, err
	}
	if err := read(`SELECT l.task_id, MIN(l.at), '' FROM status_lines l JOIN task_timing t ON t.task_id = l.task_id
		WHERE t.asked_at != '' AND l.at >= t.asked_at GROUP BY l.task_id`, func(id, a, _ string) { firstLine[id] = parseTime(a) }); err != nil {
		return LeadTimes{}, err
	}
	if err := read(cardWaits, func(id, a, b string) {
		if w := (wait{parseTime(a), parseTime(b)}); !w.Opened.Before(asked[id]) { // a card before the ask is not the task's own
			waits[id] = append(waits[id], w)
		}
	}); err != nil {
		return LeadTimes{}, err
	}
	since := s.now().AddDate(0, 0, -leadTimeDays)
	var stages [6]time.Duration
	var totals []time.Duration
	for _, t := range snap.Tasks {
		from := asked[t.ID]
		if from.IsZero() || t.State != "done" || !keep(t) {
			continue
		}
		m := milestones{started: firstLine[t.ID]}
		for _, e := range t.Events {
			if e.At.Before(from) {
				continue
			}
			m.note(e.At, e.Text)
			// no status line: its first event is the first sign of work
			if firstLine[t.ID].IsZero() && (m.started.IsZero() || e.At.Before(m.started)) {
				m.started = e.At
			}
		}
		if !m.live.After(from) || m.live.Before(since) {
			continue
		}
		var total time.Duration
		for i, d := range leadStagesOf(from, m, waits[t.ID]) {
			stages[i] += d
			total += d
		}
		totals = append(totals, total)
	}
	slices.Sort(totals)
	out := LeadTimes{Days: leadTimeDays, Tasks: len(totals), MedianSeconds: seconds(percentile(totals, 50)), P90Seconds: seconds(percentile(totals, 90))}
	for i, name := range leadStages {
		out.Stages = append(out.Stages, StageTime{name, seconds(stages[i])})
	}
	return out, nil
}
