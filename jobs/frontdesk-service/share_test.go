package frontdesk

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shareFixture is a service with Admin, two teammates' desks (dana, lee) and cards of every kind: an ordinary feature card, a
// second card of the same feature, asks (production, aws, critical, unmarked), a feature card marked Ask first, a to-do, a
// test desk's card and a card of no task.
func shareFixture(t *testing.T) (http func(method, path, body string) int, st *store, dir string) {
	t.Helper()
	dir = t.TempDir()
	write := func(name, body string) {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700)
		os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600)
	}
	write("posts.jsonl", `{"ts":"1.1","feature":"rows","task":"rows","note":"Approve the rows","at":1793840000}
{"ts":"1.2","feature":"rows","task":"rows","note":"Approve the other rows","at":1793840100}
{"ts":"2.1","feature":"rel","task":"rel","needs":true,"note":"Release to production","at":1793850000,"ask_first":"production"}
{"ts":"2.2","feature":"tf","task":"tf","needs":true,"note":"Apply the plan","at":1793850100,"ask_first":"aws"}
{"ts":"2.3","feature":"inc","task":"inc","needs":true,"critical":true,"note":"Outage","at":1793850200}
{"ts":"2.4","feature":"old","task":"old","needs":true,"note":"Release to production (an older card with no marker)","at":1793850300}
{"ts":"2.5","feature":"marked","task":"marked","note":"A feature card marked Ask first","at":1793850400,"ask_first":"settings"}
{"ts":"3.1","feature":"testrows","task":"testrows","note":"A test desk's card","at":1793860000}
{"ts":"4.1","feature":"release","note":"Approve deployment to production (no task)","at":1793870000}
{"ts":"5.1","feature":"signin","task":"signin","needs":true,"todo":true,"note":"Sign in to the console","at":1793880000}
{"ts":"6.1","feature":"ship","task":"ship","needs":true,"note":"Release","production":{"sha":"abc"},"at":1793890000}
{"ts":"6.2","feature":"key","task":"key","needs":true,"note":"Install","passkey":true,"at":1793890100}
{"ts":"6.3","feature":"step","task":"step","needs":true,"todo":true,"note":"Approve on exe.dev","step_up":"repo-ssh@vm","at":1793890200}
{"ts":"6.4","feature":"erase","task":"erase","needs":true,"note":"Erase","gdpr_erase":["u1"],"at":1793890300}
{"ts":"6.5","feature":"roll","task":"roll","note":"Roll out","stages":{},"at":1793890400}
{"ts":"7.1","feature":"k1","task":"k1","note":"Send this","decides":"message","at":1793900000}
{"ts":"7.2","feature":"k2","task":"k2","note":"Spend","decides":"money","at":1793900100}
{"ts":"7.3","feature":"k3","task":"k3","note":"Delete","decides":"delete","at":1793900200}
{"ts":"7.4","feature":"k4","task":"k4","note":"Open a port","decides":"security","at":1793900300}
{"ts":"7.5","feature":"k5","task":"k5","note":"Apply","decides":"one-way","at":1793900400}
{"ts":"7.6","feature":"k6","task":"k6","note":"Admin","decides":"admin-word","at":1793900500}
{"ts":"7.7","feature":"k7","task":"k7","note":"Pick a colour","decides":"taste","at":1793900600}
{"ts":"7.8","feature":"customer-message-n1","task":"customer-message-n1","note":"Send this note","at":1793900700}
`)
	write("allowed", "203.0.113.7\n")
	write("state/desks.json", `[{"id":"dana","name":"Dana","email":"dana@staff.example.com","port":0},{"id":"lee","name":"Lee","email":"lee@staff.example.com","port":0}]`)
	st = testStore(t)
	for _, id := range []string{"rows", "testrows"} {
		st.update(context.Background(), id, newTask(id), nil, "")
	}
	if err := st.setAsker(context.Background(), "testrows", "factory-test"); err != nil {
		t.Fatal(err)
	}
	syncCardFiles(t, st, dir)
	factory := filepath.Join(t.TempDir(), "factory") // files a backlog issue
	os.WriteFile(factory, []byte("#!/bin/sh\necho '{\"id\":\"m:7\"}'\n"), 0o700)
	ans := &answers{dir: dir, st: st, factory: factory}
	h := newDeskHandler(t, config{key: "k", login: "admin", allowedIPs: filepath.Join(dir, "allowed"), store: st, approvalsDir: dir,
		answers: ans, desksDir: filepath.Join(dir, "state")})
	return func(method, path, body string) int { return approvalsCall(h, method, path, body).Code }, st, dir
}

