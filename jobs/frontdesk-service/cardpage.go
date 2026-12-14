package frontdesk

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"fmt"
	"html"
	"image"
	_ "image/gif" // a GIF card picture is measured too (tall)
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer"
	ghtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"
)

// quietDesk says whether cards for this desk take the minimal shape: every desk but Admin's, whose cards keep his layout
// (skill front-desk, What a good card shows). A task nobody asked for through a desk is Admin's.
func quietDesk(desk string) bool { return desk != "" && desk != primaryAdminLogin }

// cardMarkdown draws a card's Markdown. A card page loads nothing, so a picture is a link to it and HTML shows as written.
var cardMarkdown = goldmark.New(goldmark.WithExtensions(extension.GFM), goldmark.WithRendererOptions(ghtml.WithHardWraps(),
	renderer.WithNodeRenderers(util.Prioritized(cardNodes{}, 100))))

type cardNodes struct{}

func (cardNodes) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	r.Register(ast.KindImage, func(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		img := n.(*ast.Image) //nolint:forcetypeassert // Registered for this kind only.
		switch {
		case entering && ghtml.IsDangerousURL(img.Destination):
			_, _ = w.WriteString("<a>")
		case entering:
			_, _ = fmt.Fprintf(w, `<a href="%s">`, util.EscapeHTML(util.URLEscape(img.Destination, true)))
		default:
			_, _ = w.WriteString("</a>")
		}
		return ast.WalkContinue, nil
	})
	r.Register(ast.KindRawHTML, func(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			segments := n.(*ast.RawHTML).Segments //nolint:forcetypeassert // Registered for this kind only.
			_, _ = w.WriteString(html.EscapeString(string(segments.Value(source))))
		}
		return ast.WalkSkipChildren, nil
	})
	r.Register(ast.KindHTMLBlock, func(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			text := string(n.Lines().Value(source))
			if b := n.(*ast.HTMLBlock); b.HasClosure() { //nolint:forcetypeassert // Registered for this kind only.
				text += string(b.ClosureLine.Value(source))
			}
			_, _ = fmt.Fprintf(w, "<p style=\"white-space:pre-wrap\">%s</p>\n", html.EscapeString(strings.TrimSpace(text)))
		}
		return ast.WalkContinue, nil
	})
}

// fontRef is a font in the card design's sheet: {{font:name}} is templates/artifacts/assets/name.woff2.
var fontRef = regexp.MustCompile(`\{\{font:([\w-]+)\}\}`)

// cardHTML is a self-contained page in the card design, from root (a checkout of software-factory): artifact.css and its
// fonts inlined, no scripts, no network.
func cardHTML(root, title, body string) (string, error) {
	dir := filepath.Join(root, "templates", "artifacts")
	sheet, err := os.ReadFile(filepath.Join(dir, "artifact.css")) //nolint:gosec // root is the factory checkout.
	if err != nil {
		return "", err
	}
	var bad error
	css := fontRef.ReplaceAllStringFunc(string(sheet), func(ref string) string {
		uri, err := dataURI(filepath.Join(dir, "assets", fontRef.FindStringSubmatch(ref)[1]+".woff2"))
		bad = cmp.Or(bad, err)
		return uri
	})
	if bad != nil {
		return "", bad
	}
	return "<!doctype html>\n<html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\">\n" +
		"<title>" + html.EscapeString(title) + "</title>\n<style>" + css + "</style>\n</head><body>\n" +
		body + "\n</body></html>\n", nil
}

func dataURI(path string) (string, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // Paths come from the card's own files.
	if err != nil {
		return "", err
	}
	typ := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	if strings.HasSuffix(path, ".woff2") {
		typ = "font/woff2"
	}
	if typ == "" {
		typ = "application/octet-stream"
	}
	typ, _, _ = strings.Cut(typ, ";")
	return "data:" + typ + ";base64," + base64.StdEncoding.EncodeToString(raw), nil
}

// plays says whether a card file is drawn as a video: anything but an image.
func plays(path string) bool {
	return !hasExt(path, ".png", ".jpg", ".jpeg", ".webp", ".gif")
}

// zoomable wraps an image so a tap opens it full size over the card and a tap anywhere, Close or Esc shuts it, with no
// script (artifact.css, details.zoom; the dashboard's frame closes it on Esc). A tall picture, a phone shot, opens at
// phone width.
func zoomable(path, summary, img string) string {
	class := "zoom"
	if tall(path) {
		class = "zoom p"
	}
	return fmt.Sprintf(`<details class="%s"><summary%s>%s</summary></details>`, class, summary, img)
}

