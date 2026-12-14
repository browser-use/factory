package frontdesk

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLinkPreviewRule(t *testing.T) {
	for _, c := range []struct {
		asker, area string
		customer    bool
		title, want string
	}{
		{"admin", "Factory", false, "Calmer settings", ""},
		{"alice", "Cloud backend", false, "Retry button", ""},
		{"", "Factory", false, "Calmer settings", "task has no asker"},
		{"sales-anna", "Factory", false, "x", "customer or sales desk"},
		{"admin", "Factory", true, "x", "customer task"},
		{"admin", "Customer success", false, "x", "customer or sales area"},
		{"admin", "Factory", false, "Reply to jo@acme.com", "title names an email"},
		{"admin", "Factory", false, "Acme.io failures", "title names a domain"},
		{"admin", "Factory", false, "Refund $40", "title names an amount"},
		{"admin", "Factory", false, "Credit 500 credits", "title names an amount"},
		{"admin", "Factory", false, "Spend 3k", "title names an amount"},
		{"admin", "Factory", false, "Visit acme.fr", "title names a domain"},
		{"admin", "Factory", false, "Fix start.ts", "title names a domain"},
		{"admin", "Factory", false, "Refund 500 CAD", "title names an amount"},
		{"admin", "Factory", false, "Refund $  40", "title names an amount"},
		{"admin", "Factory", false, "Pay 40€", "title names an amount"},
		{"admin", "Factory", false, "1.2m bill", "title names an amount"},
		{"admin", "Factory", false, "Release v1.2 notes", ""},
		{"admin", "Factory", false, "Export button, 1 Jan 2000", ""},
		{"admin", "Factory", false, "3 bugs fixed in 2 days", ""},
	} {
		if got := linkPreviewRule(c.asker, c.area, c.customer, c.title); got != c.want {
			t.Errorf("%q %q %v %q: got %q, want %q", c.asker, c.area, c.customer, c.title, got, c.want)
		}
	}
}