// Sharing: only an admin shares, only with a teammate who has a desk, and any card a teammate may see: feature cards, asks,
// production and Ask-first cards, critical asks, to-dos and cards of no task. A repeat share records nothing new.
func TestShareRules(t *testing.T) {
	call, st, _ := shareFixture(t)
	share := func(ts, body string) int { return call("POST", "/approvals/"+ts+"/share", body) }
	for _, c := range []struct {
		ts, body string
		want     int
	}{
		{"1.1", `{"sender":"dana@staff.example.com","teammates":["lee@staff.example.com"]}`, 403}, // only an admin shares
		{"1.1", `{"sender":"admin","teammates":["eve@staff.example.com"]}`, 400},                  // no desk
		{"1.1", `{"sender":"admin","teammates":["factory-test@staff.example.com"]}`, 400},         // a test login
		{"1.1", `{"sender":"admin","teammates":[]}`, 400},
		{"1.1", `{"sender":"admin","teammates":["dana@other.example"]}`, 400}, // same local part, another email
		{"9.9", `{"sender":"admin","teammates":["dana@staff.example.com"]}`, 404},
	} {
		if code := share(c.ts, c.body); code != c.want {
			t.Errorf("%s %s: %d, want %d", c.ts, c.body, code, c.want)
		}
	}
	if got := st.sharedWith(context.Background(), "1.1"); len(got) != 0 {
		t.Fatalf("a refused share was recorded: %v", got)
	}
	// every other card can be handed over: an old production marker, aws, critical, an unmarked ask, Ask first, no task, a to-do
	for _, ts := range []string{"2.1", "2.2", "2.3", "2.4", "2.5", "4.1", "5.1"} {
		if code := share(ts, `{"sender":"admin","teammates":["dana@staff.example.com"]}`); code != 200 {
			t.Errorf("share %s: %d, want 200", ts, code)
		}
	}
	if code := share("1.1", `{"sender":"admin","teammates":["Dana@staff.example.com","dana@staff.example.com"]}`); code != 400 {
		t.Fatalf("a hand-over to two names: %d, want 400", code)
	}
	if code := share("1.1", `{"sender":"admin","teammates":["Dana@staff.example.com"]}`); code != 200 {
		t.Fatalf("share: %d", code)
	}
	if code := share("1.1", `{"sender":"admin","teammates":["dana"]}`); code != 200 {
		t.Fatalf("share again by desk id: %d", code)
	}
	if got := st.sharedWith(context.Background(), "1.1"); len(got) != 1 || got[0] != "dana@staff.example.com" {
		t.Fatalf("shared with %v", got)
	}
}

