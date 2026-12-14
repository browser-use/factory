package frontdesk

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// cardSpec is what `frontdesk-service card-page` makes a card's page from, in the reference card's shape: the kind,
// the point as the heading, one lead sentence, a few sections that each open with their point and hold a table, a short list
// or a picture, then the options. The page is the sheet (cardHTML) around it, so it follows the reader's look.
type cardSpec struct {
	Kind     string        `json:"kind,omitempty"`  // Decision, Plan, To do, Release...; empty says Decision, or To do without options
	Where    string        `json:"where,omitempty"` // what it is about, in plain words
	Date     string        `json:"date,omitempty"`  // empty is today, in IST
	Title    string        `json:"title"`
	Lead     string        `json:"lead"`
	Quote    string        `json:"quote,omitempty"` // text shown exactly as written, such as a message to send
	Sections []specSection `json:"sections,omitempty"`
	Options  [][2]string   `json:"options,omitempty"` // label, trade-off; none on a to-do
	Rec      int           `json:"recommend,omitempty"`
	Why      string        `json:"why,omitempty"`
	StepUp   bool          `json:"step_up,omitempty"` // an exe.dev approval: says where its button goes
	// the Report style the page opens in outside the dashboard, such as printed to a PDF (card-page -report): the
	// sheet's Quiet block keys on <html data-report=quiet>; inside the dashboard the viewer's own style replaces it
	Report string `json:"-"`

	// A card posted without a page supplies its Markdown note and attachments.
	Note  string   `json:"-"`
	Media []string `json:"-"`
}

type specSection struct {
	Heading  string     `json:"heading"`
	Table    [][]string `json:"table,omitempty"` // the first row is the header
	Bullets  []string   `json:"bullets,omitempty"`
	Pictures []string   `json:"pictures,omitempty"` // image or video files, relative to the spec, inlined
	// phone shots and clips, shown in the iPhone frame after the pictures
	PhonePictures []string `json:"phone_pictures,omitempty"`
	// its videos play side by side on their own, silent and looping, as animation variants (2 to 4) do
	Loop bool   `json:"loop,omitempty"`
	HTML string `json:"html,omitempty"` // a figure drawn in markup, such as an inline SVG
	Note string `json:"note,omitempty"`
}

// errSpec says what a spec lacks.
func (c cardSpec) check() error {
	switch {
	case len(c.Options) > 0 && (c.Rec < 1 || c.Rec > len(c.Options)):
		return errors.New("recommend names one of the options, from 1")
	case len(c.Options) == 0 && (c.Rec != 0 || c.Why != ""):
		return errors.New("recommend and why go with options; a to-do has none")
	}
	for _, s := range c.Sections {
		if strings.TrimSpace(s.Heading) == "" {
			return errors.New("each section opens with its point as a heading")
		}
	}
	return nil
}

