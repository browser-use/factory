package frontdesk

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/alerts"
)

// closedFalse puts a closed alert of title that its investigation found false (or not) at the time given.
func closedFalse(t *testing.T, path, id, title, source string, at time.Time, isFalse bool) {
	t.Helper()
	putAlert(t, path, Alert{ID: id, Key: "k-" + id, Title: title, Source: source, Severity: "critical", RaisedAt: at, ClearedAt: &at,
		Group: id, Investigation: "alert-" + id, Result: "Not a problem: expected sample data", False: isFalse})
}

// The third alert of a class that closed false twice in 7 days starts the class's fix task, not an investigation; the next
// cause of that class joins it while it runs. Release alerts, older verdicts and real findings start investigations as before.
func TestRepeatFalseAlertsStartOneFixTask(t *testing.T) {
	f := newInvestigateFake(t)
	now := time.Now()
	const probe = "Gallery export reported an unapproved drawing: run "
	closedFalse(t, f.Path, "a1", probe+"11111111", "Security watch", now.Add(-6*24*time.Hour), true)
	closedFalse(t, f.Path, "a2", probe+"22222222", "Security watch", now.Add(-time.Hour), true)
	closedFalse(t, f.Path, "old", "Old thing 1", "Monitor", now.Add(-8*24*time.Hour), true)
	closedFalse(t, f.Path, "old2", "Old thing 2", "Monitor", now.Add(-time.Hour), true)
	closedFalse(t, f.Path, "real1", "Real thing 1", "Monitor", now.Add(-time.Hour), false)
	closedFalse(t, f.Path, "real2", "Real thing 2", "Monitor", now.Add(-time.Hour), false)

	raiseAlert(t, f.Path, "k3", probe+"33333333", "Security watch", "c3")
	for _, title := range []string{"Old thing 3", "Real thing 3"} {
		raiseAlert(t, f.Path, "k "+title, title, "Monitor", title)
	}
	if err := f.Investigate(context.Background()); err != nil {
		t.Fatal(err)
	}
	fix := "alert-fix-d5ce2e6490"
	if len(f.started) != 3 || !slices.Contains(f.started, fix) {
		t.Fatalf("started %v, want two investigations and the fix task %s", f.started, fix)
	}
	brief, err := os.ReadFile(filepath.Join(f.BriefDir, "brief-"+fix+".md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Repeat false alert: Security watch: " + probe + "#", "closed false 2 times",
		"Never silence a security-watch class", "alert result --task " + fix} {
		if !strings.Contains(string(brief), want) {
			t.Errorf("brief lacks %q:\n%s", want, brief)
		}
	}
	// a later cause of the class, an hour on, joins the running fix task
	f.Now = func() time.Time { return now.Add(2 * time.Hour) }
	later := Alert{ID: "k4", Key: "k4", Title: probe + "44444444", Source: "Security watch", Severity: "critical", RaisedAt: now.Add(2 * time.Hour), Group: "k4", Review: true}
	putAlert(t, f.Path, later)
	n := len(f.started)
	if err := f.Investigate(context.Background()); err != nil {
		t.Fatal(err)
	}
	all, _ := latestAlerts(context.Background(), f.Path)
	for _, a := range all {
		if a.ID == "k4" && a.Investigation != fix {
			t.Fatalf("later alert's investigation %q, want %s", a.Investigation, fix)
		}
	}
	if slices.Contains(f.started[n:], fix) {
		t.Fatalf("fix task started twice: %v", f.started)
	}
}

func TestFalseResultMarksItsAlerts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	a := raiseAlert(t, path, "k", "Thing", "Monitor", "c")
	if err := updateAlerts(context.Background(), path, func(x Alert) bool { return x.ID == a.ID }, func(x *Alert) { x.Investigation = "inv" }); err != nil {
		t.Fatal(err)
	}
	if err := runAlertCommand(context.Background(), path, []string{"result", "--task", "inv", "--text", "Not a problem: our pentest", "--over", "--false"}, os.Stderr); err != nil {
		t.Fatal(err)
	}
	all, _ := latestAlerts(context.Background(), path)
	if !all[0].False || all[0].ClearedAt == nil {
		t.Fatalf("%+v", all[0])
	}
}