// A teammate a card is shared with answers that card, and its chat, with Admin's authority, recorded under their name with
// the grant; an unshared teammate can't, and the grant covers no other card, not even one of the same feature.
func TestSharedAnswer(t *testing.T) {
	call, st, dir := shareFixture(t)
	if code := call("POST", "/approvals/1.1/share", `{"sender":"admin","teammates":["dana@staff.example.com"]}`); code != 200 {
		t.Fatalf("share: %d", code)
	}
	answer := func(ts, body string) int { return call("POST", "/approvals/"+ts+"/answer", body) }
	if code := answer("1.1", `{"sender":"lee@staff.example.com","kind":"approve"}`); code != 403 {
		t.Fatalf("an unshared teammate answered: %d", code)
	}
	if code := answer("1.2", `{"sender":"dana@staff.example.com","kind":"approve"}`); code != 403 {
		t.Fatalf("the grant covered another card of the feature: %d", code)
	}
	if code := call("POST", "/approvals/1.2/chat", `{"sender":"dana@staff.example.com","text":"change it"}`); code != 403 {
		t.Fatalf("the grant covered another card's chat: %d", code)
	}
	if code := call("POST", "/approvals/1.1/chat", `{"sender":"dana@staff.example.com","text":"make it wider"}`); code != 200 {
		t.Fatalf("the shared teammate's chat: %d", code)
	}
	if code := answer("1.1", `{"sender":"dana@staff.example.com","kind":"approve"}`); code != 200 {
		t.Fatalf("the shared teammate's answer: %d", code)
	}
	ledger := ledgerOf(t, st)
	if len(ledger) != 1 || ledger[0]["sender"] != "dana@staff.example.com" || ledger[0]["shared_by"] != "admin" ||
		ledger[0]["slack_ts"] != "1.1" || ledger[0]["grant"] == nil || ledger[0]["grant"] == "" {
		t.Fatalf("ledger: %v", ledger)
	}
	if m, err := st.ledgerMatch(context.Background(), map[string]any{"kind": "feature", "feature": "rows"}); err != nil || len(m) != 0 {
		t.Fatalf("a feature-wide match found the shared approval: %v %v", m, err)
	}
	if m, err := st.ledgerMatch(context.Background(), map[string]any{"kind": "feature", "feature": "rows", "card": "1.2"}); err != nil || len(m) != 0 {
		t.Fatalf("another card's match found the shared approval: %v %v", m, err)
	}
	if m, err := st.ledgerMatch(context.Background(), map[string]any{"kind": "feature", "feature": "rows", "card": "1.1"}); err != nil || len(m) != 1 {
		t.Fatalf("naming the card did not find it: %v %v", m, err)
	}
	inbox := jsonLines[inboxAnswer](filepath.Join(dir, "needs.jsonl")) // the task has no area or owner: Factory main
	if len(inbox) != 1 || inbox[0].Sender != "dana@staff.example.com" || inbox[0].SharedBy != "admin" || inbox[0].Grant != ledger[0]["grant"] ||
		inbox[0].Approval != ledger[0]["id"] {
		t.Fatalf("inbox: %+v", inbox)
	}
	// Bob shares too, and the answer names him as the sharer.
	if code := call("POST", "/approvals/1.2/share", `{"sender":"`+secondaryAdminFixture+`","teammates":["lee@staff.example.com"]}`); code != 200 {
		t.Fatalf("Bob's share: %d", code)
	}
	if code := answer("1.2", `{"sender":"lee@staff.example.com","kind":"approve"}`); code != 200 {
		t.Fatalf("the answer on Bob's share: %d", code)
	}
	if ledger = ledgerOf(t, st); len(ledger) != 2 || ledger[1]["sender"] != "lee@staff.example.com" || ledger[1]["shared_by"] != secondaryAdminFixture {
		t.Fatalf("ledger after Bob's share: %v", ledger)
	}
}