// linkFixture is a store with one task per desk and a posted file on each.
func linkFixture(t *testing.T) (*store, map[string]string) {
	t.Helper()
	s := testStore(t)
	s.blobs = dirBlobs(t.TempDir())
	ctx := context.Background()
	ids := map[string]string{}
	at := time.Date(1999, 12, 31, 20, 0, 0, 0, time.UTC) // 1 Jan in IST
	for _, task := range []string{"ok", "cust", "sales", "noasker"} {
		s.update(ctx, task, func(t *Task) { t.Title = "Private task title " + task }, nil, "")
		id, err := s.addImage(ctx, task, "Report", "", "fyi", "text/html", at, strings.NewReader("<p>secret page</p>"))
		if err != nil {
			t.Fatal(err)
		}
		ids[task] = id
	}
	for task, asker := range map[string]string{"ok": "admin", "cust": "admin", "sales": "sales"} {
		if err := s.setAsker(ctx, task, asker); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.setCustomer(ctx, "cust", true); err != nil {
		t.Fatal(err)
	}
	return s, ids
}

func TestLinkPreviewOptInAndRule(t *testing.T) {
	s, ids := linkFixture(t)
	ctx := context.Background()
	// nothing is shown before a page is marked
	for _, id := range ids {
		if _, ok := s.linkPreview(ctx, id); ok {
			t.Fatalf("%s has a preview before it was marked", id)
		}
	}
	kind, err := s.setLinkPreview(ctx, ids["ok"], "  Public <b>title</b> \"q\" 🚀  ")
	if err != nil || kind != "Explainer" {
		t.Fatalf("mark: %q %v", kind, err)
	}
	p, ok := s.linkPreview(ctx, ids["ok"])
	if !ok || p != (LinkPreview{Title: `Public <b>title</b> "q" 🚀`, Kind: "Explainer", Date: "1 Jan 2000"}) {
		t.Fatalf("preview: %+v %v", p, ok)
	}
	for task, signal := range map[string]string{"cust": "customer task", "sales": "customer or sales desk", "noasker": "task has no asker"} {
		_, err := s.setLinkPreview(ctx, ids[task], "Fine title")
		if err == nil || err.Error() != "no preview: "+signal {
			t.Errorf("%s: %v, want refusal %q", task, err, signal)
		}
		if _, ok := s.linkPreview(ctx, ids[task]); ok {
			t.Errorf("%s: refused page has a preview", task)
		}
	}
	// the public title is checked by the title signals too
	if _, err := s.setLinkPreview(ctx, ids["ok"], "Bill acme.com $500"); err == nil {
		t.Fatal("a title naming a domain was accepted")
	}
	if s := linkPreviewRule("admin", "Factory", false, "Export button, 1 Jan 2000"); s != "" {
		t.Fatalf("refused: %s", s)
	}
	// a task marked customer after its page was marked loses the preview
	if err := s.setCustomer(ctx, "ok", true); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.linkPreview(ctx, ids["ok"]); ok {
		t.Fatal("a page of a task now marked customer still has a preview")
	}
}

func TestLinkPreviewBadInput(t *testing.T) {
	s, ids := linkFixture(t)
	ctx := context.Background()
	for _, title := range []string{"", "   ", strings.Repeat("a", maxPreviewTitle+1), "two\nlines", "tab\there", "bad \xff"} {
		if _, err := s.setLinkPreview(ctx, ids["ok"], title); err != errBadTitle {
			t.Errorf("title %q: %v", title, err)
		}
	}
	if _, err := s.setLinkPreview(ctx, ids["ok"], strings.Repeat("é", maxPreviewTitle)); err != nil {
		t.Errorf("a %d-character title: %v", maxPreviewTitle, err)
	}
	for _, id := range []string{"", "abc", strings.ToUpper(ids["ok"]), ids["ok"] + "0", "../" + ids["ok"], "0123456789abcdef01234567", strings.Repeat("a", 5000)} {
		if _, err := s.setLinkPreview(ctx, id, "Fine"); err != errNoArtifact {
			t.Errorf("id %q: %v", id, err)
		}
		if _, ok := s.linkPreview(ctx, id); ok {
			t.Errorf("id %q has a preview", id)
		}
	}
}

// The dashboard backend reads a preview with the key; every id without one gets the same 404, and the answer holds only
// the three fields.
func TestLinkPreviewRoute(t *testing.T) {
	e := deskFixture(t)
	s, ids := linkFixture(t)
	e.cfg.store = s
	h := newHandler(e.cfg)
	if _, err := s.setLinkPreview(context.Background(), ids["ok"], "Calmer settings"); err != nil {
		t.Fatal(err)
	}
	if w := do(h, "GET", "/artifact-previews/"+ids["ok"], "", ""); w.Code != 401 && w.Code != 403 {
		t.Fatalf("no key: %d", w.Code)
	}
	w := do(h, "GET", "/artifact-previews/"+ids["ok"], bearer, "")
	var got map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got) != 3 || got["title"] != "Calmer settings" || got["kind"] != "Explainer" || got["date"] != "1 Jan 2000" {
		t.Fatalf("marked: %d %s", w.Code, w.Body)
	}
	var miss string
	for i, id := range []string{ids["cust"], ids["test"], "0123456789abcdef01234567", "nothex", strings.Repeat("a", 300), "", "a/b", ids["ok"] + "/x"} {
		w := do(h, "GET", "/artifact-previews/"+id, bearer, "")
		if w.Code != 404 || (i > 0 && w.Body.String() != miss) {
			t.Fatalf("%s: %d %s", id, w.Code, w.Body)
		}
		miss = w.Body.String()
	}
}

func TestLinkPreviewAdminRoute(t *testing.T) {
	s, ids := linkFixture(t)
	h := adminHandler(adminTestKey, s, nil, nil, nil, nil)
	post := func(id, body, key string) int {
		return do(h, "POST", "/artifact-previews/"+id, key, body).Code
	}
	key := "Bearer " + adminTestKey
	if c := post(ids["ok"], `{"title":"T one"}`, ""); c != 403 {
		t.Fatalf("no key: %d", c)
	}
	for body, want := range map[string]int{
		`{"title":"T one"}`:                     200,
		`{"title":""}`:                          400,
		`not json`:                              400,
		`{"title":"T one","override":true}`:     400,
		`{"title":"Mail jo@x.com"}`:             409,
		`{"title":"Mail jo@x.com","by":"root"}`: 400,
	} {
		if c := post(ids["ok"], body, key); c != want {
			t.Errorf("%s: %d, want %d", body, c, want)
		}
	}
	if c := post(ids["cust"], `{"title":"T one"}`, key); c != 409 {
		t.Errorf("customer task: %d", c)
	}
	if c := post("0123456789abcdef01234567", `{"title":"T one"}`, key); c != 404 {
		t.Errorf("unknown id: %d", c)
	}
}

