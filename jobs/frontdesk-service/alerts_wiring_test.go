package frontdesk

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/alerts"
)

func TestAlertRegistration(t *testing.T) {
	home, st := alertWiringHome(t)
	commands := []string{"alert", "alert-check", "alert-brief"}
	want := factory.Plugin{Name: "plugins/alerts", Version: "1", Commands: commands}
	binding := alertCommands(home, tasksDB(home))
	if !reflect.DeepEqual(binding.descriptor, want) || binding.command == nil || binding.route != nil || binding.run != nil {
		t.Fatalf("commands: %+v", binding.descriptor)
	}
	s := &server{cfg: config{store: st, alertsPath: tasksDB(home)}}
	want.Commands, want.Routes = nil, []string{"GET /alerts", "POST /alerts/{id}/{action}"}
	routes := s.alertRoutes()
	if len(routes) != 1 || !reflect.DeepEqual(routes[0].descriptor, want) || routes[0].route == nil || routes[0].run != nil || routes[0].command != nil {
		t.Fatalf("routes: %+v", routes)
	}
	want.Routes, want.Ticks = nil, []string{"shell", "check"}
	background := alertBackground(newShellWatch(home), newAlertChecker(home, "unused.sock", st))
	if len(background) != 1 || !reflect.DeepEqual(background[0].descriptor, want) || background[0].run == nil || background[0].route != nil || background[0].command != nil {
		t.Fatalf("ticks: %+v", background)
	}
}

func TestAlertRegistrationRunsShellAndCheckerInTheirOwnSlots(t *testing.T) {
	home, st := alertWiringHome(t)
	shell := newShellWatch(home)
	shell.Proc = t.TempDir()
	shell.Histories = nil
	journal := make(chan struct{}, 1)
	shell.Journal = func(context.Context, time.Time) ([]byte, error) {
		journal <- struct{}{}
		return nil, nil
	}
	checker := newAlertChecker(home, "unused.sock", st)
	checker.Off = func() bool { return true }
	check := make(chan struct{}, 1)
	checker.RunCheck = func(context.Context, string) (int, string) {
		check <- struct{}{}
		return 1, ""
	}
	raiseAlert(t, tasksDB(home), "test:checked", "Check me", "source", "cause", "--check", "fixture check")
	runs := alertBackground(shell, checker).loops()
	for _, tc := range []struct {
		name string
		run  func(context.Context)
		saw  <-chan struct{}
	}{
		{"shell", runs[0], journal},
		{"check", runs[1], check},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { defer close(done); tc.run(ctx) }()
			defer func() { cancel(); <-done }()
			select {
			case <-tc.saw:
			case <-done:
				t.Fatal("loop returned before its first pass")
			case <-time.After(2 * time.Second):
				t.Fatal("loop did not run its first pass")
			}
		})
	}
}

