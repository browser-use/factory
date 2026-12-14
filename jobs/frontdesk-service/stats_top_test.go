package frontdesk

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/usage"
)

func TestDecidedSinceReadsEveryLineShape(t *testing.T) {
	since := time.Date(2026, 11, 26, 12, 0, 0, 0, ist)
	raw := []byte(`{"at":"2026-11-26T21:56:22+05:30","what":"seconds and offset","why":"w","likely_choice":"yes"}
{"at":"2026-11-26T18:35:00Z","what":"zulu","undo":"u1"}
{"at":"2026-11-27T00:08+05:30","what":"minutes only"}
{"at":"2026-11-26T18:54:38.934983+00:00","what":"fraction"}
{"at":"2026-11-26T13:00:00+05:30","by":"promoter","what":"service line","likely_choice":"flip","undo":"u2"}
{"at":"2026-11-26T11:59:59+05:30","what":"before the window"}

not json
{"at":"yesterday","what":"bad time"}
{"at":"2026-11-26T20:00:00+05:30","what":"  "}
`)
	r := decidedSince(raw, since)
	if r.Skipped != 3 {
		t.Fatalf("skipped = %d, want 3", r.Skipped)
	}
	var whats []string
	for _, it := range r.Items {
		whats = append(whats, it.What)
	}
	want := []string{"fraction", "minutes only", "zulu", "seconds and offset", "service line"}
	if len(whats) != len(want) {
		t.Fatalf("items = %v, want %v", whats, want)
	}
	for i := range want {
		if whats[i] != want[i] {
			t.Fatalf("items = %v, want %v (newest first)", whats, want)
		}
	}
	if it := r.Items[3]; it.Likely != "yes" || it.Why != "w" {
		t.Errorf("likely_choice not read: %+v", it)
	}
	if it := r.Items[4]; it.Likely != "flip" || it.By != "promoter" || it.Undo != "u2" {
		t.Errorf("service line not read: %+v", it)
	}
	if empty := decidedSince(nil, since); empty.Items == nil || len(empty.Items) != 0 {
		t.Errorf("no log = %+v, want an empty list", empty)
	}
}

// formatTS is a Slack ts for a time, to the second.
func formatTS(at time.Time) string { return strconv.FormatInt(at.Unix(), 10) + ".000000" }

func slackDigits(at time.Time) string { return strconv.FormatInt(at.Unix(), 10) + "000000" }

func TestSpendNowSplitsTodayFromTheWeekBefore(t *testing.T) {
	st := spendStore(t)
	const million = 1_000_000 // Opus input is $4 a million
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, ist)
	spendRow(t, st, "2026-11-26T04:00:00.000Z", "worker", "task-a", "claude-opus-5-5", million)   // today
	spendRow(t, st, "2026-11-26T05:00:00.000Z", "Front desk", "", "claude-opus-5-5", million)     // today, no task
	spendRow(t, st, "2026-11-26T05:30:00.000Z", "worker", "gone", "claude-opus-5-5", million)     // today, unknown task
	spendRow(t, st, "2026-11-25T04:00:00.000Z", "worker", "task-a", "claude-opus-5-5", 2*million) // 1 day before
	spendRow(t, st, "2026-11-19T04:00:00.000Z", "worker", "task-b", "claude-opus-5-5", million)   // 7 days before
	spendRow(t, st, "2026-11-18T04:00:00.000Z", "worker", "task-b", "claude-opus-5-5", 5*million) // 8 days before: out
	rows, err := st.usageTotals(context.Background(), url.Values{"by": {"day,model,service,task"}})
	if err != nil {
		t.Fatal(err)
	}
	n := usageConfig().SpendNowOf(rows, now, map[string]string{"task-a": "Cloud backend", "task-b": "Factory"})
	line := func(ls []usage.SpendLine, name string) float64 {
		for _, l := range ls {
			if l.Name == name {
				return l.Cost
			}
		}
		return -1
	}
	if !near(line(n.Today.Areas, "Cloud backend"), 4) || !near(line(n.Today.Areas, "No task"), 4) || !near(line(n.Today.Areas, "Other"), 4) {
		t.Fatalf("today areas = %+v", n.Today.Areas)
	}
	if !near(line(n.Today.Services, "worker"), 8) || !near(line(n.Today.Services, "Front desk"), 4) || len(n.Today.Tasks) != 2 {
		t.Fatalf("today = %+v", n.Today)
	}
	if !near(line(n.Prior7.Areas, "Cloud backend"), 8) || !near(line(n.Prior7.Areas, "Factory"), 4) || !near(line(n.Prior7.Services, "worker"), 12) {
		t.Fatalf("prior7 = %+v", n.Prior7)
	}
}

func TestStatsTopReadsAreAdminsAlone(t *testing.T) {
	st := spendStore(t)
	notes := t.TempDir()
	at := time.Now().In(ist).Add(-time.Hour).Format(time.RFC3339)
	if err := os.WriteFile(filepath.Join(notes, decidedLog), []byte(`{"at":"`+at+`","what":"closed m:1","undo":"reopen m:1"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	allowed := filepath.Join(t.TempDir(), "allowed")
	if err := os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHandler(config{key: "k", login: "admin", allowedIPs: allowed, store: st, notesDir: notes})
	for path, want := range map[string]int{
		"/live/decided": 403,
		"/live/decided?as=lena@staff.example.com": 403,
		"/live/decided?as=admin":                  200,
	} {
		if w := do(h, "GET", path, "Bearer k", ""); w.Code != want {
			t.Errorf("%s = %d, want %d: %s", path, w.Code, want, w.Body)
		}
	}
	var d decidedReport
	if err := json.Unmarshal(do(h, "GET", "/live/decided?as=admin", "Bearer k", "").Body.Bytes(), &d); err != nil || len(d.Items) != 1 || d.Items[0].Undo != "reopen m:1" {
		t.Fatalf("decided = %+v, %v", d, err)
	}
	// with neither file there yet, both still answer
	h = newHandler(config{key: "k", login: "admin", allowedIPs: allowed, store: st, notesDir: t.TempDir()})
	for _, path := range []string{"/live/decided?as=admin"} {
		if w := do(h, "GET", path, "Bearer k", ""); w.Code != 200 {
			t.Errorf("%s without its file = %d: %s", path, w.Code, w.Body)
		}
	}
}
