package frontdesk

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pngFile(t *testing.T, dir, name string) string {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A decision card posted without a page gets the one card-page makes from its fields: the
// question, the options with their trade-offs and recommendation, quoted text and pictures. Only --fyi carries a PDF.
func TestDecisionCardsAreDrawn(t *testing.T) {
	a, s, _, out, errOut := askFixture(t)
	ctx, st := context.Background(), s.cfg.store
	dir := filepath.Dir(a.state)
	one, two := pngFile(t, dir, "1.png"), pngFile(t, dir, "2.png")
	report := filepath.Join(dir, "report.html")
	os.WriteFile(report, []byte(`<html><body><h1>Done</h1></body></html>`), 0o600)
	choices := []string{"--choices", "1: Menu | one more item under the menu", "2: Tab | stays open beside the chat", "--recommend", "2", "it is one tap away"}
	page := func(args ...string) (postLine, string) {
		t.Helper()
		out.Reset()
		if err := a.ask(append([]string{"--keep", "--why", "taste", "--task", "t1"}, args...)); err != nil {
			t.Fatalf("ask %v: %v (%s)", args, err, errOut.String())
		}
		ts := strings.TrimSpace(out.String())
		posts, err := cardPosts(ctx, st.db)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range posts {
			if p.TS == ts {
				if len(p.Images) != 1 {
					t.Fatalf("card %s carries %d files, want its one drawn page", ts, len(p.Images))
				}
				raw, err := st.blobs.get(imageKey(p.Images[0]))
				if err != nil {
					t.Fatal(err)
				}
				return p, string(raw)
			}
		}
		t.Fatalf("card %s not found", ts)
		return postLine{}, ""
	}
	const sideChat = "A side chat asks without leaving the task.\n\nPlan: #12."
	has := func(html string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(html, w) {
				t.Errorf("page lacks %q", w)
			}
		}
	}

	p, html := page(append(choices, "--title", "Where should a side chat open", "t1", "A side chat asks **without** leaving the task.", one, two)...)
	if !strings.HasPrefix(p.Note, "Recommended: Tab, because it is one tap away\n") || p.Recommend != "2" {
		t.Errorf("note %q, recommend %q", p.Note, p.Recommend)
	}
	has(html, `<p class="kind"><b>Decision</b> · `, `<h1>Where should a side chat open</h1>`,
		`<li class="rec"><span class="n">2</span><b>Tab</b><span class="t">stays open beside the chat</span><span class="tag">Recommended</span><span class="why">it is one tap away</span></li>`,
		"data:image/png;base64,", "A side chat asks <strong>without</strong> leaving the task.", `font-family:"Libre Franklin";src:url(data:font/woff2;base64,`, `font-family:"Source Serif 4";src:url(data:font/woff2;base64,`)
	if strings.Count(html, "data:image/png") != 2 || !strings.Contains(html, "<figcaption>2</figcaption></figure></div></section>\n<section><ol class=\"opts\">") {
		t.Errorf("pictures should sit above the options")
	}
	if !madeByHelper(html) {
		t.Error("the page is not card-page's")
	}

	if p, _ := page("--title", "Where should a side chat open", "--choices", "1: Menu | a", "2: Tab | b", "--recommend", "02", "it is one tap away", "t1", sideChat, one); p.Recommend != "2" {
		t.Errorf("--recommend 02 is stored as %q, not as the choice's number", p.Recommend)
	}
	p, html = page("--title", "Send Acme the export message", "--recommend", "1", "The fix is live.", "--quote", "Hi <b>\n*fixed*", "t1", "It tells the customer that their export works again.")
	has(html, `<blockquote class="say">Hi &lt;b&gt;`+"\n*fixed*</blockquote>",
		`<li class="rec"><span class="n">1</span><b>Approve</b><span class="t">Goes ahead as described.</span><span class="tag">Recommended</span><span class="why">The fix is live.</span></li>`)
	if p.Recommend != "1" || strings.Contains(html, "Request changes") || !strings.HasPrefix(p.Note, "Recommended: Approve, because the fix is live.") {
		t.Errorf("a yes/no: recommend %q, note %q", p.Recommend, p.Note)
	}
	_, html = page("--title", "Approve the new export button", "--recommend", "1", "It reads better.", "t1", "The export button on the runs page, before and after the fix.", one, two)
	if !strings.Contains(html, `<section><div class="vars"><figure><details class="zoom"><summary class="panel"><img alt="1"`) || !strings.Contains(html, "<figcaption>2</figcaption></figure></div></section>\n<section><ol class=\"opts\">") {
		t.Errorf("a yes/no's before and after show above its options, not as them")
	}
	_, html = page(append(choices, "--title", "Which export fix should ship", "t1", "The export button on the runs page, before and after the fix.", one)...)
	has(html, `<section><figure><details class="zoom"><summary class="panel"><img alt="1"`, "<figcaption>1</figcaption></figure></section>\n<section><ol class=\"opts\">")

	for _, bad := range []struct {
		args []string
		want string
	}{
		{[]string{"--title", "Approve the new plan", "--recommend", "2", "it is the safe step", "t1", "Approve?"}, "--recommend"},
		{[]string{"--title", "Approve the new plan", "--recommend", "1", "it is the safe step", "t1", "Approve?", "plan.pdf"}, "only --fyi carries a PDF"},
		{[]string{"--title", "Where should a side chat open", "--choices", "1: Menu", "2: Tab", "--recommend", "2", "it is one tap away", "t1", "Which?"}, "trade-off"},
		{[]string{"--title", "Approve the new plan", "--recommend", "1", "it is the safe step", "--recommend", "1", "it is safe", "t1", "Approve?"}, "--recommend is given once"},
	} {
		if err := a.ask(append([]string{"--keep", "--why", "taste", "--task", "t1"}, bad.args...)); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%v: %v, want %q", bad.args, err, bad.want)
		}
	}
	if err := a.ask([]string{"--fyi", "--quote", "x", "--task", "t1", "t1", "For the record"}); err == nil || !strings.Contains(err.Error(), "go on a decision card") {
		t.Errorf("an --fyi with --quote: %v", err)
	}
	if err := a.ask([]string{"--fyi", "--task", "t1", "t1", "For the record", report, one, two}); err != nil {
		t.Errorf("an --fyi with a page and pictures: %v", err)
	}
}

