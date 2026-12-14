package frontdesk

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Views in a Front desk reply. The desk
// writes each view as a fenced block in its reply text: a line "```factory-view", one JSON object, and a line "```". The
// service reads them into Item.Views and leaves the text as written, as it does for pictures, so every reader of the text
// keeps it; the web chat draws a factory-view code block as the view, and the web call and the Post iPhone app draw
// Item.Views. A view is data only: a table, a chart, a list, progress, or a card named by its ts, which a client answers through the
// card's own routes and rules; its strings are plain text, never markup or links. Only a complete block at the top level
// counts: one inside another fenced block is an example, and one still being written is not a view yet.
const (
	viewsMax     = 4
	viewBytesMax = 8 << 10
	viewTextMax  = 200 // runes in any one string
	viewRowsMax  = 20
	viewColsMax  = 6
	viewPointMax = 31
	viewStepsMax = 8
)

// cardTS is a card's ts, as Slack-style seconds.micros.
var cardTS = regexp.MustCompile(`^[0-9]{1,12}\.[0-9]{1,6}$`)

// View is one view the desk sent: Kind says which fields it uses.
type View struct {
	Kind  string `json:"kind"` // table, chart, list, card or progress
	Title string `json:"title,omitempty"`
	// table
	Columns []string   `json:"columns,omitempty"`
	Rows    [][]string `json:"rows,omitempty"`
	// chart: one series of labelled values, as bars or a line
	Chart  string    `json:"chart,omitempty"` // bar or line
	Labels []string  `json:"labels,omitempty"`
	Values []float64 `json:"values,omitempty"`
	Unit   string    `json:"unit,omitempty"`
	// list
	Items []ViewItem `json:"items,omitempty"`
	// card: the card's ts only; its title, options and rules come from the card itself
	Card  string     `json:"card,omitempty"`
	Steps []ViewStep `json:"steps,omitempty"`
}

type ViewItem struct {
	Text   string `json:"text"`
	Detail string `json:"detail,omitempty"`
	Card   string `json:"card,omitempty"` // a card the item opens
}

type ViewStep struct {
	ViewItem
	State string `json:"state"`
}

// parseViews reads the reply's views, in order, at most viewsMax.
func parseViews(text string) []View {
	var views []View
	for _, raw := range viewBlocks(text) {
		if len(views) == viewsMax {
			break
		}
		if v, ok := parseView(raw); ok {
			views = append(views, v)
		}
	}
	return views
}

// viewBlocks are the bodies of the complete factory-view blocks at the top level of Markdown text: a fence opened inside
// another fenced block is part of that block, and one never closed is no block.
func viewBlocks(text string) []string {
	var blocks []string
	var outer string // the fence of the code block the scan is in, "" at the top level
	var body []string
	inView := false
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimRight(line, " \t")
		switch {
		case inView && isViewClose(trimmed):
			blocks, inView = append(blocks, strings.Join(body, "\n")), false
		case inView:
			body = append(body, line)
		case outer != "":
			// a closing fence is the same mark, at least as long, alone on its line
			if fence := fenceOf(trimmed); fence != "" && fence[0] == outer[0] && len(fence) >= len(outer) && strings.Trim(trimmed, " "+fence[:1]) == "" {
				outer = ""
			}
		case trimmed == "```factory-view":
			inView, body = true, nil
		default:
			outer = fenceOf(trimmed)
		}
	}
	return blocks
}

// isViewClose is whether a line closes a factory-view block: a backtick fence of three or more, alone on its line, as
// Markdown reads it.
func isViewClose(line string) bool {
	fence := fenceOf(line)
	// only space may follow the fence, as Markdown reads a closing fence
	return fence != "" && fence[0] == 0x60 && strings.TrimSpace(strings.TrimPrefix(strings.TrimLeft(line, " "), fence)) == ""
}

// fenceOf is the fence a Markdown line opens or closes (docs.go codeFence), or "".
func fenceOf(line string) string {
	if m := codeFence.FindStringSubmatch(line); m != nil {
		return m[1]
	}
	return ""
}

func parseView(raw string) (View, bool) {
	var v View
	if len(raw) > viewBytesMax {
		return v, false
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&v) != nil {
		return v, false
	}
	if _, err := decoder.Token(); err != io.EOF { // nothing but space may follow the object
		return v, false
	}
	return v, v.valid()
}

func (v View) valid() bool {
	if v.Kind != "progress" && v.Steps != nil {
		return false
	}
	texts := append([]string{v.Title, v.Unit}, v.Columns...)
	texts = append(texts, v.Labels...)
	for _, row := range v.Rows {
		texts = append(texts, row...)
	}
	for _, it := range v.Items {
		texts = append(texts, it.Text, it.Detail)
		if it.Text == "" || (it.Card != "" && !cardTS.MatchString(it.Card)) {
			return false
		}
	}
	for _, s := range texts {
		if !viewText(s) {
			return false
		}
	}
	has := func(n int) bool { return n > 0 }
	if v.Kind != "chart" && v.Unit != "" { // a unit belongs to a chart
		return false
	}
	switch v.Kind {
	case "table":
		if !has(len(v.Columns)) || len(v.Columns) > viewColsMax || !has(len(v.Rows)) || len(v.Rows) > viewRowsMax ||
			v.Chart != "" || v.Labels != nil || v.Values != nil || v.Items != nil || v.Card != "" {
			return false
		}
		for _, row := range v.Rows {
			if len(row) != len(v.Columns) {
				return false
			}
		}
		return true
	case "chart":
		if (v.Chart != "bar" && v.Chart != "line") || !has(len(v.Values)) || len(v.Values) > viewPointMax || len(v.Labels) != len(v.Values) ||
			v.Columns != nil || v.Rows != nil || v.Items != nil || v.Card != "" {
			return false
		}
		for _, n := range v.Values {
			if math.IsNaN(n) || math.IsInf(n, 0) {
				return false
			}
		}
		return true
	case "list":
		return has(len(v.Items)) && len(v.Items) <= viewRowsMax && v.Columns == nil && v.Rows == nil && v.Chart == "" &&
			v.Labels == nil && v.Values == nil && v.Card == ""
	case "card":
		return cardTS.MatchString(v.Card) && v.Columns == nil && v.Rows == nil && v.Chart == "" && v.Labels == nil &&
			v.Values == nil && v.Items == nil
	case "progress":
		if !has(len(v.Steps)) || len(v.Steps) > viewStepsMax || v.Columns != nil || v.Rows != nil || v.Chart != "" ||
			v.Labels != nil || v.Values != nil || v.Items != nil || v.Card != "" {
			return false
		}
		for _, step := range v.Steps {
			if (step.State != "done" && step.State != "now" && step.State != "next") || step.Text == "" ||
				!viewText(step.Text) || !viewText(step.Detail) || (step.Card != "" && !cardTS.MatchString(step.Card)) {
				return false
			}
		}
		return true
	}
	return false
}

// viewText is plain, short, one-line text: no control characters, so a client shows it as written.
func viewText(s string) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > viewTextMax {
		return false
	}
	return !bytes.ContainsFunc([]byte(s), func(r rune) bool { return r < 0x20 || r == 0x7f })
}
