//go:build ignore

// Builds one self-contained report page per src/*.html (artifact.css and its fonts inlined), and
// index.html, which shows every template as a card that opens it full width. No scripts, no network.
// Run: go run templates/artifacts/build.go (from any folder)
package main

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

var kinds = map[string][2]string{ // file name: kind, one line for the index
	"5-report":   {"Report", "The conclusion, a small table, one recommendation."},
	"6-incident": {"Incident", "What broke, since when, the cost, who fixes it."},
}

func must[T any](v T, err error) T {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	return v
}

func uri(path, kind string) string {
	encoded := base64.StdEncoding.EncodeToString(must(os.ReadFile(path)))
	return "data:" + kind + ";base64," + url.QueryEscape(encoded)
}

// escape is Python's html.escape: & < > " and '.
var escape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#x27;").Replace

func page(title, body, css string) string {
	return "<!doctype html>\n<html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\">\n" +
		"<title>" + escape(title) + "</title>\n<style>" + css + "</style>\n</head><body>\n" + body + "</body></html>\n"
}

const indexCSS = `
.sheets{list-style:none;padding:0;border-top:1px solid var(--rule)}
.sheets>li{margin:0}
.index{max-width:680px;margin:0 auto;padding:40px max(20px,env(safe-area-inset-right,0px)) 48px max(20px,env(safe-area-inset-left,0px))}
.index>*+*{margin-top:16px}
.sheet>summary{padding:14px 0;border-bottom:1px solid var(--rule);list-style:none;cursor:pointer}
.sheet>summary::-webkit-details-marker{display:none}
.sheet .txt b{display:block}
.sheet .txt span{display:block;color:var(--muted);font-size:15px}
.sheet .open{display:none}
.sheet[open] .open{display:block;position:fixed;inset:0;z-index:5;overflow:auto;background:var(--bg)}
.sheet[open]>summary{position:fixed;top:12px;right:12px;z-index:6;display:block;padding:5px 12px;border:1px solid var(--rule);border-radius:999px;background:var(--bg)}
.sheet[open]>summary>*{display:none}
.sheet[open]>summary::after{content:"Close";font-size:14px;font-weight:500}
.sheet:has(.zoom[open])>summary{display:none}
body:has(.sheet[open]){overflow:hidden}
`

func main() {
	_, self, _, _ := runtime.Caller(0)
	must(0, os.Chdir(filepath.Dir(self)))
	css := regexp.MustCompile(`\{\{font:([\w-]+)\}\}`).ReplaceAllStringFunc(string(must(os.ReadFile("artifact.css"))), func(ref string) string {
		return uri("assets/"+ref[len("{{font:"):len(ref)-2]+".woff2", "font/woff2")
	})
	titleRe := regexp.MustCompile(`^<!-- title: (.*?) -->\n`)
	comment := regexp.MustCompile(`(?s)<!--.*?-->\n`)
	ref := regexp.MustCompile(`(id="|href="#|url\(#)([\w-]+)`)
	paths := must(filepath.Glob("src/[0-9]*.html"))
	sort.Slice(paths, func(i, j int) bool { return num(paths[i]) < num(paths[j]) }) // 1 to 11, not 1, 10, 11, 2
	var cards []string
	for _, path := range paths {
		name := strings.TrimSuffix(filepath.Base(path), ".html")
		src := string(must(os.ReadFile(path)))
		m := titleRe.FindStringSubmatch(src)
		if m == nil {
			fmt.Fprintf(os.Stderr, "%s has no <!-- title: ... --> first line\n", path)
			os.Exit(1)
		}
		title := m[1]

		out := page(title, src, css)
		must(0, os.WriteFile(name+".html", []byte(out), 0o644))
		fmt.Println(name+".html", len(out)>>10, "KB")
		// Index: a card per template; tapping one opens the template over the page, full width.
		k := kinds[name]
		// Every template shares the index: one shadow filter for all, and every other id (arrow markers, index anchors) made
		// unique per template, since an id inside a closed sheet doesn't render and a link to it goes nowhere.
		card := comment.ReplaceAllString(src, "")
		card = ref.ReplaceAllStringFunc(card, func(m string) string {
			g := ref.FindStringSubmatch(m)
			if g[2] == "sh" {
				return m
			}
			return g[1] + name + "-" + g[2]
		})
		cards = append(cards, `<li><details class="sheet"><summary><span class="txt"><b>`+k[0]+`</b><span>`+k[1]+`</span></span></summary>`+
			`<div class="open">`+card+`</div></details></li>`)
	}
	// the index is a div, not a <main>: each template it holds is a <main> of its own
	index := `<div class="index">
<p class="kind"><b>Card pages</b> · ` + strconv.Itoa(len(cards)) + ` templates</p>
<h1>One look for every card page.</h1>
<p class="lead">Report templates with fictional examples. Tap one to open it. Decision cards get their page from <code>frontdesk-service card-page</code>, which fills card-reference.html.</p>
<ol class="sheets">
` + strings.Join(cards, "\n") + `
</ol>
<p class="why"><b>Copy the closest one for an --fyi report.</b></p>
<p class="ev">One stylesheet, artifact.css; pages add no CSS. Checked at 1440 and 393 in Chrome and WebKit, light and dark.</p>
</div>
`
	out := page("Card pages", index, css+indexCSS)
	must(0, os.WriteFile("index.html", []byte(out), 0o644))
	fmt.Println("index.html", len(out)>>10, "KB")
}

func num(path string) int {
	n, _ := strconv.Atoi(strings.SplitN(filepath.Base(path), "-", 2)[0])
	return n
}
