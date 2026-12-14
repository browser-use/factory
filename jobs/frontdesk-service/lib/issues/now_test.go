package issues

import (
	"slices"
	"testing"
	"time"
)

func TestIssuesNow(t *testing.T) {
	typ := func(s string) *string { return &s }
	issue := func(kind, state string) Issue {
		i := Issue{State: state}
		if kind != "" {
			i.Type = typ(kind)
		}
		return i
	}
	all := []Issue{
		issue("bug", "in_progress"),
		issue("bug", "in_review"),
		issue("bug", "in_review"),
		issue("feature", "in_progress"),
		issue("improvement", "in_progress"), // neither a fix nor a feature
		issue("", "in_review"),              // no type yet
		issue("bug", "todo"),                // nobody on it
		issue("bug", "done"),                // what went live comes from the shipped changes, not issue state
		issue("feature", "done"),
	}
	now := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	if n := issuesNow(all, now); n.Fixing != (NowCount{Building: 1, Review: 2}) || n.Adding != (NowCount{Building: 1}) {
		t.Fatalf("counts: %+v", n)
	}
	if n := issuesNow(nil, now); n.Fixing != (NowCount{}) || n.Adding != (NowCount{}) || n.Open.Total != 0 || n.Open.Parked == nil {
		t.Fatalf("empty: %+v", n)
	}
}

func TestIssuesNowParkedOrder(t *testing.T) {
	now := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	older := now.Add(-48 * time.Hour)
	newer := now.Add(-24 * time.Hour)
	all := []Issue{
		{ID: "a-undated", State: "backlog"},
		{ID: "a-older", State: "backlog", StateAt: &older, opened: older},
		{ID: "z-newer", State: "backlog", StateAt: &newer, opened: older.Add(-time.Hour)},
		{ID: "b-newer", State: "backlog", StateAt: &newer, opened: older.Add(-time.Hour)},
		{ID: "z-undated", State: "backlog"},
	}
	reversed := slices.Clone(all)
	slices.Reverse(reversed)
	want := []string{"b-newer", "z-newer", "a-older", "a-undated", "z-undated"}
	for _, input := range [][]Issue{all, reversed} {
		var got []string
		for _, issue := range issuesNow(input, now).Open.Parked {
			got = append(got, issue.ID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("parked order = %v, want %v", got, want)
		}
	}
}

// The open-issues block counts every open issue once, leaves parked ones out of the total with their reason, and counts the
// last seven days' openings and closings.
func TestIssuesNowOpen(t *testing.T) {
	now := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	typ := func(s string) *string { return &s }
	at := func(days int) time.Time { return now.Add(-time.Duration(days) * 24 * time.Hour) }
	issue := func(id, kind, state string, opened int, stateAt *time.Time, note *string) Issue {
		i := Issue{ID: id, Title: "t" + id, State: state, StateAt: stateAt, StateNote: note, opened: at(opened)}
		if kind != "" {
			i.Type = typ(kind)
		}
		return i
	}
	day := func(d int) *time.Time { t := at(d); return &t }
	all := []Issue{
		issue("1", "bug", "in_progress", 1, nil, nil),
		issue("2", "bug", "in_review", 10, nil, nil),
		issue("3", "feature", "in_progress", 2, nil, nil),
		issue("4", "", "in_review", 30, nil, nil),
		issue("5", "bug", "todo", 3, nil, nil),
		issue("6", "bug", "backlog", 20, day(5), typ("waits for the proxy owner")),
		issue("7", "improvement", "backlog", 2, nil, nil),
		issue("8", "bug", "done", 9, day(2), nil),
		issue("9", "bug", "canceled", 30, day(8), nil),
	}
	o := issuesNow(all, now).Open
	if o.Total != 5 || o.Fixing != 2 || o.Building != 2 || o.NotStarted != 1 {
		t.Fatalf("open: %+v", o)
	}
	if o.Opened7d != 4 || o.Closed7d != 1 {
		t.Fatalf("flow: %+v", o)
	}
	if len(o.Parked) != 2 || o.Parked[0].ID != "6" || *o.Parked[0].Reason != "waits for the proxy owner" || o.Parked[1].Reason != nil {
		t.Fatalf("parked: %+v", o.Parked)
	}
}