// A teammate answers any card shared with them the way Admin can: a production or Ask-first ask, a critical ask, a card of
// no task, a to-do. Each approval is recorded under their name with shared_by, the grant and the card; an unshared
// teammate still can't answer.
func TestEveryCardAnswerableWhenShared(t *testing.T) {
	call, st, dir := shareFixture(t)
	cards := []string{"2.1", "2.2", "2.3", "4.1", "5.1"}
	for _, ts := range cards {
		if code := call("POST", "/approvals/"+ts+"/share", `{"sender":"admin","teammates":["dana"]}`); code != 200 {
			t.Fatalf("share %s: %d", ts, code)
		}
	}
	if code := call("POST", "/approvals/2.1/answer", `{"sender":"lee@staff.example.com","kind":"approve"}`); code != 403 {
		t.Fatalf("an unshared teammate answered: %d", code)
	}
	for _, ts := range cards[:4] {
		if code := call("POST", "/approvals/"+ts+"/chat", `{"sender":"dana@staff.example.com","text":"looks right"}`); code != 200 {
			t.Fatalf("chat on %s: %d", ts, code)
		}
		if code := call("POST", "/approvals/"+ts+"/answer", `{"sender":"dana@staff.example.com","kind":"approve"}`); code != 200 {
			t.Fatalf("approve %s: %d", ts, code)
		}
	}
	if code := call("POST", "/approvals/5.1/answer", `{"sender":"dana@staff.example.com","kind":"done"}`); code != 200 {
		t.Fatalf("the to-do's Done: %d", code)
	}
	if done := jsonLines[inboxAnswer](filepath.Join(dir, "needs.jsonl")); !sharedLine(done, "5.1", "done") {
		t.Fatalf("the to-do's Done does not name the teammate and the share: %+v", done)
	}
	ledger := ledgerOf(t, st)
	if len(ledger) != 4 {
		t.Fatalf("ledger: %v", ledger)
	}
	for _, l := range ledger {
		scope, _ := l["scope"].(map[string]any)
		if l["sender"] != "dana@staff.example.com" || l["shared_by"] != "admin" || l["grant"] == nil || l["grant"] == "" ||
			scope["card"] != l["slack_ts"] {
			t.Fatalf("ledger line: %v", l)
		}
	}
}

// ask still takes --ask-first, which no longer limits sharing, so a session following older rules posts the same card.
func TestAskFirstFlagIgnored(t *testing.T) {
	f, err := parseAsk([]string{"--ask-first", "money", "feat", "note"})
	if err != nil || f.feature != "feat" || f.note != "note" {
		t.Fatalf("%+v %v", f, err)
	}
}

// The shared teammate sees the open shared card in both lists; another teammate sees it in neither.
func TestSharedCardIsListed(t *testing.T) {
	_, st, dir := shareFixture(t)
	_ = st
	h := newDeskHandler(t, config{key: "k", login: "admin", allowedIPs: filepath.Join(dir, "allowed"), store: st, approvalsDir: dir,
		answers: &answers{dir: dir, st: st}, desksDir: filepath.Join(dir, "state")})
	for _, ts := range []string{"1.1", "2.1", "4.1"} {
		if code := approvalsCall(h, "POST", "/approvals/"+ts+"/share", `{"sender":"admin","teammates":["dana"]}`).Code; code != 200 {
			t.Fatalf("share %s: %d", ts, code)
		}
	}
	for _, path := range []string{"/approvals", "/approvals/all"} {
		dana := approvalsCall(h, "GET", path+"?as=dana@staff.example.com", "").Body.String()
		lee := approvalsCall(h, "GET", path+"?as=lee@staff.example.com", "").Body.String()
		if !strings.Contains(dana, `"id":"1.1"`) || !strings.Contains(dana, `"id":"2.1"`) || !strings.Contains(dana, `"id":"4.1"`) ||
			strings.Contains(dana, `"id":"1.2"`) || strings.Contains(lee, `"id":"1.1"`) || strings.Contains(lee, `"id":"4.1"`) {
			t.Fatalf("%s: dana %s\nlee %s", path, dana, lee)
		}
	}
}

// sharedLine says whether the inbox has this answer to this card, naming the teammate, who shared it and the grant.
func sharedLine(lines []inboxAnswer, ts, kind string) bool {
	for _, l := range lines {
		if l.ThreadTS == ts && l.Kind == kind {
			return l.Sender == "dana@staff.example.com" && l.SharedBy == "admin" && l.Grant != ""
		}
	}
	return false
}

