package frontdesk

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A tap on a card goes through the page to every place that reads it: the ledger, the owner's inbox and the
// card record; a teammate can't answer a card that is not theirs, and a card is answered once.
func TestCardAnswerRoundTrip(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) { os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600) }
	write("posts.jsonl", `{"ts":"1.1","feature":"rows","task":"rows","note":"pick one","at":1793840000,"choices":[["1","rows"],["2","cards"]],"explainer":true,"images":["page"]}
{"ts":"2.2","feature":"signin","task":"signin","needs":true,"note":"Approve the plan","at":1793850000}
{"ts":"3.3","feature":"zoom","task":"zoom","needs":true,"todo":true,"title":"Check browser zoom","note":"Set zoom to 100%","at":1793860000}
`)
	write("allowed", "203.0.113.7\n")
	st := testStore(t)
	if err := st.update(t.Context(), "rows", func(task *Task) { task.Title, task.Owner = "Rows", dashboardSession }, nil, ""); err != nil {
		t.Fatal(err)
	}
	syncCardFiles(t, st, dir)
	ans := &answers{dir: dir, st: st}
	h := newHandler(config{key: "k", login: "admin", allowedIPs: filepath.Join(dir, "allowed"), store: st, approvalsDir: dir, answers: ans})
	answer := func(ts, body string) int {
		return approvalsCall(h, "POST", "/approvals/"+ts+"/answer", body).Code
	}
	if code := answer("2.2", `{"sender":"dana@staff.example.com","kind":"approve"}`); code != 403 {
		t.Fatalf("a teammate answered: %d", code)
	}
	for ts, body := range map[string]string{"1.1": `{"sender":"admin","kind":"approve"}`, "9.9": `{"sender":"admin","kind":"approve"}`,
		"2.2": `{"sender":"admin","kind":"changes","text":" "}`} {
		if code := answer(ts, body); code != 400 {
			t.Errorf("%s %s: %d, want 400", ts, body, code)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "answered.jsonl")); err == nil {
		t.Fatal("a refused answer was written")
	}
	for _, c := range [][2]string{{"1.1", `{"sender":"admin","kind":"choose","choice":"2"}`}, {"2.2", `{"sender":"admin","kind":"approve"}`},
		{"3.3", `{"sender":"admin","kind":"done"}`}} {
		ts, body := c[0], c[1]
		if code := answer(ts, body); code != 200 {
			t.Fatalf("%s: %d", ts, code)
		}
		if code := answer(ts, body); code != 409 {
			t.Fatalf("%s answered twice: %d", ts, code)
		}
	}
	ledger := ledgerOf(t, st)
	if len(ledger) != 2 || ledger[0]["slack_ts"] != "1.1" || ledger[0]["quote"] != "Build 2" || ledger[0]["to"] != "Internal dashboard" ||
		ledger[1]["slack_ts"] != "2.2" || ledger[1]["to"] != "Factory main" {
		t.Fatalf("ledger: %v", ledger)
	}
	if scope, _ := ledger[0]["scope"].(map[string]any); scope["choice"] != "2" {
		t.Fatalf("choice scope: %v", scope)
	}
	inbox := jsonLines[inboxAnswer](filepath.Join(dir, "inbox.jsonl"))
	needs := jsonLines[inboxAnswer](filepath.Join(dir, "needs.jsonl"))
	if len(inbox) != 1 || inbox[0].Choice != "2" || inbox[0].Approval != ledger[0]["id"] ||
		len(needs) != 2 || needs[0].Approval != ledger[1]["id"] || needs[1].Kind != "done" {
		t.Fatalf("inbox %+v needs %+v", inbox, needs)
	}
	if _, err := os.Stat(filepath.Join(dir, "answered.jsonl")); err == nil {
		t.Fatal("answered.jsonl was written: the card record is the only record")
	}
	var answered int
	if err := st.db.QueryRow("SELECT COUNT(*) FROM cards WHERE answered_at != ''").Scan(&answered); err != nil || answered != 3 {
		t.Fatalf("card records: %d %v", answered, err)
	}
}

