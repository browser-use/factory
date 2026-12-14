package frontdesk

import (
	"strings"
	"testing"
)

// A Front desk reply's views are read from its complete, top-level factory-view blocks; the text stays as written, and
// anything that isn't a valid view adds none.
func TestReplyViews(t *testing.T) {
	block := func(json string) string { return "```factory-view\n" + json + "\n```" }
	table := `{"kind":"table","title":"Waiting on you","columns":["Card","Kind"],"rows":[["Settings layout","taste"],["Release","release"]]}`
	chart := `{"kind":"chart","title":"PRs merged","chart":"bar","labels":["Mon","Tue"],"values":[6,9.5],"unit":"PRs"}`
	list := `{"kind":"list","items":[{"text":"Stats page","detail":"3 h","card":"1796.42"}]}`
	card := `{"kind":"card","card":"946684800.000001"}`
	text := "Three things wait on you.\n\n" + block(table) + "\n\n" + block(chart) + "\n" + block(list) + "\r\n\r\n" +
		strings.ReplaceAll(block(card), "\n", "\r\n") + "\n\nPick one?"
	views := parseViews(text)
	if len(views) != 4 || views[0].Kind != "table" || views[1].Values[1] != 9.5 || views[2].Items[0].Card != "1796.42" || views[3].Card != "946684800.000001" {
		t.Fatalf("views = %+v", views)
	}
	// a reply's text keeps its blocks, and its views come with it
	var it Item
	replyText(&it, text)
	if len(it.Views) != 4 || !strings.Contains(it.Text, "factory-view") {
		t.Fatalf("replyText: %d views, text kept blocks %v", len(it.Views), strings.Contains(it.Text, "factory-view"))
	}
	if parseViews("no views here") != nil {
		t.Fatal("plain text has views")
	}
	if n := len(parseViews(strings.Repeat(block(card)+"\n", 5))); n != 4 {
		t.Fatalf("five blocks gave %d views", n)
	}

	// only complete blocks at the top level count: an example inside another fenced block, or one still being written,
	// is no view
	for _, text := range []string{
		"````md\n" + block(card) + "\n````",
		"~~~\n" + block(card) + "\n~~~",
		"```go\nx := 1\n" + block(card) + "\n```",
		"Here it comes:\n```factory-view\n" + card,
		"text ```factory-view\n" + card + "\n```",
		"```factory-view-x\n" + card + "\n```",
	} {
		if views := parseViews(text); views != nil {
			t.Errorf("%q gave %v", text, views)
		}
	}
	// a view closed by a longer or indented fence ends there, so the next one is read too
	if n := len(parseViews("```factory-view\n" + card + "\n````\n" + block(card) + "\n```factory-view\n" + card + "\n   ```")); n != 3 {
		t.Fatalf("views closed by other fences: %d", n)
	}
	// a line with more after its fence does not close the block
	if parseViews("```factory-view\n"+card+"\n``` ```\n") != nil {
		t.Fatal("a fence with text after it closed a view")
	}
	// a fenced block that closes first leaves the next view at the top level
	if n := len(parseViews("```go\nx\n```\n" + block(card))); n != 1 {
		t.Fatalf("a view after a closed code block: %d", n)
	}

	for _, bad := range []string{
		`{"kind":"table","columns":["A"],"rows":[["1","2"]]}`,                   // row wider than the columns
		`{"kind":"table","columns":["A"],"rows":[]}`,                            // no rows
		`{"kind":"table","columns":["A"],"rows":[["1"]],"card":"1.2"}`,          // another kind's field
		`{"kind":"chart","chart":"pie","labels":["a"],"values":[1]}`,            // unknown chart
		`{"kind":"chart","chart":"bar","labels":["a","b"],"values":[1]}`,        // labels and values differ
		`{"kind":"list","items":[{"text":""}]}`,                                 // an empty item
		`{"kind":"list","items":[{"text":"x","card":"javascript:1"}]}`,          // not a card ts
		`{"kind":"card","card":"1796.42","script":"x"}`,                         // an unknown field
		`{"kind":"card","card":"../approvals"}`,                                 // not a card ts
		`{"kind":"html","title":"<b>x</b>"}`,                                    // not a kind
		`{"kind":"card","card":"1.2"} {"kind":"card","card":"1.3"}`,             // two objects
		`{"kind":"table","title":"tab\there","columns":["A"],"rows":[["1"]]}`,   // a control character
		`{"kind":"list","items":[{"text":"` + strings.Repeat("x", 201) + `"}]}`, // too long
		`{"kind":"chart","chart":"bar","labels":["a"],"values":["1"]}`,          // a value that isn't a number
		`{"kind":"card","card":"1.2"`,                                           // not JSON
		`{"kind":"card","card":"1.2"} ]`,
		`{"kind":"card","card":"1.2","unit":"PRs"}`, // a unit off a chart                                        // something after the object
	} {
		if views := parseViews("before\n" + block(bad) + "\nafter"); views != nil {
			t.Errorf("bad view %s: %v", bad, views)
		}
	}
	big := block(`{"kind":"list","items":[` + strings.Repeat(`{"text":"`+strings.Repeat("y", 150)+`"},`, 60) + `{"text":"z"}]}`)
	if parseViews(big) != nil {
		t.Fatal("a block over 8 KB was read")
	}
}

