package frontdesk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// chatFixture is two versions' worth of cards of one task, on a store and a page handler.
func chatFixture(t *testing.T) (*answers, *store, func(method, ts, body string) (int, string), http.Handler) {
	t.Helper()
	dir := t.TempDir()
	st := testStore(t)
	post := func(ts, task, changes string) {
		raw, _ := json.Marshal(postLine{TS: ts, Feature: task, Task: task, Note: "Build it", Title: "Build it", Changes: changes, At: 1793840000, Images: []string{}})
		if err := st.recordCard(context.Background(), ts, cardWrite{Action: "posted", Task: task, Title: "Build it", Kind: "approval", Post: string(raw)}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	post("1.1", "rows", "")
	post("2.2", "rows", "took it out")
	if err := st.update(context.Background(), "rows", func(t *Task) { t.Title, t.Session = "Rows", "rows-worker" }, &TaskEvent{Text: "started"}, ""); err != nil {
		t.Fatal(err)
	}
	allowed := filepath.Join(dir, "allowed")
	if err := os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ans := &answers{dir: dir, st: st}
	h := newHandler(config{key: "k", login: "admin", allowedIPs: allowed, store: st, approvalsDir: dir, answers: ans})
	call := func(method, ts, body string) (int, string) {
		rec := approvalsCall(h, method, "/approvals/"+ts+"/chat?as=admin", body)
		return rec.Code, rec.Body.String()
	}
	return ans, st, call, h
}

func TestChatWordsKeepTheCardOpenAndNeverApprove(t *testing.T) {
	ans, st, call, _ := chatFixture(t)
	if code, _ := call("POST", "1.1", `{"sender":"dana@staff.example.com","text":"no"}`); code != 403 {
		t.Fatalf("a stranger wrote: %d", code)
	}
	if code, _ := call("POST", "1.1", `{"sender":"admin","text":"  "}`); code != 400 {
		t.Fatalf("empty words: %d", code)
	}
	for _, text := range []string{"approve", "take it out"} {
		if code, body := call("POST", "1.1", `{"sender":"admin","text":"`+text+`"}`); code != 200 {
			t.Fatalf("%d %s", code, body)
		}
	}
	if done, _ := ans.closedIDs(context.Background()); done["1.1"] {
		t.Fatal("the chat closed the card")
	}
	if lines := ledgerOf(t, st); len(lines) != 0 {
		t.Fatalf("words reached the ledger: %v", lines)
	}
	if got := len(openApprovals(context.Background(), st)); got != 2 {
		t.Fatalf("open cards: %d", got)
	}
	f, err := st.vmFacts(context.Background(), "rows", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if f.OpenIssues != 2 {
		t.Fatalf("each message is an issue, as a changes answer is: %d", f.OpenIssues)
	}
	if err := st.recordCard(context.Background(), "1.1", cardWrite{Action: "answered", Answer: "approved", By: "front-desk"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := appendJSONLine(ans.path("answered.jsonl"), map[string]any{"ts": "1.1", "kind": "approved"}); err != nil {
		t.Fatal(err)
	}
	if code, _ := call("POST", "1.1", `{"sender":"admin","text":"late"}`); code != 409 {
		t.Fatalf("words on a closed card: %d", code)
	}
}

func TestChatFollowsTheCardToItsNewVersion(t *testing.T) {
	ans, st, call, _ := chatFixture(t)
	if code, _ := call("POST", "1.1", `{"sender":"admin","text":"take it out"}`); code != 200 {
		t.Fatal(code)
	}
	if err := ans.chatReply(context.Background(), nil, "1.1", "Taking it out now.", true); err != nil {
		t.Fatal(err)
	}
	view, err := ans.chatView(context.Background(), "1.1")
	if err != nil {
		t.Fatal(err)
	}
	if view.Waiting || !view.Revising || len(view.Messages) != 2 || view.Messages[1].From != "worker" {
		t.Fatalf("after the reply: %+v", view)
	}
	if err := st.recordCard(context.Background(), "1.1", cardWrite{Action: "answered", Answer: "replaced", By: "2.2"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if st.newestVersion(context.Background(), "1.1") != "2.2" {
		t.Fatal("the old card does not lead to the new one")
	}
	if code, body := call("GET", "2.2", ""); code != 200 || !strings.Contains(body, "take it out") {
		t.Fatalf("%d %s", code, body)
	}
	open := openApprovals(context.Background(), st)
	if len(open) != 1 || open[0].ID != "2.2" || len(open[0].Versions) != 1 || open[0].Versions[0].ID != "1.1" {
		t.Fatalf("open: %+v", open)
	}
	if open[0].ChatFrom != "worker" || open[0].ChatAt.IsZero() {
		t.Fatalf("last word: %+v", open[0])
	}
}

func TestChatReachesTheWorkerOrTheDesk(t *testing.T) {
	ans, st, _, _ := chatFixture(t)
	state, sent := workerLive, []string{}
	failing := errors.New("no")
	var sendErr error
	ans.chatWorker = func(context.Context, string) (string, string, error) { return "rows-worker", state, nil }
	ans.sendChat = func(_ context.Context, session, text string) error {
		if sendErr != nil {
			return sendErr
		}
		sent = append(sent, session+"|"+text)
		return nil
	}
	ans.resume = func(task, ts, said, approval string) { t.Errorf("a chat started a worker: %s", said) }
	add := func(text string) {
		if err := st.addChat(context.Background(), "1.1", "admin", text, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	pending := func() int {
		rows, err := st.undeliveredChat(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	ctx := context.Background()

	// a failed send stays, and goes on the next pass
	add("one")
	sendErr = failing
	ans.deliverChat(ctx)
	if pending() != 1 || len(sent) != 0 {
		t.Fatalf("after a failed send: %d %v", pending(), sent)
	}
	sendErr = nil
	ans.deliverChat(ctx)
	if pending() != 0 || len(sent) != 1 || !strings.HasPrefix(sent[0], "rows-worker|") || !strings.Contains(sent[0], "admin: one") || !strings.Contains(sent[0], "never an approval") {
		t.Fatalf("after the send: %d %v", pending(), sent)
	}

	// no worker running: the words go to the desk of whoever the card is for, Admin's when no desk asked, once each
	state = workerNone
	add("two")
	ans.deliverChat(ctx)
	ans.deliverChat(ctx)
	got := peopleLines(ctx, st, primaryAdminLogin)
	if pending() != 0 || len(sent) != 1 || len(got) != 1 || got[0].Sender != "admin" || got[0].Ref == nil || got[0].Ref.Card != "1.1" || got[0].Ref.Task != "rows" ||
		!got[0].Ref.Chat || got[0].Text != "two" {
		t.Fatalf("Admin's desk: %+v", got)
	}
	// the words join the card's task's thread, and the desk reads where they were said
	if id, _ := st.taskIDStrict(ctx, "rows"); got[0].Task != id || id == "" || !strings.Contains(withFiles(got[0]), "Thread: "+id+" (said in its card's chat:") {
		t.Fatalf("thread of the chat words: %q in %q", got[0].Task, withFiles(got[0]))
	}
	if id, err := st.taskIDStrict(ctx, "rows"); err != nil || st.setAsker(ctx, id, "lena") != nil {
		t.Fatal(id, err)
	}
	add("three")
	ans.deliverChat(ctx)
	if got := peopleLines(ctx, st, "lena"); len(got) != 1 || got[0].Text != "three" || len(peopleLines(ctx, st, primaryAdminLogin)) != 1 {
		t.Fatalf("the asker's desk: %+v", got)
	}
	for _, inbox := range []string{"needs.jsonl", "inbox.jsonl"} {
		if _, err := os.Stat(ans.path(inbox)); err == nil {
			t.Errorf("a chat reached %s", inbox)
		}
	}
}

func TestEarlierVersionsAreOldestFirstAndSurviveALoop(t *testing.T) {
	older := map[string][]string{"3.3": {"2.2"}, "2.2": {"10.1", "1.1"}, "1.1": {"3.3"}}
	if got := strings.Join(earlierVersions(older, "3.3"), " "); got != "1.1 2.2 10.1" {
		t.Fatalf("got %s", got)
	}
}

// Every signed-in member reads a card's chat, whoever's desk asked for it.
func TestEveryMemberReadsACardsChat(t *testing.T) {
	_, st, call, h := chatFixture(t)
	if code, _ := call("POST", "1.1", `{"sender":"admin","text":"private words"}`); code != 200 {
		t.Fatal(code)
	}
	if err := st.setAsker(context.Background(), "rows", "alex"); err != nil {
		t.Fatal(err)
	}
	for who, want := range map[string]int{"admin": 200, "dana%40your-org.com": 200, "not%20a%20login": 400} {
		if code := approvalsCall(h, "GET", "/approvals/1.1/chat?as="+who, "").Code; code != want {
			t.Errorf("%s read: %d, want %d", who, code, want)
		}
	}
}

// A worker's reply on a card with no bell item yet becomes the card's one item, under the card's own title and kind.
func TestChatReplyIsTheCardsOneItem(t *testing.T) {
	ans, st, _, _ := chatFixture(t)
	notes := &notifier{db: st.db, writer: st.writer}
	for range 2 {
		if err := ans.chatReply(context.Background(), notes, "1.1", "Taking it out.", false); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	var severity, title string
	if err := st.db.QueryRow("SELECT COUNT(*), MAX(severity), MAX(title) FROM notifications WHERE url LIKE '/factory?card=1.1%'").Scan(&n, &severity, &title); err != nil || n != 1 || severity != "needs" || title != "Build it" {
		t.Fatalf("the card's items: %d %s %q %v", n, severity, title, err)
	}
}