func TestAlertRegisteredCommandsWriteBytesAndReturnExitCodes(t *testing.T) {
	home, _ := alertWiringHome(t)
	path := tasksDB(home)
	alert := raiseAlert(t, path, "test:fixture", "Fixture", "source", "cause")
	vmFixtureWrite(t, filepath.Join(home, "bin", "claude"), "#!/bin/sh\nprintf '[]\\n'\n", 0o700)
	command := builtinPlugins(DefaultPlugins(), home, path).commands()
	file := filepath.Join(home, "fresh")
	vmFixtureWrite(t, file, "", 0o600)
	vmFixtureWrite(t, filepath.Join(home, "last-ok"), "", 0o600)
	vmFixtureWrite(t, filepath.Join(home, ".local/state/alerts/inbox.jsonl"), "{\"job\":\"fixture\",\"event\":\"recovered\"}\n", 0o600)
	for _, tc := range []struct {
		name   string
		args   []string
		code   int
		out    string
		stderr string
	}{
		{"alert", []string{"list"}, 0, "Alert " + alert.ID + ": Fixture\n  Raised " + alert.RaisedAt.In(ist).Format("2 Jan 15:04 IST") + " by source.\n  Cause: cause\n  L: https://example.com\n", ""},
		{"alert", []string{"clear"}, 1, "", "alerts close only when verified: there is no clear. Raise with --check and it closes when the check passes, or with --review and a review session decides\n"},
		{"alert-check", []string{"fresh", file, "60"}, 0, "", ""},
		{"alert-check", []string{"fresh", file + ".absent", "60"}, 1, "", ""},
		{"alert-check", []string{"fresh", file, "bad"}, 2, "", "strconv.Atoi: parsing \"bad\": invalid syntax\n"},
		{"alert-check", []string{"backup-ok", home}, 0, "", ""},
		{"alert-check", []string{"scheduled", "fixture"}, 0, "", ""},
		{"alert-check", []string{"factory-vm", "invalid", "fixture"}, 2, "", "no factory limit \"invalid\"\n"},
		{"alert-brief", []string{"--job", "fixture", "--recovered"}, 0, "none\n", ""},
	} {
		t.Run(tc.name+"/"+strings.Join(tc.args, " "), func(t *testing.T) {
			var out, stderr bytes.Buffer
			code := command[tc.name](tc.args, commandOutput(&out, &stderr))
			if code != tc.code || out.String() != tc.out || stderr.String() != tc.stderr {
				t.Fatalf("got (%d, %q, %q), want (%d, %q, %q)", code, &out, &stderr, tc.code, tc.out, tc.stderr)
			}
		})
	}
	for _, tc := range []struct {
		name string
		args []string
		code int
	}{
		{"alert", []string{"list"}, 0},
		{"alert-brief", []string{"--job", "fixture", "--recovered"}, 0},
		{"alert-check", []string{"fresh", file, "bad"}, 2},
	} {
		writes := 0
		code := command[tc.name](tc.args, func(factory.CommandOutput) (int, error) {
			writes++
			return 0, errors.New("broken output")
		})
		if code != tc.code || writes != 1 {
			t.Fatalf("%s with failed writer: code=%d, writes=%d", tc.name, code, writes)
		}
	}
}

func TestAlertWiringRoutesKeepAuthAndGroupWithTheStoreCard(t *testing.T) {
	h, cfg := fixture(t)
	const taskID = "investigation"
	if err := cfg.store.update(t.Context(), taskID, func(task *Task) { task.Title = "Fixture task" }, nil, ""); err != nil {
		t.Fatal(err)
	}
	alert := raiseAlert(t, cfg.alertsPath, "group:fixture", "Fixture", "fixture", "cause")
	if err := alerts.SetInvestigation(t.Context(), cfg.alertsPath, alert.Group, taskID, ""); err != nil {
		t.Fatal(err)
	}
	if w := do(h, "GET", "/alerts", "", ""); w.Code != 401 {
		t.Fatalf("unauthenticated alert list: %d %q", w.Code, w.Body)
	}
	if w := do(h, "GET", "/alerts", bearer, ""); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"line":"Investigating"`)) {
		t.Fatalf("investigation without a card: %d %q", w.Code, w.Body)
	}
	const card = "123.456"
	raw := `{"ts":"123.456","task":"investigation","note":"Investigate <detail>","at":1793840000}`
	if err := cfg.store.recordCard(t.Context(), card, cardWrite{Action: "posted", Task: taskID, Kind: "approval", Post: raw}, time.Now()); err != nil {
		t.Fatal(err)
	}
	w := do(h, "GET", "/alerts", bearer, "")
	var page alerts.Alerts
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" || !bytes.Contains(w.Body.Bytes(), []byte("Waiting on you: Investigate <detail>")) ||
		json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Alerts) != 1 || len(page.Groups) != 1 || page.Groups[0].Card != card || page.Groups[0].Task != taskID {
		t.Fatalf("alert list: %d %q", w.Code, w.Body)
	}
	raw = `{"ts":"123.457","task":"investigation","title":"Latest question","note":"Older wording","at":1793840001}`
	if err := cfg.store.recordCard(t.Context(), "123.457", cardWrite{Action: "posted", Task: taskID, Title: "Latest question", Kind: "approval", Post: raw}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if w := do(h, "GET", "/alerts", bearer, ""); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"line":"Waiting on you: Latest question","task":"investigation","card":"123.457"`)) {
		t.Fatalf("newest card: %d %q", w.Code, w.Body)
	}
	for _, tc := range []struct {
		action string
		body   string
		code   int
		want   string
	}{
		{"dismiss", `{"by":"admin"}`, 404, "{\"error\":\"no such action\"}\n"},
		{"close", `{"by":"a/b"}`, 400, "{\"error\":\"body must be {\\\"by\\\": login}\"}\n"},
		{"close", `{"by":"nonmember"}`, 403, "{\"error\":\"this sender cannot close an alert\"}\n"},
	} {
		w := do(h, "POST", "/alerts/"+alert.ID+"/"+tc.action, bearer, tc.body)
		if w.Code != tc.code || w.Body.String() != tc.want {
			t.Errorf("%s %s: got (%d, %q), want (%d, %q)", tc.action, tc.body, w.Code, w.Body, tc.code, tc.want)
		}
	}
}