// A change request becomes an issue of its task before its card counts as answered; a card with no task needs none.
func TestChangesAnswerRecordsAnIssueFirst(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(`{"ts":"2.2","feature":"signin","task":"signin","needs":true,"note":"Approve the plan","at":1793850000}
{"ts":"4.4","feature":"needs-front-desk","task":"needs-front-desk","needs":true,"note":"x","at":1793850000}
`), 0o600)
	st := testStore(t)
	st.update(context.Background(), "signin", newTask("Sign in"), nil, "")
	syncCardFiles(t, st, dir)
	ans := &answers{dir: dir, st: st}
	if _, err := ans.answer(context.Background(), "changes", "2.2", "Make the button blue, and the header", "", primaryAdminLogin); err != nil {
		t.Fatal(err)
	}
	var text string
	var issueID, answered int64
	if err := st.db.QueryRow("SELECT id, text FROM events WHERE task_id = 'signin' AND issue = 1").Scan(&issueID, &text); err != nil || text != "Make the button blue, and the header" {
		t.Fatalf("issue: %q %v", text, err)
	}
	if _, err := ans.answer(context.Background(), "changes", "4.4", "no task here", "", primaryAdminLogin); err != nil {
		t.Fatalf("a card with no task: %v", err)
	}
	if err := st.db.QueryRow("SELECT COUNT(*) FROM cards WHERE ts = '2.2' AND answered_at != ''").Scan(&answered); err != nil || answered != 1 {
		t.Fatalf("card record: %d %v", answered, err)
	}
}

