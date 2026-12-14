package frontdesk

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The page lists the rules, every skill's Markdown, the reference and the template pages, and serves only those: no
// links, scripts, other files, secret-shaped files or paths outside the list.
func TestDocsListAndServeOnlyTheListedFiles(t *testing.T) {
	e := deskFixture(t)
	root := t.TempDir()
	write := func(rel, text string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("config/AGENTS.md", "# Software factory rules\n")
	write("skills/ship/SKILL.md", "---\nname: ship\ndescription: \"Merge a ready PR.\"\n---\n\n# Ship\n\n## Merge\n```sh\n## not a heading\n```\n~~~\n## nor this\n```\n~~~\n   ### Staging ##\n")
	write("skills/factory-main/SKILL.md", "---\nname: factory-main\ndescription: Run Factory main.\n---\n")
	write("skills/factory-main/TICK.md", "# Factory main tick\n")
	write("skills/factory-main/notes.txt", "not served")
	write("skills/support-tool-readonly/scripts/support-tool", "#!/bin/sh\n")
	write("skills/leaky/SKILL.md", "key AKIAABCDEFGHIJKLMNOP\n")
	write("skills/leaky2/SKILL.md", "token ghu_abcdefghijklmnopqrstuvwxyz0123\n")
	write("skills/leaky3/SKILL.md", "temporary ASIAABCDEFGHIJKLMNOP\n")
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "SKILL.md"), []byte("# Outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	write("reference.md", "# Reference\n")
	write("templates/artifacts/1-plan.html", "<html><!-- title: Release train -->\n<!-- Plan: a short plan. --></html>")
	write("templates/artifacts/10-diagram.html", "<html></html>")
	write("templates/artifacts/index.html", "<html></html>")
	write("templates/artifacts/src/1-plan.html", "<html></html>")
	write("templates/artifacts/artifact.css", "body{}")
	write("secret.md", "outside the list")
	write(".commit", "abc1234\n")
	if err := os.Symlink(filepath.Join(root, "secret.md"), filepath.Join(root, "skills", "ship", "linked.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "templates"), filepath.Join(root, "skills", "linked")); err != nil {
		t.Fatal(err)
	}
	// a link to the export, as ~/factory-live is, is followed once; a link below it never is
	if err := os.MkdirAll(filepath.Join(root, "skills", "parent"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "skills", "parent", "inner")); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(t.TempDir(), "factory-live")
	if err := os.Symlink(root, live); err != nil {
		t.Fatal(err)
	}
	e.cfg.docsDir = live
	h := newHandler(e.cfg)

	w := do(h, "GET", "/docs?as=teammate%40your-org.com", bearer, "")
	if w.Code != 200 {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	var list struct {
		Commit  string `json:"commit"`
		Version string `json:"version"`
		Items   []Doc  `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range list.Items {
		got = append(got, d.Group+":"+d.Name+":"+d.Path+":"+d.Title)
	}
	want := []string{
		"rules:AGENTS.md:config/AGENTS.md:Software factory rules",
		"skills:factory-main:skills/factory-main/SKILL.md:Run Factory main.",
		"skills:factory-main/TICK:skills/factory-main/TICK.md:Factory main tick",
		"skills:ship:skills/ship/SKILL.md:Merge a ready PR.",
		"reference:reference.md:reference.md:Reference",
		"templates:1-plan:templates/artifacts/1-plan.html:Plan: a short plan.",
		"templates:10-diagram:templates/artifacts/10-diagram.html:",
		"templates:index:templates/artifacts/index.html:",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("list:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if list.Commit != "abc1234" || strings.Join(list.Items[3].Headings, "|") != "Merge|Staging" || list.Items[5].Headings != nil {
		t.Fatalf("commit %q, headings %q, page headings %q", list.Commit, list.Items[3].Headings, list.Items[5].Headings)
	}
	if strings.Contains(w.Body.String(), "# Ship") {
		t.Fatalf("the list carries text: %s", w.Body)
	}

	w = do(h, "GET", "/docs/file?as=admin&path=skills/ship/SKILL.md", bearer, "")
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/markdown") || !strings.Contains(w.Body.String(), "# Ship") {
		t.Fatalf("markdown: %d %s %q", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
	// kept for good only at the list's current version, which an in-place edit changes
	if len(list.Version) != 16 {
		t.Fatalf("version %q", list.Version)
	}
	cache := func(v string) string {
		w := do(h, "GET", "/docs/file?as=admin&path=skills/ship/SKILL.md"+v, bearer, "")
		if w.Code != 200 {
			t.Fatalf("v %q: %d", v, w.Code)
		}
		return w.Header().Get("Cache-Control")
	}
	for v, want := range map[string]string{"": "no-store", "&v=abc1234": "no-store", "&v=" + list.Version: "private, max-age=31536000, immutable"} {
		if got := cache(v); got != want {
			t.Fatalf("v %q: cache %q", v, got)
		}
	}
	write("skills/ship/SKILL.md", "# Ship, edited in place\n")
	if got := cache("&v=" + list.Version); got != "no-store" {
		t.Fatalf("after an edit: cache %q", got)
	}
	write("skills/ship/SKILL.md", "---\nname: ship\ndescription: \"Merge a ready PR.\"\n---\n\n# Ship\n")
	w = do(h, "GET", "/docs/file?as=admin&path=templates/artifacts/1-plan.html", bearer, "")
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || w.Header().Get("Content-Security-Policy") != filePolicy {
		t.Fatalf("page: %d %s %s", w.Code, w.Header().Get("Content-Type"), w.Header().Get("Content-Security-Policy"))
	}
	for _, p := range []string{"secret.md", "skills/ship/linked.md", "skills/leaky/SKILL.md", "skills/factory-main/notes.txt",
		"skills/support-tool-readonly/scripts/support-tool", "templates/artifacts/artifact.css", "templates/artifacts/src/1-plan.html",
		"skills/ship/../../secret.md", "/etc/passwd", "skills/linked/artifacts/1-plan.html", "skills/leaky2/SKILL.md", "skills/leaky3/SKILL.md",
		"skills/parent/inner/SKILL.md", ""} {
		if w := do(h, "GET", "/docs/file?as=admin&path="+p, bearer, ""); w.Code != 404 {
			t.Fatalf("%q: %d", p, w.Code)
		}
	}
	if w := do(h, "GET", "/docs", bearer, ""); w.Code != 400 {
		t.Fatalf("no login: %d", w.Code)
	}
}

// A folder of the export that is a link, such as skills or templates, serves nothing from where it points.
func TestDocsNeverFollowALinkedFolder(t *testing.T) {
	e := deskFixture(t)
	root, outside := t.TempDir(), t.TempDir()
	for _, rel := range []string{"ship/SKILL.md", "artifacts/1-plan.html", "AGENTS.md"} {
		p := filepath.Join(outside, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("# Outside\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"skills": outside, "templates": outside, "config": outside, ".commit": filepath.Join(outside, "AGENTS.md")} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	e.cfg.docsDir = root
	h := newHandler(e.cfg)
	w := do(h, "GET", "/docs?as=admin", bearer, "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "Outside") || strings.Contains(w.Body.String(), `"path"`) {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	for _, p := range []string{"skills/ship/SKILL.md", "templates/artifacts/1-plan.html", "config/AGENTS.md"} {
		if w := do(h, "GET", "/docs/file?as=admin&path="+p, bearer, ""); w.Code != 404 {
			t.Fatalf("%s: %d", p, w.Code)
		}
	}
}

// The commit line carries only a hash, whatever the file holds.
func TestDocsCommitIsOnlyAHash(t *testing.T) {
	e := deskFixture(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".commit"), []byte("ghu_abcdefghijklmnopqrstuvwxyz0123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.cfg.docsDir = root
	w := do(newHandler(e.cfg), "GET", "/docs?as=admin", bearer, "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "ghu_") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// The list is built once per export and always sent plain (the dashboard's path broke on gzip), and a refresh (the link swapped to a new
// export) is seen on the next request.
func TestDocsListPerExport(t *testing.T) {
	e := deskFixture(t)
	export := func(skill string) string {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "skills", skill), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "skills", skill, "SKILL.md"), []byte("# "+skill+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return root
	}
	live := filepath.Join(t.TempDir(), "factory-live")
	if err := os.Symlink(export("ship"), live); err != nil {
		t.Fatal(err)
	}
	e.cfg.docsDir = live
	h := newHandler(e.cfg)
	plain := do(h, "GET", "/docs?as=admin", bearer, "")
	if plain.Code != 200 || plain.Header().Get("Content-Encoding") != "" || !strings.Contains(plain.Body.String(), "skills/ship/SKILL.md") {
		t.Fatalf("plain: %d %v %s", plain.Code, plain.Header(), plain.Body)
	}
	req := httptest.NewRequest("GET", "/docs?as=admin", nil)
	req.Header.Set("Authorization", bearer)
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	req.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Header().Get("Content-Encoding") != "" || w.Body.String() != plain.Body.String() {
		t.Fatalf("gzip asked: %v %s", w.Header(), w.Body)
	}
	next := filepath.Join(t.TempDir(), "next")
	if err := os.Symlink(export("bug-fix"), next); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, live); err != nil {
		t.Fatal(err)
	}
	if w := do(h, "GET", "/docs?as=admin", bearer, ""); !strings.Contains(w.Body.String(), "skills/bug-fix/SKILL.md") || strings.Contains(w.Body.String(), "skills/ship/") {
		t.Fatalf("after refresh: %s", w.Body)
	}
}

// A file edited in place, or swapped for something the list leaves out, is seen on the next visit.
func TestDocsListSeesInPlaceEdits(t *testing.T) {
	e := deskFixture(t)
	root := t.TempDir()
	skill := filepath.Join(root, "skills", "demo", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skill, []byte("# safe\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.cfg.docsDir = root
	h := newHandler(e.cfg)
	if w := do(h, "GET", "/docs?as=admin", bearer, ""); !strings.Contains(w.Body.String(), "skills/demo/SKILL.md") {
		t.Fatalf("first: %s", w.Body)
	}
	if err := os.WriteFile(skill, []byte("aws_secret_access_key = x and more text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := do(h, "GET", "/docs?as=admin", bearer, ""); strings.Contains(w.Body.String(), "skills/demo/SKILL.md") {
		t.Fatalf("after edit: %s", w.Body)
	}
}