func TestAlertHostReadsKeepLegacyDismissalAndStableOrder(t *testing.T) {
	home, _ := alertWiringHome(t)
	path := tasksDB(home)
	now := time.Date(2026, time.December, 4, 12, 30, 0, 0, time.UTC)
	for _, row := range []Alert{
		{ID: "legacy", Key: "dismissed", RaisedAt: now, DismissedAt: &now},
		{ID: "checked", Key: "still-checking", Source: "fixture", Check: "false", RaisedAt: now, DismissedAt: &now},
		{ID: "closed", Key: "closed", RaisedAt: now, ClearedAt: &now},
		{ID: "review", Key: "still-reviewing", Source: "fixture", Review: true, RaisedAt: now, DismissedAt: &now},
	} {
		putAlert(t, path, row)
	}
	host := pluginHost{path: path}
	open, err := host.ListOpenAlerts(t.Context())
	if err != nil || !reflect.DeepEqual(open, []factory.OpenAlert{
		{ID: "checked", Key: "still-checking", Source: "fixture"}, {ID: "review", Key: "still-reviewing", Source: "fixture"},
	}) {
		t.Fatalf("open=%+v, err=%v", open, err)
	}
	states, err := host.ListAlertStates(t.Context())
	if err != nil || !reflect.DeepEqual(states, []factory.AlertState{
		{Key: "dismissed", RaisedAt: now}, {Key: "still-checking", RaisedAt: now, Open: true},
		{Key: "closed", RaisedAt: now}, {Key: "still-reviewing", RaisedAt: now, Open: true},
	}) {
		t.Fatalf("states=%+v, err=%v", states, err)
	}
}

