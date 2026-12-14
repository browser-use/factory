package frontdesk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTaskWhy(t *testing.T) {
	for _, tc := range []struct {
		name, pr, result, want     string
		card, timer, fresh, closed bool
	}{
		{name: "no fact"},
		{name: "card alias wins", card: true, pr: "open", timer: true, fresh: true, want: "person:bob"},
		{name: "old head or other PR", pr: "open", result: "old", timer: true, want: "ci"},
		{name: "checks passed", pr: "open", result: "passed", timer: true, fresh: true, want: "timer"},
		{name: "checks failed", pr: "open", result: "failed", fresh: true, want: "building"},
		{name: "merged pending deployment", pr: "merged", result: "passed", timer: true, want: "ci"},
		{name: "merged without tracked deployment", pr: "untracked", timer: true, want: "timer"},
		{name: "deployed", pr: "deployed", want: ""},
		{name: "PR closed without merging", pr: "closed", want: ""},
		{name: "closed task", card: true, pr: "open", timer: true, fresh: true, closed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, now := deriveStore(t)
			ctx := t.Context()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			st.projects = t.TempDir()
			st.deskOwner = func(id string) string {
				if id == "bob-loop" {
					return "bob"
				}
				return id
			}
			if tc.card {
				cardRuleExec(t, st, `INSERT INTO aliases VALUES ('old-a', 'a')`)
			}
			if tc.card {
				must(st.writeCard(ctx, "1.1", cardWrite{Action: "posted", Task: "old-a", Kind: "ask", Post: `{"ts":"1.1","task":"old-a","desk":"bob-loop"}`}, *now))
			}
			if tc.pr != "" {
				pr := prRow{Repo: factoryRepo, Number: 7, TaskID: "a", State: tc.pr, Step: "testing", HeadSHA: "current"}
				if tc.pr == "deployed" {
					pr.State, pr.Step = "merged", "deployed"
				}
				if tc.pr == "untracked" {
					pr.Repo, pr.State = "org/other", "merged"
				}
				_, err := st.linkPR(ctx, "a", pr.Repo, pr.Number)
				must(err)
				must(st.savePR(ctx, pr))
				if tc.result == "old" {
					must(st.update(ctx, "a", nil, &TaskEvent{Text: "Checks passed on #7 (old)", Kind: eventNote}, "pr:"+factoryRepo+"#7:checks:old:passed"))
					must(st.update(ctx, "a", nil, &TaskEvent{Text: "Checks passed on #7 (current)", Kind: eventNote}, "pr:"+cloudRepo+"#7:checks:current:passed"))
				} else if tc.result != "" {
					must(st.update(ctx, "a", nil, &TaskEvent{Text: "Checks " + tc.result + " on #7 (current)", Kind: eventNote}, "pr:"+factoryRepo+"#7:checks:current:"+tc.result))
				}
			}
			until := now.Add(time.Hour)
			if tc.timer {
				must(st.setWait(ctx, "a", until, "timer test"))
			} else {
				must(st.setWait(ctx, "a", now.Add(-time.Minute), "expired"))
			}
			project := filepath.Join(st.projects, "project")
			must(os.Mkdir(project, 0o700))
			transcript := filepath.Join(project, "worker.jsonl")
			must(os.WriteFile(transcript, nil, 0o600))
			mtime := now.Add(-10 * time.Minute)
			if tc.fresh {
				mtime = now.Add(-9 * time.Minute)
			}
			must(os.Chtimes(transcript, mtime, mtime))
			if tc.closed {
				closeIf(st, "a", "done")
			}
			_, err := st.loadLiveFacts(ctx, []agent{{Name: "w", SessionID: "worker", PID: 7}})
			must(err)
			snap, err := st.snapshot(ctx)
			must(err)
			want := tc.want
			if want == "timer" {
				want += ":" + until.Format(time.RFC3339)
			}
			if got := snap.Tasks[0].Why; got != want {
				t.Errorf("why = %q, want %q", got, want)
			}
		})
	}
}

func TestTasksEndpointWhy(t *testing.T) {
	st, now := deriveStore(t)
	until := now.Add(time.Hour)
	if err := st.setWait(t.Context(), "a", until, "handoff"); err != nil {
		t.Fatal(err)
	}
	res := httptest.NewRecorder()
	adminHandler(adminTestKey, st, nil, nil, nil, nil).ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/tasks", nil))
	var tasks []taskView
	if err := json.Unmarshal(res.Body.Bytes(), &tasks); res.Code != http.StatusOK || err != nil || len(tasks) != 1 {
		t.Fatalf("GET /tasks: %d %s (%v)", res.Code, res.Body, err)
	}
	if got := tasks[0]; got.Why != "timer:"+until.Format(time.RFC3339) || got.WaitWhat != "handoff" || got.WaitUntil.Format(time.RFC3339) != until.UTC().Format(time.RFC3339) {
		t.Fatalf("GET /tasks: %+v", got)
	}
}
