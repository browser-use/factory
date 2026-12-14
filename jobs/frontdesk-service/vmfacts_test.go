package frontdesk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/exevms"
)

func vmStore(t *testing.T) *store {
	s := testStore(t)
	s.syncThreads(context.Background(), []agent{{Name: "someone", State: "working", PID: 1}}) // the live service has always read the session list
	return s
}

type servedVMFacts struct {
	Closed        bool
	MergedPRs     int        `json:"merged_prs"`
	OpenIssues    int        `json:"open_issues"`
	IssuesVersion int64      `json:"issues_version"`
	FinishedAt    *time.Time `json:"finished_at"`
	Holds         []string
}

func vmFactsOf(t *testing.T, s *store, id string) servedVMFacts {
	t.Helper()
	request := httptest.NewRequest("GET", "/vm-facts/", nil)
	request.SetPathValue("name", id)
	response := httptest.NewRecorder()
	exevms.FactsHandler(pluginHost{store: s}, time.Now).ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("vm-facts %q: %d %s", id, response.Code, response.Body)
	}
	var f servedVMFacts
	if err := json.Unmarshal(response.Body.Bytes(), &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func holding(f servedVMFacts, part string) bool {
	for _, h := range f.Holds {
		if strings.Contains(h, part) {
			return true
		}
	}
	return false
}

func TestVMFactsMissingTask(t *testing.T) {
	store := vmStore(t)
	now := time.Now()
	host := pluginHost{store: store}
	facts, err := host.TaskHistory(t.Context(), "missing/alias", now)
	if err != nil || facts.Found {
		t.Fatalf("missing task = %+v, %v; want Found false and no error", facts, err)
	}
	request := httptest.NewRequest("GET", "/vm-facts/missing%2Falias", nil)
	request.SetPathValue("name", "missing/alias")
	response := httptest.NewRecorder()
	exevms.FactsHandler(host, func() time.Time { return now }).ServeHTTP(response, request)
	if response.Code != 404 || response.Header().Get("Content-Type") != "application/json" || response.Body.String() != "{\"error\":\"no task with that id\"}\n" {
		t.Fatalf("missing task response = %d %v %q", response.Code, response.Header(), response.Body)
	}
}

// a task finished by a deploy record an hour ago, with the given later events
var nextPR = 100

var reopened = []TaskEvent{
	{Text: "Waiting until 04:00 IST 1 Jan: review export button"},
	{Text: "Reopened"},
	{Text: "Worker started from export-button.md"},
	{Text: "Worker said it is done: export button added"},
	{Text: "Deployed: production release", Kind: eventNote},
}

func deployedTask(t *testing.T, s *store, id string, later ...TaskEvent) {
	t.Helper()
	nextPR++
	n := nextPR
	at := time.Now().Add(-2 * time.Hour)
	s.update(context.Background(), id, newTask("Fix "+id), &TaskEvent{At: at, Text: "PR opened: fix"}, "")
	s.linkPR(context.Background(), id, "your-org/cloud", n)
	s.savePR(context.Background(), prRow{Repo: "your-org/cloud", Number: n, TaskID: id, State: "merged", Step: "deployed"})
	s.writer.Exec("UPDATE stage_changes SET at = ? WHERE task_id = ?", at.UTC().Format(timeFormat), id) // created when the work began
	s.update(context.Background(), id, nil, &TaskEvent{At: at.Add(time.Minute), Text: "Deployed: production release", Kind: eventNote}, "")
	for i, e := range later {
		e.At = at.Add(time.Duration(10+i) * time.Minute)
		s.update(context.Background(), id, nil, &e, "")
	}
}

func TestVMFactsFollowTheRule(t *testing.T) {
	s := vmStore(t)
	deployedTask(t, s, "clean", TaskEvent{Text: "Verified on staging (label tested-in-staging)", Kind: eventNote}, TaskEvent{Text: reapEvent, Kind: eventNote})
	if f := vmFactsOf(t, s, "clean"); f.FinishedAt == nil || len(f.Holds) != 0 || f.Closed || f.MergedPRs != 1 {
		t.Fatalf("clean: %+v", f)
	}
	cases := map[string]struct {
		later []TaskEvent
		hold  string
	}{
		"note":      {[]TaskEvent{{Text: "Handover: Carol has it", Kind: eventNote}}, "event after the finish"},
		"no-note":   {[]TaskEvent{{Text: "The customer already knows", Kind: eventNoNote}, {Text: "PR opened: internal follow-up only", Kind: eventNoNote}}, ""},
		"waitnote":  {[]TaskEvent{{Text: "Waiting until the customer replies", Kind: eventNote}}, "event after the finish"},
		"closedpr":  {[]TaskEvent{{Text: "PR closed without merging: x", Kind: eventNote}}, "event after the finish"},
		"failed":    {[]TaskEvent{{Text: "Checks failed on #2 (abc)"}}, "new work after the finish"},
		"admin":     {[]TaskEvent{{Text: "Admin raised: the trail map shows the lake twice", Kind: eventNote}}, "an open issue"},
		"issue":     {[]TaskEvent{{Text: "the trail map shows the lake twice", Kind: eventNote, Issue: issueRaised}}, "an open issue"},
		"adminwait": {[]TaskEvent{{Text: "Waiting until 04:00 IST 1 Jan: review export button"}}, ""},
		"waitissue": {[]TaskEvent{{Text: "Waiting until 04:00 IST 1 Jan: review export button", Issue: issueRaised}}, "an open issue"},
		"donetext":  {[]TaskEvent{{Text: "Worker said it is done: shipped", Kind: eventDone}}, ""},
		// a reopened task's newest finish settles the events before it
		"refinished":       {reopened, ""},
		"refinished-pr":    {append(reopened[:len(reopened):len(reopened)], TaskEvent{Text: "PR opened: more"}), "new work after the finish"},
		"refinished-admin": {append(reopened[:len(reopened):len(reopened)], TaskEvent{Text: "Admin raised: wrong colour", Kind: eventNote}), "an open issue"},
		// a done note on a task already closed is a finish too, though it sets no new done time
		"donenote": {[]TaskEvent{{Text: "Marked done", Kind: eventDone}, {Text: "Worker said it is done: shipped", Kind: eventDone}}, ""},
	}
	for id, c := range cases {
		deployedTask(t, s, id, c.later...)
		if f := vmFactsOf(t, s, id); c.hold == "" && len(f.Holds) != 0 || c.hold != "" && !holding(f, c.hold) {
			t.Errorf("%s: want %q, got %+v", id, c.hold, f.Holds)
		}
	}
	// a wait declared after the finish holds while it is ahead
	deployedTask(t, s, "waiting")
	s.setWait(context.Background(), "waiting", time.Now().Add(time.Hour), "staging check")
	if f := vmFactsOf(t, s, "waiting"); !holding(f, "a declared wait until") || holding(f, "event after the finish") {
		t.Errorf("future wait: %+v", f.Holds)
	}
	// Factory main's resolution releases an issue raised after the finish; a note it did not resolve still holds
	deployedTask(t, s, "resolved", TaskEvent{Text: "Admin raised: wrong colour", Kind: eventNote}, TaskEvent{Text: "fixed in #9", Kind: eventNote, Issue: issueResolved})
	if f := vmFactsOf(t, s, "resolved"); len(f.Holds) != 0 {
		t.Errorf("resolved: %+v", f.Holds)
	}
	deployedTask(t, s, "resolved-note", TaskEvent{Text: "Admin raised: wrong colour", Kind: eventNote}, TaskEvent{Text: "fixed in #9", Kind: eventNote, Issue: issueResolved}, TaskEvent{Text: "Handover to Carol", Kind: eventNote})
	if f := vmFactsOf(t, s, "resolved-note"); !holding(f, "event after the finish") {
		t.Errorf("resolved, then a note: %+v", f.Holds)
	}
	// a resolution with new-work words still counts as new work
	deployedTask(t, s, "resolved-pr", TaskEvent{Text: "PR opened: more", Kind: eventNote, Issue: issueResolved})
	if f := vmFactsOf(t, s, "resolved-pr"); !holding(f, "new work after the finish") {
		t.Errorf("resolved with PR words: %+v", f.Holds)
	}
	// migrateIssues' mark on a wait from before -issue existed holds nothing, and the resolve check reads the same version
	deployedTask(t, s, "oldwait")
	s.writer.Exec("INSERT INTO events (task_id, at, text, issue) VALUES ('oldwait', '2000-01-01T10:00:00Z', 'Waiting until 05:00 IST 2 Jan: review export button', ?)", issueRaised)
	v, err := issuesVersion(s.db, "oldwait")
	if f := vmFactsOf(t, s, "oldwait"); len(f.Holds) != 0 || err != nil || v != f.IssuesVersion {
		t.Errorf("old marked wait: holds %+v, version %d, resolve check %d (%v)", f.Holds, f.IssuesVersion, v, err)
	}
	// approvals and PR titles naming him are not issues
	deployedTask(t, s, "approved", TaskEvent{Text: "PR merged: Admin's fix", Kind: eventNote})
	if f := vmFactsOf(t, s, "approved"); len(f.Holds) != 0 {
		t.Errorf("approved: %+v", f.Holds)
	}
}

// The migration marks the issues the VM rule found by their words, never changes a kind, and runs once.
func TestMigrateIssuesMarksAdminsWordsOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	s, err := openStore(DefaultPlugins(), context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	s.update(context.Background(), "a", newTask("Fix a"), nil, "")
	closeIf(s, "a", "done")
	at := time.Now().UTC().Add(time.Minute).Format(timeFormat)
	for _, e := range [][2]string{{"Admin raised: wrong colour", ""}, {"Admin approved the plan", ""}, {"PR opened: Admin's fix", ""},
		{"pr opened: admin lower case", ""}, {"Admin reports it is broken", "done"}, {"Worker started", ""}} {
		s.writer.Exec("INSERT INTO events (task_id, at, text, kind) VALUES ('a', ?, ?, ?)", at, e[0], e[1])
	}
	state := func() string { x, _ := s.task(context.Background(), "a"); return x.State }
	before := state()
	s.writer.Exec("PRAGMA user_version = 0")
	s.close()
	if s, err = openStore(DefaultPlugins(), context.Background(), path); err != nil {
		t.Fatal(err)
	}
	var issues, kinds int
	s.db.QueryRow("SELECT COUNT(*) FROM events WHERE issue = 1").Scan(&issues)
	s.db.QueryRow("SELECT COUNT(*) FROM events WHERE kind NOT IN ('', 'done')").Scan(&kinds)
	if issues != 3 || kinds != 0 || state() != before {
		t.Fatalf("%d issues, %d changed kinds, state %s (was %s)", issues, kinds, state(), before)
	}
	s.writer.Exec("INSERT INTO events (task_id, at, text) VALUES ('a', ?, 'Admin said hi')", at)
	s.close()
	if s, err = openStore(DefaultPlugins(), context.Background(), path); err != nil {
		t.Fatal(err)
	}
	s.db.QueryRow("SELECT COUNT(*) FROM events WHERE issue = 1").Scan(&issues)
	if issues != 3 {
		t.Fatalf("migration ran twice: %d issues", issues)
	}
}

// A resolution must name the issues version its writer read, and is refused once any issue or resolution came after it,
// even when the count of open issues is the same again.
func TestResolutionMustMatchTheIssuesVersion(t *testing.T) {
	s := vmStore(t)
	deployedTask(t, s, "r", TaskEvent{Text: "Admin raised: wrong colour", Kind: eventNote})
	h := adminHandler(adminTestKey, s, nil, nil, nil, nil)
	post := func(body string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/tasks/r", strings.NewReader(body)))
		return rec.Code
	}
	read := vmFactsOf(t, s, "r") // Factory main reads issue A
	if code := post(`{"resolved": "fixed in #9"}`); code != 400 {
		t.Fatalf("no version: %d", code)
	}
	if code := post(fmt.Sprintf(`{"resolved": "fixed in #9", "version": %d}`, read.IssuesVersion)); code != 200 { // A resolved
		t.Fatalf("resolve A: %d", code)
	}
	if code := post(`{"issue": "and the trail map shows the lake twice"}`); code != 200 { // B, one open issue again
		t.Fatalf("issue B: %d", code)
	}
	if code := post(fmt.Sprintf(`{"resolved": "fixed in #9", "version": %d}`, read.IssuesVersion)); code != 409 {
		t.Fatalf("a stale version resolved B: %d", code)
	}
	if f := vmFactsOf(t, s, "r"); f.OpenIssues != 1 || !holding(f, "trail map shows the lake twice") {
		t.Fatalf("B: %+v", f)
	}
	// an event naming Admin, written by any path, also moves the version
	now := vmFactsOf(t, s, "r")
	s.update(context.Background(), "r", nil, &TaskEvent{Text: "Waiting: Admin reported the colour again", Kind: eventNote}, "")
	if code := post(fmt.Sprintf(`{"resolved": "fixed", "version": %d}`, now.IssuesVersion)); code != 409 {
		t.Fatalf("a version before a new Admin event: %d", code)
	}
}

func TestUnknownDeployPartHoldsTheVM(t *testing.T) {
	s := vmStore(t)
	deployedTask(t, s, "joined", TaskEvent{Text: "Deployed: dashboard backend production deploy and dashboard frontend Vercel production deploy", Kind: eventNote})
	if f := vmFactsOf(t, s, "joined"); len(f.Holds) != 0 {
		t.Fatalf("a joined deploy record should not hold: %+v", f)
	}
	deployedTask(t, s, "unknown", TaskEvent{Text: "Deployed: dashboard backend production deploy and something else", Kind: eventNote})
	if f := vmFactsOf(t, s, "unknown"); len(f.Holds) == 0 {
		t.Fatalf("an unknown deploy part should hold: %+v", f)
	}
}
