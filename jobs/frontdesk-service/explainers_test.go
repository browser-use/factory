package frontdesk

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// The Explainers icon counts the pages, PDFs and Markdown sent to a person until they open them: one per file and its
// re-posts, only the last week's, only those of tasks whose messages go to them; opening marks it read on every device,
// and a re-post makes it unread again.
func TestExplainersCountUntilOpened(t *testing.T) {
	seed := explainersReadBefore
	explainersReadBefore = time.Time{} // every file here comes after it
	t.Cleanup(func() { explainersReadBefore = seed })
	e := deskFixture(t)
	s := testStore(t)
	s.blobs = dirBlobs(t.TempDir())
	e.cfg.store = s
	if _, err := e.srv.desks.touch("moe", moe, time.Now()); err != nil {
		t.Fatal(err)
	}
	h := newHandler(e.cfg)
	ctx := context.Background()
	s.update(ctx, "profit", func(t *Task) { t.Title = "Profit study" }, nil, "")
	s.update(ctx, "moes", func(t *Task) { t.Title = "Moe's report" }, nil, "")
	if err := s.setAsker(ctx, "moes", "moe"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	add := func(task, label, kind, typ string, at time.Time) string {
		id, err := s.addImage(ctx, task, label, "", kind, typ, at, strings.NewReader("x"))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	old := add("profit", "Last month", "fyi", "text/html", now.Add(-8*24*time.Hour))
	report := add("profit", "Report", "fyi", "text/html", now.Add(-2*time.Hour))
	pdf := add("profit", "Slides", "fyi", "application/pdf", now.Add(-time.Hour))
	picture := add("profit", "Mobile", "fyi", "image/webp", now.Add(-time.Hour))
	card := add("profit", "Variants", "approval", "text/html", now.Add(-time.Hour))
	moes := add("moes", "Report", "fyi", "text/markdown", now.Add(-time.Hour))
	// listed: every explainer listed for who, newest first, each with read or unread
	listed := func(who string) string {
		t.Helper()
		w := do(h, "GET", "/explainers?as="+who, bearer, "")
		if w.Code != 200 {
			t.Fatalf("explainers for %s: %d %s", who, w.Code, w.Body)
		}
		var r struct {
			Explainers []Explainer `json:"explainers"`
		}
		json.Unmarshal(w.Body.Bytes(), &r)
		var rows []string
		for _, x := range r.Explainers {
			state := "unread"
			if x.Read {
				state = "read"
			}
			rows = append(rows, x.ID+":"+state)
		}
		return strings.Join(rows, ",")
	}
	// list: only the unread ones
	list := func(who string) string {
		t.Helper()
		var ids []string
		for _, row := range strings.Split(listed(who), ",") {
			if id, ok := strings.CutSuffix(row, ":unread"); ok {
				ids = append(ids, id)
			}
		}
		return strings.Join(ids, ",")
	}
	mark := func(path, who, id string, code int) {
		t.Helper()
		if w := do(h, "POST", path, bearer, `{"sender":"`+who+`","id":"`+id+`"}`); w.Code != code {
			t.Fatalf("%s %s as %s: %d %s", path, id, who, w.Code, w.Body)
		}
	}
	read := func(who, id string, code int) { t.Helper(); mark("/explainers/read", who, id, code) }
	if got := list("admin"); got != pdf+","+report {
		t.Fatalf("Admin's unread: %s, want the PDF then the page (not the old page, the picture, the card or Moe's)", got)
	}
	if got := list(moe); got != moes {
		t.Fatalf("Moe's unread: %s", got)
	}
	read("admin", report, 200)
	if got := listed("admin"); got != pdf+":unread,"+report+":read" {
		t.Fatalf("after opening the page it stays listed, read: %s", got)
	}
	if got := list(moe); got != moes {
		t.Fatalf("Admin's open is his own: Moe still has %s", got)
	}
	time.Sleep(10 * time.Millisecond)
	again := add("profit", "Report 2", "fyi", "text/html", time.Now())
	if got := list("admin"); got != again+","+pdf {
		t.Fatalf("a re-post is unread again, once: %s", got)
	}
	read("admin", old, 200) // an older file of another name changes nothing listed
	read("admin", "nope", 404)
	read("admin", picture, 200)
	read("admin", card, 200)
	var rows int
	s.db.QueryRow("SELECT COUNT(*) FROM explainer_reads").Scan(&rows)
	if rows != 2 { // Admin's Report and Last month; never the picture or the card's page
		t.Fatalf("explainer_reads rows = %d, want 2", rows)
	}
	read(moe, again, 200) // Moe may open it too; that is his own read
	if got := list("admin"); got != again+","+pdf {
		t.Fatalf("after the other reads: %s", got)
	}
	// marked unread, it counts again until opened; another desk's file can't be marked
	mark("/explainers/unread", "admin", report, 200)
	if got := list("admin"); got != again+","+pdf {
		t.Fatalf("Report and Report 2 are one explainer, already unread: %s", got)
	}
	read("admin", again, 200)
	mark("/explainers/unread", "admin", again, 200)
	if got := list("admin"); got != again+","+pdf {
		t.Fatalf("after marking it unread: %s", got)
	}
	// Mark All as Read clears only the sender's own, and every explainer stays listed, read
	if w := do(h, "POST", "/explainers/read-all", bearer, `{"sender":"admin"}`); w.Code != 200 {
		t.Fatalf("read-all: %d %s", w.Code, w.Body)
	}
	if got := listed("admin"); got != again+":read,"+pdf+":read" {
		t.Fatalf("after Mark All as Read every explainer stays listed, read: %s", got)
	}
	if got := list(moe); got != moes {
		t.Fatalf("Admin's Mark All as Read is his own: Moe has %s", got)
	}
	if w := do(h, "POST", "/explainers/read-all", bearer, `{"sender":"admin","id":"x"}`); w.Code != 400 {
		t.Fatalf("read-all takes only the sender: %d", w.Code)
	}
}

// Explainers posted before reads were kept count as read until marked unread, and stay listed.
func TestExplainersBeforeTheSeedAreRead(t *testing.T) {
	e := deskFixture(t)
	s := testStore(t)
	s.blobs = dirBlobs(t.TempDir())
	e.cfg.store = s
	srv := newServer(e.cfg)
	h := srv.handler()
	ctx := context.Background()
	s.update(ctx, "profit", func(t *Task) { t.Title = "Profit study" }, nil, "")
	before, err := s.addImage(ctx, "profit", "Report", "", "fyi", "text/html", explainersReadBefore.Add(-time.Hour), strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	now := explainersReadBefore.Add(24 * time.Hour)
	got, err := srv.listExplainers(ctx, "admin", now)
	if err != nil || len(got) != 1 || !got[0].Read {
		t.Fatalf("a page posted before the seed: %+v %v, want listed and read", got, err)
	}
	if w := do(h, "POST", "/explainers/unread", bearer, `{"sender":"admin","id":"`+before+`"}`); w.Code != 200 {
		t.Fatalf("unread: %d %s", w.Code, w.Body)
	}
	if got, _ = srv.listExplainers(ctx, "admin", now); len(got) != 1 || got[0].Read {
		t.Fatalf("after marking it unread: %+v", got)
	}
}