// body is the page's <main>.
func (c cardSpec) body(dir string) (string, error) {
	if err := c.check(); err != nil {
		return "", err
	}
	e := html.EscapeString
	var b strings.Builder
	kind := cmp.Or(c.Kind, "Decision")
	if c.Kind == "" && len(c.Options) == 0 {
		kind = "To do"
	}
	fmt.Fprintf(&b, `<main><p class="kind"><b>%s</b>`, e(kind))
	for _, s := range []string{c.Where, cmp.Or(c.Date, time.Now().In(ist).Format("2 Jan"))} {
		if s != "" {
			fmt.Fprintf(&b, " · %s", e(s))
		}
	}
	fmt.Fprintf(&b, "</p>\n<h1>%s</h1>\n", e(c.Title))
	if c.Lead != "" {
		fmt.Fprintf(&b, "<p class=\"lead\">%s</p>\n", e(c.Lead))
	}
	if err := writeLead(&b, strings.TrimSpace(c.Note)); err != nil {
		return "", err
	}
	if c.Quote != "" {
		fmt.Fprintf(&b, "<section><h2>Exactly as written</h2><blockquote class=\"say\">%s</blockquote></section>\n", e(c.Quote))
	}
	for _, s := range c.Sections {
		fmt.Fprintf(&b, "<section><h2>%s</h2>", e(s.Heading))
		if len(s.Table) > 0 {
			b.WriteString(`<div class="wrap"><table>`)
			for i, row := range s.Table {
				cell := "td"
				if i == 0 {
					cell = "th"
				}
				b.WriteString("<tr>")
				for _, v := range row {
					fmt.Fprintf(&b, "<%s>%s</%s>", cell, e(v), cell)
				}
				b.WriteString("</tr>")
			}
			b.WriteString("</table></div>")
		}
		if len(s.Bullets) > 0 {
			b.WriteString("<ul>")
			for _, v := range s.Bullets {
				fmt.Fprintf(&b, "<li>%s</li>", e(v))
			}
			b.WriteString("</ul>")
		}
		if len(s.Pictures)+len(s.PhonePictures) > 0 {
			var paths []string
			var phone []bool
			for i, p := range append(slices.Clone(s.Pictures), s.PhonePictures...) {
				paths, phone = append(paths, filepath.Join(dir, p)), append(phone, i >= len(s.Pictures))
			}
			if err := writePictures(&b, paths, s.Loop, phone...); err != nil {
				return "", err
			}
		}
		if m := frameBlockers.FindString(s.HTML); m != "" {
			return "", fmt.Errorf("the section %q carries %q, which turns off the dashboard's link and theme handling or restyles the card: draw figures in plain markup or inline SVG, and show a mock-up as pictures of it", s.Heading, m)
		}
		b.WriteString(s.HTML)
		if s.Note != "" {
			fmt.Fprintf(&b, `<p class="small">%s</p>`, e(s.Note))
		}
		b.WriteString("</section>\n")
	}
	if len(c.Media) > 0 {
		b.WriteString("<section>")
		if err := writePictures(&b, c.Media, false); err != nil {
			return "", err
		}
		b.WriteString("</section>\n")
	}
	if c.StepUp {
		b.WriteString("<section><p class=\"small\">The button opens exe.dev, where your passkey approves it.</p></section>\n")
	}
	if len(c.Options) > 0 {
		b.WriteString(`<section><ol class="opts">`)
		for i, o := range c.Options {
			class, tail := "", ""
			if i+1 == c.Rec {
				class, tail = ` class="rec"`, `<span class="tag">Recommended</span>`
				if strings.TrimSpace(c.Why) != "" {
					tail += `<span class="why">` + e(c.Why) + `</span>`
				}
			}
			fmt.Fprintf(&b, `<li%s><span class="n">%d</span><b>%s</b>`, class, i+1, e(o[0]))
			if o[1] != "" {
				fmt.Fprintf(&b, `<span class="t">%s</span>`, e(o[1]))
			}
			b.WriteString(tail)
			b.WriteString("</li>")
		}
		b.WriteString("</ol></section>\n")
	}
	b.WriteString("</main>")
	return b.String(), nil
}

// frameBlockers are what makes the dashboard drop a card frame's scripts (HtmlPage.tsx frameScripts), which hand its
// links to the default browser and switch its look; what runs or restyles the page, which could hide the text an
// Approve records; and the stamp, which only the helper writes.
var frameBlockers = regexp.MustCompile(`(?i)http-equiv|shadowroot|<\w*frame|<script|<style|<link|name="card-page"`)

// page is the card's whole page, stamped as the helper's (stampPage).
func (c cardSpec) page(root, dir string) (string, error) {
	body, err := c.body(dir)
	if err != nil {
		return "", err
	}
	page, err := cardHTML(root, c.Title, body)
	if err != nil {
		return "", err
	}
	if c.Report != "" {
		page = strings.Replace(page, `<html lang="en">`, `<html lang="en" data-report="`+c.Report+`">`, 1)
	}
	return stampPage(page), nil
}

// cardStampTag names the helper's stamp: a sha256 of the page without it, so a page changed after the helper made it
// shows as not made by it (madeByHelper). It keeps pages from drifting from the one look; it is no signature, as the
// page's author can recompute it.
const cardStampTag = `<meta name="card-page" content="`