// Only a ledger line spends once, production needs an admin, a sha and an expiry, an expiry must be a future RFC 3339 time, and an expired approval matches nothing.
func TestLedgerRules(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	if _, err := st.ledgerAdd(ctx, "ship it", primaryAdminLogin, map[string]any{"kind": "production", "sha": "abc"}, "Factory main", "", ""); err == nil {
		t.Fatal("a production approval without a full sha and an expiry was recorded")
	}
	soon := time.Now().Add(time.Hour).Format(time.RFC3339)
	if _, err := st.ledgerAdd(ctx, "ship it", "dana@staff.example.com", map[string]any{"kind": "production", "sha": strings.Repeat("a", 40)}, "Factory main", soon, ""); err == nil {
		t.Fatal("a teammate's production approval was recorded")
	}
	prod, err := st.ledgerAdd(ctx, "ship it", primaryAdminLogin, map[string]any{"kind": "production", "sha": strings.Repeat("a", 40)}, "Factory main", soon, "")
	if err != nil {
		t.Fatal(err)
	}
	writeLedger(t, st, `{"id":"old","scope":{"kind":"production"},"expires":"2026-01-01T00:00:00+05:30"}`)
	for _, expires := range []string{"2026-12-17", "2026-01-01T00:00:00+05:30"} {
		if _, err := st.ledgerAdd(ctx, "go", primaryAdminLogin, map[string]any{"kind": "feature"}, "x", expires, ""); err == nil {
			t.Errorf("recorded an approval with expiry %q, which can never match", expires)
		}
	}
	if m, err := st.ledgerMatch(ctx, map[string]any{"kind": "production"}); err != nil || len(m) != 1 || m[0]["id"] != prod.ID {
		t.Fatalf("match: %v", m)
	}
	if _, err := st.ledgerUse(ctx, prod.ID, "Factory main"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ledgerUse(ctx, prod.ID, "Factory main"); err == nil {
		t.Fatal("an approval was spent twice")
	}
	if m, err := st.ledgerMatch(ctx, map[string]any{"kind": "production"}); err != nil || len(m) != 0 {
		t.Fatalf("a spent approval still matches: %v %v", m, err)
	}
	// a line it cannot read stops a spend, so a used line it skipped can never let an approval be spent twice
	writeLedger(t, st, `{"id":"x1","scope":{}}`, strings.Repeat("x", 2<<20), `{"used":"x1"}`)
	if _, err := st.ledgerUse(ctx, "x1", "me"); err == nil {
		t.Fatal("spent an approval past a line it could not read")
	}
}

// An answer goes to the session that owns the card's task: an Internal dashboard task's to Internal dashboard's inbox, a
// worker's task to that worker through needs.jsonl, and a card of no task to Factory main.
func TestAnswerGoesToTheTaskOwner(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(`{"ts":"1.1","feature":"tabs","task":"tabs","needs":true,"note":"x","at":1793850000}
{"ts":"2.2","feature":"fix","task":"fix","needs":true,"note":"x","at":1793850000}
{"ts":"3.3","feature":"none","task":"none","needs":true,"note":"x","at":1793850000}
{"ts":"4.4","feature":"mock","task":"mock","note":"x","at":1793850000}
{"ts":"5.5","feature":"old","task":"old","needs":true,"note":"x","at":1793850000}
{"ts":"6.6","feature":"fork","task":"fork","needs":true,"note":"x","at":1793850000}
{"ts":"7.7","feature":"slack-session","task":"slack-session","needs":true,"note":"x","at":1793850000}
{"ts":"8.8","feature":"skill-edit","task":"skill-edit","needs":true,"note":"x","at":1793850000}
{"ts":"9.9","feature":"unregistered","task":"unregistered","note":"x","at":1793850000}
`), 0o600)
	st := testStore(t)
	ctx := context.Background()
	worker := func(id string) func(*Task) {
		return func(t *Task) { t.Title, t.Owner, t.Session = id, id, id }
	}
	st.update(ctx, "tabs", worker("tabs"), nil, "")
	if err := st.setArea(ctx, "tabs", dashboardSession, areaHand); err != nil {
		t.Fatal(err)
	}
	st.update(ctx, "fix", worker("fix"), nil, "")
	st.update(ctx, "mock", worker("mock"), nil, "")
	st.update(ctx, "old", newTask("Old"), nil, "")
	st.update(ctx, "fork", func(t *Task) { t.Title, t.Owner, t.Session = "fork", dashboardSession, "fork" }, nil, "")
	st.update(ctx, "slack-session", func(t *Task) { t.Title, t.Session = "Slack", "Slack" }, nil, "")
	st.update(ctx, "skill-edit", func(t *Task) { t.Title, t.Owner = "skill edit", "Skills" }, nil, "")
	syncCardFiles(t, st, dir)
	if _, err := st.writer.ExecContext(ctx, `UPDATE cards SET kind = 'ask', post = ? WHERE ts = '3.3'`,
		`{"ts":"3.3","feature":"none","task":"none","needs":true,"title":"Carry on?","note":"x","approve_label":"Carry on","at":1793850000}`); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(openApprovals(ctx, st), func(card Approval) bool { return card.ID == "3.3" && card.ApproveLabel == "Carry on" }) {
		t.Fatal("the existing card's button changed")
	}
	ans := &answers{dir: dir, st: st}
	for _, ts := range []string{"1.1", "2.2", "3.3", "4.4", "5.5", "6.6", "7.7", "8.8", "9.9"} {
		if _, err := ans.answer(ctx, "approve", ts, "", "", primaryAdminLogin); err != nil {
			t.Fatalf("%s: %v", ts, err)
		}
	}
	to := map[string]any{}
	for _, l := range ledgerOf(t, st) {
		to[l["slack_ts"].(string)] = l["to"]
	}
	want := map[string]any{"1.1": dashboardSession, "2.2": "fix", "3.3": factoryMainSession, "4.4": "mock", "5.5": factoryMainSession, "6.6": dashboardSession, "7.7": "Slack", "8.8": "Skills", "9.9": factoryMainSession}
	for ts, w := range want {
		if to[ts] != w {
			t.Errorf("%s to %v, want %v", ts, to[ts], w)
		}
	}
	inbox := jsonLines[inboxAnswer](filepath.Join(dir, "inbox.jsonl"))
	needs := jsonLines[inboxAnswer](filepath.Join(dir, "needs.jsonl"))
	slack := jsonLines[inboxAnswer](filepath.Join(dir, "answers-slack.jsonl"))
	skills := jsonLines[inboxAnswer](filepath.Join(dir, "answers-skills.jsonl"))
	if len(inbox) != 2 || inbox[0].ThreadTS != "1.1" || inbox[1].ThreadTS != "6.6" || len(needs) != 5 || len(slack) != 1 || slack[0].ThreadTS != "7.7" ||
		len(skills) != 1 || skills[0].ThreadTS != "8.8" {
		t.Fatalf("inbox %+v needs %+v slack %+v skills %+v", inbox, needs, slack, skills)
	}
}

