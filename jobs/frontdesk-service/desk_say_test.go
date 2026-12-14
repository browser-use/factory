package frontdesk

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A turn with news on three topics sends three small replies, each into its own place, and each reads like a reply of
// the turn: it threads, notifies, asks and can be hidden.
func TestDeskSayPostsRepliesIntoThreads(t *testing.T) {
	f := newDeskViewFixture(t)
	f.must("lena.w", "say", "lena-task", "[state: done] [notify]\nDone: the button is fixed.")
	f.v.now = f.v.now.Add(time.Second)
	f.must("lena.w", "say", "general", "Morning, nothing else today.")
	f.v.now = f.v.now.Add(time.Second)
	if out := f.must("lena.w", "say", "new", "lena-export", "Export page", "[state: needs-you]\nWorking: looking at the export."); !strings.Contains(out, "task lena-export created") {
		t.Fatal(out)
	}

	thread := f.must("lena.w", "lena-task")
	if !strings.Contains(thread, "6 09:10 desk: Done: the button is fixed.") {
		t.Fatalf("the said reply is not the thread's newest message, its tags dropped:\n%s", thread)
	}
	main := f.must("lena.w")
	if !strings.Contains(main, "5 09:10 desk: Morning, nothing else today.") {
		t.Fatalf("the General reply is not in the main chat:\n%s", main)
	}
	items, _ := f.v.items("lena.w")
	info := map[string]*ThreadInfo{}
	for _, it := range mainChat(items) {
		if it.Thread != nil {
			info[it.Task] = it.Thread
		}
	}
	if info["lena-task"] == nil || info["lena-task"].State != "done" {
		t.Fatalf("[state: done] did not set the thread's state: %+v", info["lena-task"])
	}
	if info["lena-export"] == nil || info["lena-export"].State != "needs-you" {
		t.Fatalf("[state: needs-you] without a card: %+v", info["lena-export"])
	}
	if !strings.Contains(main, "lena-export · needs-you · ") {
		t.Fatalf("the conversation without a card is not needs-you:\n%s", main)
	}

	// a said reply is the desk's own: it can be hidden, and the undo brings it back
	f.must("lena.w", "lena-task", "rm", "6")
	if strings.Contains(f.must("lena.w", "lena-task"), "button is fixed") {
		t.Fatal("rm did not hide the said reply")
	}
}

func TestDeskSayRefuses(t *testing.T) {
	f := newDeskViewFixture(t)
	for _, args := range [][]string{
		{"lena.w", "say", "moe-task", "not my desk"},
		{"lena.w", "say", "nope", "no such task"},
		{"lena.w", "say", "lena-task", " "},
		{"lena.w", "say", "lena-task", "[task: moe-task]\nsmuggled"},
		{"lena.w", "say", "lena-task", "[area: Billing]\nmisplaced"},
		{"lena.w", "say", "lena-task", "Merge #10?\n[ask: Merge #10? | Merge | Not yet]"},
		{"lena.w", "say", "new", "fresh", "Fresh", "Send it?\n[ask: Send it? | Send | Hold]"},
		{"lena.w", "say", "lena-task"},
		{"lena.w", "lena-task", "say", "words"},
		{"lena.w", "say", "new", "lena-task", "Taken", "words"},
		{"lena.w", "say", "new", "done", "A verb", "words"},
		{"lena.w", "say", "new", "fresh", " ", "words"},
	} {
		if out, err := f.run(args...); err == nil {
			t.Errorf("%v: no error: %s", args, out)
		}
	}
	if says, _ := f.st.says(context.Background(), "lena.w"); len(says) != 0 || len(f.writes) != 0 {
		t.Fatalf("a refused say left a reply or a task: %v %v", says, f.writes)
	}
}

// A reply said in the middle of a turn ends nothing: the page keeps showing the desk at work.
func TestDeskSayKeepsTheTurnBusy(t *testing.T) {
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, ist)
	items := []Item{sayItem("s", at.Add(time.Second), "[task: x]\nnews"), {ID: "u", Role: "user", Sender: "lena.w", At: at}}
	if !stillBusy(items, true, true) {
		t.Fatal("a said reply ended the turn on the page")
	}
	items = append([]Item{{ID: "r", Role: "front-desk", Sender: frontDesk, At: at.Add(2 * time.Second)}}, items...)
	if stillBusy(items, true, true) {
		t.Fatal("the turn's own finished reply still shows busy")
	}
}