// tall says whether an image is taller than it is wide.
func tall(path string) bool {
	f, err := os.Open(path) //nolint:gosec // Paths come from the card's own files.
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	c, _, err := image.DecodeConfig(f)
	return err == nil && c.Height > c.Width
}

// picture is one image or video of a card, framed by a hairline, with its caption when it has one. A looping video plays
// on its own, silent and without controls, as an animation variant does.
func picture(path, alt, caption string, phone, loop bool) (string, error) {
	uri, err := dataURI(path)
	if err != nil {
		return "", err
	}
	e := html.EscapeString
	panel := "panel"
	if phone { // in the iPhone frame (artifact.css .panel.phone), as a phone shot or clip is shown
		panel = "panel phone"
	}
	tag := zoomable(path, ` class="`+panel+`"`, fmt.Sprintf(`<img alt="%s" src="%s">`, e(alt), uri))
	if plays(path) {
		play := `controls playsinline preload="metadata"`
		if loop {
			play = `autoplay muted loop playsinline`
		}
		tag = fmt.Sprintf(`<video %s src="%s" aria-label="%s"></video>`, play, uri, e(alt))
		if phone {
			tag = `<div class="panel phone">` + tag + "</div>"
		}
	}
	if caption != "" {
		tag += "<figcaption>" + e(caption) + "</figcaption>"
	}
	return "<figure>" + tag + "</figure>", nil
}

// writeLead writes a card's Markdown note: its first paragraph reads as the lead, the rest as body (artifact.css, div.lead).
func writeLead(b *strings.Builder, note string) error {
	if note == "" {
		return nil
	}
	var lead bytes.Buffer
	if err := cardMarkdown.Convert([]byte(note), &lead); err != nil {
		return err
	}
	fmt.Fprintf(b, `<div class="lead">%s</div>`, lead.String())
	return nil
}

// writePictures writes a card's images and videos, each captioned by its file name; several sit side by side. Looping
// ones (2 to 4 variants) sit in columns from tablet width up and stack on a phone (artifact.css, .vars.loops).
func writePictures(b *strings.Builder, media []string, loop bool, phone ...bool) error {
	switch {
	case loop && len(media) == 3:
		b.WriteString(`<div class="vars loops three">`)
	case loop && len(media) > 1:
		b.WriteString(`<div class="vars loops">`)
	case len(media) > 1:
		b.WriteString(`<div class="vars">`)
	}
	for i, path := range media {
		name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		fig, err := picture(path, name, name, i < len(phone) && phone[i], loop)
		if err != nil {
			return err
		}
		b.WriteString(fig)
	}
	if len(media) > 1 {
		b.WriteString("</div>")
	}
	return nil
}

func todoPage(root string, p postLine) (string, error) {
	spec := cardSpec{Kind: "To do", Title: cmp.Or(p.Title, p.Said, p.Feature), Note: strings.TrimSpace(p.Note), StepUp: p.StepUp != "",
		Date: time.Unix(int64(p.At), 0).In(ist).Format("2 Jan")}
	body, err := spec.body("")
	if err != nil {
		return "", err
	}
	return cardHTML(root, p.Title, body)
}

func (p postLine) hasInlinePage() bool {
	if p.Page != "" || p.Frame != "" && len(p.Images) == 0 {
		return true
	}
	// legacy to-dos posted before one-card step 2; new posts always store a page
	return p.Frame == "" && p.isTodo() && !p.Explainer
}

// cardPage serves a card's page to a viewer who may see the card.
func (s *server) cardPage(w http.ResponseWriter, r *http.Request) {
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	ts := r.PathValue("ts")
	if !slackTS.MatchString(ts) {
		fail(w, 400, "not a post")
		return
	}
	ctx := context.WithoutCancel(r.Context())
	if !s.seesCard(ctx, who, ts) {
		fail(w, 403, "not your card")
		return
	}
	p, found, err := s.cfg.answers.post(ctx, ts)
	switch {
	case err != nil:
		fail(w, 503, "cards unavailable")
		return
	case !found:
		fail(w, 404, "no such card")
		return
	}
	if !p.hasInlinePage() {
		fail(w, 404, "this card keeps the page it was posted with")
		return
	}
	page := p.Page
	if page == "" {
		if p.Frame != "" {
			page, err = cardHTML(s.cfg.docsDir, p.Title, p.Frame)
		} else {
			page, err = todoPage(s.cfg.docsDir, p)
		}
		if err != nil {
			fail(w, 500, "the page could not be drawn")
			return
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = io.WriteString(w, page)
}
