package frontdesk

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// specPage makes the page of a spec with the real card sheet.
func specPage(t *testing.T, c cardSpec) string {
	t.Helper()
	page, err := c.page("../..", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return page
}

var decisionSpec = cardSpec{Kind: "Decision", Where: "Sample gallery", Date: "1 Jan 2000", Title: "Add the gallery export button?",
	Lead: "The export button downloads a copy of the selected drawing.",
	Sections: []specSection{{Heading: "What changes", Table: [][]string{{"Change", "State"}, {"Export button", "Ready for review"}}},
		{Heading: "What stays the same", Bullets: []string{"The artist's original drawing stays in the gallery"}}},
	Options: [][2]string{{"Add the button", "enables gallery exports"}, {"Wait", "keeps the gallery unchanged"}}, Rec: 1, Why: "The sample drawings export correctly."}

// The helper's page is the reference card's: the card sheet (artifact.css, with its dark and paper looks) around the same
// markup as templates/artifacts/card-reference.html, stamped as made by the helper.
func TestCardPageIsTheReferenceLook(t *testing.T) {
	page := specPage(t, decisionSpec)
	sheet, err := os.ReadFile("../../templates/artifacts/artifact.css")
	if err != nil {
		t.Fatal(err)
	}
	reference, err := os.ReadFile("../../templates/artifacts/card-reference.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<p class="kind"><b>Decision</b> · Sample gallery · 1 Jan 2000</p>`,
		`<h1>Add the gallery export button?</h1>`,
		`<p class="lead">The export button`,
		`<section><h2>What changes</h2><div class="wrap"><table><tr><th>Change</th>`,
		`<ul><li>The artist&#39;s original drawing stays in the gallery</li></ul>`,
		`<li class="rec"><span class="n">1</span><b>Add the button</b><span class="t">enables gallery exports</span><span class="tag">Recommended</span><span class="why">The sample drawings`,
		`<li><span class="n">2</span><b>Wait</b>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	// the same classes as the reference card, and the sheet's rules for dark and paper, so it follows the reader's look
	for _, class := range []string{`class="kind"`, `class="lead"`, `class="wrap"`, `class="opts"`, `class="rec"`, `class="tag"`, `class="why"`} {
		if !strings.Contains(string(reference), class) {
			t.Errorf("the reference card no longer uses %s", class)
		}
	}
	for _, rule := range []string{"prefers-color-scheme:dark", ":root[data-theme=dark]", ":root:not([data-theme=light])"} {
		if !strings.Contains(string(sheet), rule) || !strings.Contains(page, rule) {
			t.Errorf("the page does not carry the sheet's %s look", rule)
		}
	}
	// nothing that stops the dashboard's frame scripts, which hand links to the default browser and switch the look
	if regexp.MustCompile(`(?i)http-equiv|shadowroot|<\w*frame|<script`).MatchString(page) {
		t.Error("the page carries what turns the frame's scripts off")
	}
	if !madeByHelper(page) {
		t.Error("the helper's own page is not stamped as made by it")
	}
	for _, changed := range []string{
		strings.Replace(page, "Wait", "Hold", 1),
		strings.Replace(page, "<style>", "<style>body{background:#fff}", 1),
		cardStamp.ReplaceAllString(page, ""),
	} {
		if madeByHelper(changed) {
			t.Error("a page changed after the helper made it still counts as the helper's")
		}
	}
}

// A to-do's page has no options and needs no reason; an exe.dev step says where its button goes.
func TestCardPageKinds(t *testing.T) {
	todo := specPage(t, cardSpec{Title: "Check that Factory links open in Chrome", Lead: "Reload the Factory dashboard, then check two links.",
		Sections: []specSection{{Heading: "What you should see", Table: [][]string{{"Link", "Opens in"}, {"A GitHub link", "Chrome"}}}}})
	if !strings.Contains(todo, `<b>To do</b>`) || strings.Contains(todo, `class="opts"`) {
		t.Errorf("to-do page: %s", todo[strings.Index(todo, "<main>"):])
	}
	step := specPage(t, cardSpec{Kind: "To do", Title: "Approve the factory's login to the build machine", Lead: "One passkey approval lets the factory install the new rules.", StepUp: true})
	if !strings.Contains(step, "The button opens exe.dev") {
		t.Error("the step-up page does not say where its button goes")
	}
	quote := decisionSpec
	quote.Quote = "Hi Ana, the fix is live."
	if page := specPage(t, quote); !strings.Contains(page, `<h2>Exactly as written</h2><blockquote class="say">Hi Ana, the fix is live.</blockquote>`) {
		t.Error("the quote is not shown exactly as written")
	}
}

// The helper refuses what ask would refuse on a page, and a spec it cannot read.
func TestCardPageRefusals(t *testing.T) {
	for _, test := range []struct {
		spec cardSpec
		want string
	}{
		{cardSpec{Title: "Publish the release", Lead: "It goes out today.", Options: [][2]string{{"Go", "now"}}, Rec: 2, Why: "ready"}, "recommend names one"},
		{cardSpec{Title: "Check the release", Lead: "It goes out today.", Rec: 1}, "a to-do has none"},
		{cardSpec{Title: "Publish the release", Lead: "It goes out today.", Sections: []specSection{{Bullets: []string{"x"}}}}, "heading"},
		{cardSpec{Title: "Publish the release", Lead: "It goes out today.", Sections: []specSection{{Heading: "A figure", HTML: `<div shadowrootmode="open"></div>`}}}, "turns off"},
		{cardSpec{Title: "Publish the release", Lead: "It goes out today.", Sections: []specSection{{Heading: "A figure", HTML: `<iframe src="x"></iframe>`}}}, "turns off"},
		{cardSpec{Title: "Publish the release", Lead: "It goes out today.", Sections: []specSection{{Heading: "A figure", HTML: `<style>blockquote{display:none}</style>`}}}, "turns off"},
	} {
		if _, err := test.spec.page("../..", t.TempDir()); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%+v: %v, want %q", test.spec, err, test.want)
		}
	}
	dir := t.TempDir()
	spec := filepath.Join(dir, "spec.json")
	if err := os.WriteFile(spec, []byte(`{"title":"Check the release","lead":"It goes out today.","colour":"red"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runCardPage("../..", []string{spec, filepath.Join(dir, "out.html")}); err == nil || !strings.Contains(err.Error(), "colour") {
		t.Errorf("an unknown field: %v", err)
	}
	// what ask refuses of any page, such as a picture from the network, the helper refuses too, and writes nothing
	remote := `{"title":"Check the release","lead":"It goes out today.","sections":[{"heading":"A figure","html":"<img src=\"https://example.com/a.png\">"}]}`
	if err := os.WriteFile(spec, []byte(remote), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runCardPage("../..", []string{spec, filepath.Join(dir, "out.html")}); err == nil || !strings.Contains(err.Error(), "self-contained") {
		t.Errorf("a picture from the network: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "out.html")); err == nil {
		t.Error("a refused page was left behind")
	}
	// a refused page leaves the last good one in place
	if err := os.WriteFile(filepath.Join(dir, "out.html"), []byte("the last page"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runCardPage("../..", []string{spec, filepath.Join(dir, "out.html")}); err == nil {
		t.Error("a picture from the network was taken")
	}
	if kept, _ := os.ReadFile(filepath.Join(dir, "out.html")); string(kept) != "the last page" {
		t.Errorf("the last page became %.40q", kept)
	}
	if err := os.WriteFile(spec, []byte(`{"title":"Check the release"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runCardPage("../..", []string{spec, filepath.Join(dir, "out.html")}); err == nil || !strings.Contains(err.Error(), "needs a lead") {
		t.Errorf("no lead: %v", err)
	}
}

// ask draws a card's page from words it has checked already: an untitled critical card, whose title is its note's
// first line, posts as it did before the helper.
func TestAskDrawsUntitledCriticalCard(t *testing.T) {
	a, _, _, out, errOut := askFixture(t)
	if err := a.ask([]string{"--critical", "--keep", "--recommend", "1", "It stops the outage now.", "t1",
		"> Ship issue #12 to all users now with this fix.\n\nThe outage ends for every customer when it ships."}); err != nil {
		t.Fatalf("an untitled critical card: %v (%s)", err, errOut)
	}
	if strings.TrimSpace(out.String()) == "" {
		t.Error("no card was posted")
	}
	// a trade-off can contain more than one pipe
	half := strings.Repeat("go ", 13) + "now"
	if err := a.ask([]string{"--keep", "--why", "taste", "--title", "Choose the export fix rollout", "--choices", "1: Fast | " + half + " | " + half, "2: Slow | users wait a week",
		"--recommend", "2", "It is the safer step.", "t1", "The export fix reaches every customer this week.\n\nPlan: #12.", pngFile(t, t.TempDir(), "rollout.png")}); err != nil {
		t.Errorf("a trade-off in parts: %v (%s)", err, errOut)
	}
}

// A to-do carries the helper's page: ask posts it as the card's page, and the service stops drawing one for it.
func TestAskTodoCarriesHelperPage(t *testing.T) {
	a, s, _, out, errOut := askFixture(t)
	ctx := context.Background()
	dir := t.TempDir()
	spec, page := filepath.Join(dir, "spec.json"), filepath.Join(dir, "Check links.html")
	raw, _ := json.Marshal(cardSpec{Title: "Check that Factory links open in Chrome", Lead: "Reload the Factory dashboard, then check two links."}) //nolint:errchkjson // Strings only.
	if err := os.WriteFile(spec, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runCardPage("../..", []string{spec, page}); err != nil {
		t.Fatal(err)
	}
	if err := a.ask([]string{"--todo", "--title", "Check that Factory links open", "t1", "Check two links on the dashboard.", page}); err != nil {
		t.Fatalf("%v (%s)", err, errOut)
	}
	ts := strings.TrimSpace(out.String())
	p, ok, err := s.cfg.store.cardPost(ctx, ts)
	if err != nil || !ok || !p.Explainer || len(p.Images) != 1 || p.Page != "" {
		t.Fatalf("to-do = %+v, %t, %v", p, ok, err)
	}
	if strings.Contains(errOut.String(), "card-page") {
		t.Errorf("a helper page was counted as not made by it: %s", errOut)
	}
	// a card with exact text carries no page of its own: the page ask draws shows the text
	if err := a.ask([]string{"--why", "message", "--keep", "--title", "Send Acme the export fix note", "--recommend", "1", "The fix is live.",
		"--quote", "Hi Ana, the fix is live.", "t1", "It tells the customer that their export works again.", page}); err == nil || !strings.Contains(err.Error(), "post it without a page") {
		t.Errorf("a helper page on a card with exact text: %v", err)
	}
	// A to-do without an attached page keeps the helper's page in the post.
	out.Reset()
	s.stepUpRunner = stepUpFixtureRunner("https://exe.dev/a/x")
	if err := a.ask([]string{"--todo", "--title", "Check that Factory links open", "--step-up", "repo-ssh@cloud-watch", "t1", "Check two links on the dashboard."}); err != nil {
		t.Fatal(err)
	}
	p, _, _ = s.cfg.store.cardPost(ctx, strings.TrimSpace(out.String()))
	if p.Page == "" || !madeByHelper(p.Page) || !strings.Contains(p.Page, `<p class="kind"><b>To do</b> · `) || !strings.Contains(p.Page, "The button opens exe.dev") {
		t.Error("the to-do did not store its generated page")
	}
	// a hand-made page is refused
	own := filepath.Join(dir, "Own.html")
	if err := os.WriteFile(own, []byte(`<!doctype html><main><h1>Check the links</h1></main>`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.ask([]string{"--todo", "--title", "Check that Factory links open", "t1", "Check two links on the dashboard.", own}); err == nil || !strings.Contains(err.Error(), "not made with frontdesk-service card-page") {
		t.Errorf("a hand-made page: %v", err)
	}
}

// A section's phone shots and clips show in the iPhone frame, beside its other pictures.
func TestCardPagePhonePictures(t *testing.T) {
	dir := t.TempDir()
	pngFile(t, dir, "desk.webp")
	pngFile(t, dir, "phone.webp")
	if err := os.WriteFile(filepath.Join(dir, "phone.mp4"), []byte("clip"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := decisionSpec
	c.Sections = []specSection{{Heading: "Before and after", Pictures: []string{"desk.webp"}, PhonePictures: []string{"phone.webp", "phone.mp4"}}}
	page, err := c.page("../..", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<div class="vars"><figure><details class="zoom"><summary class="panel"><img alt="desk"`,
		`<summary class="panel phone"><img alt="phone"`, `<div class="panel phone"><video controls playsinline preload="metadata" src="data:video/mp4;base64,`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
}

// A looping section plays its 2 to 4 variants side by side, silent and on their own, each captioned by its file name.
func TestCardPageLoopingVariants(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"spring.mp4", "fade.mp4", "slide.mp4"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("clip"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pngFile(t, dir, "still.webp")
	c := decisionSpec
	c.Sections = []specSection{{Heading: "Three variants", Loop: true, Pictures: []string{"spring.mp4", "fade.mp4", "slide.mp4"}},
		{Heading: "Two variants", Loop: true, Pictures: []string{"spring.mp4", "still.webp"}}}
	page, err := c.page("../..", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<div class="vars loops three"><figure><video autoplay muted loop playsinline src="data:video/mp4;base64,`,
		`aria-label="fade"></video><figcaption>fade</figcaption>`, `<div class="vars loops"><figure><video autoplay muted loop playsinline`,
		`<img alt="still"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	if strings.Count(page, "<video autoplay") != 4 || strings.Contains(page, "<video controls") {
		t.Error("every looping video plays on its own, without controls")
	}
}