func TestAlertDigestOncePerDayAfterNine(t *testing.T) {
	home, st := alertWiringHomeWithRegistrations(t, nil)
	path := tasksDB(home)
	inbox := filepath.Join(home, ".local", "state", "factory-main", "inbox.jsonl")
	marker := inbox + ".alert-digest"
	at := time.Date(2026, 12, 3, 20, 59, 0, 0, ist)
	c := newAlertChecker(home, "unused.sock", st)
	c.Now = func() time.Time { return at.UTC() }
	closedFalse(t, path, "f1", "Probe run 1", "Security watch", at.Add(-time.Hour), true)
	closedFalse(t, path, "f2", "Probe run 2", "Security watch", at.Add(-2*time.Hour), true)
	closedFalse(t, path, "r1", "Disk full", "Factory VM metrics", at.Add(-time.Hour), false)
	closedFalse(t, path, "y", "Yesterday", "Monitor", at.Add(-25*time.Hour), true)
	if err := os.MkdirAll(filepath.Dir(inbox), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := c.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(inbox); err == nil {
		t.Fatal("digest before 21:00")
	}
	at = at.Add(time.Minute)
	if err := os.Mkdir(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := c.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(inbox); !os.IsNotExist(err) {
		t.Fatalf("inbox exists despite failed marker write: %v", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(inbox, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := c.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("marker survived a failed append: %v", err)
	}
	if err := os.Remove(inbox); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := c.Pass(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := os.ReadFile(inbox)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "3 raised, 0 still open; 1 closed with a finding, 2 closed false (Security watch: Probe run # ×2)") {
		t.Fatalf("digest %q", raw)
	}
	var record map[string]string
	if err := json.Unmarshal([]byte(lines[0]), &record); err != nil || record["kind"] != "alerts-digest" || record["at"] != "2026-12-03T21:00:00+05:30" {
		t.Fatalf("digest record %v: %v", record, err)
	}
	if got := vmFixtureRead(t, marker); got != "2026-12-03" {
		t.Fatalf("digest marker %q", got)
	}
	at = at.Add(24 * time.Hour)
	if err := c.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(inbox)
	if n := strings.Count(string(raw), "\n"); n != 2 {
		t.Fatalf("%d lines on the next day", n)
	}

}

// Two new causes of one repeated class in one pass start its fix task once, and an alert its source raised with a task is
// ruled like any other.
func TestRepeatRuleOneStartPerPass(t *testing.T) {
	f := newInvestigateFake(t)
	f.Tasks = func() (map[string]alerts.TaskState, error) { return map[string]alerts.TaskState{}, nil } // the snapshot knows no task started this pass
	now := time.Now()
	closedFalse(t, f.Path, "a1", "Scheduled check failing: e2e-15 (staging)", "Alerts", now.Add(-time.Hour), true)
	closedFalse(t, f.Path, "a2", "Scheduled check failing: e2e-15 (staging)", "Alerts", now.Add(-time.Hour), true)
	putAlert(t, f.Path, Alert{ID: "n1", Key: "scheduled:e2e-15", Title: "Scheduled check failing: e2e-15 (staging)", Source: "Alerts", Group: "n1", RaisedAt: now, Review: true, Task: "alert-e2e-15"})
	putAlert(t, f.Path, Alert{ID: "n2", Key: "n2", Title: "Scheduled check failing: e2e-15 (staging)", Source: "Alerts", Group: "n2", RaisedAt: now, Review: true})
	if err := f.Investigate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.started) != 1 || !strings.HasPrefix(f.started[0], "alert-fix-") {
		t.Fatalf("started %v, want one fix task", f.started)
	}
}

// A group whose members are of different classes is investigated as before, whatever the lead's history.
func TestRepeatRuleNeedsOneClassPerGroup(t *testing.T) {
	f := newInvestigateFake(t)
	now := time.Now()
	closedFalse(t, f.Path, "a1", "Scheduled check failing: api (staging)", "Alerts", now.Add(-time.Hour), true)
	closedFalse(t, f.Path, "a2", "Scheduled check failing: api (staging)", "Alerts", now.Add(-time.Hour), true)
	putAlert(t, f.Path, Alert{ID: "n1", Key: "n1", Title: "Scheduled check failing: api (staging)", Source: "Alerts", Group: "g", RaisedAt: now, Review: true})
	putAlert(t, f.Path, Alert{ID: "n2", Key: "n2", Title: "Scheduled check failing: e2e-15 (staging)", Source: "Alerts", Group: "g", RaisedAt: now, Review: true})
	if err := f.Investigate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.started) != 1 || f.started[0] != "alert-g" {
		t.Fatalf("started %v, want the group's own investigation", f.started)
	}
}

// A later verdict of a reused task id leaves alerts closed long before alone.
func TestFalseVerdictKeepsOlderAlerts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	old := time.Now().Add(-48 * time.Hour)
	putAlert(t, path, Alert{ID: "old", Key: "old", Title: "t", Source: "s", Severity: "critical", RaisedAt: old, ClearedAt: &old, Investigation: "inv", Result: "Real: disk"})
	putAlert(t, path, Alert{ID: "new", Key: "new", Title: "t", Source: "s", Severity: "critical", RaisedAt: time.Now(), Investigation: "inv", Review: true})
	if err := runAlertResult(context.Background(), path, "inv", "Not a problem", true, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	all, _ := latestAlerts(context.Background(), path)
	for _, a := range all {
		if a.False != (a.ID == "new") {
			t.Fatalf("%s false=%v", a.ID, a.False)
		}
	}
}