func TestDoneGoesToTheTaskOwner(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(`{"ts":"1.1","feature":"slack-session","task":"slack-session","needs":true,"todo":true,"note":"do it","at":1793850000}
{"ts":"2.2","feature":"fix","task":"fix","needs":true,"todo":true,"note":"do it","at":1793850000}
{"ts":"3.3","feature":"tabs","task":"tabs","todo":true,"note":"check it","at":1793850000}
`), 0o600)
	st := testStore(t)
	ctx := context.Background()
	st.update(ctx, "slack-session", func(t *Task) { t.Title, t.Session = "Slack", "Slack" }, nil, "")
	st.update(ctx, "fix", func(t *Task) { t.Title, t.Owner, t.Session = "fix", "fix", "fix" }, nil, "")
	st.update(ctx, "tabs", func(t *Task) { t.Title, t.Owner = "Tabs", dashboardSession }, nil, "")
	syncCardFiles(t, st, dir)
	ans := &answers{dir: dir, st: st}
	for _, ts := range []string{"1.1", "2.2", "3.3"} {
		if _, err := ans.answer(ctx, "done", ts, "", "", primaryAdminLogin); err != nil {
			t.Fatalf("%s: %v", ts, err)
		}
	}
	needs := jsonLines[inboxAnswer](filepath.Join(dir, "needs.jsonl"))
	slack := jsonLines[inboxAnswer](filepath.Join(dir, "answers-slack.jsonl"))
	dashboard := jsonLines[inboxAnswer](filepath.Join(dir, "inbox.jsonl"))
	if len(needs) != 1 || needs[0].ThreadTS != "2.2" || len(slack) != 1 || slack[0].ThreadTS != "1.1" || slack[0].Kind != "done" ||
		len(dashboard) != 1 || dashboard[0].ThreadTS != "3.3" || dashboard[0].Kind != "done" {
		t.Fatalf("needs %+v slack %+v dashboard %+v", needs, slack, dashboard)
	}
}

func TestCardWithSourceStillRefusesApproval(t *testing.T) {
	st := testStore(t)
	ctx := t.Context()
	const ts = "1.1"
	post := `{"ts":"1.1","task":"legacy","feature":"legacy","source":"https://example.invalid/source"}`
	if err := st.recordCard(ctx, ts, cardWrite{Action: "posted", Task: "legacy", Post: post}, time.Now()); err != nil {
		t.Fatal(err)
	}
	ans := &answers{dir: t.TempDir(), st: st}
	if _, err := ans.answer(ctx, "approve", ts, "", "", primaryAdminLogin); err != unfrozenCard {
		t.Fatalf("approval: %v, want refusal for the stored source", err)
	}
	if len(st.ledgerLines(ctx)) != 0 || cardAnswer(t, st, ts).Kind != "" {
		t.Fatal("the refused answer was recorded")
	}
}

