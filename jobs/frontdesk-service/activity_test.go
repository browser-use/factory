package frontdesk

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/usage"
)

func activityRow(t *testing.T, st *store, at time.Time, session string, output int64) {
	t.Helper()
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM llm_usage`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, err := st.writer.Exec(`INSERT INTO llm_usage (uid, at, service, task, session, session_id, model, input, cache_read, cache_write, output, source)
		VALUES (?, ?, 'worker', '', ?, ?, 'claude-opus-5-5', 1000, 50000, 0, ?, 'test')`,
		fmt.Sprint("a", n), at.UTC().Format(usageTimeForm), session, session, output); err != nil {
		t.Fatal(err)
	}
}

func TestActivityCountsOutputPerMinuteAndHour(t *testing.T) {
	st := spendStore(t)
	now := time.Date(2026, 11, 16, 18, 30, 20, 0, time.UTC)
	activityRow(t, st, now.Add(-10*time.Second), "busy", 900)              // the minute so far: not in minutes yet
	activityRow(t, st, now.Add(-50*time.Second), "busy", 300)              // 18:29: ended 20 s ago, not read in full yet
	activityRow(t, st, now.Add(-70*time.Second), "quiet", 20)              // 18:29 too
	activityRow(t, st, now.Add(-5*time.Minute), "quiet", 7)                // 18:25
	activityRow(t, st, now.Add(-61*time.Minute), "old", 5000)              // 17:29: the first minute shown
	activityRow(t, st, now.Add(-7*24*time.Hour+31*time.Minute), "old", 11) // 19:01 a week ago: the first hour
	activityRow(t, st, now.Add(-7*24*time.Hour), "old", 13)                // 18:30 a week ago: too old

	activityRow(t, st, now.Add(time.Minute), "future", 99) // a skewed clock: not counted yet

	var m activityMemo
	a, err := m.get(context.Background(), st, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Minutes) != 60 || len(a.Hours) != 168 {
		t.Fatalf("minutes %d, hours %d", len(a.Minutes), len(a.Hours))
	}
	if last := a.Minutes[59]; !last.At.Equal(time.Date(2026, 11, 16, 18, 28, 0, 0, time.UTC)) || last.Output != 0 {
		t.Errorf("last minute = %+v", last)
	}
	if m := a.Minutes[56]; !m.At.Equal(time.Date(2026, 11, 16, 18, 25, 0, 0, time.UTC)) || m.Output != 7 {
		t.Errorf("18:25 = %+v", m)
	}
	if first := a.Minutes[0]; !first.At.Equal(time.Date(2026, 11, 16, 17, 29, 0, 0, time.UTC)) || first.Output != 5000 {
		t.Errorf("first minute = %+v", first)
	}
	var sum int64
	for _, m := range a.Minutes {
		sum += m.Output
	}
	if sum != 5007 {
		t.Errorf("hour of minutes = %d, want 5007", sum)
	}
	if h := a.Hours[167]; !h.At.Equal(time.Date(2026, 11, 16, 18, 0, 0, 0, time.UTC)) || h.Output != 1227 {
		t.Errorf("hour so far = %+v", h)
	}
	if h := a.Hours[166]; h.Output != 5000 {
		t.Errorf("17:00 = %+v", h)
	}
	if h := a.Hours[0]; !h.At.Equal(time.Date(2026, 11, 9, 19, 0, 0, 0, time.UTC)) || h.Output != 11 {
		t.Errorf("first hour = %+v", h)
	}
	var week int64
	for _, h := range a.Hours {
		week += h.Output
	}
	if week != 6238 {
		t.Errorf("week = %d, want 6238", week)
	}
	// the sessions count the whole week up to now: not the 13 before its first hour or the 99 from the future
	if want := []activitySession{{"old", 5011}, {"busy", 1200}, {"quiet", 27}}; !slices.Equal(a.Sessions, want) {
		t.Errorf("sessions = %+v, want %+v", a.Sessions, want)
	}

	// within the minute the same answer is kept; a late row in the last two hours shows on the next build, one older than
	// that only once the hour turns and the week is read whole
	activityRow(t, st, now.Add(-90*time.Minute), "late", 40) // 17:00
	activityRow(t, st, now.Add(-5*time.Hour), "late", 8)     // 13:30
	if b, _ := m.get(context.Background(), st, now.Add(5*time.Second)); b.Hours[166].Output != 5000 {
		t.Errorf("kept within the minute: %+v", b.Hours[166])
	}
	b, err := m.get(context.Background(), st, now.Add(time.Minute))
	if err != nil || b.Hours[166].Output != 5040 || b.Hours[162].Output != 0 || b.Hours[167].Output != 1227 {
		t.Errorf("next minute: %v %+v %+v %+v", err, b.Hours[166], b.Hours[162], b.Hours[167])
	}
	// the late 40 is in the last two hours, so it counts at once; the 8 before them only once the hour turns
	if want := []activitySession{{"old", 5011}, {"busy", 1200}, {"late", 40}, {"quiet", 27}}; !slices.Equal(b.Sessions, want) {
		t.Errorf("sessions next minute = %+v, want %+v", b.Sessions, want)
	}
	if a.Hours[166].Output != 5000 {
		t.Errorf("an earlier answer changed: %+v", a.Hours[166])
	}
	c, err := m.get(context.Background(), st, now.Add(30*time.Minute))
	if err != nil || len(c.Hours) != 168 || c.Hours[166].Output != 1227+99 || c.Hours[161].Output != 8 || c.Hours[0].Output != 0 {
		t.Errorf("next hour: %v %+v %+v %+v", err, c.Hours[166], c.Hours[161], c.Hours[0])
	}
	// the week now starts at 20:00 a week ago, so the old 11 drops out; the late rows and the 99 count
	if want := []activitySession{{"old", 5000}, {"busy", 1200}, {"future", 99}, {"late", 48}, {"quiet", 27}}; !slices.Equal(c.Sessions, want) {
		t.Errorf("sessions next hour = %+v, want %+v", c.Sessions, want)
	}
}

func TestLiveActivityShowsSessionsToAdminsOnly(t *testing.T) {
	st := spendStore(t)
	activityRow(t, st, time.Now().Add(-time.Minute), "Front desk", 400)
	allowed := filepath.Join(t.TempDir(), "allowed")
	if err := os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHandler(config{key: "k", login: "admin", allowedIPs: allowed, store: st})
	for path, want := range map[string]int{
		"/live/activity":                           400,
		"/live/activity?as=admin":                  1,
		"/live/activity?as=lena@staff.example.com": 0,
	} {
		w := do(h, "GET", path, "Bearer k", "")
		if want == 400 {
			if w.Code != 400 {
				t.Errorf("%s = %d", path, w.Code)
			}
			continue
		}
		var a activity
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &a) != nil {
			t.Fatalf("%s = %d: %s", path, w.Code, w.Body)
		}
		if len(a.Sessions) != want || len(a.Minutes) != 60 {
			t.Errorf("%s: %d sessions, %d minutes", path, len(a.Sessions), len(a.Minutes))
		}
	}
}

func TestActivityNamesOneShotCallsByService(t *testing.T) {
	st := spendStore(t)
	now := time.Date(2026, 11, 16, 21, 30, 0, 0, time.UTC)
	activityRow(t, st, now.Add(-time.Minute), "Skills", 50)
	// one-shot claude -p calls have no session, so they go by their service
	activityRow(t, st, now.Add(-2*time.Minute), "", 25)
	activityRow(t, st, now.Add(-3*time.Minute), "", 35)
	if _, err := st.writer.Exec(`UPDATE llm_usage SET service = 'haiku-status' WHERE session = ''`); err != nil {
		t.Fatal(err)
	}
	var m activityMemo
	a, err := m.get(context.Background(), st, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Sessions) != 2 || a.Sessions[0] != (activitySession{"haiku-status", 60}) || a.Sessions[1] != (activitySession{"Skills", 50}) {
		t.Errorf("sessions = %+v", a.Sessions)
	}
}

func TestActivityRenamesSettledSessions(t *testing.T) {
	st := spendStore(t)
	now := time.Date(2026, 11, 16, 21, 30, 0, 0, time.UTC)
	activityRow(t, st, now.Add(-5*time.Hour), "abc123", 500) // settled, under the transcript's first name
	activityRow(t, st, now.Add(-time.Minute), "abc123", 20)
	var m activityMemo
	if a, err := m.get(context.Background(), st, now); err != nil || !slices.Equal(a.Sessions, []activitySession{{"abc123", 520}}) {
		t.Fatalf("before: %v %+v", err, a.Sessions)
	}
	// the tracker learns the session's name: every row of it is renamed, within the hour
	if err := st.usageLedger().Save(context.Background(), nil, "", 0, "", &usage.Row{Service: "worker", Session: "Skills", SessionID: "abc123"}); err != nil {
		t.Fatal(err)
	}
	a, err := m.get(context.Background(), st, now.Add(time.Minute))
	if err != nil || !slices.Equal(a.Sessions, []activitySession{{"Skills", 520}}) {
		t.Errorf("after the rename: %v %+v", err, a.Sessions)
	}
}

func TestActivityShowsMinutesUpToTheLastFullRead(t *testing.T) {
	st := spendStore(t)
	now := time.Date(2026, 11, 16, 21, 36, 8, 0, time.UTC)
	activityRow(t, st, now.Add(-3*time.Minute), "a", 6005)  // 21:33
	activityRow(t, st, now.Add(-2*time.Minute), "a", 11529) // 21:34
	activityRow(t, st, now.Add(-time.Minute), "a", 3901)    // 21:35
	for _, c := range []struct {
		read time.Time
		last string
		out  int64
	}{
		{time.Time{}, "21:34", 11529},                                     // no read yet: a minute ago
		{time.Date(2026, 11, 16, 21, 35, 2, 0, time.UTC), "21:34", 11529}, // read from 21:35:02: 21:35 not in full
		{time.Date(2026, 11, 16, 21, 34, 58, 0, time.UTC), "21:33", 6005}, // a slow read that started in 21:34
		{time.Date(2026, 11, 16, 21, 36, 1, 0, time.UTC), "21:35", 3901},
	} {
		st.transcriptsRead.Store(0)
		if !c.read.IsZero() {
			st.transcriptsRead.Store(c.read.UnixMilli())
		}
		var m activityMemo
		a, err := m.get(context.Background(), st, now)
		if err != nil {
			t.Fatal(err)
		}
		last := a.Minutes[59]
		if got := last.At.Format("15:04"); got != c.last || last.Output != c.out || len(a.Minutes) != 60 {
			t.Errorf("read %v: last %s %d, want %s %d", c.read, got, last.Output, c.last, c.out)
		}
	}
}
