package issues

import (
	"cmp"
	"log/slog"
	"net/http"
	"slices"
	"time"
)

// IssuesNow is the counts of the live strip at the top of Stats: the bugs being fixed and the features being added right
// now. What went live, and how long it took, the strip reads from the shipped changes (GET /admin/factory/shipped).
type IssuesNow struct {
	Fixing NowCount   `json:"fixing"`
	Adding NowCount   `json:"adding"`
	Open   OpenIssues `json:"open"`
}

// OpenIssues is the open-issues block at the top of Stats (task stats-renovate): every open issue by what is happening to it,
// the last seven days' flow, and the parked ones with the reason given when they were parked. The goal is no open issue.
// States are as the Issues tab shows them: a parked issue an open pull request names is in review, not parked. Issues keep no
// state history, so Closed7d counts those closed in the last seven days that are still closed.
type OpenIssues struct {
	Total      int           `json:"total"`       // open, parked ones left out, as the Issues tab counts them
	Fixing     int           `json:"fixing"`      // bugs in progress or in review
	Building   int           `json:"building"`    // every other type in progress or in review
	NotStarted int           `json:"not_started"` // to do
	Opened7d   int           `json:"opened_7d"`
	Closed7d   int           `json:"closed_7d"`
	Parked     []ParkedIssue `json:"parked"`
}

// ParkedIssue is an issue in the backlog; Reason is its status note, null when none was given.
type ParkedIssue struct {
	ID     string  `json:"id"`
	Title  string  `json:"title"`
	Reason *string `json:"reason"`
}

// NowCount counts the open issues of one type someone is working on: building (in progress) or in review.
type NowCount struct {
	Building int `json:"building"`
	Review   int `json:"review"`
}

// issuesNow counts the bugs and features being worked on (other types are left out of those two) and every open issue.
func issuesNow(all []Issue, now time.Time) IssuesNow {
	out := IssuesNow{Open: OpenIssues{Parked: []ParkedIssue{}}}
	var parked []*Issue
	week := now.Add(-7 * 24 * time.Hour)
	for index := range all {
		i := &all[index]
		o := &out.Open
		if i.opened.After(week) {
			o.Opened7d++
		}
		if !openState(i.State) && i.StateAt != nil && i.StateAt.After(week) {
			o.Closed7d++
		}
		switch {
		case i.State == "backlog":
			parked = append(parked, i)
		case i.State == "todo":
			o.Total++
			o.NotStarted++
		case openState(i.State) && deref(i.Type) == "bug":
			o.Total++
			o.Fixing++
		case openState(i.State):
			o.Total++
			o.Building++
		}
	}
	slices.SortFunc(parked, func(left, right *Issue) int {
		switch {
		case left.StateAt != nil && right.StateAt != nil:
			return cmp.Or(right.StateAt.Compare(*left.StateAt), cmp.Compare(left.ID, right.ID))
		case left.StateAt != nil:
			return -1
		case right.StateAt != nil:
			return 1
		default:
			return cmp.Compare(left.ID, right.ID)
		}
	})
	for _, issue := range parked {
		out.Open.Parked = append(out.Open.Parked, ParkedIssue{ID: issue.ID, Title: issue.Title, Reason: issue.StateNote})
	}
	for _, i := range all {
		c := &out.Fixing
		switch deref(i.Type) {
		case "bug":
		case "feature":
			c = &out.Adding
		default:
			continue
		}
		switch i.State {
		case "in_progress":
			c.Building++
		case "in_review":
			c.Review++
		}
	}
	return out
}

func liveNow(w http.ResponseWriter, r *http.Request, s *Store) {
	all, err := s.loadIssues(r.Context(), "")
	if err != nil {
		slog.Default().ErrorContext(r.Context(), "dashboard.review_store_failed", "route", "factory_now", "error", err.Error())
		replyError(w, 503, "Review store unavailable")
		return
	}
	replyJSON(w, 200, issuesNow(all, time.Now()))
}