func TestProgressView(t *testing.T) {
	text := "```factory-view\n" + `{"kind":"progress","title":"Print constellation cards","steps":[{"text":"Code merged","detail":"Example PR 7","state":"done"},{"text":"Your approval","detail":"Waiting for print approval","state":"now","card":"946684800.000002"},{"text":"Production","state":"next"}]}` + "\n```"
	views := parseViews(text)
	if len(views) != 1 || views[0].Kind != "progress" || views[0].Title != "Print constellation cards" || len(views[0].Steps) != 3 {
		t.Fatalf("progress views = %+v", views)
	}
	steps := views[0].Steps
	if steps[0].State != "done" || steps[0].Detail != "Example PR 7" || steps[1].Text != "Your approval" || steps[1].State != "now" ||
		steps[1].Card != "946684800.000002" || steps[2].State != "next" || steps[2].Card != "" {
		t.Fatalf("steps = %+v", steps)
	}
	maxText := strings.Repeat("é", viewTextMax)
	step := `{"text":"` + maxText + `","detail":"` + maxText + `","state":"next"}`
	progress := func(steps string) string { return `{"kind":"progress","steps":[` + steps + `]}` }
	if _, ok := parseView(progress(strings.Repeat(step+",", viewStepsMax-1) + step)); !ok {
		t.Fatal("progress at the step and text limits was refused")
	}
	for _, bad := range []string{
		`{"kind":"progress"}`,
		progress(""),
		progress(`{"text":"x","state":"later"}`),
		progress(`{"text":"x"}`),
		progress(`{"text":"","state":"done"}`),
		progress(`{"text":"x","state":"now","card":"../x"}`),
		progress(`{"text":"x","state":"now","card":123}`),
		progress(`{"text":"x","state":"now","extra":true}`),
		progress(`{"text":"x\ny","state":"done"}`),
		progress(`{"text":"x","detail":"x\ty","state":"done"}`),
		progress(`{"text":"` + maxText + `é","state":"next"}`),
		progress(`{"text":"x","detail":"` + maxText + `é","state":"next"}`),
		progress(strings.Repeat(step+",", viewStepsMax) + step),
		`{"kind":"progress","steps":[` + step + `],"items":[]}`,
		`{"kind":"progress","title":"` + maxText + `é","steps":[` + step + `]}`,
		`{"kind":"card","card":"1.2","steps":[]}`,
	} {
		if _, ok := parseView(bad); ok {
			t.Errorf("invalid progress parsed: %q", bad)
		}
	}
}
