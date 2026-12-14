package frontdesk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func approvalsServer(t *testing.T) (http.Handler, string, *store) {
	t.Helper()
	dir := t.TempDir()
	allowed := filepath.Join(dir, "allowed")
	os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600)
	s := testStore(t)
	s.blobs = dirBlobs(t.TempDir())
	s.update(context.Background(), "approvals-on-page", func(t *Task) { t.Title = "A" }, nil, "")
	img, err := s.addImage(context.Background(), "approvals-on-page", "Mock up", "", "approval", "image/png", time.Date(2026, 11, 5, 1, 0, 0, 0, time.UTC), strings.NewReader("png"))
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) { os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600) }
	write("posts.jsonl", `{"ts":"1.1","feature":"approvals-on-page","task":"approvals-on-page","needs":false,"note":"pick one","at":1793840000,"images":["`+img+`"],"choices":[["A","rows"],["B","cards"]]}
{"ts":"2.2","feature":"signin","task":"signin","needs":true,"note":"Needs you: open the link","at":1793850000,"images":[]}
{"ts":"3.3","feature":"done","task":"done","needs":false,"note":"already answered","at":1793860000,"images":[]}
not json
`)
	write("answered.jsonl", `{"ts":"3.3","kind":"approved"}`+"\n")
	syncCardFiles(t, s, dir)
	ans := &answers{dir: dir, st: s}
	cfg := config{key: "k", login: "admin", allowedIPs: allowed, store: s, approvalsDir: dir, answers: ans}
	return newHandler(cfg), img, s
}

