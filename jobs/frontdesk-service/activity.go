package frontdesk

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// The Front desk's activity meter: output tokens of every LLM call in llm_usage, per minute over the last hour and per hour
// over the last 7 days, plus the sessions that generated the most over those 7 days (a one-shot `claude -p` call has no session, so it
// goes by its service, such as haiku-status). Output only: input and cache reads
// are context read again on every call, about a hundred times what the agents generate. The transcripts are read once, by
// usageTracker; a request at most reads llm_usage through llm_usage_at, and only the current and previous hour of it except once an hour,
// when the week of hours and each session's output in it are read whole.

const (
	activityFresh   = 15 * time.Second
	activityHours   = 7 * 24
	activityMinutes = 60
	activityRecent  = 2 // the clock hours read again on every build (this one and the last): Codex rows arrive up to 10 minutes late
	activityTop     = 5
)

type activityPoint struct {
	At     time.Time `json:"at"`
	Output int64     `json:"output"`
}

type activitySession struct {
	Name   string `json:"name"`
	Output int64  `json:"output"`
}

type activity struct {
	Minutes  []activityPoint   `json:"minutes"`     // oldest first; the last is the last minute the transcripts were read in full
	Hours    []activityPoint   `json:"hours"`       // oldest first; the last is the hour so far
	Sessions []activitySession `json:"sessions"`    // busiest first, over the hours; admins only
	Sent     []sentQuarter     `json:"sent"`        // the viewer's own messages, every quarter hour they sent any (sent.go)
	Points   []pointsQuarter   `json:"points"`      // the impact score of the viewer's desks, each quarter hour of the last pointsWindow they scored in (points.go)
	Best     *pointsBest       `json:"points_best"` // their best day ever, in the time zone the page sends (tzo); null before any points
}

// activityMemo builds one activity at a time, under its lock, so requests never build it twice at once or get one from an
// earlier minute. The week of hours, and each session's output in all but its last activityRecent hours, are read whole once
// per hour, and again after a session is renamed (its rows then go by the new name); every build reads only those last hours again.
type activityMemo struct {
	mu      sync.Mutex
	built   time.Time
	value   activity
	week    []activityPoint  // the hours as of weekOf
	settled map[string]int64 // each session's output before the last activityRecent hours of week
	weekOf  time.Time
	renames int64 // st.usageRenames when settled was read
}

func (m *activityMemo) get(ctx context.Context, st *store, now time.Time) (activity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now.Truncate(time.Minute).Equal(m.built.Truncate(time.Minute)) && now.Sub(m.built) < activityFresh {
		return m.value, nil
	}
	hour := now.UTC().Truncate(time.Hour)
	recent := activityHours - activityRecent
	week, from, settled, renames := m.week, recent, m.settled, st.usageRenames.Load()
	if !m.weekOf.Equal(hour) || renames != m.renames {
		week, from = make([]activityPoint, activityHours), 0
		for i := range week {
			week[i].At = hour.Add(time.Duration(i-activityHours+1) * time.Hour)
		}
		var err error
		if settled, err = st.sessionOutput(ctx, week[0].At, week[recent].At); err != nil {
			return activity{}, err
		}
	} else {
		week = slices.Clone(week)
	}
	a, err := st.activity(ctx, now, week, from)
	if err != nil {
		return a, err
	}
	latest, err := st.sessionOutput(ctx, week[recent].At, now)
	if err != nil {
		return a, err
	}
	a.Sessions = topSessions(settled, latest)
	m.built, m.value, m.week, m.settled, m.weekOf, m.renames = now, a, week, settled, hour, renames
	return a, nil
}

func (s *server) liveActivity(w http.ResponseWriter, r *http.Request) {
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	if s.cfg.store == nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	a, err := s.activity.get(r.Context(), s.cfg.store, time.Now())
	if err != nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	// session names say who is working on what; a teammate sees the totals only
	if !isAdmin(who) {
		a.Sessions = []activitySession{}
	}
	if a.Sent, err = s.cfg.store.sent(r.Context(), who); err != nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	own := s.desks.ownDesks(who)
	if a.Points, err = s.cfg.store.scores(r.Context(), own, time.Now().Add(-pointsWindow)); err != nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	if a.Best, err = s.best.get(r.Context(), s.cfg.store, own, zoneOffset(r)); err != nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	respond(w, 200, a)
}

// activity reads the last hour of minutes and hours[from:] (the hours before stay as they are); hours
// ends with the current hour. Nothing at or after now counts, so a skewed clock adds nothing early.
func (s *store) activity(ctx context.Context, now time.Time, hours []activityPoint, from int) (activity, error) {
	now = now.UTC()
	// the minutes end before this one: the minute the last complete transcript read started in, so every minute shown
	// was read in full (before the first read, a minute ago)
	read := now.Add(-time.Minute)
	if ms := s.transcriptsRead.Load(); ms != 0 && ms <= now.UnixMilli() {
		read = time.UnixMilli(ms).UTC()
	}
	minute := read.Truncate(time.Minute)
	a := activity{Minutes: make([]activityPoint, activityMinutes), Hours: hours}
	for i := range a.Minutes {
		a.Minutes[i].At = minute.Add(time.Duration(i-activityMinutes) * time.Minute)
	}
	for i := from; i < len(hours); i++ {
		hours[i].Output = 0
	}
	// llm_usage.at is 2006-01-02T15:04:05.000Z, so its first 13 characters name the hour and its first 16 the minute
	fill := func(points []activityPoint, width int, to time.Time, step time.Duration) error {
		start := points[0].At
		rows, err := s.db.QueryContext(ctx, `SELECT substr(at, 1, ?), SUM(output) FROM llm_usage WHERE at >= ? AND at < ? GROUP BY 1`,
			width, start.Format(usageTimeForm), to.Format(usageTimeForm))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var key string
			var out int64
			if err := rows.Scan(&key, &out); err != nil {
				return err
			}
			at, err := time.Parse(usageTimeForm[:width], key)
			if err != nil {
				continue
			}
			if i := int(at.Sub(start) / step); i >= 0 && i < len(points) {
				points[i].Output = out
			}
		}
		return rows.Err()
	}
	if err := fill(a.Minutes, 16, minute, time.Minute); err != nil {
		return a, err
	}
	return a, fill(hours[from:], 13, now, time.Hour)
}

// sessionOutput is each session's output from from until to.
func (s *store) sessionOutput(ctx context.Context, from, to time.Time) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT CASE session WHEN '' THEN service ELSE session END AS name, SUM(output) FROM llm_usage
		WHERE at >= ? AND at < ? GROUP BY name`, from.UTC().Format(usageTimeForm), to.UTC().Format(usageTimeForm))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int64{}
	for rows.Next() {
		var name string
		var n int64
		if err := rows.Scan(&name, &n); err != nil {
			return nil, err
		}
		out[name] = n
	}
	return out, rows.Err()
}

// topSessions are the activityTop sessions with the most output in the two parts together, busiest first.
func topSessions(settled, latest map[string]int64) []activitySession {
	all := make([]activitySession, 0, len(settled)+len(latest))
	for name, n := range settled {
		all = append(all, activitySession{name, n + latest[name]})
	}
	for name, n := range latest {
		if _, ok := settled[name]; !ok {
			all = append(all, activitySession{name, n})
		}
	}
	all = slices.DeleteFunc(all, func(x activitySession) bool { return x.Output <= 0 })
	slices.SortFunc(all, func(a, b activitySession) int {
		if a.Output != b.Output {
			return cmp.Compare(b.Output, a.Output)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return all[:min(len(all), activityTop)]
}