// ask --preview marks the files it posts, and refuses a post with no file to mark.
func TestAskPreview(t *testing.T) {
	a, s, _, _, errOut := askFixture(t)
	st := s.cfg.store
	ctx := context.Background()
	if err := st.setAsker(ctx, "t1", "admin"); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--fyi", "--preview", "--title", "Calmer settings", "t1", "note"},
		{"--todo", "--preview", "--title", "Check the bar", "t1", "note"},
		{"--fyi", "--preview", "t1", "note", "x.html"},
	} {
		if err := a.ask(args); err == nil || !strings.Contains(err.Error(), "--preview needs") {
			t.Errorf("%v: %v", args, err)
		}
	}
	page := filepath.Join(t.TempDir(), "Report.html")
	if err := os.WriteFile(page, []byte("<p>secret page</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.ask([]string{"--fyi", "--preview", "--title", "Calmer settings", "--task", "t1", "t1", "A report", page}); err != nil {
		t.Fatal(err, errOut)
	}
	var id string
	if err := st.db.QueryRow("SELECT id FROM task_images WHERE task_id = ? AND label = ?", "t1", "Report").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if p, ok := st.linkPreview(ctx, id); !ok || p.Title != "Calmer settings" || p.Kind != "Explainer" {
		t.Fatalf("preview %+v %v; %s", p, ok, errOut)
	}
}

// -off takes a preview away whatever the task has become, repeats and unmarked ids are off too, and a page can be marked
// again.
func TestLinkPreviewOff(t *testing.T) {
	s, ids := linkFixture(t)
	ctx := context.Background()
	id := ids["ok"]
	if _, err := s.setLinkPreview(ctx, id, "Calmer settings"); err != nil {
		t.Fatal(err)
	}
	if err := s.clearLinkPreview(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.linkPreview(ctx, id); ok {
		t.Fatal("still a preview after off")
	}
	// marked again after off
	if _, err := s.setLinkPreview(ctx, id, "Calmer settings"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.linkPreview(ctx, id); !ok {
		t.Fatal("no preview after marking again")
	}
	// the task became customer: the rule would refuse, off still works and the row is gone
	if err := s.setCustomer(ctx, "ok", true); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.clearLinkPreview(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM artifact_previews WHERE id = ?", id).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows left: %d %v", n, err)
	}
	if err := s.clearLinkPreview(ctx, ids["noasker"]); err != nil {
		t.Fatalf("an unmarked id: %v", err)
	}
	if err := s.clearLinkPreview(ctx, "0123456789abcdef01234567"); err != nil {
		t.Fatalf("an unknown id: %v", err)
	}
	for _, bad := range []string{"", "nothex", strings.ToUpper(id), id + "0"} {
		if err := s.clearLinkPreview(ctx, bad); err != errNoArtifact {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestLinkPreviewOffRoute(t *testing.T) {
	s, ids := linkFixture(t)
	h := adminHandler(adminTestKey, s, nil, nil, nil, nil)
	key := "Bearer " + adminTestKey
	if _, err := s.setLinkPreview(context.Background(), ids["ok"], "Calmer settings"); err != nil {
		t.Fatal(err)
	}
	if c := do(h, "POST", "/artifact-previews/"+ids["ok"]+"/off", "", "{}").Code; c != 403 {
		t.Fatalf("no key: %d", c)
	}
	for id, want := range map[string]int{ids["ok"]: 200, "0123456789abcdef01234567": 200, "nothex": 400} {
		if c := do(h, "POST", "/artifact-previews/"+id+"/off", key, "{}").Code; c != want {
			t.Errorf("%s: %d, want %d", id, c, want)
		}
	}
	if _, ok := s.linkPreview(context.Background(), ids["ok"]); ok {
		t.Fatal("still a preview after the off route")
	}
}

func TestRunLinkPreviewFlags(t *testing.T) {
	for _, args := range [][]string{{"0123456789abcdef01234567"}, {"0123456789abcdef01234567", "-off", "-title", "T"}, {"0123456789abcdef01234567", "-off", "-title", ""}, {"0123456789abcdef01234567", "-title", ""}, {"-off"}} {
		if err := runLinkPreview("/nonexistent.sock", args, io.Discard); err == nil || !strings.HasPrefix(err.Error(), "usage:") {
			t.Errorf("%v: %v", args, err)
		}
	}
}
