package text

import (
	"fmt"
	"regexp"
	"strings"
)

// Shape is the rule for a delegation draft the factory sends to people in its own voice. It refuses a wall of text: everything outside a list runs to at most two sentences in all, and each item of
// a list to at most two. An item is a list line ("- ", "• ", "* ", "1. ") or a labelled line ("**Why:** ...", Slack's
// "*Cause:* ..."), with the lines right under it. Quoted text, code and "> " quotes aren't counted, nor is a sentence of one or
// two words ("hey!", "thanks!"). A Slack post follows AdminShape instead.
func Shape(text string) error {
	text = Unquoted(shapeQuoted.ReplaceAllString(text, " "))
	var lead, items []string
	inItem := false
	for line := range strings.SplitSeq(text, "\n") {
		switch {
		case strings.TrimSpace(line) == "":
			inItem = false
		case strings.HasPrefix(strings.TrimSpace(line), ">"):
		case shapeList.MatchString(line) || shapeLabel.MatchString(line):
			items, inItem = append(items, shapeMarker.ReplaceAllString(line, "")), true
		case inItem:
			items[len(items)-1] += "\n" + line
		default:
			lead = append(lead, line)
		}
	}
	if n := sentences(strings.Join(lead, "\n")); n > 2 && len(items) == 0 {
		return fmt.Errorf("%d sentences, a wall of text: cut words until it says the same in at most two sentences; don't turn it into a list", n)
	} else if n > 2 {
		return fmt.Errorf("%d sentences outside the list, a wall of text: cut words until the text outside the list is at most two sentences", n)
	}
	for _, item := range items {
		if n := sentences(item); n > 2 {
			return fmt.Errorf("a list item of %d sentences, a wall of text: cut words until each item is at most two sentences: %q", n, shapeCut(item))
		}
	}
	return nil
}

// ShapeQuote is a title or other text the factory didn't write, on one line in curly quotes and without backticks (which could
// close a code span around it), so a service post that names it is never refused as a wall of text.
func ShapeQuote(text string) string {
	return "“" + straightQuotes.Replace(strings.Join(strings.Fields(text), " ")) + "”"
}

// sentences counts the sentences in text of more than two words.
func sentences(text string) int {
	n := 0
	for _, s := range shapeSentence.Split(text, -1) {
		if len(strings.Fields(s)) > 2 {
			n++
		}
	}
	return n
}

// shapeCut is the start of a refused item, so the refusal says which one.
func shapeCut(item string) string {
	if r := []rune(strings.TrimSpace(item)); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return strings.TrimSpace(item)
}

var (
	// shapeList is a list line: "- ", "• ", "* " or "1. ".
	shapeList = regexp.MustCompile(`^[ \t]*([-•*]|\p{Nd}+[.)])[ \t]+\S`)
	// shapeLabel is a labelled line ("**Why:** ..."), which Shape counts as a list item and AdminShape refuses.
	shapeLabel = regexp.MustCompile(`^[ \t]*\*{1,2}[^*\n]+:\*{1,2}[ \t]+\S`)
	// shapeMarker is a list line's bullet or number, which isn't a word of its first sentence. A label stays: its words are
	// the item's.
	shapeMarker = regexp.MustCompile(`^[ \t]*([-•*]|\p{Nd}+[.)])[ \t]+`)
	// shapeQuoted is fenced code or text in curly quotes, whichever opens first, so neither can hide prose behind the other.
	shapeQuoted = regexp.MustCompile("(?s:```.*?```)|“[^“”\n]*”")
	// straightQuotes makes curly quotes straight and backticks plain, so text put inside curly quotes stays one quoted span.
	straightQuotes = strings.NewReplacer("“", `"`, "”", `"`, "`", "'")
	// shapeSentence ends a sentence: one or more of . ! ? followed by a space or the end.
	shapeSentence = regexp.MustCompile(`[.!?]+(\s|$)`)
)