// A card's body is Markdown: HTML in it shows as written, a picture is a link and no link runs a script.
func TestCardMarkdown(t *testing.T) {
	body, err := cardSpec{Title: "Q", Options: [][2]string{{"Yes", ""}}, Rec: 1, Why: "Ok.", Note: "To: Ada\n> hi\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n" +
		"Say <b>x</b> ![shot](https://x.test/a.png) ![bad](javascript:alert(1)) [go](javascript:alert(1))\n\n<script>alert(1)</script>\n"}.body("")
	if err != nil {
		t.Fatal(err)
	}
	page, err := cardHTML("../..", "Q", body)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<p>To: Ada</p>", "<blockquote>", "<td>2</td>", "&lt;b&gt;x&lt;/b&gt;", `<a href="https://x.test/a.png">shot</a>`, "<a>bad</a>", `<a href="">go</a>`, "&lt;script&gt;alert(1)&lt;/script&gt;"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	path := filepath.Join(t.TempDir(), "page.html")
	if err := os.WriteFile(path, []byte(page), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkPage(path); err != nil {
		t.Error(err)
	}
}

func TestQuietCardsOnOtherDesks(t *testing.T) {
	a, s, _, out, errOut := askFixture(t)
	ctx, st := context.Background(), s.cfg.store
	dir := filepath.Dir(a.state)
	one, two := pngFile(t, dir, "1.png"), pngFile(t, dir, "2.png")
	for id, desk := range map[string]string{"tm": "bob", "ts": "admin"} {
		if err := st.update(ctx, id, newTask("Plan"), nil, ""); err != nil {
			t.Fatal(err)
		}
		if err := st.setAsker(ctx, id, desk); err != nil {
			t.Fatal(err)
		}
	}
	post := func(task string, args ...string) (postLine, string) {
		t.Helper()
		out.Reset()
		if err := a.ask(append([]string{"--keep", "--why", "taste", "--task", task}, args...)); err != nil {
			t.Fatalf("ask %v: %v (%s)", args, err, errOut.String())
		}
		ts := strings.TrimSpace(out.String())
		posts, err := cardPosts(ctx, st.db)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range posts {
			if p.TS == ts {
				raw, err := st.blobs.get(imageKey(p.Images[0]))
				if err != nil {
					t.Fatal(err)
				}
				return p, string(raw)
			}
		}
		t.Fatalf("card %s not found", ts)
		return postLine{}, ""
	}
	choices := []string{"--title", "Where should a side chat open", "--choices", "1: Menu | one more item under the menu", "2: Tab | stays open beside the chat",
		"--recommend", "2", "it is one tap away", "t1", "A side chat asks **without** leaving the task.\n\nPlan: #12.", one}

	p, page := post("tm", choices...)
	if p.Note != "A side chat asks **without** leaving the task.\n\nPlan: #12." || p.Said != "" || p.Recommend != "2" || p.Why != "it is one tap away" {
		t.Errorf("a quiet card's text says only its lead: note %q, said %q, recommend %q, why %q", p.Note, p.Said, p.Recommend, p.Why)
	}
	// every desk's card has the one look, which says each thing once
	for _, want := range []string{`<p class="kind"><b>Decision</b>`, `<h1>Where should a side chat open</h1>`, "<strong>without</strong>",
		`<li class="rec"><span class="n">2</span><b>Tab</b><span class="t">stays open beside the chat</span><span class="tag">Recommended</span><span class="why">it is one tap away</span>`,
		`<li><span class="n">1</span><b>Menu</b><span class="t">one more item under the menu</span></li>`} {
		if !strings.Contains(page, want) {
			t.Errorf("the quiet page lacks %q", want)
		}
	}
	if n := strings.Count(page, ">Recommended<"); n != 1 {
		t.Errorf("the recommendation shows %d times, want once", n)
	}

	_, page = post("tm", "--title", "Send Acme the export message", "--recommend", "1", "The fix is live.", "--quote", "Hi <b>\n*fixed*",
		"t1", "Email from the support account to Acme's admin, saying their export works again.", one, two)
	for _, want := range []string{`<blockquote class="say">Hi &lt;b&gt;` + "\n*fixed*</blockquote>", `<figure><details class="zoom"><summary class="panel"><img alt="1"`, `<figure><details class="zoom"><summary class="panel"><img alt="2"`,
		`<li class="rec"><span class="n">1</span><b>Approve</b><span class="t">Goes ahead as described.</span><span class="tag">Recommended</span><span class="why">The fix is live.</span>`} {
		if !strings.Contains(page, want) {
			t.Errorf("a quiet yes/no lacks %q", want)
		}
	}
	if _, err := st.writer.ExecContext(ctx, "INSERT INTO aliases (alias, task_id) VALUES ('tm-old', 'tm')"); err != nil {
		t.Fatal(err)
	}
	if p, _ = post("tm-old", choices...); strings.HasPrefix(p.Note, "Recommended:") {
		t.Errorf("a task named by its alias is still the desk's: note %q", p.Note)
	}
	out.Reset()
	if err := a.ask([]string{"--fyi", "--task", "tm", "tm", "For the record (#12)."}); err != nil {
		t.Fatalf("an --fyi on a quiet desk: %v", err)
	}

	for _, task := range []string{"ts", "t1"} {
		p, page = post(task, choices...)
		if !strings.HasPrefix(p.Note, "Recommended: Tab, because it is one tap away\n") || !strings.Contains(p.Note, "\nChoices: *1* Menu, *2* Tab") || p.Said == "" {
			t.Errorf("%s: Admin's card text changed: note %q, said %q", task, p.Note, p.Said)
		}
		if !strings.Contains(page, `<li class="rec"><span class="n">2</span><b>Tab</b><span class="t">stays open beside the chat</span><span class="tag">Recommended</span><span class="why">it is one tap away</span>`) || strings.Count(page, ">Recommended<") != 1 {
			t.Errorf("%s: Admin's page is not the one look", task)
		}
	}
}
