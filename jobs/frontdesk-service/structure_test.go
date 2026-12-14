package frontdesk

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAskCardStructure(t *testing.T) {
	a, _, _, _, _ := askFixture(t)
	thirtyOne := strings.TrimSpace(strings.Repeat("word ", 31))
	decision := func(note string, files ...string) []string {
		return append([]string{"--keep", "--why", "one-way", "--title", "Merge the alert inboxes", "--recommend", "1", "It removes the repeats.", "t1", note}, files...)
	}
	long := "One inbox would show each alert once.\n\nPlan: #12.\n\n" + thirtyOne
	quoted := filepath.Join(t.TempDir(), "Quoted.html")
	if err := os.WriteFile(quoted, []byte(stampPage("<!doctype html><main><h1>Merge the inboxes</h1><p>One inbox shows each alert once.</p><blockquote>"+thirtyOne+"</blockquote><pre>"+thirtyOne+"</pre></main>")), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"list":       decision("One inbox would show each alert once.\n\nPlan: #12.\n\n- " + strings.Repeat("word ", 20) + "\n- " + strings.Repeat("word ", 20)),
		"table":      decision("One inbox would show each alert once.\n\nPlan: #12.\n\n| a | b |\n|---|---|\n| " + strings.Repeat("Short words here. ", 10) + " | x |"),
		"blockquote": decision("One inbox would show each alert once.\n\nPlan: #12.\n\n> " + thirtyOne),
		"code":       decision("One inbox would show each alert once.\n\nPlan: #12.\n\n```\n" + thirtyOne + "\n```"),
		"quote":      append([]string{"--quote", thirtyOne}, decision("One inbox would show each alert once.\n\nPlan: #12.")...),
		"page":       decision("One inbox would show each alert once instead of three times.\n\nPlan: #12.", quoted),
		"fyi":        {"--fyi", "--task", "t1", "t1", long},
	} {
		if err := a.ask(args); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAskStoresTodoPage(t *testing.T) {
	a, s, _, out, errOut := askFixture(t)
	if err := a.ask([]string{"--todo", "--title", "Check browser zoom", "t1", "Set zoom to 100% on the build machine."}); err != nil {
		t.Fatalf("%v (%s)", err, errOut.String())
	}
	ts := strings.TrimSpace(out.String())
	p, ok, err := s.cfg.store.cardPost(t.Context(), ts)
	if err != nil || !ok || !p.isTodo() || p.Page == "" || len(p.Images) != 0 || !madeByHelper(p.Page) {
		t.Fatalf("the to-do did not keep its page: found %v, err %v", ok, err)
	}
	cards := openApprovals(t.Context(), s.cfg.store)
	wire, err := json.Marshal(cards)
	if err != nil || len(cards) != 1 || cards[0].ID != ts || cards[0].Kind != "todo" || strings.Contains(string(wire), `"todo":`) {
		t.Fatalf("the to-do was not published in its legacy wire format: %s (%v)", wire, err)
	}
	s.cfg.answers = &answers{dir: a.state, st: s.cfg.store}
	s.cfg.docsDir = t.TempDir()
	r := approvalsCall(s.handler(), "GET", "/approvals/"+ts+"/page?as=admin", "")
	if r.Code != 200 || r.Body.String() != p.Page {
		t.Errorf("the service did not return the stored page: status %d", r.Code)
	}
}

// Older to-dos without stored pages still show their original note.
func TestTodoPageDrawnOnRead(t *testing.T) {
	dir := t.TempDir()
	st := testStore(t)
	post := func(ts, task string, p postLine) {
		p.TS, p.Feature, p.Task, p.At, p.Images = ts, task, task, 1793840000, []string{}
		raw, _ := json.Marshal(p)
		kind := "approval"
		if p.Todo {
			kind = "todo"
		}
		if err := st.recordCard(context.Background(), ts, cardWrite{Action: "posted", Task: task, Title: p.Title, Kind: kind, Post: string(raw)}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	note := "Sign these in on the build machine, then press Done.\n\n- **github**: [profile](https://github.com/settings/profile)\n- **grafana**: the org page"
	post("1.1", "login-signin-watch", postLine{Todo: true, Needs: true, Title: "Sign in to 2 work sites", Note: note + "\nRelated:\nAn older sign-in card."})
	post("2.2", "rows", postLine{Title: "Build it", Note: "Build it"})
	legacy := `{"ts":"3.3","feature":"legacy","task":"legacy","title":"Keep the question?","source":"https://example.invalid/moved","frame":"<main><h1>Keep the question?</h1></main>"}`
	if err := st.recordCard(t.Context(), "3.3", cardWrite{Action: "posted", Task: "legacy", Kind: "approval", Post: legacy}, time.Now()); err != nil {
		t.Fatal(err)
	}
	allowed := filepath.Join(dir, "allowed")
	if err := os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHandler(config{key: "k", login: "admin", allowedIPs: allowed, store: st, approvalsDir: dir, answers: &answers{dir: dir, st: st}, docsDir: "../.."})

	list := approvalsCall(h, "GET", "/approvals/all?as=admin", "").Body.String()
	if !strings.Contains(list, `"id":"1.1","kind":"todo","drawn":true`) || strings.Contains(list, `"id":"2.2","kind":"approval","drawn"`) {
		t.Errorf("the card list says which pages are drawn: %.400s", list)
	}
	rec := approvalsCall(h, "GET", "/approvals/1.1/page?as=admin", "")
	page := rec.Body.String()
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("the to-do's page: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	for _, want := range []string{`<main><p class="kind"><b>To do</b> · `, "</p>\n<h1>Sign in to 2 work sites</h1>\n<div class=\"lead\"><p>Sign these in on the build machine, then press Done.</p>",
		`<li><strong>github</strong>: <a href="https://github.com/settings/profile">profile</a></li>`, `font-family:"Source Serif 4";src:url(data:font/woff2;base64,`} {
		if !strings.Contains(page, want) {
			t.Errorf("the to-do's page lacks %q", want)
		}
	}
	if !strings.Contains(page, "older sign-in") {
		t.Error("the page leaves out part of the note") // an author's own "Related:" line is the note too (the Codex review)
	}
	if found := networkFound(base64Data.ReplaceAllString(page, "$1")); found != "" {
		t.Errorf("the drawn page is not self-contained: %q", found)
	}
	legacyPage := approvalsCall(h, "GET", "/approvals/3.3/page?as=admin", "")
	if legacyPage.Code != 200 || !strings.Contains(legacyPage.Body.String(), `<main><h1>Keep the question?</h1></main>`) || strings.Contains(legacyPage.Body.String(), "example.invalid") {
		t.Errorf("the legacy card did not show its stored frame: status %d", legacyPage.Code)
	}
	for target, want := range map[string]int{"/approvals/2.2/page?as=admin": 404, "/approvals/9.9/page?as=admin": 404, "/approvals/x/page?as=admin": 400} {
		if code := approvalsCall(h, "GET", target, "").Code; code != want {
			t.Errorf("%s: %d, want %d", target, code, want)
		}
	}
}
