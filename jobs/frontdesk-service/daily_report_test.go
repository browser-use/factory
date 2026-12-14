package frontdesk

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDailyReportStartsOncePerISTDayFrom2140(t *testing.T) {
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	for _, c := range []struct {
		name     string
		now      time.Time
		off      bool
		startErr error
		alertErr error
		want     string // the task id started; "" when none
	}{
		{name: "at 21:40 IST", now: at("2026-11-26T21:40:00+05:30"), want: "daily-report-20261126"},
		{name: "late restart", now: at("2026-11-26T18:20:00Z"), want: "daily-report-20261126"},                  // 23:50 IST
		{name: "IST date in another zone", now: at("2026-11-27T05:10:00+13:00"), want: "daily-report-20261126"}, // 21:40 IST
		{name: "at 21:39 IST", now: at("2026-11-26T21:39:00+05:30")},
		{name: "after midnight IST", now: at("2026-11-27T00:10:00+05:30")},
		{name: "factory off", now: at("2026-11-26T22:00:00+05:30"), off: true},
		{name: "start fails", now: at("2026-11-26T22:00:00+05:30"), startErr: errors.New("no claude")},
		{name: "start and alert fail", now: at("2026-11-26T22:00:00+05:30"), startErr: errors.New("no claude"), alertErr: errors.New("no claude")},
	} {
		notes := t.TempDir()
		var started, alerts []string
		d := dailyReport{notes: notes, skill: "/missing/daily-report/SKILL.md",
			off: func() bool { return c.off },
			start: func(id, title, brief string) error {
				started = append(started, id+" | "+title+" | "+brief)
				return c.startErr
			},
			alert: func(text string) error { alerts = append(alerts, text); return c.alertErr },
		}
		id, err := d.once(c.now)
		if (err != nil) != (c.startErr != nil) {
			t.Errorf("%s: once error = %v; want error: %v", c.name, err, c.startErr != nil)
		}
		if c.want != "" || c.startErr != nil {
			if _, err := d.once(c.now.Add(10 * time.Minute)); (err != nil) != (c.alertErr != nil) {
				t.Errorf("%s: second tick the same day: %v", c.name, err)
			}
		}
		if c.startErr != nil {
			tries := 1 // a failed start is tried again only while Factory main has not been told
			if c.alertErr != nil {
				tries = 2
			}
			if len(started) != tries || len(alerts) != tries || !strings.Contains(alerts[0], "daily-report-20261126") {
				t.Errorf("%s: started %v, alerts %v; want %d starts and alerts naming the task", c.name, started, alerts, tries)
			}
			continue
		}
		if id != c.want {
			t.Errorf("%s: once = %q; want %q", c.name, id, c.want)
		}
		if c.want == "" {
			if len(started) != 0 {
				t.Errorf("%s: started %v; want none", c.name, started)
			}
			continue
		}
		brief := filepath.Join(notes, "brief-"+c.want+".md")
		want := c.want + " | Factory daily report 26 Nov 2026 | " + brief
		if len(started) != 1 || started[0] != want || len(alerts) != 0 {
			t.Errorf("%s: started %v, alerts %v; want exactly [%s] and no alert", c.name, started, alerts, want)
		}
		raw, _ := os.ReadFile(brief)
		// The report has no "Decided without you" section: the brief names only the skill and the day.
		if got := string(raw); got != "Use the daily-report skill (/missing/daily-report/SKILL.md) for 26 Nov 2026.\n" {
			t.Errorf("%s: brief = %q", c.name, got)
		}
	}
}