func TestStepUpCardRoundTrip(t *testing.T) {
	const link = "https://exe.dev/step-up?id=123"
	const confirmation = "Approved for 1 hour"
	asker, server, _, out, _ := askFixture(t)
	st := server.cfg.store
	server.stepUpRunner = stepUpFixtureRunner(link)
	if err := asker.ask(stepUpAskArgs); err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(out.String())
	out.Reset()
	if err := asker.ask([]string{"--todo", "--title", "Check browser zoom", "t1", "Set zoom to 100%."}); err != nil {
		t.Fatal(err)
	}
	ordinary := strings.TrimSpace(out.String())
	allowed := filepath.Join(t.TempDir(), "allowed")
	if err := os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ans := &answers{dir: asker.state, st: st}
	handler := newHandler(config{key: "k", login: "admin", allowedIPs: allowed, store: st, approvalsDir: asker.state, answers: ans})
	response := approvalsCall(handler, "GET", "/approvals?as=admin", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"step_up":"`+link+`"`) {
		t.Fatalf("approvals = %d %s", response.Code, response.Body)
	}
	response = approvalsCall(handler, "POST", "/approvals/"+id+"/answer", `{"sender":"admin","kind":"done"}`)
	if response.Code != 409 || !strings.Contains(response.Body.String(), "approve this on exe.dev; the card closes once exe.dev or the worker confirms it") {
		t.Fatalf("tap = %d %s", response.Code, response.Body)
	}
	// a chat word (answer done -message) is not exe.dev's approval either
	if _, err := ans.answer(context.Background(), "done", id, "done", "", "admin"); err == nil || !strings.Contains(err.Error(), "approve this on exe.dev") {
		t.Fatalf("done with a sender: %v", err)
	}
	socket := filepath.Join(t.TempDir(), "admin.sock")
	startTestAdmin(t, socket, adminHandler(adminTestKey, st, nil, nil, ans, nil))
	reply, err := os.CreateTemp(t.TempDir(), "reply")
	if err != nil {
		t.Fatal(err)
	}
	defer reply.Close()
	if err := runAnswerCommand(socket, []string{"done", ordinary, "-text", confirmation}, reply); err == nil || !strings.Contains(err.Error(), "-message") {
		t.Fatalf("ordinary done without a message: %v", err)
	}
	if err := runAnswerCommand(socket, []string{"done", id, "-text", confirmation}, reply); err != nil {
		t.Fatal(err)
	}
	var answer, by, sender string
	if err := st.db.QueryRow("SELECT answer, answered_by, sender FROM cards WHERE ts = ?", id).Scan(&answer, &by, &sender); err != nil || answer != "done" || by != "desk" || sender != "" {
		t.Fatalf("card record: %q %q %q %v", answer, by, sender, err)
	}
	needs := jsonLines[inboxAnswer](filepath.Join(asker.state, "needs.jsonl"))
	if len(needs) != 1 || needs[0].Kind != "done" || needs[0].Text != confirmation || needs[0].Sender != "" {
		t.Fatalf("needs: %+v", needs)
	}
	if ledger := ledgerOf(t, st); len(ledger) != 0 {
		t.Fatalf("done wrote a ledger line: %v", ledger)
	}
}

// A desk closes a card whose matter resolved on its own: the card shows why, its owner hears it was resolved, and nothing
// is approved; an answered card stays as it was.
func TestResolvedClosesACardWithoutApproving(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(`{"ts":"2.2","feature":"signin","task":"signin","needs":true,"passkey":true,"note":"Approve the plan","at":1793850000}
{"ts":"3.3","feature":"deploy","task":"deploy","needs":true,"note":"Approve the deploy","at":1793850000}
`), 0o600)
	st := testStore(t)
	syncCardFiles(t, st, dir)
	if _, err := st.ledgerAdd(context.Background(), "yes", primaryAdminLogin, map[string]any{"kind": "feature", "feature": "deploy"}, "Factory main", "", "3.3"); err != nil {
		t.Fatal(err)
	}
	h := adminHandler(adminTestKey, st, nil, nil, &answers{dir: dir, st: st}, nil)
	resolve := func(ts, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/answers/"+ts, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+adminTestKey)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	for _, reason := range []string{" ", strings.Repeat("x", maxText+1)} {
		if w := resolve("2.2", `{"kind":"resolved","text":"`+reason+`"}`); w.Code != 400 {
			t.Fatalf("resolved with a %d-byte reason = %d %s", len(reason), w.Code, w.Body)
		}
	}
	if w := resolve("2.2", `{"kind":"resolved","text":"The integration is back"}`); w.Code != 200 {
		t.Fatalf("resolved = %d %s", w.Code, w.Body)
	}
	if w := resolve("2.2", `{"kind":"resolved","text":"again"}`); w.Code != 409 {
		t.Fatalf("resolved an answered card = %d %s", w.Code, w.Body)
	}
	if w := resolve("3.3", `{"kind":"resolved","text":"gone"}`); w.Code != 409 {
		t.Fatalf("resolved a card the ledger approved = %d %s", w.Code, w.Body)
	}
	var answer, sender string
	if err := st.db.QueryRow("SELECT answer, sender FROM cards WHERE ts = '2.2'").Scan(&answer, &sender); err != nil || answer != "resolved" || sender != "" {
		t.Fatalf("card record: %q %q %v", answer, sender, err)
	}
	if ledger := ledgerOf(t, st); len(ledger) != 1 {
		t.Fatalf("resolved wrote a ledger line: %v", ledger)
	}
	needs := jsonLines[inboxAnswer](filepath.Join(dir, "needs.jsonl"))
	if len(needs) != 1 || needs[0].Kind != "resolved" || needs[0].Text != "The integration is back" || needs[0].Approval != "" || needs[0].Sender != "" {
		t.Fatalf("needs: %+v", needs)
	}
	if chat, err := st.chatOf(context.Background(), "2.2"); err != nil || len(chat) != 1 || chat[0].Text != "The integration is back" {
		t.Fatalf("card chat: %+v %v", chat, err)
	}
}
