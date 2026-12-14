package frontdesk

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An in-review issue joins the issue stall once nothing moved it for a day: no state change and no event on a linked task.
func TestIssueStallInReview(t *testing.T) {
	f := newStallFixture(t)
	ctx := context.Background()
	start := f.now
	for _, tt := range []struct {
		id, issue string
		ago       time.Duration
	}{{"t7", "m:7", 25 * time.Hour}, {"t8", "m:8", 2 * time.Hour}, {"t15", "m:15", 30 * time.Hour}} {
		f.now = start.Add(-tt.ago)
		f.task(tt.id, "", "done")
		if err := f.st.update(ctx, tt.id, func(task *Task) { task.Title = "Fix " + tt.issue }, nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	f.now = start
	if err := f.st.writeCard(ctx, "1.1", cardWrite{Action: "posted", Task: "c", Kind: "approval", Post: `{"ts":"1.1"}`}, f.now); err != nil {
		t.Fatal(err)
	}
	old := start.Add(-30 * time.Hour)
	issues := []openIssue{
		{ID: "m:7", State: "in_review", Title: "Unmerged", StateAt: old},                     // its task ended a day ago
		{ID: "m:8", State: "in_review", Title: "Task moved lately", StateAt: old},            // its task moved 2 h ago
		{ID: "m:9", State: "in_review", Title: "Recent", StateAt: start.Add(-2 * time.Hour)}, // in review for 2 h
		{ID: "m:10", State: "in_review", Title: "Blocked", StateAt: old, StateNote: "Waits on Admin", StateRef: cardPage + "1.1"},
		{ID: "m:11", State: "backlog", Title: "Parked", StateAt: old},
		{ID: "m:12", State: "in_review", Title: "Handed", StateAt: old, Repo: "your-org/cloud", PR: 5,
			StateNote: issueWaits + "Carol (PR #5): a review finding on its open PR, drafted to Carol.", StateRef: "https://github.com/your-org/cloud/pull/5"},
		{ID: "m:13", State: "in_review", Title: "Launch failed lately", StateAt: old},
		{ID: "m:14", State: "in_review", Title: "Handed, PR closed", StateAt: old, Repo: "your-org/cloud", PR: 6,
			StateNote: issueWaits + "Carol (PR #6): a review finding on its open PR, drafted to Carol.", StateRef: "https://github.com/your-org/cloud/pull/6"},
		{ID: "m:15", State: "in_review", Title: "Handed, old task ended", StateAt: old, Repo: "your-org/cloud", PR: 5,
			StateNote: issueWaits + "Carol (PR #5): a review finding on its open PR, drafted to Carol.", StateRef: "https://github.com/your-org/cloud/pull/5"},
		{ID: "m:16", State: "in_review", Title: "Old failed launch with a recent wait", StateAt: old},
	}
	reference := filepath.Join(t.TempDir(), "reference.md")
	if err := os.WriteFile(reference, []byte("## Delegation\n| proxy | Carol | U1 | C1 | Browsers |\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.st.update(ctx, "retry13", newTask("Fix m:13"), &TaskEvent{At: start.Add(-time.Hour), Text: workerFailed + "no claude"}, ""); err != nil {
		t.Fatal(err)
	}
	f.now = start.Add(-25 * time.Hour)
	if err := f.st.update(ctx, "retry16", newTask("Fix m:16"), &TaskEvent{Text: workerFailed + "no claude"}, ""); err != nil {
		t.Fatal(err)
	}
	f.now = start.Add(-time.Hour)
	if err := f.st.setWait(ctx, "retry16", start.Add(time.Hour), "CI"); err != nil {
		t.Fatal(err)
	}
	starter := &issueStarter{st: f.st, now: func() time.Time { return f.now }, off: f.w.off, stalls: f.w,
		list:     func(context.Context) ([]openIssue, error) { return issues, nil },
		start:    func(openIssue) error { return errMemoryHeld },
		prAuthor: func(_ context.Context, _ string, n int) (string, bool, error) { return "Carol", n == 5, nil },
	}
	for _, tt := range []struct {
		minute int
		want   [3]int
	}{{0, [3]int{}}, {19, [3]int{}}, {20, [3]int{0, 1, 0}}} {
		f.now = start.Add(time.Duration(tt.minute) * time.Minute)
		if err := starter.pass(ctx); err != nil {
			t.Fatal(err)
		}
		if got := f.counts(); got != tt.want {
			t.Fatalf("minute %d: nudges, alerts, pushes = %v, want %v", tt.minute, got, tt.want)
		}
	}
	for _, id := range []string{"m:8 ", "m:9 ", "m:10 ", "m:11 ", "m:12 ", "m:13 ", "m:15 "} {
		if !strings.Contains(f.alerts[0], "m:7 ") || !strings.Contains(f.alerts[0], "m:14 ") || !strings.Contains(f.alerts[0], "m:16 ") || strings.Contains(f.alerts[0], id) {
			t.Fatalf("alert %q, want only m:7, m:14 and m:16", f.alerts[0])
		}
	}
}

// A spell saved before spells carried the issue's state keeps its ladder: the upgrade alerts on time.
func TestIssueStallKeepsOldSpell(t *testing.T) {
	f := newStallFixture(t)
	start := f.now
	f.w.spells["issue:m:1"] = stallSpell{Since: start.Add(-19 * time.Minute)}
	issues := []openIssue{{ID: "m:1", State: "todo", Title: "Old spell", OpenedAt: start}}
	batch := new(stallBatch)
	f.now = start.Add(time.Minute)
	f.w.issues(issues, nil, nil, f.now, batch)
	if len(*batch) != 1 {
		t.Fatalf("an old spell 20 minutes old: %d due, want 1", len(*batch))
	}
}
