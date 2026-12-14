package frontdesk

import (
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

func TestAskCardsWithOrWithoutVisuals(t *testing.T) {
	a, _, _ := cardGuidanceFixture(t)
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	const options = `,"options":[["One inbox","fewer repeats"],["Three inboxes","as today"]],"recommend":1,"why":"It removes the repeats."`
	spec := func(name, section, more string) string {
		s := write(name+".json", `{"title":"Choose the alert inbox layout","lead":"One inbox would show each alert once instead of three times.",`+
			`"sections":[{"heading":"Inboxes today","table":[["Inbox","Alerts"],["Main","12"]]`+section+`}]`+more+`}`)
		out := filepath.Join(dir, name+".html")
		if err := runCardPage("../..", []string{s, out}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	textPage := spec("Text", "", options)
	diagram := spec("Diagram", `,"html":"<svg viewBox=\"0 0 100 20\" role=\"img\" aria-label=\"Three inboxes into one\"><rect width=\"40\" height=\"20\"/><rect x=\"60\" width=\"40\" height=\"20\"/></svg>"`, options)
	shot := write("after.png", string(pngBytes(t, color.White)))
	const note = "One inbox would show each alert once instead of three times.\n\nPlan: #12."
	choices := []string{"--choices", "1: One inbox | fewer repeats", "2: Three inboxes | as today", "--recommend", "1", "It removes the repeats."}
	card := func(why string, more ...string) []string {
		args := append([]string{"--keep", "--why", why, "--title", "Choose the alert inbox layout"}, more...)
		return args
	}
	posted := map[string][]string{
		"taste, drawn from words":      append(card("taste", "--recommend", "1", "It removes the repeats."), "t1", note),
		"options, drawn from words":    append(card("one-way", choices...), "t1", note),
		"options, page of words":       append(card("one-way", choices...), "t1", note, textPage),
		"taste to-do with options":     append(card("taste", append([]string{"--todo"}, choices...)...), "t1", note),
		"critical with options":        append([]string{"--critical", "--keep", "--title", "Choose the alert inbox layout"}, append(choices, "t1", note)...),
		"options, page with a diagram": append(card("one-way", choices...), "t1", note, diagram),
		"taste, page with a diagram":   append(card("taste", "--recommend", "1", "It removes the repeats."), "t1", note, diagram),
		"options with a picture":       append(card("one-way", choices...), "t1", note, shot),
		"taste with a picture":         append(card("taste", "--recommend", "1", "It removes the repeats."), "t1", note, shot),
		"approve, words only":          append(card("one-way", "--recommend", "1", "It removes the repeats."), "t1", note),
		"approve, page of words":       append(card("money", "--recommend", "1", "It removes the repeats."), "t1", note, spec("Approve", "", "")),
		"options with a quote":         append(card("message", append([]string{"--quote", "We merged the alert inboxes today."}, choices...)...), "t1", note),
		"to-do":                        {"--todo", "--title", "Check the alert inbox", "t1", note},
		"taste to-do without options":  {"--todo", "--why", "taste", "--title", "Check the alert inbox", "t1", note},
		"fyi":                          {"--fyi", "--task", "t1", "t1", note},
	}
	for name, args := range posted {
		if err := a.ask(args); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