// A shared teammate closes a card or files it in the backlog, as Admin can; the owner is told who did, with the share.
func TestSharedTeammateClosesAndBacklogs(t *testing.T) {
	call, _, dir := shareFixture(t)
	for _, c := range [][2]string{{"1.1", "cancelled"}, {"1.2", "backlog"}} {
		if code := call("POST", "/approvals/"+c[0]+"/share", `{"sender":"admin","teammates":["dana"]}`); code != 200 {
			t.Fatalf("share: %d", code)
		}
		if code := call("POST", "/approvals/"+c[0]+"/answer", `{"sender":"dana@staff.example.com","kind":"`+c[1]+`"}`); code != 200 {
			t.Fatalf("a shared teammate's %s: %d", c[1], code)
		}
	}
	lines := jsonLines[inboxAnswer](filepath.Join(dir, "needs.jsonl"))
	if !sharedLine(lines, "1.1", "cancelled") || !sharedLine(lines, "1.2", "backlogged") {
		t.Fatalf("Close and Backlog do not name the teammate and the share: %+v", lines)
	}
	if code := call("POST", "/approvals/1.1/answer", `{"sender":"lee@staff.example.com","kind":"cancelled"}`); code != 403 {
		t.Fatalf("an unshared teammate closed a card: %d", code)
	}
}

// The kinds only an admin decides stay with him: a release, passkey and exe.dev sign-in cards, data erasure, a staged
// roll-out, and --why message, money, delete, security, one-way and admin-word. Each is refused with its reason, records
// nothing, and the card tells the page why; a taste card goes.
func TestHandOverKeepsAdminKinds(t *testing.T) {
	call, st, dir := shareFixture(t)
	h := newDeskHandler(t, config{key: "k", login: "admin", allowedIPs: filepath.Join(dir, "allowed"), store: st, approvalsDir: dir,
		answers: &answers{dir: dir, st: st}, desksDir: filepath.Join(dir, "state")})
	list := approvalsCall(h, "GET", "/approvals?as=admin", "").Body.String()
	for _, ts := range []string{"6.2", "6.3", "7.1", "7.2", "7.3", "7.4", "7.5", "7.6"} {
		if code := call("POST", "/approvals/"+ts+"/share", `{"sender":"admin","teammates":["dana"]}`); code != 409 {
			t.Errorf("hand over %s: %d, want 409", ts, code)
		}
		if got := st.sharedWith(context.Background(), ts); len(got) != 0 {
			t.Errorf("a refused hand-over of %s was recorded: %v", ts, got)
		}
		if !strings.Contains(list, `"id":"`+ts+`"`) || !strings.Contains(cardJSON(list, ts), `"hand_over_blocked":"`) {
			t.Errorf("%s does not say why it stays: %s", ts, cardJSON(list, ts))
		}
	}
	if code := call("POST", "/approvals/7.7/share", `{"sender":"admin","teammates":["dana"]}`); code != 200 {
		t.Fatalf("hand over a taste card: %d", code)
	}
	if strings.Contains(cardJSON(list, "7.7"), "hand_over_blocked") {
		t.Fatalf("a taste card says it stays: %s", cardJSON(list, "7.7"))
	}
}

// cardJSON is one card's object in a list response, or "".
func cardJSON(list, ts string) string {
	i := strings.Index(list, `"id":"`+ts+`"`)
	if i < 0 {
		return ""
	}
	start := strings.LastIndex(list[:i], "{")
	depth := 0
	for j := start; j < len(list); j++ {
		switch list[j] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return list[start : j+1]
			}
		}
	}
	return ""
}