var cardStamp = regexp.MustCompile(`<meta name="card-page" content="[0-9a-f]{64}">`)

func stampPage(page string) string {
	sum := sha256.Sum256([]byte(page))
	stamp := cardStampTag + hex.EncodeToString(sum[:]) + `">`
	if !strings.Contains(page, "<head>") {
		return stamp + page
	}
	return strings.Replace(page, "<head>", "<head>"+stamp, 1)
}

// madeByHelper says whether a page is one card-page made and nobody changed since.
func madeByHelper(page string) bool {
	stamp := cardStamp.FindString(page)
	if stamp == "" {
		return false
	}
	return stampPage(strings.Replace(page, stamp, "", 1)) == page
}

// runCardPage is `frontdesk-service card-page <spec.json> <out.html>`.
func runCardPage(root string, args []string) error {
	report := ""
	if len(args) > 1 && args[0] == "-report" {
		report, args = args[1], args[2:]
		if !slices.Contains(reportStyles, report) {
			return fmt.Errorf("-report is quiet or artifact, not %q", report)
		}
	}
	if len(args) != 2 {
		return errors.New(cardPageUsage)
	}
	raw, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	var c cardSpec
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return fmt.Errorf("%s: %w", args[0], err)
	}
	if strings.TrimSpace(c.Lead) == "" {
		return errors.New("a card page needs a lead: one sentence on what changes, where and the effect")
	}
	c.Report = report
	page, err := c.page(root, filepath.Dir(args[0]))
	if err != nil {
		return err
	}
	// written beside the output and moved there once it passes ask's check of every page (nothing loaded from the
	// network...), so a refused page leaves the last good one in place
	tmp, err := os.CreateTemp(filepath.Dir(args[1]), ".card-page-*.html")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.WriteString(page); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := checkPage(tmp.Name()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), args[1])
}

const cardPageUsage = `frontdesk-service card-page [-report quiet|artifact] <spec.json> <out.html>

Makes a card's page in the card look (templates/artifacts/card-reference.html), for ask to carry. The spec is JSON:
  title     the question or the thing to do, in plain words
  lead      one sentence: what changes, where and the effect
  kind      Decision, Plan, To do...; empty says Decision, or To do without options
  where     what it is about, in plain words; date (empty is today)
  quote     text shown exactly as written; with ask --quote, omit the page
            so card-page shows the exact text and scope from the posted fields
  sections  [{"heading": "<its point>", "table": [["Header", ...], [...]], "bullets": [...], "pictures": ["shot.webp", "after.mp4"],
              "phone_pictures": ["phone.webp", "phone.mp4"],
              "html": "<svg ...>", "note": "<a short line>"}]; files are relative to the spec;
            phone_pictures show in the iPhone frame, beside the pictures;
            "loop": true plays the section's videos side by side (2 to 4, captioned by file name), silent and looping,
            as animation variants; they stack on a phone
            a mock-up shows as pictures of it (screenshots of each look)
  options   [["<label>", "<trade-off>"], ...], as ask's --choices (one, Approve, without them); recommend <n> and optional why
  step_up   true on an exe.dev approval to-do (ask --step-up <integration>@<vm>); its button gets a fresh link
It checks that the page is self-contained and stamps it as the helper's.
-report draws the page in that Report style when it is opened outside the dashboard, such as printed to a PDF (A4, the
sheet's print rules: weasyprint page.html page.pdf); take the asker's with frontdesk-service layout report <login> on
factory-host, where the layouts are. In
the dashboard every viewer sees their own style.`

// cardSpecExample is a spec of one line, which ask's refusal of a page not made by card-page shows.
const cardSpecExample = `{"title":"Publish 2.0.0?","lead":"It brings constellation labels to users.","sections":[{"heading":"Checks","table":[["Check","State"],["CI","green"]]}],"options":[["Release","can't be withdrawn"]],"recommend":1,"why":"CI is green."}`