func TestAlertHostReadsTaskLifecycleFacts(t *testing.T) {
	_, st := alertWiringHome(t)
	stamp := time.Date(2026, time.December, 4, 12, 30, 0, 0, time.UTC)
	st.clock = func() time.Time { return stamp }
	for _, id := range []string{"blocked", "waiting", "working"} {
		if err := st.update(t.Context(), id, func(task *Task) { task.Title, task.Session = id, id }, nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	st.cards = func() (map[string]bool, error) { return map[string]bool{"blocked": true}, nil }
	if _, err := st.loadLiveFacts(t.Context(), []agent{{Name: "waiting", PID: 1, State: "working", Status: "idle"}, {Name: "working", PID: 1, State: "working", Status: "busy"}}); err != nil {
		t.Fatal(err)
	}
	tasks, err := alerts.TasksByID(t.Context(), pluginHost{store: st})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []factory.TaskSummary{
		{ID: "blocked", Session: "blocked", Blocked: true, WaitingForReply: true, UpdatedAt: stamp},
		{ID: "waiting", Session: "waiting", Running: true, WaitingForReply: true, UpdatedAt: stamp},
		{ID: "working", Session: "working", Running: true, UpdatedAt: stamp},
	} {
		got := tasks[want.ID]
		if !got.UpdatedAt.Equal(stamp) {
			t.Errorf("%s: last update = %s", want.ID, got.UpdatedAt)
		}
		got.UpdatedAt = got.UpdatedAt.UTC()
		if got != want {
			t.Errorf("got %+v, want %+v", got, want)
		}
	}
}

func TestAlertSelectionTakesStoreWriteLockAndReleasesItBeforeRaise(t *testing.T) {
	home, _ := alertWiringHome(t)
	path := tasksDB(home)
	probe, err := sql.Open("sqlite", "file:"+path+"?_txlock=immediate&_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	var chooseCalls int
	raised := raiseChosen(t.Context(), path, "fixture", func(all []Alert) string {
		chooseCalls++
		tx, err := probe.BeginTx(t.Context(), nil)
		if err == nil {
			_ = tx.Rollback()
			t.Error("another writer obtained the lock during selection")
		} else if !strings.Contains(err.Error(), "SQLITE_BUSY") {
			t.Errorf("unexpected writer error: %v", err)
		}
		if len(all) != 0 {
			t.Errorf("selection read unexpected rows: %+v", all)
		}
		return "test:under-write-lock"
	}, "Test", "cause", "Findings=https://example.test")
	rows, err := latestAlerts(t.Context(), path)
	if !raised || chooseCalls != 1 || err != nil || len(rows) != 1 || rows[0].Key != "test:under-write-lock" {
		t.Fatalf("raised=%t selections=%d rows=%+v err=%v", raised, chooseCalls, rows, err)
	}
}

func TestAlertWiringReviewSerializesHoldAndStart(t *testing.T) {
	home, st := alertWiringHome(t)
	checker := newAlertChecker(home, "unused.sock", st)
	oldHold := sessionHold
	t.Cleanup(func() { sessionHold = oldHold })
	entered := make(chan struct{})
	leave := make(chan struct{})
	sessionHold = func() error {
		entered <- struct{}{}
		<-leave
		return errMemoryHeld
	}
	starts := make(chan error, 2)
	callbacks := make(chan error, 2)
	start := func(id string) {
		starts <- checker.StartCheck([]Alert{{ID: id}}, func(err error) { callbacks <- err })
	}
	go start("first")
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first review did not check the hold")
	}
	go start("second")
	select {
	case <-entered:
		close(leave)
		<-starts
		<-starts
		t.Fatal("second review checked the hold before the first start released it")
	case <-time.After(50 * time.Millisecond):
	}
	close(leave)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("second review did not check the hold")
	}
	for range 2 {
		if err := <-starts; !errors.Is(err, errMemoryHeld) {
			t.Fatalf("held review was accepted: %v", err)
		}
	}
	if len(callbacks) != 0 {
		t.Fatal("start refusal delivered a completion callback")
	}
}

func TestAlertWiringInvestigationConfigWithRealStore(t *testing.T) {
	home, st := alertWiringHome(t)
	notes := filepath.Join(home, "factory-notes")
	if err := os.Remove(notes); err != nil {
		t.Fatal(err)
	}
	path := tasksDB(home)
	if err := st.update(t.Context(), "already-working", func(task *Task) { task.Title = "Running" }, nil, ""); err != nil {
		t.Fatal(err)
	}
	checker := newAlertChecker(home, "unused.sock", st)
	if err := checker.Start("fixture", "Fixture", filepath.Join(home, "missing.md"), "", "", ""); err == nil || !strings.HasSuffix(err.Error(), ": not a readable file") {
		t.Fatalf("investigation start did not validate its brief: %v", err)
	}
	oldHold := sessionHold
	t.Cleanup(func() { sessionHold = oldHold })
	sessionHold = func() error { return errMemoryHeld }
	raiseAlert(t, path, "local:existing", "Join this one", "fixture", "cause", "--review", "--task", "already-working")
	raiseAlert(t, path, "local:release", "Check release", "operator", "cause", "--review", "--task", "new-release")
	var starts []string
	checker.Start = func(id, title, brief, area, about, _ string) error {
		starts = append(starts, id, title, brief, area)
		return st.update(t.Context(), id, func(task *Task) { task.Title = title }, nil, "")
	}
	if err := checker.Investigate(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err := latestAlerts(t.Context(), path)
	if err != nil || len(rows) != 2 || rows[0].Investigation != "already-working" || rows[1].Investigation != "" || len(starts) != 0 {
		t.Fatalf("held pass: rows=%+v starts=%v err=%v", rows, starts, err)
	}
	sessionHold = func() error { return nil }
	if err := checker.Investigate(t.Context()); err != nil {
		t.Fatal(err)
	}
	brief := filepath.Join(notes, "brief-new-release.md")
	if want := []string{"new-release", "Investigate: Check release", brief, ""}; !reflect.DeepEqual(starts, want) {
		t.Fatalf("starts=%v, want %v", starts, want)
	}
	if info, err := os.Stat(notes); err != nil {
		t.Fatal(err)
	} else if info.Mode().Perm() != 0o700 {
		t.Fatalf("notes permissions = %o, want 700", info.Mode().Perm())
	}
	for _, want := range []string{"# Alert: Check release", "Not a regression: sample renderer unavailable", "Factory main hears of it only in the daily digest", "`~/.local/bin/frontdesk-service alert list --investigation new-release`"} {
		if content := vmFixtureRead(t, brief); !strings.Contains(content, want) {
			t.Fatalf("brief is missing %q: %s", want, content)
		}
	}
	now := checker.Now()
	closedFalse(t, path, "first", "Flaky check 11", "fixture", now.Add(-time.Hour), true)
	closedFalse(t, path, "second", "Flaky check 22", "fixture", now.Add(-time.Hour), true)
	raiseAlert(t, path, "local:repeat", "Flaky check 33", "fixture", "cause")
	if err := checker.Investigate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(starts) != 8 || !strings.HasPrefix(starts[4], "alert-fix-") || !strings.Contains(vmFixtureRead(t, starts[6]), "# Repeat false alert: fixture: Flaky check #") {
		t.Fatalf("repeat cause did not get its fix brief: %v", starts)
	}
}

const alertCheckPasses = alerts.CheckPasses

var (
	alertGroupID          = alerts.GroupID
	setAlertInvestigation = alerts.SetInvestigation
	openAlertDB           = alerts.OpenDB
	readAlerts            = alerts.ReadRows
)

func runAlertCheck(home string, args []string, now time.Time) (bool, error) {
	return alertChecks(home).Run(context.Background(), args, now)
}

func alertTaskStates(tasks map[string]Task) map[string]alerts.TaskState {
	states := make(map[string]alerts.TaskState, len(tasks))
	for id, task := range tasks {
		states[id] = alerts.TaskState{Running: task.State == "running", Blocked: task.State == "blocked",
			WaitingForReply: task.Thread == "waiting", UpdatedAt: task.Updated}
	}
	return states
}

func alertGroups(all []Alert, tasks map[string]Task, cards map[string]Approval) []AlertGroup {
	views := make(map[string]alerts.Card, len(cards))
	for id, card := range cards {
		views[id] = alerts.Card{ID: card.ID, Title: card.Title, Note: card.Text}
	}
	return alertPolicy.Groups(all, alertTaskStates(tasks), views)
}

func alertWiringHome(t *testing.T) (string, *store) {
	t.Helper()
	return alertWiringHomeWithRegistrations(t, DefaultPlugins())
}

func alertWiringHomeWithRegistrations(t *testing.T, registrations []Registration) (string, *store) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", filepath.Join(home, "bin")+":/usr/bin:/bin")
	for _, dir := range []string{filepath.Dir(tasksDB(home)), "factory-notes", "software-factory", ".local/state/monitor"} {
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(home, dir)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	st, err := openStore(registrations, t.Context(), tasksDB(home))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.close() })
	return home, st
}

