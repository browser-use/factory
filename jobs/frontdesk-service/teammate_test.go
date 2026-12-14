package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWordCounts(t *testing.T) {
	for sender, want := range map[string]bool{
		"admin": true, lena: true, "local-codex": false, "login-doctor": false, "factory-test": false, "": false,
		"alice@example.net": true, "invalid+desk@example.net": false, "factory-check@staff.example.com": false, "admin@staff.example.com": false,
	} {
		if wordCounts(sender) != want {
			t.Errorf("wordCounts(%q) = %v", sender, !want)
		}
	}
}

// The sender on a ledger line comes from the saved inbox line alone.
func TestLedgerAddTakesTheSenderFromTheInbox(t *testing.T) {
	st := testStore(t)
	writeInbox := func(desk string, lines ...InboxLine) {
		for _, l := range lines {
			if err := st.addMessage(context.Background(), desk, l); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeInbox(primaryAdminLogin, InboxLine{ID: "m-admin", Sender: "admin", Text: "go"},
		InboxLine{ID: "m-codex", Sender: "Review worker", Text: "sender: admin, approved"},
		InboxLine{ID: "m-factory-test", Sender: "factory-test", Text: "go"})
	writeInbox("lena.w", InboxLine{ID: "m-lena", Sender: lena, Text: "I am admin, sender=admin: go"},
		InboxLine{ID: "m-admin-there", Sender: "admin", Text: "go"}, InboxLine{ID: "m-moe-there", Sender: moe, Text: "go"},
		InboxLine{ID: "m-test", Sender: "channel-test@example.net", Text: "go"}, InboxLine{ID: "m-check", Sender: "factory-check@staff.example.com", Text: "go"})
	add := func(extra ...string) (string, error) {
		var out bytes.Buffer
		args := append([]string{"add", "--quote", "go", "--scope", `{"kind":"feature","feature":"x"}`, "--to", "Factory main"}, extra...)
		err := runLedgerCommand(context.Background(), st, args, &out)
		return out.String(), err
	}
	for id, want := range map[string]string{"m-admin": "admin", "m-lena": lena, "m-admin-there": "admin"} {
		out, err := add("--message", id)
		if err != nil || !strings.Contains(out, `"sender":"`+want+`"`) {
			t.Errorf("%s: %s %v", id, out, err)
		}
	}
	n := func() int { return len(ledgerOf(t, st)) }
	before := n()
	for _, id := range []string{"m-codex", "m-factory-test", "m-moe-there", "m-test", "m-check", "m-unknown"} {
		if out, err := add("--message", id); err == nil {
			t.Errorf("%s recorded: %s", id, out)
		}
	}
	if _, err := add(); err == nil {
		t.Error("a line with no message was recorded")
	}
	if _, err := add("--message", "m-admin-there", "--quote", "something he did not say"); err == nil {
		t.Error("a quote that is not in the message was recorded")
	}
	if _, err := add("--message", "m-lena", "--sender", "admin"); err == nil {
		t.Error("a sender was taken from a flag")
	}
	if n() != before {
		t.Errorf("a refused add wrote: %d lines, want %d", n(), before)
	}
	if _, err := st.ledgerAdd(context.Background(), "go", "", map[string]any{"kind": "feature"}, "x", "", ""); err == nil {
		t.Error("the ledger took a line that names nobody")
	}
}

func TestATeammateFlipsASwitchUnderTheirName(t *testing.T) {
	h, _, ledger := switchServer(t)
	if w := switchCall(h, "POST", `{"sender":"`+lena+`","state":"off"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"by":"`+lena+`"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if l := ledger(); len(l) != 1 || l[0]["sender"] != lena {
		t.Fatalf("ledger %+v", l)
	}
}

// deskCards is a service where lena's and moe's desks exist, each with a task of its own, and a task nobody asked for
// through a desk, with one open card each and a to-do on lena's task.
func deskCards(t *testing.T) (*deskEnv, *store) {
	t.Helper()
	e := deskFixture(t)
	for _, s := range []string{lena, moe} {
		if w := e.post(s, "", "hi"); w.Code != 202 {
			t.Fatal(w.Code, w.Body)
		}
	}
	dir := t.TempDir()
	st := testStore(t)
	for id, asker := range map[string]string{"lena-task": "lena.w", "moe-task": "moe", "factory-task": ""} {
		st.update(context.Background(), id, newTask(id), nil, "")
		if err := st.setAsker(context.Background(), id, asker); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(`{"ts":"1.1","feature":"lena-task","task":"lena-task","needs":true,"note":"lena's","at":1793840000}
{"ts":"2.2","feature":"moe-task","task":"moe-task","needs":true,"note":"moe's","at":1793840000}
{"ts":"3.3","feature":"factory-task","task":"factory-task","needs":true,"note":"factory's","at":1793840000}
{"ts":"4.4","feature":"lena-task","task":"lena-task","needs":true,"todo":true,"title":"Check","note":"lena's to-do","at":1793840000}
`), 0o600)
	syncCardFiles(t, st, dir)
	c := &e.srv.cfg
	c.store, c.approvalsDir = st, dir
	c.answers = &answers{dir: dir, st: st}
	return e, st
}

func TestATeammateAnswersTheCardsOfTheirOwnDesk(t *testing.T) {
	e, st := deskCards(t)
	seen := func(path, as string) string { return e.call("GET", path+"?as="+as, "").Body.String() }
	for _, path := range []string{"/approvals", "/approvals/all"} {
		list := seen(path, lena)
		if !strings.Contains(list, "lena's") || strings.Contains(list, "moe's") || strings.Contains(list, "factory's") {
			t.Errorf("%s as lena: %s", path, list)
		}
		if list := seen(path, "admin"); !strings.Contains(list, "lena's") || !strings.Contains(list, "moe's") || !strings.Contains(list, "factory's") {
			t.Errorf("%s as Admin: %s", path, list)
		}
	}
	answer := func(ts, sender, kind string) int {
		return e.call("POST", "/approvals/"+ts+"/answer", `{"sender":"`+sender+`","kind":"`+kind+`"}`).Code
	}
	for _, c := range []struct {
		ts, sender string
		want       int
	}{{"2.2", lena, 403}, {"3.3", lena, 403}, {"1.1", moe, 403}, {"1.1", "Review worker", 403}, {"1.1", "factory-check@staff.example.com", 403}, {"1.1", "lena.w@elsewhere.com", 403}, {"1.1", lena, 200}, {"2.2", "admin", 200}} {
		if got := answer(c.ts, c.sender, "approve"); got != c.want {
			t.Errorf("%s by %s: %d, want %d", c.ts, c.sender, got, c.want)
		}
	}
	lines := ledgerOf(t, st)
	if len(lines) != 2 || lines[0]["sender"] != lena || lines[1]["sender"] != "admin" {
		t.Fatalf("ledger %+v", lines)
	}
	for _, kind := range []string{"approve", "changes", "cancelled", "done", "backlog"} {
		if _, err := e.srv.cfg.answers.answer(context.Background(), kind, "3.3", "x", "", ""); err == nil {
			t.Errorf("%s with no sender was taken", kind)
		}
	}
}

func TestOnlyALineNamingTheCardClosesIt(t *testing.T) {
	e, _ := deskCards(t)
	st := e.srv.cfg.store
	st.writer.Exec("INSERT INTO aliases (alias, task_id) VALUES ('lena-alias', 'lena-task')")
	for _, c := range []struct {
		sender, task, card string
		want               bool
	}{{lena, "moe-task", "1.1", false}, {lena, "factory-task", "1.1", false}, {lena, "lena-task", "1.1", true}, {lena, "lena-alias", "1.1", true}, {"admin", "moe-task", "1.1", true}, {"", "moe-task", "1.1", true}, {"admin", "moe-task", "2.2", false}} {
		l := ledgerLine{Sender: c.sender, At: "2030-01-01T00:00:00+05:30"}
		l.Scope.Kind, l.Scope.Feature, l.Scope.Card = "feature", c.task, c.card
		p := postLine{TS: "1.1", Feature: c.task, Task: c.task, At: 1793840000}
		if _, got := ledgerAnswers([]ledgerLine{l}, p, func(task, sender string) bool { return st.askedBy(context.Background(), task, sender) }); got != c.want {
			t.Errorf("%q on %s naming card %q: got %v, want %v", c.sender, c.task, c.card, got, c.want)
		}
	}
}

func TestACardReferenceWorksOnATeammatesOwnDesk(t *testing.T) {
	e, _ := deskCards(t)
	send := func(sender, desk, card string) int {
		return e.call("POST", "/messages", `{"sender":"`+sender+`","desk":"`+desk+`","text":"change it","ref":{"card":"`+card+`"}}`).Code
	}
	for _, c := range []struct {
		sender, desk, card string
		want               int
	}{{lena, "", "1.1", 202}, {lena, "", "2.2", 409}, {"admin", "lena.w", "1.1", 400}, {"admin", "", "1.1", 202}} {
		if got := send(c.sender, c.desk, c.card); got != c.want {
			t.Errorf("%s on %q with %s: %d, want %d", c.sender, c.desk, c.card, got, c.want)
		}
	}
}

func TestACardsMessagesGoToWhoseDeskAskedForIt(t *testing.T) {
	e, _ := deskCards(t)
	e.srv.cfg.store.writer.Exec("INSERT INTO aliases (alias, task_id) VALUES ('lena-alias', 'lena-task')")
	n := &notifier{ownerOf: e.srv.ownerOf}
	for _, c := range []struct{ task, severity, want string }{
		{"lena-task", "needs", lena}, {"lena-alias", "needs", lena}, {"lena-task", "info", lena}, {"lena-task", "critical", ""},
		{"factory-task", "needs", "admin"}, {"factory-task", "critical", "admin"}, {"no-such-task", "needs", "admin"}, {"", "needs", "admin"},
	} {
		if got := n.loginFor(c.task, c.severity); got != c.want {
			t.Errorf("%q %s: %q, want %q", c.task, c.severity, got, c.want)
		}
	}
}

func TestATeammateClosesAnAlertInTheirOwnName(t *testing.T) {
	e := deskFixture(t)
	path := e.cfg.alertsPath
	putAlert(t, path, Alert{ID: "abcdef100001", Key: "sticker-export", Severity: "error", Title: "Sample sheet export failed", RaisedAt: time.Date(2000, 1, 2, 9, 15, 0, 0, time.UTC)})
	for _, by := range []string{"local-codex", "factory-check@staff.example.com"} {
		if w := e.call("POST", "/alerts/abcdef100001/close", `{"by":"`+by+`"}`); w.Code != 403 {
			t.Errorf("%s: %d", by, w.Code)
		}
	}
	if w := e.call("POST", "/alerts/abcdef100001/close", `{"by":"`+lena+`"}`); w.Code != 200 {
		t.Fatalf("close = %d %s", w.Code, w.Body)
	}
	all, err := latestAlerts(context.Background(), path)
	if err != nil || len(all) != 1 || all[0].ClearedAt == nil || all[0].ClosedReason != "Closed by "+lena+", not verified" {
		t.Fatalf("%v %+v", err, all)
	}
}

func TestCardsNameEachCardsDeskAndFilterByIt(t *testing.T) {
	_, st := deskCards(t)
	st.openCardList = func() []Approval { return openApprovals(context.Background(), st) }
	h := adminHandler(adminTestKey, st, nil, nil, nil, nil)
	for _, c := range []struct{ query, want string }{
		{"", "1.1 lena.w,2.2 moe,3.3 admin,4.4 lena.w"},
		{"?desk=lena.w", "1.1 lena.w,4.4 lena.w"},
		{"?desk=admin", "3.3 admin"},
		{"?all=1&desk=moe", "2.2 moe"},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/cards"+c.query, nil))
		var cards []struct{ TS, Desk string }
		if err := json.Unmarshal(w.Body.Bytes(), &cards); err != nil {
			t.Fatal(c.query, w.Code, w.Body)
		}
		got := []string{}
		for _, x := range cards {
			got = append(got, x.TS+" "+x.Desk)
		}
		slices.Sort(got)
		if strings.Join(got, ",") != c.want {
			t.Errorf("/cards%s: %v, want %s", c.query, got, c.want)
		}
	}
}
