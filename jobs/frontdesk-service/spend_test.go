package frontdesk

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/usage"
)

func spendRow(t *testing.T, st *store, at, service, task, model string, input int64) {
	t.Helper()
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM llm_usage`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, err := st.writer.Exec(`INSERT INTO llm_usage (uid, at, service, task, session, session_id, model, input, cache_read, cache_write, output, source)
		VALUES (?, ?, ?, ?, 's', 's', ?, ?, 0, 0, 0, 'test')`, fmt.Sprint("u", n), at, service, task, model, input); err != nil {
		t.Fatal(err)
	}
}

func spendStore(t *testing.T) *store {
	t.Helper()
	st, err := openStore(DefaultPlugins(), context.Background(), filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.close() })
	return st
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestSpendAddsUpWhatTokensShows(t *testing.T) {
	st := spendStore(t)
	const million = 1_000_000 // Opus input is $4 a million, Sonnet $2, terra $2 at this prompt length
	// 18:29 UTC is 23:59 IST on the same day; 18:31 UTC is already the next IST day
	spendRow(t, st, "2026-10-28T10:00:00.000Z", "codex", "old-task", "gpt-6.1-terra", million)
	spendRow(t, st, "2026-11-03T10:00:00.000Z", "Monitor", "", "claude-opus-5-5", million)
	spendRow(t, st, "2026-11-05T18:29:00.000Z", "worker", "task-a", "claude-opus-5-5", 2*million)
	spendRow(t, st, "2026-11-05T18:31:00.000Z", "worker", "task-b", "claude-sonnet-5-5", million)
	spendRow(t, st, "2026-11-07T01:00:00.000Z", "worker", "", "claude-opus-5-5", million)
	spendRow(t, st, "2026-11-07T02:00:00.000Z", "worker", "task-a", "made-up-model", million)
	now := time.Date(2026, 11, 7, 6, 0, 0, 0, ist)
	rows, err := st.usageTotals(context.Background(), url.Values{"by": {"day,model,service,task"}})
	if err != nil {
		t.Fatal(err)
	}

	all := usageConfig().SpendOf(rows, 0, now)
	if !near(all.Today, 4) || !near(all.Yesterday, 2) || !near(all.Week, 4+8+2+4) || !near(all.AllTime, 2+4+8+2+4) {
		t.Fatalf("tiles = %+v", all)
	}
	if all.AllFrom != "2026-10-28" || all.CodexFrom != "2026-10-28" || all.ClaudeFrom != "2026-11-03" || all.WeekFrom != "2026-11-01" {
		t.Fatalf("starts = %+v", all)
	}
	if len(all.Days) != 11 || all.Days[0].Day != "2026-10-28" || all.Days[10].Day != "2026-11-07" {
		t.Fatalf("days = %+v", all.Days)
	}
	if got := all.Days[8]; got.Day != "2026-11-05" || !near(got.Models["claude-opus-5-5"], 8) {
		t.Fatalf("23:59 IST day = %+v", got)
	}
	if got := all.Days[9]; got.Day != "2026-11-06" || !near(got.Models["claude-sonnet-5-5"], 2) {
		t.Fatalf("00:01 IST day = %+v", got)
	}
	if !near(all.InTask, 12) || !near(all.NoTask, 8) || all.UnpricedTokens != million {
		t.Fatalf("split = %+v", all)
	}
	if len(all.Tasks) != 3 || all.Tasks[0].Name != "task-a" || !near(all.Tasks[0].Cost, 8) {
		t.Fatalf("tasks = %+v", all.Tasks)
	}
	if w := all.Services[0]; w.Name != "worker" || !near(w.InTask, 10) || !near(w.NoTask, 4) {
		t.Fatalf("services = %+v", all.Services)
	}

	// every range's model lines equal the command's own totals since that IST day
	for days, since := range map[int]string{7: "2026-11-01", 3: "2026-11-05"} {
		at, err := time.ParseInLocation("2006-01-02", since, ist)
		if err != nil {
			t.Fatal(err)
		}
		want, err := st.usageTotals(context.Background(), url.Values{"by": {"model"}, "since": {at.UTC().Format(usageTimeForm)}})
		if err != nil {
			t.Fatal(err)
		}
		got := usageConfig().SpendOf(rows, days, now)
		if got.Days[0].Day != since || len(got.Models) != len(want) {
			t.Fatalf("%d days: %+v, want %+v", days, got, want)
		}
		for i, m := range got.Models {
			if m.Name != want[i].Keys["model"] || !near(m.Cost, want[i].CostUSD) {
				t.Fatalf("%d days, line %d: %+v, want %+v", days, i, m, want[i])
			}
		}
	}

	// a range clears the rows before it, but never the tiles
	week := usageConfig().SpendOf(rows, 7, now)
	if len(week.Days) != 7 || len(week.Tasks) != 2 || !near(week.AllTime, all.AllTime) {
		t.Fatalf("7 days = %+v", week)
	}
}

func TestSpendKeepsTenTasksAndNoTaskApart(t *testing.T) {
	st := spendStore(t)
	for i := range 12 {
		spendRow(t, st, "2026-11-06T10:00:00.000Z", "worker", fmt.Sprint("task-", i), "claude-opus-5-5", int64(i+1)*1000)
	}
	spendRow(t, st, "2026-11-06T10:00:00.000Z", "Monitor", "", "claude-opus-5-5", 1_000_000)
	rows, err := st.usageTotals(context.Background(), url.Values{"by": {"day,model,service,task"}})
	if err != nil {
		t.Fatal(err)
	}
	r := usageConfig().SpendOf(rows, 30, time.Date(2026, 11, 7, 6, 0, 0, 0, ist))
	if len(r.Tasks) != 10 || r.Tasks[0].Name != "task-11" {
		t.Fatalf("tasks = %+v", r.Tasks)
	}
	for _, x := range r.Tasks {
		if x.Name == "" {
			t.Fatal("No task is listed among the tasks")
		}
	}
	// InTask counts the tasks beyond the top ten too
	if want := float64(78*1000) * 4 / 1e6; !near(r.InTask, want) {
		t.Fatalf("in task = %v, want %v", r.InTask, want)
	}
}

func TestSpendKeepsARowDatedAfterToday(t *testing.T) {
	st := spendStore(t)
	spendRow(t, st, "2026-11-07T20:00:00.000Z", "worker", "task-a", "claude-opus-5-5", 1_000_000) // 8 Nov 01:30 IST
	rows, err := st.usageTotals(context.Background(), url.Values{"by": {"day,model,service,task"}})
	if err != nil {
		t.Fatal(err)
	}
	r := usageConfig().SpendOf(rows, 7, time.Date(2026, 11, 7, 23, 0, 0, 0, ist))
	if !near(r.AllTime, 4) || !near(r.InTask, 4) || len(r.Days) != 1 || r.Days[0].Day != "2026-11-08" || len(r.Models) != 1 {
		t.Fatalf("report = %+v", r)
	}
}

func TestLiveSpendIsAdminsAlone(t *testing.T) {
	st := spendStore(t)
	spendRow(t, st, time.Now().UTC().Format(usageTimeForm), "worker", "task-a", "claude-opus-5-5", 1_000_000)
	allowed := filepath.Join(t.TempDir(), "allowed")
	if err := os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHandler(config{key: "k", login: "admin", allowedIPs: allowed, store: st})
	for path, want := range map[string]int{
		"/live/spend":                           403,
		"/live/spend?as=lena@staff.example.com": 403,
		"/live/spend?as=admin&days=9":           400,
		"/live/spend?as=admin":                  200,
		"/live/spend?as=admin&days=7":           200,
		"/live/spend?as=admin&days=all":         200,
	} {
		if w := do(h, "GET", path, "Bearer k", ""); w.Code != want {
			t.Errorf("%s = %d, want %d: %s", path, w.Code, want, w.Body)
		}
	}
	w := do(h, "GET", "/live/spend?as=admin", "Bearer k", "")
	var r usage.SpendReport
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if !near(r.Today, 4) || len(r.Days) != 1 || r.Tasks[0].Name != "task-a" {
		t.Fatalf("report = %+v", r)
	}
}

// Every range and segment comes from one read of llm_usage, since each read scans the whole table on the store's one connection.
func TestSpendReportsShareOneRead(t *testing.T) {
	st := spendStore(t)
	now := time.Now().UTC().Format(usageTimeForm)
	spendRow(t, st, now, "worker", "task-a", "claude-opus-5-5", 1_000_000)
	s := newServer(config{store: st})
	if _, err := s.spend(context.Background(), usage.SpendKey{Days: 7}); err != nil {
		t.Fatal(err)
	}
	spendRow(t, st, now, "worker", "task-b", "claude-opus-5-5", 1_000_000)
	for _, k := range []usage.SpendKey{{Days: 30}, {Days: 0, Segment: segmentProduct}} {
		if r, err := s.spend(context.Background(), k); err != nil || !near(r.AllTime, 4) {
			t.Errorf("%+v: all time = %v, %v; want 4 from the first read", k, r.AllTime, err)
		}
	}
}

// The report for both sides together still shows when the tasks cannot be read; a segment's needs them.
func TestSpendWithoutTasksStillShowsBothSides(t *testing.T) {
	st := spendStore(t)
	spendRow(t, st, time.Now().UTC().Format(usageTimeForm), "worker", "task-a", "claude-opus-5-5", 1_000_000)
	if _, err := st.writer.Exec(`DROP TABLE events`); err != nil {
		t.Fatal(err)
	}
	s := newServer(config{store: st})
	r, err := s.spend(context.Background(), usage.SpendKey{Days: 7})
	// the row is today's, or yesterday's when the test straddles 00:00 IST: either way it is in one split, as Other
	areas := append(r.Now.Today.Areas, r.Now.Prior7.Areas...)
	if err != nil || !near(r.AllTime, 4) || len(areas) != 1 || areas[0].Name != "Other" {
		t.Fatalf("report = %+v, %v", r.Now, err)
	}
	if _, err := s.spend(context.Background(), usage.SpendKey{Days: 7, Segment: segmentProduct}); err == nil {
		t.Fatal("a segment without the tasks answered")
	}
}
