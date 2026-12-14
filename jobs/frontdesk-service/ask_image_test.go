package frontdesk

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A card page may name a stored release image by its exact path in an <img> src, and nothing else on the network.
func TestCheckPageReleaseImages(t *testing.T) {
	id := strings.Repeat("ab", 32)
	img := releaseImagePath + id
	page := func(t *testing.T, body string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "p.html")
		if err := os.WriteFile(p, []byte("<html><body>"+body+"</body></html>"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ok := map[string]string{
		"double quotes":       `<img src="` + img + `">`,
		"single quotes":       `<img alt="x" src='` + img + `'>`,
		"self-closing":        `<img class="shot" src="` + img + `" width="1200" />`,
		"beside data image":   `<img src="data:image/png;base64,iVBORw0KGgo="><img src="` + img + `">`,
		"one image many uses": strings.Repeat(`<img src="`+img+`">`, 70),
	}
	for name, body := range ok {
		t.Run("ok/"+name, func(t *testing.T) {
			if err := checkPage(page(t, body)); err != nil {
				t.Fatalf("refused: %v", err)
			}
		})
	}
	refused := map[string]string{
		"traversal":           `<img src="` + releaseImagePath + `../../secret/` + id + `">`,
		"encoded traversal":   `<img src="` + releaseImagePath + `%2e%2e/` + id + `">`,
		"query":               `<img src="` + img + `?x=1">`,
		"fragment":            `<img src="` + img + `#x">`,
		"uppercase id":        `<img src="` + releaseImagePath + strings.ToUpper(id) + `">`,
		"short id":            `<img src="` + releaseImagePath + id[:63] + `">`,
		"long id":             `<img src="` + img + `0">`,
		"other admin path":    `<img src="/api/admin-proxy/admin/factory/front-desk/release/` + id + `">`,
		"sibling admin route": `<img src="/api/admin-proxy/admin/factory/front-desk/approvals/images/` + id + `">`,
		"other origin":        `<img src="https://evil.example` + img + `">`,
		"protocol relative":   `<img src="//evil.example` + img + `">`,
		"same host absolute":  `<img src="https://factory.example.com` + img + `">`,
		"r2 link":             `<img src="https://storage.example.com/sample-bucket/` + id + `.webp">`,
		"srcset":              `<img srcset="` + img + ` 2x">`,
		"unquoted":            `<img src=` + img + `>`,
		"mismatched quotes":   `<img src="` + img + `'>`,
		"not an img":          `<video src="` + img + `"></video>`,
		"source tag":          `<picture><source src="` + img + `"></picture>`,
		"css url":             `<div style="background:url(` + img + `)"></div>`,
		"uppercase tag":       `<IMG SRC="` + img + `">`,
		"decoy in alt":        `<img alt=' src="` + img + `"'src=https://x>`,
		"next-line space":     "<img src=\u0085\"" + img + "\">",
		"handler no space":    `<img src="` + img + `"onerror=alert(1)>`,
		"handler":             `<img src="` + img + `" onerror="alert(1)">`,
		"second src":          `<img src="` + img + `" src="https://x">`,
		"style url in img":    `<img style="background:url(https://x)" src="` + img + `">`,
		"unterminated tag":    `<img src="` + img + `"`,
		"vertical tab space":  "<img src=\v\"" + img + "\">",
	}
	for name, body := range refused {
		t.Run("refused/"+name, func(t *testing.T) {
			if err := checkPage(page(t, body)); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	t.Run("refused/over the image cap", func(t *testing.T) {
		var b strings.Builder
		for i := range releaseImages + 1 {
			fmt.Fprintf(&b, `<img src="%s%064x">`, releaseImagePath, i)
		}
		err := checkPage(page(t, b.String()))
		if err == nil || !strings.Contains(err.Error(), "at most 64") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("refused/quoted > hides images from the count", func(t *testing.T) {
		var b strings.Builder
		for i := range releaseImages + 1 {
			fmt.Fprintf(&b, `<img alt=">" src="%s%064x">`, releaseImagePath, i)
		}
		if err := checkPage(page(t, b.String())); err == nil || !strings.Contains(err.Error(), "at most 64") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("refused/long s hides images from the count", func(t *testing.T) {
		var b strings.Builder
		for i := range releaseImages + 1 {
			fmt.Fprintf(&b, "<!-- \u017frc=\" src=\"%s%064x\" -->", releaseImagePath, i)
		}
		if err := checkPage(page(t, b.String())); err == nil || !strings.Contains(err.Error(), "at most 64") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("ok/at the image cap", func(t *testing.T) {
		var b strings.Builder
		for i := range releaseImages {
			fmt.Fprintf(&b, `<img src="%s%064x">`, releaseImagePath, i)
		}
		if err := checkPage(page(t, b.String())); err != nil {
			t.Fatalf("refused: %v", err)
		}
	})
}