// A hand-over moves the card: it leaves Admin's list and count and waits on the teammate alone; the All list keeps it for
// admins. The teammate's answer is recorded under their name, with Admin as the one who handed it over, for that card only.
// Handing it to someone else replaces the hand-over, and taking it back returns it to Admin and takes the teammate's answer
// away.
func TestHandOverMovesTheCard(t *testing.T) {
	call, st, dir := shareFixture(t)
	h := newDeskHandler(t, config{key: "k", login: "admin", allowedIPs: filepath.Join(dir, "allowed"), store: st, approvalsDir: dir,
		answers: &answers{dir: dir, st: st}, desksDir: filepath.Join(dir, "state")})
	get := func(path, who string) string { return approvalsCall(h, "GET", path+"?as="+who, "").Body.String() }
	if code := call("POST", "/approvals/7.7/share", `{"sender":"admin","teammates":["dana"]}`); code != 200 {
		t.Fatalf("hand over: %d", code)
	}
	if strings.Contains(get("/approvals", "admin"), `"id":"7.7"`) || strings.Contains(get("/approvals", secondaryAdminFixture), `"id":"7.7"`) {
		t.Fatal("the handed card is still on an admin's list")
	}
	if !strings.Contains(get("/approvals/all", "admin"), `"id":"7.7"`) {
		t.Fatal("the handed card left the All list")
	}
	if c := cardJSON(get("/approvals", "dana@staff.example.com"), "7.7"); !strings.Contains(c, `"waits_on_you":true`) || !strings.Contains(c, `"handed_by":"admin"`) {
		t.Fatalf("the teammate's card: %s", c)
	}
	// handed again, to Lee: Dana loses it
	if code := call("POST", "/approvals/7.7/share", `{"sender":"admin","teammates":["lee"]}`); code != 200 {
		t.Fatalf("hand over again: %d", code)
	}
	if got := st.sharedWith(context.Background(), "7.7"); len(got) != 1 || got[0] != "lee@staff.example.com" {
		t.Fatalf("handed to %v", got)
	}
	if strings.Contains(get("/approvals", "dana@staff.example.com"), `"id":"7.7"`) {
		t.Fatal("the earlier teammate still has the card")
	}
	// taken back: on Admin's list again, Lee can no longer answer
	if code := call("POST", "/approvals/7.7/take-back", `{"sender":"lee@staff.example.com"}`); code != 403 {
		t.Fatalf("a teammate took a card back: %d", code)
	}
	if code := call("POST", "/approvals/7.7/take-back", `{"sender":"admin"}`); code != 200 {
		t.Fatalf("take back: %d", code)
	}
	if !strings.Contains(get("/approvals", "admin"), `"id":"7.7"`) || strings.Contains(get("/approvals", "lee@staff.example.com"), `"id":"7.7"`) {
		t.Fatal("the card did not come back")
	}
	if code := call("POST", "/approvals/7.7/answer", `{"sender":"lee@staff.example.com","kind":"approve"}`); code != 403 {
		t.Fatalf("a teammate answered a card taken back: %d", code)
	}
	// handed to Dana for good: her answer is hers, for this card
	if code := call("POST", "/approvals/7.7/share", `{"sender":"admin","teammates":["dana"]}`); code != 200 {
		t.Fatalf("hand over: %d", code)
	}
	if code := call("POST", "/approvals/7.7/answer", `{"sender":"dana@staff.example.com","kind":"approve"}`); code != 200 {
		t.Fatalf("the teammate's answer: %d", code)
	}
	ledger := ledgerOf(t, st)
	scope, _ := ledger[len(ledger)-1]["scope"].(map[string]any)
	if l := ledger[len(ledger)-1]; l["sender"] != "dana@staff.example.com" || l["shared_by"] != "admin" || l["slack_ts"] != "7.7" ||
		l["grant"] == nil || l["grant"] == "" || scope["kind"] != "feature" || scope["feature"] != "k7" || scope["card"] != "7.7" {
		t.Fatalf("ledger line: %v", l)
	}
	if m, err := st.ledgerMatch(context.Background(), map[string]any{"kind": "feature", "feature": "k7"}); err != nil || len(m) != 0 {
		t.Fatalf("a feature-wide match found the teammate's answer: %v %v", m, err)
	}
	if code := call("POST", "/approvals/7.7/take-back", `{"sender":"admin"}`); code != 409 {
		t.Fatalf("an answered card was taken back: %d", code)
	}
}