func serveAlertFixture(t *testing.T, socket string, handler http.Handler) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })
}

func TestAlertWiringChecksAndReviews(t *testing.T) {
	home, st := alertWiringHome(t)
	path := tasksDB(home)
	vmFixtureWrite(t, filepath.Join(home, "factory-notes", "factory-switch.json"), `{"state":"off"}`, 0o600)
	vmFixtureWrite(t, filepath.Join(home, "bin", "claude"), `#!/bin/sh
printf '%s\n' "$PWD" "$@" > "$HOME/review-args"
exit 7
`, 0o700)
	raiseAlert(t, path, "shell:ok", "Shell returned success", "fixture", "c", "--check", "exit 0")
	review := raiseAlert(t, path, "review:one", "Review this", "fixture", "cause")
	checker := newAlertChecker(home, "unused.sock", st)
	if err := checker.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		all, err := latestAlerts(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		if all[0].Passes != 1 || all[0].Investigation != "" || all[1].Investigation != "" || all[0].StartError != "" || all[1].StartError != "" {
			t.Fatalf("check or hold lost: %+v", all)
		}
		if strings.Contains(all[1].Verify, "failed: exit status 7") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("real review did not finish: %+v", all[1])
		}
		time.Sleep(10 * time.Millisecond)
	}
	args := vmFixtureRead(t, filepath.Join(home, "review-args"))
	for _, want := range []string{home + "/software-factory\n-p\n-n\nalert-review-" + review.ID, "Review open factory alerts of one cause", "`~/.local/bin/frontdesk-service alert close", workerSettings(home)} {
		if !strings.Contains(args, want) {
			t.Fatalf("review missing %q: %s", want, args)
		}
	}
	if now := checker.Now(); time.Since(now) > 3*time.Second || now.Location() != ist || now.Nanosecond() != 0 {
		t.Fatalf("checker clock = %s", now)
	}
}

