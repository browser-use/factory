package issues

import (
	"log/slog"
	"net/http"
	"slices"
	"time"
)

// IssueFlow is the Issue flow section of Stats (task stats-issue-flow): how long the open issues have been in progress
// or in review, and how many issues opened and closed each week. The page buckets the ages and picks the stuck ones.
type IssueFlow struct {
	// HistoryFrom is the oldest change in issue_state_history from the audit log or later; before it only the state an
	// issue had reached is known, not when it moved. Null while the history is empty.
	HistoryFrom *time.Time  `json:"history_from"`
	Active      []FlowIssue `json:"active"` // in progress or in review, oldest change first
	Weeks       []FlowWeek  `json:"weeks"`  // the last flowWeeks weeks, IST Monday to Sunday, oldest first
}

// FlowIssue is one issue in progress or in review. StateAt is when it moved to that state; null when the state is only
// shown (an open PR names an issue whose stored state is earlier), since nothing records that move.
type FlowIssue struct {
	ID       string     `json:"id"`
	Title    string     `json:"title"`
	State    string     `json:"state"`
	OpenedAt time.Time  `json:"opened_at"`
	StateAt  *time.Time `json:"state_at"`
}

// FlowWeek counts one week: issues opened, and issues that moved from an open state to a closed one (an issue closed,
// reopened and closed again counts in each week it closed). Done counts the moves to done, from any state, and
// MedianDoneHours is their median time from opening.
type FlowWeek struct {
	Start           string   `json:"start"` // the Monday, as 2026-11-23
	Opened          int      `json:"opened"`
	Closed          int      `json:"closed"`
	Done            int      `json:"done"`
	MedianDoneHours *float64 `json:"median_done_hours"`
}

const flowWeeks = 8

// weekStart is the IST Monday of t.
func weekStart(t time.Time) time.Time {
	d := t.In(shippedIST)
	d = time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, shippedIST)
	return d.AddDate(0, 0, -(int(d.Weekday())+6)%7)
}

// historyQuery lists every recorded change with the issue key the Issues tab uses, per issue oldest first.
const historyQuery = `SELECT COALESCE('f:' || finding_id, 'm:' || issue_id), status, at, source FROM issue_state_history
ORDER BY 1, at, id`

type stateChange struct {
	issue, status, source string
	at                    time.Time
}

func issueFlow(all []Issue, history []stateChange, now time.Time) IssueFlow {
	out := IssueFlow{Active: []FlowIssue{}, Weeks: make([]FlowWeek, flowWeeks)}
	opened := map[string]time.Time{}
	first := weekStart(now).AddDate(0, 0, -7*(flowWeeks-1))
	byWeek := map[time.Time]*FlowWeek{}
	done := map[time.Time][]float64{}
	for k := range flowWeeks {
		w := first.AddDate(0, 0, 7*k)
		out.Weeks[k].Start = w.Format(time.DateOnly)
		byWeek[w] = &out.Weeks[k]
	}
	for _, i := range all {
		opened[i.ID] = i.opened
		if w := byWeek[weekStart(i.opened)]; w != nil {
			w.Opened++
		}
		if i.State != "in_progress" && i.State != "in_review" {
			continue
		}
		f := FlowIssue{ID: i.ID, Title: i.Title, State: i.State, OpenedAt: i.opened.UTC(), StateAt: i.StateAt}
		if i.stored != i.State {
			f.StateAt = nil
		}
		out.Active = append(out.Active, f)
	}
	slices.SortFunc(out.Active, func(a, b FlowIssue) int {
		switch {
		case a.StateAt == nil || b.StateAt == nil:
			return boolCmp(a.StateAt == nil, b.StateAt == nil)
		default:
			return a.StateAt.Compare(*b.StateAt)
		}
	})
	prev := map[string]string{}
	for _, c := range history {
		if c.source != "state" && (out.HistoryFrom == nil || c.at.Before(*out.HistoryFrom)) {
			at := c.at.UTC()
			out.HistoryFrom = &at
		}
		was, seen := prev[c.issue]
		prev[c.issue] = c.status
		start := weekStart(c.at)
		w := byWeek[start]
		if w == nil || openState(c.status) {
			continue
		}
		if !seen || openState(was) {
			w.Closed++
		}
		if o, ok := opened[c.issue]; ok && c.status == "done" && was != "done" && !c.at.Before(o) {
			w.Done++
			done[start] = append(done[start], c.at.Sub(o).Hours())
		}
	}
	for start, h := range done {
		m := median(h)
		byWeek[start].MedianDoneHours = &m
	}
	return out
}

func boolCmp(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

func loadHistory(r *http.Request, s *Store) ([]stateChange, error) {
	rows, err := s.db.QueryContext(r.Context(), historyQuery)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []stateChange
	for rows.Next() {
		var c stateChange
		if err := rows.Scan(&c.issue, &c.status, &c.at, &c.source); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func issueFlowGet(w http.ResponseWriter, r *http.Request, s *Store) {
	all, err := s.loadIssues(r.Context(), "")
	var history []stateChange
	if err == nil {
		history, err = loadHistory(r, s)
	}
	if err != nil {
		slog.Default().ErrorContext(r.Context(), "dashboard.review_store_failed", "route", "issue_flow", "error", err.Error())
		replyError(w, 503, "Review store unavailable")
		return
	}
	replyJSON(w, 200, issueFlow(all, history, time.Now()))
}
