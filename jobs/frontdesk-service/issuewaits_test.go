package frontdesk

import (
	"maps"
	"slices"
	"testing"
	"time"
)

// Each issue shows the most pressing thing any of its tasks waits on; with its tasks closed and no PR open or waiting
// for production, nobody.
func TestIssueWaitsOf(t *testing.T) {
	links := []issueLink{
		{task: "issue-m-1", issue: "m:1", statusLine: "working"},                           // running, card on Admin's desk
		{task: "t-2", issue: "m:2"},                                                        // running, card on a teammate's desk
		{task: "issue-m-3", issue: "m:3"},                                                  // running, declared wait
		{task: "issue-m-4", issue: "m:4", closed: "done"},                                  // closed, merged PR on staging
		{task: "issue-m-5", issue: "m:5", closed: "done"},                                  // closed, open PR
		{task: "issue-m-6", issue: "m:6", statusLine: "testing"},                           // running, nothing else
		{task: "issue-m-7", issue: "m:7", closed: "done", statusLine: "all live"},          // closed, every PR live
		{task: "issue-m-8-old", issue: "m:8", closed: "done", statusLine: "first attempt"}, // two tasks: the running one counts
		{task: "issue-m-8", issue: "m:8", statusLine: "second attempt"},
		{task: "issue-m-9", issue: "m:9", closed: "done", closedAt: time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC), statusLine: "latest"}, // two closed: the later one counts
		{task: "issue-m-9-old", issue: "m:9", closed: "done", closedAt: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), statusLine: "older"},
	}
	prs := []prRow{
		{Repo: "o/r", Number: 4, TaskID: "issue-m-4", State: "merged", Step: "testing"},
		{Repo: "o/r", Number: 5, TaskID: "issue-m-5", State: "open", Step: "building"},
		{Repo: "o/r", Number: 7, TaskID: "issue-m-7", State: "merged", Step: "deployed"},
		{Repo: "o/r", Number: 6, TaskID: "issue-m-6", State: "closed", Step: "building"},
	}
	cards := map[string]Approval{"issue-m-1": {Title: "Ship the fix?"}, "t-2": {Text: "Pick a name\nmore"}, "issue-m-7": {Title: "stale"}}
	askers := map[string]string{"t-2": "alice"}
	asked := map[string]int{}
	declared := func(task string) string {
		asked[task]++
		if task == "issue-m-3" {
			return "Alice's eval id"
		}
		return ""
	}
	got := issueWaitsOf(links, prs, cards, askers, declared)
	want := map[string]issueWait{
		"m:1": {On: "you", Task: "issue-m-1", Detail: "Ship the fix?"},
		"m:2": {On: "teammate", Task: "t-2", Detail: "alice: Pick a name"},
		"m:3": {On: "wait", Task: "issue-m-3", Detail: "Alice's eval id"},
		"m:4": {On: "release", Task: "issue-m-4", Detail: "o/r#4"},
		"m:5": {On: "pr", Task: "issue-m-5", Detail: "o/r#5"},
		"m:6": {On: "worker", Task: "issue-m-6", Detail: "testing"},
		"m:7": {On: "nobody", Task: "issue-m-7", Detail: "all live"},
		"m:8": {On: "worker", Task: "issue-m-8", Detail: "second attempt"},
		"m:9": {On: "nobody", Task: "issue-m-9", Detail: "latest"},
	}
	if !maps.Equal(got, want) {
		for _, k := range slices.Sorted(maps.Keys(want)) {
			if got[k] != want[k] {
				t.Errorf("%s: got %+v, want %+v", k, got[k], want[k])
			}
		}
		t.Fatalf("got %d issues", len(got))
	}
	if asked["issue-m-3"] != 1 || asked["issue-m-1"] != 0 || asked["issue-m-4"] != 0 {
		t.Fatalf("declared waits read: %v (once per running task without a card)", asked)
	}
}