func TestAlertWiringInvestigationUsesStoreAndWorker(t *testing.T) {
	home, st := alertWiringHome(t)
	path := tasksDB(home)
	socket := filepath.Join(home, "fixture.sock")
	serveAlertFixture(t, socket, adminHandler(adminTestKey, st, nil, nil, nil, nil))
	vmFixtureWrite(t, filepath.Join(home, "bin", "claude"), `#!/bin/sh
case "$1" in
  agents) printf '%s\n' '[]' ;;
  --bg) printf '%s\n' "$@" > "$HOME/start-args" ;;
  *) exit 9 ;;
esac
`, 0o700)
	if err := st.update(t.Context(), "already-working", func(task *Task) { task.Title = "Existing task" }, nil, ""); err != nil {
		t.Fatal(err)
	}
	raiseAlert(t, path, "scheduled:one", "Scheduled job (prod)", "fixture", "c", "--check", "true", "--task", "already-working")
	raiseAlert(t, path, "release:one", "Release line", "operator", "c", "--check", "true", "--task", "new-release")
	checker := newAlertChecker(home, socket, st)
	oldHold := sessionHold
	t.Cleanup(func() { sessionHold = oldHold })
	sessionHold = func() error { return errMemoryHeld }
	if err := checker.Investigate(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err := latestAlerts(t.Context(), path)
	if err != nil || rows[0].Investigation != "already-working" || rows[1].Investigation != "" || rows[1].StartError != "held for memory" {
		t.Fatalf("wrong task join or hold: %+v, %v", rows, err)
	}
	sessionHold = func() error { return nil }
	if err := checker.Investigate(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err = latestAlerts(t.Context(), path)
	if err != nil || rows[1].Investigation != "new-release" {
		t.Fatalf("wrong investigation: %+v, %v", rows, err)
	}
	brief := filepath.Join(home, "factory-notes", "brief-new-release.md")
	text := vmFixtureRead(t, brief)
	for _, want := range []string{"# Alert: Release line", "skills exe-dev and bug-fix", "Not a regression: sample renderer unavailable", "`~/.local/bin/frontdesk-service alert list --investigation new-release`"} {
		if !strings.Contains(text, want) {
			t.Fatalf("brief missing %q: %s", want, text)
		}
	}
	t.Run("VerdictInstructions", func(t *testing.T) {
		for _, want := range []string{"add `--over`: that closes this investigation's alerts that have no check, with your line", "An alert with a check closes by itself after the check passes 3 times in a row; `--over` and `alert close` leave it open", "The task can't be marked done while one with no check stays open", "ask them on a card and wait", "Add `--false`", "goes only in your `alert result --false`, which the daily digest gives Factory main", "Factory main hears of it only in the daily digest"} {
			if !strings.Contains(text, want) {
				t.Fatalf("brief missing %q: %s", want, text)
			}
		}
	})
	tasks, err := st.tasksByID(t.Context())
	if err != nil || tasks["new-release"].Title != "Investigate: Release line" {
		t.Fatalf("worker did not reach the real store: %+v, %v", tasks["new-release"], err)
	}
	if args := vmFixtureRead(t, filepath.Join(home, "start-args")); !strings.Contains(args, brief) {
		t.Fatalf("worker did not get the brief: %s", args)
	}
	t.Run("RepeatFix", func(t *testing.T) {
		now := checker.Now()
		closedFalse(t, path, "false-1", "Recurring probe 1", "fixture", now.Add(-time.Hour), true)
		closedFalse(t, path, "false-2", "Recurring probe 2", "fixture", now.Add(-time.Hour), true)
		putAlert(t, path, Alert{ID: "new-probe", Key: "new-probe", Title: "Recurring probe 3", Source: "fixture", Group: "probe", RaisedAt: now, Review: true})
		if err := checker.Investigate(t.Context()); err != nil {
			t.Fatal(err)
		}
		rows, err := latestAlerts(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		var fix string
		for _, row := range rows {
			if row.ID == "new-probe" && row.ClearedAt == nil {
				fix = row.Investigation
			}
		}
		tasks, err := st.tasksByID(t.Context())
		if err != nil || !strings.HasPrefix(fix, "alert-fix-") || tasks[fix].Title != "Investigate: repeat false alert: Recurring probe 3" {
			t.Fatalf("fix task %q did not reach the real store: %+v, %v", fix, tasks[fix], err)
		}
		brief := filepath.Join(home, "factory-notes", "brief-"+fix+".md")
		if text := vmFixtureRead(t, brief); !strings.Contains(text, "Never silence a security-watch class") {
			t.Fatalf("worker did not get the fix brief: %s", text)
		}
	})
}

func TestAlertWiringBriefWriter(t *testing.T) {
	home, _ := alertWiringHome(t)
	vmFixtureWrite(t, filepath.Join(home, "factory-live", "jobs", "alerts", "brief-template.md"), "{job}|{sites}|{event}|{since}|{result}|{task}\n", 0o600)
	vmFixtureWrite(t, filepath.Join(home, "bin", "claude"), "#!/bin/sh\nprintf '%s\\n' '[{\"name\":\"alert-live\",\"pid\":"+fmt.Sprint(os.Getpid())+"}]'\n", 0o700)
	writer := newAlertBriefWriter(home)
	var out bytes.Buffer
	if err := writer.Run([]string{"--job", "fixture", "--event", "stale"}, &out); err != nil {
		t.Fatal(err)
	}
	brief := filepath.Join(home, "factory-notes", "brief-alert-fixture.md")
	marker := filepath.Join(home, ".local", "state", "alerts", "workers", "alert-fixture")
	if out.String() != "--task alert-fixture --brief "+brief+"\n" || vmFixtureRead(t, marker) != brief+"\n" || vmFixtureRead(t, brief) != "fixture|all sites|stale|now||alert-fixture\n" {
		t.Fatalf("wrong flags, brief or marker: %q", out.String())
	}
	out.Reset()
	if err := writer.Run([]string{"--job", "live"}, &out); err != nil || out.String() != "--task alert-live\n" {
		t.Fatalf("live worker probe: %s, %v", &out, err)
	}
}

func TestAlertWiringShell(t *testing.T) {
	home, _ := alertWiringHome(t)
	vmFixtureWrite(t, filepath.Join(home, "bin", "journalctl"), `#!/bin/sh
printf '%s\n' "$@" > "$HOME/journal-args"
printf '{"_COMM":"shelley","__REALTIME_TIMESTAMP":"1795815900000000","MESSAGE":"spawned persistent terminal id=fixture"}\n'
`, 0o700)
	vmFixtureWrite(t, filepath.Join(home, "bin", "claude"), "#!/bin/sh\n", 0o700) // the claude on PATH, wherever an upgrade put it
	t.Setenv("PATH", filepath.Join(home, "bin")+":"+os.Getenv("PATH"))
	watch := newShellWatch(home)
	wantExe, _ := filepath.EvalSymlinks(filepath.Join(home, "bin", "claude"))
	if watch.Proc != "/proc" || watch.WorkerExe != wantExe {
		t.Fatalf("wrong process source or worker executable: %q, %q", watch.Proc, watch.WorkerExe)
	}
	watch.Tick(t.Context())
	for _, history := range []string{".bash_history", ".zsh_history", ".local/share/fish/fish_history"} {
		vmFixtureWrite(t, filepath.Join(home, history), "fixture history\n", 0o600)
	}
	watch.Tick(t.Context())
	args := vmFixtureRead(t, filepath.Join(home, "journal-args"))
	if !strings.Contains(args, "--grep\n : tty=pts/[0-9]+ ;|spawned persistent terminal\n--since\n@") || !strings.HasSuffix(args, "_COMM=sudo\n+\n_COMM=shelley\n") {
		t.Fatalf("wrong journal query: %s", args)
	}
	rows, err := latestAlerts(t.Context(), tasksDB(home))
	if err != nil || len(rows) < 4 {
		t.Fatalf("wrong shell alerts: %+v, %v", rows, err)
	}
	var histories, web int
	for _, row := range rows {
		if strings.HasPrefix(row.Key, "shell-watch:history:") && strings.HasPrefix(row.Title, "Shell history written on factory-host: ") {
			histories++
		}
		if strings.HasPrefix(row.Key, "shell-watch:web:fixture:") && row.Title == "Web terminal opened on factory-host" && strings.Contains(row.Cause, "Shelley (the exe.dev web agent) started terminal fixture") && row.Source == "Shell watch" && len(row.Links) == 1 && row.Links[0].URL == frontDeskPage {
			web++
		}
	}
	if histories != 3 || web != 1 {
		t.Fatalf("missing history or terminal evidence: %+v", rows)
	}
}

type alertFixtureTransport func(*http.Request) (*http.Response, error)

func (f alertFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func alertFixtureResponse(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
}
