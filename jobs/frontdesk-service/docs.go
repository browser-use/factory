package frontdesk

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// The Docs page: the factory's rules, skills, reference and card templates, read from the live export of
// software-factory main (~/factory-live). Only the files docCandidates names are served, each read once per request
// from the export the request started in, so a path never reaches anything else and a refresh never mixes exports.
// Every signed-in member may read them all.

// Doc is one file as the page lists it. The list carries no text, so it stays small: a Markdown file's h2 and h3
// headings are what the page searches beside its name and title, and the file itself is read from /docs/file.
type Doc struct {
	Path     string    `json:"path"`  // relative to the export, with forward slashes
	Group    string    `json:"group"` // rules, skills, reference or templates
	Name     string    `json:"name"`
	Title    string    `json:"title,omitempty"` // a skill's description, a file's first heading or a template's note
	Lines    int       `json:"lines"`
	Modified time.Time `json:"modified"`
	Headings []string  `json:"headings,omitempty"`
}

const (
	maxDocText = 1 << 20 // a Markdown file; the skills are a few KB each
	maxDocPage = 4 << 20 // a template page, which carries its pictures
)

var (
	commitHash   = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	templatePage = regexp.MustCompile(`^(\d+-[a-z0-9-]+|index)\.html$`)
	// secretShaped leaves out a file that looks as if it holds a credential, in case one is ever committed by mistake.
	secretShaped = regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b|(?i:aws_secret_access_key)\s*[=:]|-----BEGIN [A-Z ]*PRIVATE KEY` +
		`|\b(gh[pousr]|github_pat)_[A-Za-z0-9_]{20,}|\bsk-[A-Za-z0-9_-]{32,}|\bxox[abposr]-[A-Za-z0-9-]{10,}`)
	frontmatter    = regexp.MustCompile(`\A---\n((?s).*?)\n---\n`)
	description    = regexp.MustCompile(`(?m)^description:\s*"?(.*?)"?\s*$`)
	firstHeading   = regexp.MustCompile(`(?m)^# (.+)$`)
	subHeading     = regexp.MustCompile(`^ {0,3}#{2,3}[ \t]+(.+?)(?:[ \t]+#+)?[ \t]*$`)
	codeFence      = regexp.MustCompile("^ {0,3}(```+|~~~+)")
	templateNote   = regexp.MustCompile(`<!-- ([^t][^>]*?) -->`)
	docGroupsOrder = []string{"rules", "skills", "reference", "templates"}
)

// docCandidate is a file the page may show, before it is read.
type docCandidate struct{ rel, group, name string }

// docRoot is the export as it is now: ~/factory-live is a link that a refresh swaps, so a request resolves it once.
func docRoot(dir string) (string, bool) {
	if dir == "" {
		return "", false
	}
	root, err := filepath.EvalSymlinks(dir)
	return root, err == nil
}

// docCandidates names AGENTS.md, every Markdown file in a skill's folder, reference.md and the built template pages.
func docCandidates(root string) []docCandidate {
	list := []docCandidate{{"config/AGENTS.md", "rules", "AGENTS.md"}}
	skills, _ := os.ReadDir(filepath.Join(root, "skills"))
	for _, s := range skills {
		if !s.IsDir() { // a link to a folder reads as not a folder here
			continue
		}
		dir := filepath.Join(root, "skills", s.Name())
		list = append(list, docCandidate{"skills/" + s.Name() + "/SKILL.md", "skills", s.Name()})
		var more []string
		_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.Type()&fs.ModeSymlink != 0 {
				return nil //nolint:nilerr // an unreadable entry is left out, the rest still list
			}
			rel, _ := filepath.Rel(dir, p)
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") && rel != "SKILL.md" {
				more = append(more, filepath.ToSlash(rel))
			}
			return nil
		})
		slices.Sort(more)
		for _, rel := range more {
			list = append(list, docCandidate{"skills/" + s.Name() + "/" + rel, "skills", s.Name() + "/" + strings.TrimSuffix(rel, ".md")})
		}
	}
	list = append(list, docCandidate{"reference.md", "reference", "reference.md"})
	pages, _ := os.ReadDir(filepath.Join(root, "templates", "artifacts"))
	var names []string
	for _, p := range pages {
		if templatePage.MatchString(p.Name()) {
			names = append(names, p.Name())
		}
	}
	// by number, with the gallery last
	slices.SortFunc(names, func(a, b string) int { return templateRank(a) - templateRank(b) })
	for _, n := range names {
		list = append(list, docCandidate{"templates/artifacts/" + n, "templates", strings.TrimSuffix(n, ".html")})
	}
	return list
}