func approvalsCall(h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer k")
	r.Header.Set("X-Forwarded-For", "203.0.113.7")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestApprovalsListOpenPostsForAdminOnly(t *testing.T) {
	h, img, _ := approvalsServer(t)
	w := approvalsCall(h, "GET", "/approvals?as=admin", "")
	body := w.Body.String()
	if w.Code != 200 || strings.Contains(body, "already answered") || !strings.Contains(body, `"id":"1.1"`) || !strings.Contains(body, `"id":"2.2"`) {
		t.Fatalf("got %d %s", w.Code, body)
	}
	// newest first; both posts are cards, and the images and task come from the store
	if strings.Index(body, `"id":"2.2"`) > strings.Index(body, `"id":"1.1"`) ||
		!strings.Contains(body, `"id":"1.1","kind":"approval"`) || !strings.Contains(body, `"id":"2.2","kind":"ask"`) ||
		!strings.Contains(body, `"id":"`+img+`"`) || !strings.Contains(body, `"task":"approvals-on-page"`) ||
		!strings.Contains(body, `"letter":"B","label":"cards"`) {
		t.Fatalf("shape: %s", body)
	}
	if strings.Contains(body, `"task":"signin"`) {
		t.Fatalf("a post with no task must not name one: %s", body)
	}
	// a teammate sees nothing actionable
	if w := approvalsCall(h, "GET", "/approvals?as=dana@staff.example.com", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"approvals":[]`) {
		t.Fatalf("teammate: %d %s", w.Code, w.Body)
	}
	if w := approvalsCall(h, "GET", "/approvals", ""); w.Code != 400 {
		t.Fatalf("no viewer: %d", w.Code)
	}
}

func TestStoredFrameServedAsPage(t *testing.T) {
	s, st, _, _ := structuralFixture(t)
	allowed := filepath.Join(t.TempDir(), "allowed")
	if err := os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.cfg.allowedIPs = allowed
	const frame = `<main><h1>Full approved terms</h1></main>`
	const raw = `{"ts":"3.3","feature":"launch","task":"launch","title":"Question","note":"Short summary","frame":"` + frame + `"}`
	if err := st.recordCard(t.Context(), "3.3", cardWrite{Action: "posted", Task: "launch", Kind: "approval", Post: raw}, time.Now()); err != nil {
		t.Fatal(err)
	}
	list := openApprovals(t.Context(), st)
	r := approvalsCall(s.handler(), "GET", "/approvals/3.3/page?as=admin", "")
	want, err := cardHTML(s.cfg.docsDir, "Question", frame)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].Drawn || r.Code != http.StatusOK || r.Body.String() != want {
		t.Fatalf("legacy page missing or changed: cards=%+v status=%d", list, r.Code)
	}
}

func TestApprovalsClosedByTheLedger(t *testing.T) {
	h, _, _ := approvalsServer(t)
	_ = h
	dir := t.TempDir()
	write := func(name, body string) { os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600) }
	write("posts.jsonl", `{"ts":"1.1","feature":"unified-inbox","needs":true,"note":"a","at":1793853272}
{"ts":"2.2","feature":"other","needs":true,"note":"b","at":1793853272}
{"ts":"3.3","feature":"chat","needs":true,"note":"c","at":1793853272}
{"ts":"4.4","feature":"old","needs":true,"note":"d","at":1793853272}
{"ts":"5.5","feature":"two","needs":true,"note":"e","at":1793853272}
{"ts":"6.6","feature":"two","needs":true,"note":"f","at":1793853272}
`)
	st := testStore(t)
	writeLedger(t, st, `{"id":"a","at":"2026-11-05T10:11:12+05:30","scope":{"kind":"feature","feature":"x"},"slack_ts":"2.2"}`,
		`{"id":"b","at":"2026-11-05T10:12:00+05:30","scope":{"kind":"feature","feature":"chat"}}`,
		`{"id":"c","at":"2026-11-05T10:00:00+05:30","scope":{"kind":"feature","feature":"old"}}`,
		`{"id":"d","at":"2026-11-05T10:20:00+05:30","scope":{"kind":"feature","feature":"two"}}`)
	syncCardFiles(t, st, dir)
	s := &server{cfg: config{store: st, approvalsDir: dir}}
	var ids []string
	for _, a := range s.openApprovals(context.Background()) {
		ids = append(ids, a.ID)
	}
	// 2.2 is named by slack_ts; a feature line that names no card closes none, even the only open post of its feature
	if got := strings.Join(ids, ","); got != "1.1,3.3,4.4,5.5,6.6" { //order: newest first, equal times keep file order {
		t.Fatalf("open posts %s", got)
	}
}

func TestAllCardsListsEveryPostWithItsAnswer(t *testing.T) {
	dir := t.TempDir()
	allowed := filepath.Join(dir, "allowed")
	os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600)
	write := func(name, body string) { os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600) }
	want := map[string]string{"1.1": "approved", "2.2": "changes", "3.3": "replaced", "4.4": "cancelled", "5.5": "backlogged", "6.6": "approved", "7.7": "", "8.8": "approved"}
	var posts strings.Builder
	for i, ts := range []string{"1.1", "2.2", "3.3", "4.4", "5.5", "6.6", "7.7", "8.8"} {
		fmt.Fprintf(&posts, `{"ts":%q,"feature":"f","task":"f","note":"n","at":%d,"images":[]}`+"\n", ts, 1793840000+i)
	}
	write("posts.jsonl", posts.String())
	write("answered.jsonl", `{"ts":"1.1","kind":"approved","at":1793850000}
{"ts":"1.1","kind":"replaced","at":1793850009}
{"ts":"2.2","kind":"replaced","at":1793850001}
{"ts":"2.2","kind":"changes","at":1793850002}
{"ts":"3.3","kind":"replaced","at":1793850003}
{"ts":"4.4","kind":"cancelled","at":1793850004}
{"ts":"5.5","kind":"changes","at":1793850099}
`)
	write("backlogged.jsonl", `{"ts":"5.5","item":"x","issue":"m:1","at":1793850005}`+"\n")
	write("picked.jsonl", `{"ts":"6.6","choice":"A","at":1793850006}`+"\n")
	st := testStore(t)
	writeLedger(t, st, `{"at":"2026-11-06T06:00:00+05:30","slack_ts":"8.8"}`)
	syncCardFiles(t, st, dir)
	h := newHandler(config{key: "k", login: "admin", allowedIPs: allowed, store: st, approvalsDir: dir})

	w := approvalsCall(h, "GET", "/approvals/all?as=admin", "")
	if w.Code != 200 {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	var got struct {
		Approvals []Approval `json:"approvals"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Approvals) != len(want) || got.Approvals[0].ID != "8.8" {
		t.Fatalf("not every post, newest first: %+v", got.Approvals)
	}
	for _, a := range got.Approvals {
		if a.Answer != want[a.ID] {
			t.Errorf("%s answer = %q, want %q", a.ID, a.Answer, want[a.ID])
		}
		// the ledger's approval has no answer log line yet, so no time
		if a.ID != "8.8" && a.AnsweredAt.IsZero() != (a.Answer == "") {
			t.Errorf("%s answered at %v with answer %q", a.ID, a.AnsweredAt, a.Answer)
		}
	}

	// a teammate with no desk reads every answered card and none of the open ones, which aren't theirs to answer
	w = approvalsCall(h, "GET", "/approvals/all?as=lena", "")
	var teammate struct {
		Approvals []Approval `json:"approvals"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &teammate); err != nil {
		t.Fatal(err)
	}
	answered := 0
	for _, a := range got.Approvals {
		if a.Answer != "" {
			answered++
		}
	}
	if len(teammate.Approvals) != answered || answered == 0 {
		t.Fatalf("a teammate sees %d cards, want the %d answered: %s", len(teammate.Approvals), answered, w.Body)
	}
	for _, a := range teammate.Approvals {
		if a.Answer == "" {
			t.Fatalf("an open card not theirs: %+v", a)
		}
	}
}

func TestAllCardsSayWhoAnsweredAndWhatTheyPicked(t *testing.T) {
	h, _, st := approvalsServer(t)
	// 2.2 approved in chat before the records kept who: its ledger line names it
	writeLedger(t, st, `{"id":"aa","at":"2026-11-06T06:00:00+05:30","sender":"admin","slack_ts":"2.2","scope":{"kind":"feature","feature":"signin","choice":"B"}}`)
	if w := approvalsCall(h, "POST", "/approvals/1.1/answer", `{"sender":"admin","kind":"choose","choice":"B"}`); w.Code != 200 {
		t.Fatalf("answer: %d %s", w.Code, w.Body)
	}
	w := approvalsCall(h, "GET", "/approvals/all?as=admin", "")
	var got struct {
		Approvals []Approval `json:"approvals"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	by := map[string]Approval{}
	for _, a := range got.Approvals {
		by[a.ID] = a
	}
	if a := by["1.1"]; a.Answer != "approved" || a.AnsweredBy != "admin" || a.Choice != "B" {
		t.Errorf("the pick: %+v", a)
	}
	if a := by["2.2"]; a.AnsweredBy != "admin" || a.Choice != "B" {
		t.Errorf("from the ledger: %+v", a)
	}
	// answered from the files, with no word of who: nothing is guessed
	if a := by["3.3"]; a.Answer != "approved" || a.AnsweredBy != "" || a.Choice != "" {
		t.Errorf("unrecorded: %+v", a)
	}
	// an answered card stays closed to a second answer, from a stale tab or anywhere
	if w := approvalsCall(h, "POST", "/approvals/1.1/answer", `{"sender":"admin","kind":"choose","choice":"A"}`); w.Code != 409 {
		t.Fatalf("second answer: %d %s", w.Code, w.Body)
	}
}

func TestAllCardsLinkAReplacedCardToTheNewer(t *testing.T) {
	st := testStore(t)
	for _, ts := range []string{"1.1", "2.2"} {
		post := fmt.Sprintf(`{"ts":%q,"feature":"f","task":"f","note":"n","at":1793840000,"images":[]}`, ts)
		if err := st.recordCard(context.Background(), ts, cardWrite{Action: "posted", Task: "f", Kind: "approval", Post: post}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.recordCard(context.Background(), "1.1", cardWrite{Action: "answered", Answer: "replaced", By: "2.2"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.addChat(context.Background(), "1.1", "admin", "wider", false, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.recordCard(context.Background(), "2.2", cardWrite{Action: "answered", Answer: "changes", By: "front-desk", Sender: "bob@staff.example.com"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	by := map[string]Approval{}
	for _, a := range allCardsOf(context.Background(), nil, st, nil) {
		by[a.ID] = a
	}
	if a := by["1.1"]; a.ReplacedBy != "2.2" || a.AnsweredBy != "" || a.ChatFrom != "person" {
		t.Errorf("replaced: %+v", a)
	}
	if a := by["2.2"]; a.AnsweredBy != "bob@staff.example.com" || len(a.Versions) != 1 || a.Versions[0].ID != "1.1" || a.ChatFrom != "person" {
		t.Errorf("newer: %+v", a)
	}
}

// cardsStore holds n cards on their own tasks, each with an image, a share and a teammate's ledger line.
func cardsStore(t *testing.T, n int) (*server, *store) {
	t.Helper()
	ctx := context.Background()
	st := testStore(t)
	st.blobs = dirBlobs(t.TempDir())
	for i := range n {
		task, ts := fmt.Sprintf("task-%d", i), fmt.Sprintf("%d.1", 1793840000+i)
		if err := st.update(ctx, task, func(t *Task) { t.Title = task }, nil, ""); err != nil {
			t.Fatal(err)
		}
		if err := st.setAsker(ctx, task, "bob-sales"); err != nil {
			t.Fatal(err)
		}
		img, err := st.addImage(ctx, task, "Mock up", "", "approval", "image/webp", time.Date(2026, 11, 5, 1, 0, 0, 0, time.UTC), strings.NewReader("webp"))
		if err != nil {
			t.Fatal(err)
		}
		post := fmt.Sprintf(`{"ts":%q,"feature":%q,"task":%q,"note":"n","at":%d,"images":[%q]}`, ts, task, task, 1793840000+i, img)
		if err := st.recordCard(ctx, ts, cardWrite{Action: "posted", Task: task, Kind: "approval", Post: post}, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := st.handOver(ctx, ts, "admin", "dana@staff.example.com"); err != nil {
			t.Fatal(err)
		}
		writeLedger(t, st, fmt.Sprintf(`{"id":"l%d","at":"2026-11-06T06:00:00+05:30","sender":"dana@staff.example.com","scope":{"kind":"feature","feature":%q,"card":%q}}`, i, task, ts))
		if i%2 == 1 {
			if err := st.recordCard(ctx, ts, cardWrite{Action: "answered", Answer: "approved", By: "front-desk", Sender: "admin"}, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
	}
	return &server{cfg: config{store: st}, desks: &desks{}}, st
}

// cardLists holds the two card reads, with how many of the n cards from cardsStore each one lists.
var cardLists = []struct {
	path   string
	read   func(*server) http.HandlerFunc
	listed func(n int) int
}{
	// every card is handed over to Dana, so the open ones are on her list alone
	{"/approvals?as=dana@staff.example.com", func(s *server) http.HandlerFunc { return s.listApprovals }, func(n int) int { return (n + 1) / 2 }},
	{"/approvals/all?as=bob@staff.example.com", func(s *server) http.HandlerFunc { return s.listAllCards }, func(n int) int { return n }},
}

// cardsRead is the cards a card list responds with, and fails the test on any status but 200.
func cardsRead(t *testing.T, w *httptest.ResponseRecorder) []Approval {
	t.Helper()
	var got struct {
		Approvals []Approval `json:"approvals"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 {
		t.Fatalf("status %d, decode %v: %s", w.Code, err, w.Body)
	}
	return got.Approvals
}

func TestCardListsReadTheStoreAFixedNumberOfTimes(t *testing.T) {
	for _, list := range cardLists {
		path := list.path
		// With no idle connection kept, every read of the store closes one connection.
		reads := func(n int) int64 {
			s, st := cardsStore(t, n)
			st.db.SetMaxIdleConns(-1)
			before := st.db.Stats().MaxIdleClosed
			w := httptest.NewRecorder()
			list.read(s)(w, httptest.NewRequest("GET", path, nil))
			got := cardsRead(t, w)
			// Every card comes back whole, so a failed read can never pass as a cheap one.
			if len(got) != list.listed(n) || slices.ContainsFunc(got, func(a Approval) bool { return a.Desk != "bob-sales" || len(a.Images) != 1 }) {
				t.Fatalf("%s with %d cards: %d listed, want %d, each with its desk and image: %s", path, n, len(got), list.listed(n), w.Body)
			}
			return st.db.Stats().MaxIdleClosed - before
		}
		if few, many := reads(3), reads(30); many > few {
			t.Errorf("%s reads the store %d times for 30 cards and %d for 3; a card list must not read it once per card", path, many, few)
		}
	}
}

func TestCardListsStopWhenTheClientLeaves(t *testing.T) {
	for _, list := range cardLists {
		path := list.path
		s, st := cardsStore(t, 3)
		// Another reader, such as a snapshot, holds the only read connection.
		st.db.SetMaxOpenConns(1)
		held, err := st.db.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			list.read(s)(httptest.NewRecorder(), httptest.NewRequest("GET", path, nil).WithContext(ctx))
		}()
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Errorf("%s still waits for the store after its client left", path)
		}
		_ = held.Close()
		<-done
	}
}

func TestCardListsKeepCardsWhenImagesCannotBeRead(t *testing.T) {
	for _, list := range cardLists {
		s, st := cardsStore(t, 2)
		if _, err := st.writer.Exec("DROP TABLE task_images"); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		list.read(s)(w, httptest.NewRequest("GET", list.path, nil))
		got := cardsRead(t, w)
		open := slices.IndexFunc(got, func(a Approval) bool { return a.ID == "1793840000.1" })
		if len(got) != list.listed(2) || open < 0 || len(got[open].Images) != 0 {
			t.Errorf("%s: %s, want the open card without its images", list.path, w.Body)
		}
	}
}