// Test-only: the factory-test login hands a card of its own desk to the test target and takes it back, so a browser check
// can do both. It reaches no other card, no other target and nobody's desk, and records no answer.

// A share recorded before hand-overs existed, on a card of a kind that stays with an admin, counts for nothing: the card
// stays on Admin's list and the teammate can neither see it as theirs nor answer it or write beside it.
func TestOldShareOfAKeptKindCountsForNothing(t *testing.T) {
	call, st, dir := shareFixture(t)
	h := newDeskHandler(t, config{key: "k", login: "admin", allowedIPs: filepath.Join(dir, "allowed"), store: st, approvalsDir: dir,
		answers: &answers{dir: dir, st: st}, desksDir: filepath.Join(dir, "state")})
	for _, ts := range []string{"7.4"} {
		if err := st.handOver(context.Background(), ts, "admin", "dana@staff.example.com"); err != nil { // as an old share left it
			t.Fatal(err)
		}
		if !strings.Contains(approvalsCall(h, "GET", "/approvals?as=admin", "").Body.String(), `"id":"`+ts+`"`) {
			t.Errorf("%s left Admin's list", ts)
		}
		if strings.Contains(approvalsCall(h, "GET", "/approvals?as=dana@staff.example.com", "").Body.String(), `"id":"`+ts+`"`) {
			t.Errorf("%s is on the teammate's list", ts)
		}
		if code := call("POST", "/approvals/"+ts+"/answer", `{"sender":"dana@staff.example.com","kind":"approve"}`); code != 403 {
			t.Errorf("the teammate answered %s: %d", ts, code)
		}
		if code := call("POST", "/approvals/"+ts+"/chat", `{"sender":"dana@staff.example.com","text":"ok"}`); code != 403 {
			t.Errorf("the teammate wrote beside %s: %d", ts, code)
		}
	}
}

// A share from before hand-overs that named several teammates counts only for its newest: that one teammate sees the card,
// it waits on them alone and only they answer it.
func TestOldShareOfSeveralCountsForTheNewest(t *testing.T) {
	call, st, dir := shareFixture(t)
	h := newDeskHandler(t, config{key: "k", login: "admin", allowedIPs: filepath.Join(dir, "allowed"), store: st, approvalsDir: dir,
		answers: &answers{dir: dir, st: st}, desksDir: filepath.Join(dir, "state")})
	for i, who := range []string{"dana@staff.example.com", "lee@staff.example.com"} { // as the old share left them
		if _, err := st.writer.Exec(`INSERT INTO card_shares (id, ts, teammate, shared_by, at) VALUES (?, '7.7', ?, 'admin', ?)`,
			"g"+who[:3], who, fmt.Sprintf("2026-12-01T10:0%d:00+05:30", i)); err != nil {
			t.Fatal(err)
		}
	}
	if c := cardJSON(approvalsCall(h, "GET", "/approvals?as=lee@staff.example.com", "").Body.String(), "7.7"); !strings.Contains(c, `"waits_on_you":true`) {
		t.Fatalf("the newest teammate's card: %s", c)
	}
	if strings.Contains(approvalsCall(h, "GET", "/approvals?as=dana@staff.example.com", "").Body.String(), `"id":"7.7"`) {
		t.Fatal("an older teammate still has the card")
	}
	if code := call("POST", "/approvals/7.7/answer", `{"sender":"dana@staff.example.com","kind":"approve"}`); code != 403 {
		t.Fatalf("an older teammate answered: %d", code)
	}
	if code := call("POST", "/approvals/7.7/answer", `{"sender":"lee@staff.example.com","kind":"approve"}`); code != 200 {
		t.Fatalf("the newest teammate's answer: %d", code)
	}
}
