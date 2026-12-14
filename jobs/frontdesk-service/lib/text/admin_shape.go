package text

import (
	"fmt"
	"regexp"
	"strings"
)

// AdminMaxWords is the most words a message in AdminShape may have; skill writing aims for under 60.
const AdminMaxWords = 120

// AdminShape is the rule for a message the factory sends as Admin (shared channels and DMs) and for every factory-bot
// Slack post. It reads like a person typing, not a report: at most AdminMaxWords words, no paragraph or list
// item over three sentences, and no bold labels or headlines. Unlike Shape it never asks for a list. Quoted text, code and
// "> " quotes aren't counted, nor, as in Shape, a sentence of one or two words ("Thanks!"); as in Shape, a line with an
// unmatched straight quote makes Unquoted keep every quoted span, so prose can't hide behind it.
func AdminShape(text string) error {
	var kept []string // "> " quotes go first, so a quote mark in one can't change what Unquoted drops elsewhere
	for line := range strings.SplitSeq(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), ">") {
			kept = append(kept, line)
		}
	}
	text = Unquoted(shapeQuoted.ReplaceAllString(strings.Join(kept, "\n"), " "))
	var units []string // paragraphs and list items, each with the lines under it
	words, inUnit := 0, false
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case shapeBold.MatchString(shapeMarker.ReplaceAllString(line, "")) || shapeLabel.MatchString(shapeMarker.ReplaceAllString(line, "")):
			return fmt.Errorf("bold label or headline %q: write it as a plain sentence, the way you would type it", shapeCut(line))
		case trimmed == "":
			inUnit = false
			continue
		case shapeList.MatchString(line):
			units, inUnit = append(units, shapeMarker.ReplaceAllString(line, "")), true
		case inUnit:
			units[len(units)-1] += "\n" + line
		default:
			units, inUnit = append(units, line), true
		}
		words += len(strings.Fields(shapeMarker.ReplaceAllString(line, "")))
	}
	if words > AdminMaxWords {
		return fmt.Errorf("%d words, a wall of text: a message stays at %d or fewer (aim for 60, a quick reply under 20): say the one thing the reader needs", words, AdminMaxWords)
	}
	for _, u := range units {
		if n := sentences(u); n > 3 {
			return fmt.Errorf("a paragraph of %d sentences, a wall of text: keep each to three at most: %q", n, shapeCut(u))
		}
	}
	return nil
}

// shapeBold is a line that is only bold text, a headline ("*Clearer error for proxy country cn*").
var shapeBold = regexp.MustCompile(`^[ \t]*\*{1,2}[^*\n]+\*{1,2}[ \t]*$`)
