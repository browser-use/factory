package frontdesk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Admin hears of cards posted for him, his tasks going live, late changes and critical alerts. Reports, the factory
// checks' lines (critical ones go to Factory main), non-critical alerts and stalls stay where the page shows them, and reach neither his list nor his devices.
func TestAdminHearsOnlyOfCardsAndLiveTasks(t *testing.T) {
	s, f := notifyFixture(t)
	s.notes.mainInbox = filepath.Join(t.TempDir(), "inbox.jsonl")
	for _, body := range []string{
		`{"title":"bu-chat restarted","task":"Watchdog","severity":"info"}`,
		`{"title":"Fixed the export","task":"export-fix","severity":"done"}`,
		`{"title":"bu-chat is down and the restart failed","task":"Watchdog","severity":"critical"}`,
		`{"title":"Front desk is down and recovery failed","task":"Chat check","severity":"critical"}`,
		`{"title":"frontdesk was hung: killed it","task":"Router check","severity":"critical"}`,
	} {
		if w := adminNotify(s, body); w.Code != 200 {
			t.Fatalf("got %d %s", w.Code, w.Body)
		}
	}
	s.notes.pushNotification(context.Background(), notification{Login: primaryAdminLogin, Title: "2 stalled items", Task: stallsThread, URL: "/factory?task=stalls"}, "Stalled")
	if got := pushedTo(f); len(got) != 0 {
		t.Fatalf("pushed to %v", got)
	}
	if list, _ := s.notes.recent(context.Background(), primaryAdminLogin); len(list) != 0 {
		t.Fatalf("listed %+v", list)
	}
	// the factory checks' critical lines go to Factory main instead, one line each
	raw, _ := os.ReadFile(s.notes.mainInbox)
	if lines := strings.Split(strings.TrimSpace(string(raw)), "\n"); len(lines) != 3 || !strings.Contains(lines[0], `"kind":"critical"`) ||
		!strings.Contains(lines[0], "Watchdog: bu-chat is down") || !strings.Contains(lines[2], "Router check: ") {
		t.Fatalf("Factory main's inbox: %q", raw)
	}
	adminNotify(s, `{"title":"Approve the plan","url":"/factory?card=1762.5","severity":"needs","tag":"1762.5","task":"plan"}`)
	if got := pushedTo(f); !slices.Equal(got, []string{"/admin"}) {
		t.Fatalf("a card pushed to %v", got)
	}
	// a critical alert (a production check failing) still reaches him, as the factory rules require, and not Factory main
	adminNotify(s, `{"title":"cloud.example.com failing","task":"Alerts","severity":"critical"}`)
	if got := pushedTo(f); !slices.Equal(got, []string{"/admin", "/admin"}) {
		t.Fatalf("a critical alert pushed to %v", got)
	}
	if raw, _ := os.ReadFile(s.notes.mainInbox); strings.Contains(string(raw), "Alerts") {
		t.Fatalf("Factory main heard of an alert: %q", raw)
	}
	if list, _ := s.notes.recent(context.Background(), primaryAdminLogin); len(list) != 2 || list[0].Severity != "critical" || list[1].URL != "/factory?card=1762.5" {
		t.Fatalf("listed %+v", list)
	}
}

// A teammate's notifications are as they were: a report is listed for them and pushed to their device.
func TestTeammatesStillHearEverything(t *testing.T) {
	s, f := notifyFixture(t)
	lena := "lena.w@staff.example.com"
	if _, err := s.notes.notify(context.Background(), notification{Login: lena, Severity: "done", Title: "Fixed the export", Task: "export-fix"}); err != nil {
		t.Fatal(err)
	}
	if got := pushedTo(f); !slices.Equal(got, []string{"/lena"}) {
		t.Fatalf("pushed to %v", got)
	}
	if list, _ := s.notes.recent(context.Background(), lena); len(list) != 1 {
		t.Fatalf("listed %+v", list)
	}
}

