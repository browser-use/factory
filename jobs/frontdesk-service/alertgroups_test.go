package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/alerts"
)

// putAlert writes an alert as it stands, as a test's setup.
func putAlert(t *testing.T, path string, a Alert) {
	t.Helper()
	if err := alerts.With(context.Background(), path, func(_ []Alert, save func(Alert) error) error { return save(a) }); err != nil {
		t.Fatal(err)
	}
}

// alertsJSON is every alert in the database at path, as JSON.
func alertsJSON(path string) ([]byte, error) {
	all, err := latestAlerts(context.Background(), path)
	if err != nil {
		return nil, err
	}
	return json.Marshal(all)
}

func raiseAlert(t *testing.T, path, key, title, source, cause string, extra ...string) Alert {
	t.Helper()
	args := append([]string{"raise", "--key", key, "--title", title, "--source", source, "--cause", cause, "--link", "L=https://example.com"}, extra...)
	if len(extra) == 0 {
		args = append(args, "--review")
	}
	if err := runAlertCommand(context.Background(), path, args, io.Discard); err != nil {
		t.Fatal(err)
	}
	all, err := latestAlerts(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	var out Alert
	for _, a := range all {
		if a.Key == key {
			out = a
		}
	}
	return out
}

func TestAlertsGroupByCause(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	r := "Release watcher"
	route := "/api/sample/v1/chat/completions"
	a := raiseAlert(t, path, "watcher:a", "Error reason new or rising: provider_error "+route, r, "3 in 15 min; release run 1")
	b := raiseAlert(t, path, "watcher:b", "Error reason new or rising: timeout "+route, r, "10 in 15 min; release run 1")
	m := raiseAlert(t, path, "monitor:deepseek", "DeepSeek 502s on LLM chat/completions, about 5% of calls", "Monitor", "upstream 500s")
	inv := raiseAlert(t, path, "watcher:c", "Error reason new or rising: operation_failed /invocations", r, "20 in 15 min; release run 1")
	if b.Group != a.Group || m.Group != a.Group || inv.Group == a.Group {
		t.Fatalf("route: %s %s %s %s", a.Group, b.Group, m.Group, inv.Group)
	}
	s1 := raiseAlert(t, path, "watcher:status-api", "Status-page check failing twice: api", r, "no result from the job; release run 1")
	s2 := raiseAlert(t, path, "watcher:status-e2e", "Status-page check failing twice: e2e-15", r, "no result from the job; release run 1")
	s3 := raiseAlert(t, path, "watcher:status-x", "Status-page check failing twice: billing", r, "a different failure; release run 1")
	if s2.Group != s1.Group || s3.Group == s1.Group {
		t.Fatalf("status: %s %s %s", s1.Group, s2.Group, s3.Group)
	}
	p1 := raiseAlert(t, path, "scheduled:api", "Scheduled check failing: api (prod, eu)", "Alerts", "402")
	p2 := raiseAlert(t, path, "scheduled:rc", "Scheduled check failing: run-creation (prod)", "Alerts", "other")
	st := raiseAlert(t, path, "scheduled:e2e", "Scheduled check failing: e2e-15 (staging)", "Alerts", "composer")
	if p2.Group != p1.Group || st.Group == p1.Group {
		t.Fatalf("scheduled: %s %s %s", p1.Group, p2.Group, st.Group)
	}
	if x := raiseAlert(t, path, "test:x", "[TEST] ignore", "me", "c"); x.Group != "" {
		t.Fatalf("a test alert has group %s", x.Group)
	}
	all, _ := latestAlerts(context.Background(), path)
	rows := alertGroups(all, nil, nil)
	if len(rows) != 7 { // the route, /invocations, two status failures, two environments and the test alert
		t.Fatalf("%d rows: %+v", len(rows), rows)
	}
	titles := map[string]bool{}
	for _, row := range rows {
		titles[row.Title] = true
	}
	for _, want := range []string{"Errors on " + route, "Status-page check failing twice: api, e2e-15", "Scheduled check failing: api (prod, eu), run-creation (prod)"} {
		if !titles[want] {
			t.Errorf("no row %q in %v", want, titles)
		}
	}
	for _, row := range rows {
		if row.ID == a.Group {
			got := row.Alerts
			if got[0].Label != "provider_error" || got[0].Detail != "3 in 15 min · Release watcher" || got[2].Detail != "upstream 500s · Monitor" {
				t.Errorf("members %+v", got)
			}
		}
	}
}

func TestAlertGroupWindowIsAnHour(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	old := raiseAlert(t, path, "k1", "Check: a", "s", "same")
	old.RaisedAt = old.RaisedAt.Add(-61 * time.Minute)
	putAlert(t, path, old)
	if n := raiseAlert(t, path, "k2", "Check: b", "s", "same"); n.Group == old.Group {
		t.Fatal("joined a group older than the window")
	}
}

type investigateFake struct {
	*alerts.Checker
	tasks   map[string]Task
	started []string
	failing bool
}

func newInvestigateFake(t *testing.T) *investigateFake {
	home, st := alertWiringHome(t)
	f := &investigateFake{tasks: map[string]Task{}}
	f.Checker = newAlertChecker(home, "unused.sock", st)
	f.Tasks = func() (map[string]alerts.TaskState, error) { return alertTaskStates(f.tasks), nil }
	f.Start = func(id, _, brief, _, _, _ string) error {
		if f.failing {
			return errors.New("claude missing")
		}
		if _, err := os.Stat(brief); err != nil {
			return err
		}
		f.started = append(f.started, id)
		f.tasks[id] = Task{ID: id, State: "running"}
		return nil
	}
	return f
}

func TestEveryNewCauseStartsAtOnce(t *testing.T) {
	f := newInvestigateFake(t)
	var groups []string
	for i := range 5 {
		a := raiseAlert(t, f.Path, fmt.Sprint("k", i), fmt.Sprint("Thing ", i), "Monitor", "c")
		groups = append(groups, a.Group)
	}
	if err := f.Investigate(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := make([]string, len(groups))
	for index, group := range groups {
		want[index] = "alert-" + group
	}
	if !slices.Equal(f.started, want) {
		t.Fatalf("one pass started %v", f.started)
	}
	all, _ := latestAlerts(context.Background(), f.Path)
	for _, r := range alertGroups(all, f.tasks, nil) {
		if r.Status != "investigating" || strings.Contains(r.Line, "Queued") {
			t.Fatalf("row %+v", r)
		}
	}
}

// An alert filed as a Factory issue links the investigation task it starts or restarts, and leaves a joined live task alone.
func TestAlertIssueLinksTheStartedInvestigation(t *testing.T) {
	for _, test := range []struct {
		state           string
		started, linked bool
	}{{"", true, true}, {"running", false, false}, {"done", true, true}} {
		f := newInvestigateFake(t)
		var linked []string
		start := f.Start
		f.Start = func(id, title, brief, area, about, issue string) error {
			if issue != "" {
				linked = append(linked, id+" "+issue)
			}
			return start(id, title, brief, area, about, issue)
		}
		if test.state != "" {
			f.tasks["alert-job"] = Task{ID: "alert-job", State: test.state, Updated: time.Now().Add(-48 * time.Hour)}
		}
		raiseAlert(t, f.Path, "scheduled:job", "Scheduled check failing: job", "Alerts", "c", "--review", "--task", "alert-job", "--issue", "m:9")
		if err := f.Investigate(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(f.started) == 1 != test.started || slices.Equal(linked, []string{"alert-job m:9"}) != test.linked {
			t.Fatalf("%+v: started %v, linked %v", test, f.started, linked)
		}
	}
}

func TestAMemoryHoldIsShownAndToldToFactoryMainOnce(t *testing.T) {
	f := newInvestigateFake(t)
	var told []string
	f.TellMain = func(line []byte) error { told = append(told, string(line)); return nil }
	held := errors.New("held for memory: 3.1 GB available")
	f.Hold = func() error { return held }
	first := raiseAlert(t, f.Path, "k1", "Thing 1", "Monitor", "c")
	raiseAlert(t, f.Path, "k2", "Thing 2", "Monitor", "c")
	for range 2 {
		if err := f.Investigate(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	all, _ := latestAlerts(context.Background(), f.Path)
	for _, r := range alertGroups(all, f.tasks, nil) {
		if r.Status != "starting" || r.Line != "Waiting for memory on the factory VM" {
			t.Fatalf("row %+v", r)
		}
	}
	if len(f.started) != 0 || len(told) != 1 || !strings.Contains(told[0], `"kind":"alerts-held"`) ||
		!strings.Contains(told[0], "Thing 1 (held for memory: 3.1 GB available); Thing 2") {
		t.Fatalf("started %v, told %q", f.started, told)
	}
	// an alert that joins a held group, naming a task, is not told again
	joined := Alert{ID: "k1b", Key: "k1b", Title: "Thing 1 again", Source: "Monitor", Severity: "critical", RaisedAt: time.Now(), Group: first.Group, Task: "named", Review: true}
	putAlert(t, f.Path, joined)
	if err := f.Investigate(context.Background()); err != nil || len(told) != 1 {
		t.Fatalf("joined %+v: told %q, %v", joined, told, err)
	}
	// a notice that could not be written is tried again on the next pass, and the row says why meanwhile
	f.TellMain = func([]byte) error { return errors.New("inbox unavailable") }
	other := raiseAlert(t, f.Path, "k3", "Other 3", "Other", "c3")
	if err := f.Investigate(context.Background()); err == nil {
		t.Fatal("a failed notice was not reported")
	}
	all, _ = latestAlerts(context.Background(), f.Path)
	for _, r := range alertGroups(all, f.tasks, nil) {
		if r.ID == other.Group && r.Line != "Waiting for memory on the factory VM" {
			t.Fatalf("row while the notice fails: %+v", r)
		}
	}
	f.TellMain = func(line []byte) error { told = append(told, string(line)); return nil }
	if err := f.Investigate(context.Background()); err != nil || len(told) != 2 || !strings.Contains(told[1], "Other 3") || strings.Contains(told[1], "Thing") {
		t.Fatalf("retry: told %q, %v", told, err)
	}
	f.Hold = func() error { return nil }
	if err := f.Investigate(context.Background()); err != nil {
		t.Fatal(err)
	}
	all, _ = latestAlerts(context.Background(), f.Path)
	if len(f.started) != 3 || all[0].StartError != "" || len(told) != 2 {
		t.Fatalf("after the hold: started %v, %+v, told %q", f.started, all[0], told)
	}
	// the start's own memory check refusing it is a hold too, told to Factory main
	f.Start = func(string, string, string, string, string, string) error {
		return errors.New("held for memory: 3.0 GB available; nothing was started, try again in a few minutes")
	}
	raiseAlert(t, f.Path, "k4", "Late 4", "Late", "c4")
	if err := f.Investigate(context.Background()); err != nil || len(told) != 3 || !strings.Contains(told[2], "Late 4") {
		t.Fatalf("start refused for memory: told %q, %v", told, err)
	}
}

func TestFactoryOffStartsNoInvestigationAndAFailedStartRetries(t *testing.T) {
	f := newInvestigateFake(t)
	a := raiseAlert(t, f.Path, "k", "Thing", "Monitor", "c")
	f.Off = func() bool { return true }
	f.Investigate(context.Background())
	if len(f.started) != 0 {
		t.Fatalf("started %v while off", f.started)
	}
	f.Off = func() bool { return false }
	f.failing = true
	f.Investigate(context.Background())
	all, _ := latestAlerts(context.Background(), f.Path)
	if all[0].Investigation != "" || all[0].StartError == "" {
		t.Fatalf("%+v", all[0])
	}
	if rows := alertGroups(all, f.tasks, nil); rows[0].Line != "Could not start, trying again" {
		t.Fatalf("%+v", rows)
	}
	f.failing = false
	f.Investigate(context.Background())
	if len(f.started) != 1 || f.started[0] != "alert-"+a.Group {
		t.Fatalf("started %v", f.started)
	}
	f.Investigate(context.Background())
	if len(f.started) != 1 {
		t.Fatalf("started again: %v", f.started)
	}
}

func TestInvestigationUsesTheSourcesBriefAndEndsWithTheResultCommand(t *testing.T) {
	f := newInvestigateFake(t)
	own := filepath.Join(t.TempDir(), "own.md")
	os.WriteFile(own, []byte("the rollback rules"), 0o644)
	raiseAlert(t, f.Path, "watcher:r", "Release thing", "Release watcher", "c", "--review", "--task", "watch-alert-7-r", "--brief", own)
	f.Investigate(context.Background())
	raw, err := os.ReadFile(filepath.Join(f.BriefDir, "brief-watch-alert-7-r.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("the rollback rules")) || !bytes.Contains(raw, []byte("alert result --task watch-alert-7-r")) || !bytes.Contains(raw, []byte("Release thing")) {
		t.Fatalf("brief: %s", raw)
	}
}

func TestATaskAlreadyOnTheJobIsJoinedNotStartedAgain(t *testing.T) {
	f := newInvestigateFake(t)
	f.tasks["alert-api"] = Task{ID: "alert-api", State: "running"}
	raiseAlert(t, f.Path, "scheduled:api", "Scheduled check failing: api (prod)", "Alerts", "c", "--review", "--task", "alert-api")
	f.Investigate(context.Background())
	all, _ := latestAlerts(context.Background(), f.Path)
	if len(f.started) != 0 || all[0].Investigation != "alert-api" {
		t.Fatalf("started %v, %+v", f.started, all[0])
	}
}

func TestRowStatusIsWorkedOutFromTheTaskAndItsCard(t *testing.T) {
	f := newInvestigateFake(t)
	raiseAlert(t, f.Path, "k", "Thing", "Monitor", "c")
	f.Investigate(context.Background())
	id := f.started[0]
	all, _ := latestAlerts(context.Background(), f.Path)
	row := func(cards map[string]Approval) AlertGroup {
		all, _ = latestAlerts(context.Background(), f.Path)
		return alertGroups(all, f.tasks, cards)[0]
	}
	if r := row(nil); r.Status != "investigating" || r.Line != "Investigating" || r.Task != id {
		t.Fatalf("%+v", r)
	}
	if r := row(map[string]Approval{id: {ID: "123.4", Title: "Switch to the sample renderer?"}}); r.Status != "waiting" || r.Line != "Waiting on you: Switch to the sample renderer?" || r.Card != "123.4" {
		t.Fatalf("%+v", r)
	}
	f.tasks[id] = Task{ID: id, State: "stopped"}
	if r := row(nil); r.Status != "finished" || r.Line != "Investigation finished" {
		t.Fatalf("%+v", r)
	}
	if err := runAlertCommand(context.Background(), f.Path, []string{"result", "--task", id, "--text", "Not a regression: sample renderer unavailable"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if r := row(nil); r.Line != "Not a regression: sample renderer unavailable" || r.Status != "finished" {
		t.Fatalf("%+v", r)
	}
}

func TestFoldMovesTheWholeGroupAndShowsCovered(t *testing.T) {
	f := newInvestigateFake(t)
	raiseAlert(t, f.Path, "k1", "One", "Monitor", "c")
	f.Investigate(context.Background())
	two := raiseAlert(t, f.Path, "k2", "Two", "Monitor", "c")
	if err := runAlertCommand(context.Background(), f.Path, []string{"fold", "--id", two.ID, "--task", f.started[0]}, io.Discard); err != nil {
		t.Fatal(err)
	}
	f.Investigate(context.Background())
	all, _ := latestAlerts(context.Background(), f.Path)
	rows := alertGroups(all, f.tasks, nil)
	if len(f.started) != 1 || len(rows) != 1 || len(rows[0].Alerts) != 2 || !strings.HasPrefix(rows[0].Alerts[1].Detail, "Covered by") {
		t.Fatalf("started %v rows %+v", f.started, rows)
	}
}

func TestCloseClosesTheRowAndAClosedCheckStaysClosedUntilItPasses(t *testing.T) {
	h, cfg := fixture(t)
	os.MkdirAll(filepath.Dir(cfg.alertsPath), 0o700)
	a := raiseAlert(t, cfg.alertsPath, "watcher:a", "Check: a", "Release watcher", "same", "--check", "false")
	b := raiseAlert(t, cfg.alertsPath, "watcher:b", "Check: b", "Release watcher", "same", "--check", "false")
	if a.Group != b.Group {
		t.Fatal("not one group")
	}
	if w := do(h, "POST", "/alerts/"+b.ID+"/dismiss", bearer, `{"by":"admin"}`); w.Code != 404 {
		t.Fatalf("dismiss = %d", w.Code)
	}
	if w := do(h, "POST", "/alerts/"+b.ID+"/close", bearer, `{"by":"admin"}`); w.Code != 200 {
		t.Fatalf("close = %d %s", w.Code, w.Body)
	}
	all, _ := latestAlerts(context.Background(), cfg.alertsPath)
	if len(openAlerts(all)) != 0 || all[0].ClosedReason != "Closed by admin, not verified" {
		t.Fatalf("%+v", all)
	}
	// the watcher raises it again on its next pass: nothing happens
	var out bytes.Buffer
	raise := []string{"raise", "--key", "watcher:a", "--title", "Check: a", "--source", "Release watcher", "--cause", "same", "--link", "L=https://example.com", "--check", "false"}
	if err := runAlertCommand(context.Background(), cfg.alertsPath, raise, &out); err != nil {
		t.Fatal(err)
	}
	if all, _ = latestAlerts(context.Background(), cfg.alertsPath); len(openAlerts(all)) != 0 || !strings.Contains(out.String(), "stays closed") {
		t.Fatalf("reopened: %+v %s", all, out.String())
	}
	// while the check fails it stays held; once it passes, the next crossing is a new alert
	c := &alerts.Checker{CheckerConfig: alerts.CheckerConfig{Policy: alertPolicy, Command: alertCommandPath, FindingExample: "Not a regression: sample renderer unavailable", Brief: genericAlertBrief, Hold: sessionHold, Path: cfg.alertsPath, Now: time.Now, RunCheck: runShellCheck}}
	if err := c.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	runAlertCommand(context.Background(), cfg.alertsPath, raise, io.Discard)
	if all, _ = latestAlerts(context.Background(), cfg.alertsPath); len(openAlerts(all)) != 0 {
		t.Fatal("reopened while the check still fails")
	}
	updateAlerts(context.Background(), cfg.alertsPath, func(a Alert) bool { return a.Key == "watcher:a" }, func(a *Alert) { a.Check = "true" })
	if err := c.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	runAlertCommand(context.Background(), cfg.alertsPath, raise, io.Discard)
	if all, _ = latestAlerts(context.Background(), cfg.alertsPath); len(openAlerts(all)) != 1 || openAlerts(all)[0].ID == a.ID {
		t.Fatalf("not raised anew: %+v", openAlerts(all))
	}
}

func TestReviewsRunPerGroup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	raiseAlert(t, path, "a", "Check: a", "s", "same")
	raiseAlert(t, path, "b", "Check: b", "s", "same")
	raiseAlert(t, path, "c", "Other", "s", "x")
	sessions, reviewed := make(chan int, 3), 0
	c := &alerts.Checker{CheckerConfig: alerts.CheckerConfig{Policy: alertPolicy, Command: alertCommandPath, FindingExample: "Not a regression: sample renderer unavailable", Brief: genericAlertBrief, Hold: sessionHold, Path: path, Now: time.Now, StartCheck: func(as []Alert, done func(error)) error {
		defer done(nil)
		sessions <- len(as)
		return nil
	}}}
	if err := c.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	close(sessions)
	n := 0
	for s := range sessions {
		n++
		reviewed += s
	}
	if n != 2 || reviewed != 3 {
		t.Fatalf("%d sessions for %d alerts", n, reviewed)
	}
}

func TestAClosedReviewAlertStaysClosedWhileItsSourceKeepsRaisingIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	a := raiseAlert(t, path, "monitor:x", "Thing", "Monitor", "c")
	now := time.Now()
	a.ClearedAt, a.ClosedBy = &now, "admin"
	putAlert(t, path, a)
	if again := raiseAlert(t, path, "monitor:x", "Thing", "Monitor", "c2"); again.ClearedAt == nil {
		t.Fatal("reopened at once")
	}
	all, _ := latestAlerts(context.Background(), path)
	held := all[0]
	old := now.Add(-61 * time.Minute)
	held.RaisedAgain = &old
	putAlert(t, path, held)
	if fresh := raiseAlert(t, path, "monitor:x", "Thing", "Monitor", "c3"); fresh.ClearedAt != nil || fresh.ID == a.ID {
		t.Fatalf("not new after an hour's gap: %+v", fresh)
	}
}

func TestAnOldFinishedTaskIsNotJoined(t *testing.T) {
	f := newInvestigateFake(t)
	f.tasks["alert-api"] = Task{ID: "alert-api", State: "stopped", Updated: time.Now().Add(-25 * time.Hour)}
	raiseAlert(t, f.Path, "scheduled:api", "Scheduled check failing: api (prod)", "Alerts", "c", "--review", "--task", "alert-api")
	f.Investigate(context.Background())
	if len(f.started) != 1 || f.started[0] != "alert-api" {
		t.Fatalf("started %v", f.started)
	}
}

// A finished investigation makes its review-only alerts due for review at once, and the review reads its finding.
func TestAnInvestigationFindingIsReviewedAtOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	a := raiseChecked(t, path, "--review")
	if err := updateAlerts(context.Background(), path, func(x Alert) bool { return x.ID == a.ID }, func(x *Alert) { x.Investigation = "inv" }); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, ist)
	var briefs []string
	c := &alerts.Checker{CheckerConfig: alerts.CheckerConfig{Policy: alertPolicy, Command: alertCommandPath, FindingExample: "Not a regression: sample renderer unavailable", Brief: genericAlertBrief, Hold: sessionHold, Path: path, Now: func() time.Time { return now }, StartCheck: func(as []Alert, done func(error)) error {
		defer done(nil)
		briefs = append(briefs, alertReviewBrief(as))
		return nil
	}}}
	c.Pass(context.Background())
	now = now.Add(5 * time.Minute)
	if err := runAlertResult(context.Background(), path, "inv", "Not an incident: probe blocked", false, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	c.Pass(context.Background())
	if len(briefs) != 2 {
		t.Fatalf("%d reviews; the finding must start one at once", len(briefs))
	}
	if !strings.Contains(briefs[1], "Not an incident: probe blocked") {
		t.Fatalf("the review brief lacks the finding:\n%s", briefs[1])
	}
	now = now.Add(5 * time.Minute)
	c.Pass(context.Background())
	if len(briefs) != 2 {
		t.Fatalf("%d reviews; the same finding must not start another", len(briefs))
	}
}

// A finding written while a review is starting leaves the next review due: that review never saw it.
func TestAFindingWrittenDuringAReviewStartIsReviewedNext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	a := raiseChecked(t, path, "--review")
	if err := updateAlerts(context.Background(), path, func(x Alert) bool { return x.ID == a.ID }, func(x *Alert) { x.Investigation = "inv" }); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, ist)
	var briefs []string
	c := &alerts.Checker{CheckerConfig: alerts.CheckerConfig{Policy: alertPolicy, Command: alertCommandPath, FindingExample: "Not a regression: sample renderer unavailable", Brief: genericAlertBrief, Hold: sessionHold, Path: path, Now: func() time.Time { return now }, StartCheck: func(as []Alert, done func(error)) error {
		defer done(nil)
		briefs = append(briefs, alertReviewBrief(as))
		if len(briefs) == 1 {
			return runAlertResult(context.Background(), path, "inv", "Not an incident: probe blocked", false, false, time.Now())
		}
		return nil
	}}}
	c.Pass(context.Background())
	now = now.Add(time.Minute)
	c.Pass(context.Background())
	if len(briefs) != 2 || !strings.Contains(briefs[1], "Not an incident: probe blocked") {
		t.Fatalf("%d reviews; the finding must be reviewed on the next pass: %q", len(briefs), briefs)
	}
}

// An alert folded into a finished investigation takes its finding, and its review is due at once too.
func TestAnAlertFoldedIntoAFindingIsReviewedAtOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	a := raiseChecked(t, path, "--review")
	if err := runAlertCommand(context.Background(), path, []string{"raise", "--key", "k2", "--title", "Other cause", "--source", "s", "--cause", "c2", "--link", "L=https://example.com", "--review"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	all, _ := latestAlerts(context.Background(), path)
	b := all[1]
	if alertGroupID(b) == alertGroupID(a) {
		t.Fatal("the second alert must start a group of its own")
	}
	if err := updateAlerts(context.Background(), path, func(x Alert) bool { return x.ID == a.ID }, func(x *Alert) { x.Investigation = "inv" }); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, ist)
	var mu sync.Mutex // its two groups start their reviews at once
	var briefs []string
	c := &alerts.Checker{CheckerConfig: alerts.CheckerConfig{Policy: alertPolicy, Command: alertCommandPath, FindingExample: "Not a regression: sample renderer unavailable", Brief: genericAlertBrief, Hold: sessionHold, Path: path, Now: func() time.Time { return now }, StartCheck: func(as []Alert, done func(error)) error {
		defer done(nil)
		mu.Lock()
		defer mu.Unlock()
		briefs = append(briefs, alertReviewBrief(as))
		return nil
	}}}
	c.Pass(context.Background())
	if err := runAlertResult(context.Background(), path, "inv", "Not an incident: probe blocked", false, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	c.Pass(context.Background())
	n := len(briefs)
	if err := runAlertFold(context.Background(), path, b.ID, "inv"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	c.Pass(context.Background())
	if len(briefs) != n+1 || !strings.Contains(briefs[n], b.ID) || !strings.Contains(briefs[n], "Not an incident: probe blocked") {
		t.Fatalf("the folded alert was not reviewed with the finding: %d -> %d %q", n, len(briefs), briefs)
	}
}

var updateAlerts = alerts.Update
var runAlertResult = alerts.Result

var runAlertFold = alerts.Fold