// A said reply in General can't be hidden there, so say offers the move; a say new whose reply fails takes its task back.
func TestDeskSayGeneralAndFailedNew(t *testing.T) {
	f := newDeskViewFixture(t)
	if out := f.must("lena.w", "say", "general", "hello"); !strings.Contains(out, "move: frontdesk-service desk lena.w mv ") {
		t.Fatalf("no move hint: %s", out)
	}
	if _, err := f.st.writer.Exec(`CREATE TRIGGER fail_say BEFORE INSERT ON desk_says BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.run("lena.w", "say", "new", "fresh", "Fresh", "words"); err == nil || !strings.Contains(err.Error(), "cancelled again") {
		t.Fatalf("say new did not take its task back: %v", err)
	}
	if want := "fresh title=Fresh asker=lena.w|fresh state=cancelled"; strings.Join(f.writes, "|") != want {
		t.Fatalf("writes %v, want %s", f.writes, want)
	}
	if _, err := f.run("lena.w", "say", "lena-task", "[notify]\n[task: moe-task]\nsmuggled"); err == nil {
		t.Fatal("a tag after [notify] was taken")
	}
}

// The service serves a desk's chat to the commands over its admin socket, without the turns' steps.
func TestDeskItemsFromTheService(t *testing.T) {
	e, st := deskCards(t)
	ctx := context.Background()
	if _, err := st.addSay(ctx, "lena.w", "[task: lena-task]\nnews", time.Now()); err != nil {
		t.Fatal(err)
	}
	h := adminHandler(adminTestKey, st, nil, nil, nil, e.srv)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/desk-items?desk=lena.w", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"said":true`) || !strings.Contains(w.Body.String(), `"task":"lena-task"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), `"steps"`) {
		t.Fatal("the steps went out")
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/desk-items?desk=Bad%20Desk", nil))
	if w.Code != 400 {
		t.Fatalf("a bad desk: %d", w.Code)
	}
}

// A said reply answers no message, so the answer times skip it.
func TestDeskSayIsNoAnswer(t *testing.T) {
	page := `{"items":[{"id":"s","at":"2026-11-17T09:02:00Z","role":"front-desk","text":"news","said":true},{"id":"u","at":"2026-11-17T09:01:00Z","role":"user","text":"q"}]}`
	if got := pageAnswers([]byte(page)); len(got) != 0 {
		t.Fatalf("a said reply counted as an answer: %v", got)
	}
}

// The read needs no key, and a service that is down or hangs
// ends the command with one line, soon.
func TestDeskItemsFromTheSocket(t *testing.T) {
	e, st := deskCards(t)
	dir, err := os.MkdirTemp("", "dk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	// the service's own handler with its key set; the command sends none
	srv := &http.Server{Handler: adminHandler(adminTestKey, st, nil, nil, nil, e.srv)}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	t.Setenv("HOME", t.TempDir()) // no key file to read
	items, err := deskItemsFrom(sock)("lena.w")
	if err != nil || len(items) == 0 {
		t.Fatalf("read without a key: %v %v", items, err)
	}
	// what file and tidy act on comes through: a filing shows on the item read over the socket
	msg := items[slices.IndexFunc(items, func(it Item) bool { return it.Role == "user" })].ID
	if _, err := st.fileItem(context.Background(), "lena.w", msg, "lena-task", false); err != nil {
		t.Fatal(err)
	}
	items, err = deskItemsFrom(sock)("lena.w")
	if err != nil || slices.IndexFunc(items, func(it Item) bool { return it.ID == msg && it.Task == "lena-task" }) < 0 {
		t.Fatalf("the filing did not come through the socket: %v %+v", err, items)
	}

	defer func(d time.Duration) { deskItemsWithin = d }(deskItemsWithin)
	deskItemsWithin = 300 * time.Millisecond
	start := time.Now()
	if _, err := deskItemsFrom(filepath.Join(dir, "gone.sock"))("lena.w"); err == nil || strings.Contains(err.Error(), "\n") {
		t.Fatalf("a service that is down: %v", err)
	}
	hung := filepath.Join(dir, "h.sock")
	hl, err := net.Listen("unix", hung) // accepts and never answers, like a service stuck mid-restart
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hl.Close() })
	go func() {
		for {
			c, err := hl.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = c.Close() })
		}
	}()
	if _, err := deskItemsFrom(hung)("lena.w"); err == nil || !strings.Contains(err.Error(), "down or restarting") {
		t.Fatalf("a hung service: %v", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("took %s", d)
	}
}

// Every call the view makes to a hung service ends soon, with one line.
func TestDeskViewHungServiceEndsSoon(t *testing.T) {
	dir, err := os.MkdirTemp("", "dk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	hung := filepath.Join(dir, "h.sock")
	hl, err := net.Listen("unix", hung)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hl.Close() })
	go func() {
		for {
			c, err := hl.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = c.Close() })
		}
	}()
	defer func(d time.Duration) { deskItemsWithin = d }(deskItemsWithin)
	deskItemsWithin = 300 * time.Millisecond
	v := newDeskView(testStore(t), hung, io.Discard)
	start := time.Now()
	_, e1 := v.items("lena.w")
	_, e2 := v.tasks()
	e3 := v.write("x", taskWrite{})
	for _, err := range []error{e1, e2, e3} {
		if err == nil || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), "down or restarting") {
			t.Errorf("not one clear line: %v", err)
		}
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("took %s", d)
	}
}

// Said replies of the same time keep the order says lists them in.
func TestDeskSaySameTimeOrder(t *testing.T) {
	e, st := deskCards(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, ist)
	for _, id := range []string{"a", "b"} {
		if _, err := st.writer.Exec("INSERT INTO desk_says (id, desk, at, text) VALUES (?, 'lena.w', ?, 'x')", id, at.UTC().Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
	}
	items := e.srv.withSays(ctx, &desk{id: "lena.w"}, []Item{{ID: "u", Role: "user", At: at}})
	if len(items) != 3 || items[0].ID != "b" || items[1].ID != "a" {
		t.Fatalf("order %v %v %v", items[0].ID, items[1].ID, items[len(items)-1].ID)
	}
}