// A task of Admin's whose step turns deployed (Live on the page) is notified and pushed once, however often it flips.
func TestATaskGoingLiveNotifiesAdminOnce(t *testing.T) {
	s, f := notifyFixture(t)
	st := s.cfg.store
	ctx := context.Background()
	now := time.Now()
	st.clock = func() time.Time { return now }
	if err := st.syncThreads(ctx, liveW); err != nil {
		t.Fatal(err)
	}
	if _, err := st.linkPR(ctx, "a", cloudRepo, 7); err != nil {
		t.Fatal(err)
	}
	if err := st.savePR(ctx, prRow{Repo: cloudRepo, Number: 7, TaskID: "a", State: "merged", Step: "deployed"}); err != nil {
		t.Fatal(err)
	}
	gone := []agent{{Name: "other", State: "working", PID: 1}}
	// an earlier live item about the task, kept before /notify stopped taking live, is not the task's own Live item
	if _, err := s.notes.writer.Exec("INSERT INTO notifications (at, login, task_id, severity, title, url) VALUES ('2026-11-20', 'admin', 'a', 'live', 'Progress', '/factory?task=a')"); err != nil {
		t.Fatal(err)
	}
	// and /notify takes live only as a report
	if w := adminNotify(s, `{"title":"Progress","severity":"live","task":"a","url":"/factory?task=a","body":"Shipped and live"}`); w.Code != 400 {
		t.Fatalf("a direct live notification: %d %s", w.Code, w.Body)
	}
	for range 2 {
		now = now.Add(time.Hour) // the worker has finished
		if err := st.syncThreads(ctx, gone); err != nil {
			t.Fatal(err)
		}
		if err := st.syncThreads(ctx, liveW); err != nil { // resumed: the page shows it building again
			t.Fatal(err)
		}
	}
	if got := pushedTo(f); !slices.Equal(got, []string{"/admin"}) {
		t.Fatalf("pushed to %v", got)
	}
	list, _ := s.notes.recent(ctx, primaryAdminLogin)
	if len(list) != 2 || list[0].Severity != "live" || list[0].Body != wentLiveBody || list[0].URL != "/factory?task=a" {
		t.Fatalf("listed %+v", list)
	}
}

// A change of Admin's running late is the third thing he hears of: listed and pushed.
func TestAdminHearsOfALateChange(t *testing.T) {
	s, f := notifyFixture(t)
	if w := adminNotify(s, `{"title":"plan: your change is 20 min late","url":"/factory?task=plan","severity":"late","tag":"msg_1","task":"plan"}`); w.Code != 200 {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if got := pushedTo(f); !slices.Equal(got, []string{"/admin"}) {
		t.Fatalf("pushed to %v", got)
	}
	if list, _ := s.notes.recent(context.Background(), primaryAdminLogin); len(list) != 1 || list[0].Severity != "late" {
		t.Fatalf("listed %+v", list)
	}
}

// The stall rule's Admin step reaches his Front desk as one inbox line, however often it is retried, and never his devices.
func TestAStallReportGoesToFrontDesk(t *testing.T) {
	s, f := notifyFixture(t)
	st := s.cfg.store
	note := notification{Login: primaryAdminLogin, Task: "t1", Tag: "task:t1@1", Title: "t1 is stalled", Body: "No activity for 30 min", URL: "/factory?task=t1"}
	for range 2 {
		if err := st.stallToFrontDesk(context.Background(), note); err != nil {
			t.Fatal(err)
		}
	}
	var lines []string
	rows, err := st.db.Query("SELECT line FROM messages WHERE desk = ?", primaryAdminLogin)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var line string
		rows.Scan(&line)
		lines = append(lines, line)
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "stall report · t1 · t1 is stalled") || !strings.Contains(lines[0], `"sender":"factory-cards"`) {
		t.Fatalf("Front desk's inbox: %q", lines)
	}
	if got := pushedTo(f); len(got) != 0 {
		t.Fatalf("pushed to %v", got)
	}
}

// A Live notification that could not be kept is tried again on the next read, and only once it is kept does it count as told.
func TestALiveNotificationThatFailsIsRetried(t *testing.T) {
	st, now := deriveStore(t)
	ctx := context.Background()
	var calls int
	st.wentLive = func(context.Context, Task) error {
		calls++
		if calls == 1 {
			return errors.New("database is locked")
		}
		return nil
	}
	if err := st.syncThreads(ctx, liveW); err != nil {
		t.Fatal(err)
	}
	if _, err := st.linkPR(ctx, "a", cloudRepo, 7); err != nil {
		t.Fatal(err)
	}
	if err := st.savePR(ctx, prRow{Repo: cloudRepo, Number: 7, TaskID: "a", State: "merged", Step: "deployed"}); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Hour)
	if err := st.syncThreads(ctx, []agent{{Name: "other", State: "working", PID: 1}}); err != nil {
		t.Fatal(err)
	}
	// the worker resumes before the retry: the task shows building again, and is still told
	for range 2 {
		if err := st.syncThreads(ctx, liveW); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatalf("wentLive called %d times, want a failure and one retry", calls)
	}
}

// The stall rule's Admin step that fails to reach Front desk fails the report, so the stall rule sends it again.
func TestAStallReportThatFailsToReachFrontDeskIsNotCounted(t *testing.T) {
	f := newStallFixture(t)
	f.w.push = func(context.Context, notification) error { return errors.New("database is locked") }
	if f.w.report(context.Background(), notification{Login: primaryAdminLogin, Task: stallsThread, Tag: "issue:m:1", Title: "Factory issue is stalled"}, "body", f.now) {
		t.Fatal("a report whose Front desk line failed counted as sent")
	}
}