func templateRank(name string) int {
	n := 0
	for _, c := range name {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	if n == 0 {
		return 1 << 20
	}
	return n
}

// readInside reads a regular file under root whose path has no link anywhere below root, up to limit bytes. The read
// goes through os.Root, so a link swapped in after the check still cannot lead outside the export.
func readInside(root, rel string, limit int64) ([]byte, os.FileInfo, bool) {
	p := filepath.Join(root, filepath.FromSlash(rel))
	if real, err := filepath.EvalSymlinks(p); err != nil || real != p {
		return nil, nil, false
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, nil, false
	}
	defer func() { _ = r.Close() }()
	f, err := r.Open(filepath.FromSlash(rel))
	if err != nil {
		return nil, nil, false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, nil, false
	}
	return data, info, true
}

// loadDoc reads one candidate, or reports it is left out: a link, too large, unreadable or secret-shaped.
func loadDoc(root string, c docCandidate) (Doc, []byte, bool) {
	limit := int64(maxDocText)
	if c.group == "templates" {
		limit = maxDocPage
	}
	data, info, ok := readInside(root, c.rel, limit)
	if !ok || secretShaped.Match(data) {
		return Doc{}, nil, false
	}
	d := Doc{Path: c.rel, Group: c.group, Name: c.name, Lines: bytes.Count(data, []byte("\n")), Modified: info.ModTime().UTC()}
	if c.group == "templates" {
		if m := templateNote.FindSubmatch(data); m != nil {
			d.Title = string(m[1])
		}
		return d, data, true
	}
	d.Headings = docHeadings(string(data))
	if m := frontmatter.FindSubmatch(data); m != nil {
		if m := description.FindSubmatch(m[1]); m != nil {
			d.Title = string(m[1])
		}
	}
	if d.Title == "" {
		if m := firstHeading.FindSubmatch(data); m != nil {
			d.Title = strings.TrimSpace(string(m[1]))
		}
	}
	return d, data, true
}

// docHeadings is a Markdown file's h2 and h3 text, outside fenced code (``` or ~~~, closed by a fence of the same kind
// at least as long).
func docHeadings(text string) []string {
	var out []string
	fence := ""
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		if m := codeFence.FindStringSubmatch(line); m != nil {
			switch {
			case fence == "":
				fence = m[1]
			case m[1][0] == fence[0] && len(m[1]) >= len(fence) && strings.TrimSpace(line[len(m[0]):]) == "":
				fence = ""
			}
			continue
		}
		if m := subHeading.FindStringSubmatch(line); m != nil && fence == "" {
			out = append(out, m[1])
		}
	}
	return out
}

// docList is the list as last built, and the stamp of the files it was built from. Building it reads and scans every
// template page, a few MB, while the stamp only looks at each file's size, time and kind, so a visit rebuilds the list
// only when the export changed: a refresh (a new export behind the link) or a file edited or replaced in place.
type docList struct {
	mu    sync.Mutex
	stamp string
	json  []byte
}

func (l *docList) get(root string) []byte {
	stamp := docStamp(root)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stamp != stamp {
		l.json = buildDocList(root, docVersion(stamp))
		l.stamp = stamp
	}
	return l.json
}

// docStamp names the export and, for every candidate and the commit file, its size, modification time and kind.
func docStamp(root string) string {
	h := sha256.New()
	_, _ = fmt.Fprintln(h, root)
	for _, rel := range append([]string{".commit"}, docCandidateRels(root)...) {
		if info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
			_, _ = fmt.Fprintln(h, rel, info.Size(), info.ModTime().UnixNano(), info.Mode())
		} else {
			_, _ = fmt.Fprintln(h, rel, "-")
		}
	}
	return string(h.Sum(nil))
}

// docVersion names the files' state for their addresses: it changes on every refresh and every in-place edit, so a
// file asked for at the current version is that version's file for good.
func docVersion(stamp string) string { return fmt.Sprintf("%x", stamp[:8]) }

func docCandidateRels(root string) []string {
	cs := docCandidates(root)
	rels := make([]string, len(cs))
	for i, c := range cs {
		rels[i] = c.rel
	}
	return rels
}

// exportCommit is the export's commit, or "" for anything but a hash.
func exportCommit(root string) string {
	commit, _, _ := readInside(root, ".commit", 100)
	hash := strings.TrimSpace(string(commit))
	if !commitHash.MatchString(hash) {
		return ""
	}
	return hash
}

// buildDocList is every file with its group, title and, for Markdown, its headings, the export's commit (for the page's
// GitHub links) and the files' version (for their addresses), as JSON.
func buildDocList(root, version string) []byte {
	items := []Doc{}
	for _, c := range docCandidates(root) {
		if d, _, ok := loadDoc(root, c); ok {
			items = append(items, d)
		}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"commit": exportCommit(root), "version": version, "groups": docGroupsOrder, "items": items}) //nolint:errchkjson // plain values
	return b.Bytes()
}

// listDocs serves the export's list.
func (s *server) listDocs(w http.ResponseWriter, r *http.Request) {
	if _, ok := viewer(r); !ok {
		fail(w, 400, "as must be a login")
		return
	}
	root, ok := docRoot(s.cfg.docsDir)
	if !ok {
		fail(w, 503, "docs unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(s.docs.get(root))
}

// docFile serves one listed file: Markdown as text, a template page as HTML under the same policy as a card's page. Asked
// for at the list's current version (?v=<version>), the answer is that version's file for good, so the browser keeps it
// until a merge or edit changes the address; it stays private, since only a signed-in member may read it.
func (s *server) docFile(w http.ResponseWriter, r *http.Request) {
	if _, ok := viewer(r); !ok {
		fail(w, 400, "as must be a login")
		return
	}
	want := r.URL.Query().Get("path")
	root, ok := docRoot(s.cfg.docsDir)
	var data []byte
	version := ""
	if ok {
		version = docVersion(docStamp(root))
		ok = false
		for _, c := range docCandidates(root) {
			if c.rel == want {
				_, data, ok = loadDoc(root, c)
				break
			}
		}
	}
	if !ok {
		fail(w, 404, "no such doc")
		return
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", "inline")
	// the version before and after the read: an edit while reading leaves the answer uncached
	if v := r.URL.Query().Get("v"); v != "" && v == version && v == docVersion(docStamp(root)) {
		h.Set("Cache-Control", "private, max-age=31536000, immutable")
	}
	h.Set("Content-Security-Policy", filePolicy)
	if strings.HasSuffix(want, ".html") {
		h.Set("Content-Type", "text/html; charset=utf-8")
	} else {
		h.Set("Content-Type", "text/markdown; charset=utf-8")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
