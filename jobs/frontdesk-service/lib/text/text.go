// Package text shares the factory's small text formatting helpers.
package text

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var plainText = strings.NewReplacer("[", "(", "]", ")", "<", "(", ">", ")")

// Plain keeps text drawn from customer messages from forming links or mentions, in markdown or in Slack's mrkdwn.
func Plain(text string) string { return plainText.Replace(text) }

// FirstRunes returns at most the first n runes of text.
func FirstRunes(text string, n int) string {
	if runes := []rune(text); len(runes) > n {
		return string(runes[:n])
	}
	return text
}

var straightQuoted = regexp.MustCompile(`"[^"\r\n]*"|` + "`[^`\r\n]*`")

// StraightQuotes returns the straight-quoted and backticked spans in text.
func StraightQuotes(text string) []string { return straightQuoted.FindAllString(text, -1) }

// Unquoted blanks straight-quoted and backticked spans when the quotes are balanced on each line.
func Unquoted(text string) string {
	for line := range strings.FieldsFuncSeq(text, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if strings.Count(line, "`")%2 != 0 || strings.Count(line, `"`)%2 != 0 || strings.ContainsAny(line, "“”") {
			return text
		}
	}
	return straightQuoted.ReplaceAllString(text, " ")
}

var (
	mdBold = regexp.MustCompile(`\*\*(.+?)\*\*`)
	mdLink = regexp.MustCompile(`\[([^\]]*)\]\((\S*)\)`) // a url has no spaces and may hold balanced parentheses
)

// ReplaceMarkdown replaces bold and links in order using regexp replacement strings.
func ReplaceMarkdown(text, bold, link string) string {
	return mdLink.ReplaceAllString(mdBold.ReplaceAllString(text, bold), link)
}

// OneLine is text on one line of at most words words, so what a card names stays in its list item and its note in
// ask's limits. A longer one keeps its first and last words around "…": a Slack place ends with its id, such as
// "(DM, U123456)", which tells two people of the same name apart.
func OneLine(s string, words int) string {
	w := strings.Fields(s)
	if len(w) > words {
		tail := words / 3
		w = slices.Concat(w[:words-tail-1], []string{"…"}, w[len(w)-tail:])
	}
	return strings.Join(w, " ")
}

// EscapeMarkdown is text that a card's Markdown shows as written: every ASCII punctuation mark escaped, so a name or subject
// can't become a link, a heading or an entity.
func EscapeMarkdown(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 128 && unicode.IsPunct(r) || r < 128 && unicode.IsSymbol(r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func TrimTo(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n]
}
