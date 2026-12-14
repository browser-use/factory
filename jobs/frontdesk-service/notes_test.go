package frontdesk

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func plantNote(t *testing.T, root, rel, text string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func noteURL(as, rel string, extra ...string) string {
	q := url.Values{"as": {as}, "path": {rel}}
	for i := 0; i+1 < len(extra); i += 2 {
		q.Set(extra[i], extra[i+1])
	}
	return "?" + q.Encode()
}

func saveBody(sender, rel, text string) string {
	b, _ := json.Marshal(map[string]string{"sender": sender, "path": rel, "text": text})
	return string(b)
}

func TestNotesReadOnlyMarkdownBelowTheRootAndOnlyForAdmin(t *testing.T) {
	e := deskFixture(t)
	real, outside := t.TempDir(), t.TempDir()
	plantNote(t, real, "content/post/post.md", "# Post\n\n![d](diagram.svg)\n", 0o644)
	plantNote(t, real, "content/post/diagram.svg", `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`, 0o644)
	plantNote(t, real, "brief-x.md", "# Brief\n", 0o600)
	plantNote(t, real, "notes.txt", "not markdown", 0o644)
	plantNote(t, real, "approvals.jsonl", "{}", 0o600)
	plantNote(t, real, ".git/HEAD.md", "dot folder", 0o644)
	plantNote(t, real, "archive/old.md", "archived", 0o644)
	plantNote(t, real, "leaky.md", "key AKIAABCDEFGHIJKLMNOP\n", 0o644)
	plantNote(t, outside, "secret.md", "# Outside\n", 0o644)
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(real, "linked.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(real, "linkdir")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "factory-notes")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	e.cfg.notesDir = link
	h := newHandler(e.cfg)

	w := do(h, "GET", "/notes/file"+noteURL("admin", "content/post/post.md"), bearer, "")
	var got Note
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Text != "# Post\n\n![d](diagram.svg)\n" || got.Modified.IsZero() {
		t.Fatalf("read: %d %s", w.Code, w.Body)
	}
	// a poll at the same time gets no text back; any other time gets the text
	w = do(h, "GET", "/notes/file"+noteURL("admin", "content/post/post.md", "modified", got.Modified.Format(time.RFC3339Nano)), bearer, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"unchanged":true`) || strings.Contains(w.Body.String(), "# Post") {
		t.Fatalf("poll: %d %s", w.Code, w.Body)
	}
	w = do(h, "GET", "/notes/file"+noteURL("admin", "content/post/post.md", "modified", "2001-01-01T00:00:00Z"), bearer, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "# Post") {
		t.Fatalf("stale poll: %d %s", w.Code, w.Body)
	}

	for _, who := range []string{"teammate@staff.example.com", "local-codex", "factory-test"} {
		if w := do(h, "GET", "/notes/file"+noteURL(who, "content/post/post.md"), bearer, ""); w.Code != 403 {
			t.Fatalf("%s read: %d", who, w.Code)
		}
	}
	if w := do(h, "GET", "/notes/file?path=brief-x.md", bearer, ""); w.Code != 403 {
		t.Fatalf("no login: %d", w.Code)
	}

	for _, rel := range []string{
		"../" + filepath.Base(outside) + "/secret.md", "/etc/passwd.md", outside + "/secret.md", "content/../brief-x.md",
		"./brief-x.md", "content//post/post.md", "notes.txt", "approvals.jsonl", ".git/HEAD.md", "archive/old.md",
		"leaky.md", "linked.md", "linkdir/secret.md", "missing.md", "content\\post\\post.md", "content/post/diagram.svg", "",
	} {
		if w := do(h, "GET", "/notes/file"+noteURL("admin", rel), bearer, ""); w.Code != 404 {
			t.Fatalf("%q: %d %s", rel, w.Code, w.Body)
		}
	}

	w = do(h, "GET", "/notes/image"+noteURL("admin", "content/post/diagram.svg"), bearer, "")
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/svg+xml" || !strings.HasPrefix(w.Header().Get("Content-Security-Policy"), "sandbox") ||
		w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("svg: %d %v", w.Code, w.Header())
	}
	for _, rel := range []string{"content/post/post.md", "notes.txt", "linkdir/x.svg", "../x.svg"} {
		if w := do(h, "GET", "/notes/image"+noteURL("admin", rel), bearer, ""); w.Code != 404 {
			t.Fatalf("image %q: %d", rel, w.Code)
		}
	}
	if w := do(h, "GET", "/notes/image"+noteURL("teammate@staff.example.com", "content/post/diagram.svg"), bearer, ""); w.Code != 403 {
		t.Fatalf("teammate image: %d", w.Code)
	}
}

func TestNotesSaveIsAdminsAndStaysInside(t *testing.T) {
	e := deskFixture(t)
	root, outside := t.TempDir(), t.TempDir()
	plantNote(t, root, "content/post/post.md", "old\n", 0o640)
	plantNote(t, outside, "secret.md", "outside\n", 0o644)
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(root, "linked.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linkdir")); err != nil {
		t.Fatal(err)
	}
	e.cfg.notesDir = root
	h := newHandler(e.cfg)
	post := filepath.Join(root, "content", "post", "post.md")

	w := do(h, "POST", "/notes/file", bearer, saveBody("admin", "content/post/post.md", "new\n"))
	var got Note
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Modified.IsZero() {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if b, _ := os.ReadFile(post); string(b) != "new\n" {
		t.Fatalf("saved text: %q", b)
	}
	if info, _ := os.Stat(post); info.Mode().Perm() != 0o640 {
		t.Fatalf("mode: %v", info.Mode())
	}
	if left, _ := filepath.Glob(filepath.Join(root, "content", "post", ".note-*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}

	for name, body := range map[string]string{
		"teammate":    saveBody("teammate@staff.example.com", "content/post/post.md", "x"),
		"local codex": saveBody("local-codex", "content/post/post.md", "x"),
		"test login":  saveBody("factory-test", "content/post/post.md", "x"),
		"no sender":   `{"path":"content/post/post.md","text":"x"}`,
	} {
		if w := do(h, "POST", "/notes/file", bearer, body); w.Code != 403 && w.Code != 400 {
			t.Fatalf("%s: %d", name, w.Code)
		}
	}
	for _, rel := range []string{"linked.md", "linkdir/secret.md", "new.md", "../x.md", "content/post/../../x.md", ".x.md", "archive/a.md", "post.txt"} {
		if w := do(h, "POST", "/notes/file", bearer, saveBody("admin", rel, "x")); w.Code != 404 {
			t.Fatalf("%q: %d %s", rel, w.Code, w.Body)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "secret.md")); string(b) != "outside\n" {
		t.Fatalf("outside changed: %q", b)
	}
	if _, err := os.Stat(filepath.Join(root, "new.md")); err == nil {
		t.Fatal("a save made a new file")
	}
	if w := do(h, "POST", "/notes/file", bearer, saveBody("admin", "content/post/post.md", "key AKIAABCDEFGHIJKLMNOP")); w.Code != 422 {
		t.Fatalf("secret: %d", w.Code)
	}
	if w := do(h, "POST", "/notes/file", bearer, saveBody("admin", "content/post/post.md", strings.Repeat("a", maxNoteText+1))); w.Code != 413 && w.Code != 400 {
		t.Fatalf("too big: %d", w.Code)
	}
	if w := do(h, "POST", "/notes/file", bearer, `{"sender":"admin","path":"content/post/post.md","text":"x","extra":1}`); w.Code != 400 {
		t.Fatalf("unknown field: %d", w.Code)
	}
	if b, _ := os.ReadFile(post); string(b) != "new\n" {
		t.Fatalf("a refused save changed the note: %q", b)
	}
}

// A second writer, such as a worker editing the draft, shows on the next poll.
func TestNotesPollSeesAnOutsideEdit(t *testing.T) {
	e := deskFixture(t)
	root := t.TempDir()
	plantNote(t, root, "d.md", "one\n", 0o644)
	e.cfg.notesDir = root
	h := newHandler(e.cfg)
	var first Note
	_ = json.Unmarshal(do(h, "GET", "/notes/file"+noteURL("admin", "d.md"), bearer, "").Body.Bytes(), &first)
	later := first.Modified.Add(2 * time.Second)
	plantNote(t, root, "d.md", "two\n", 0o644)
	if err := os.Chtimes(filepath.Join(root, "d.md"), later, later); err != nil {
		t.Fatal(err)
	}
	w := do(h, "GET", "/notes/file"+noteURL("admin", "d.md", "modified", first.Modified.Format(time.RFC3339Nano)), bearer, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "two") {
		t.Fatalf("poll after an edit: %d %s", w.Code, w.Body)
	}
}

// What a session could plant under a note's name: a pipe (which must not hold the request), a hard link to a file
// elsewhere, a folder swapped for a link to another folder; and a save keeps a mode the umask would narrow.
func TestNotesRefusePlantedFiles(t *testing.T) {
	e := deskFixture(t)
	root, outside := t.TempDir(), t.TempDir()
	plantNote(t, root, "dir/x.md", "dir\n", 0o644)
	plantNote(t, root, "other/x.md", "other\n", 0o644)
	plantNote(t, root, "shared.md", "old\n", 0o644)
	plantNote(t, outside, "secret.md", "outside\n", 0o644)
	if err := syscall.Mkfifo(filepath.Join(root, "pipe.md"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(outside, "secret.md"), filepath.Join(root, "hard.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "shared.md"), 0o666); err != nil {
		t.Fatal(err)
	}
	e.cfg.notesDir = root
	h := newHandler(e.cfg)

	done := make(chan int, 1)
	go func() { done <- do(h, "GET", "/notes/file"+noteURL("admin", "pipe.md"), bearer, "").Code }()
	select {
	case code := <-done:
		if code != 404 {
			t.Fatalf("pipe: %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a pipe held the read")
	}
	for _, rel := range []string{"hard.md", "pipe.md"} {
		if w := do(h, "GET", "/notes/file"+noteURL("admin", rel), bearer, ""); w.Code != 404 {
			t.Fatalf("read %s: %d", rel, w.Code)
		}
		if w := do(h, "POST", "/notes/file", bearer, saveBody("admin", rel, "x")); w.Code != 404 {
			t.Fatalf("save %s: %d", rel, w.Code)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "secret.md")); string(b) != "outside\n" {
		t.Fatalf("a hard link let a save change a file elsewhere: %q", b)
	}

	// a folder swapped for a link, even to another folder inside the root, is never followed
	if err := os.Rename(filepath.Join(root, "dir"), filepath.Join(root, "dir-old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "other"), filepath.Join(root, "dir")); err != nil {
		t.Fatal(err)
	}
	if w := do(h, "GET", "/notes/file"+noteURL("admin", "dir/x.md"), bearer, ""); w.Code != 404 {
		t.Fatalf("read through a swapped folder: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/notes/file", bearer, saveBody("admin", "dir/x.md", "swapped")); w.Code != 404 {
		t.Fatalf("save through a swapped folder: %d", w.Code)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "other", "x.md")); string(b) != "other\n" {
		t.Fatalf("a save went through the link: %q", b)
	}

	old := syscall.Umask(0o022)
	defer syscall.Umask(old)
	if w := do(h, "POST", "/notes/file", bearer, saveBody("admin", "shared.md", "new\n")); w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if info, _ := os.Stat(filepath.Join(root, "shared.md")); info.Mode().Perm() != 0o666 {
		t.Fatalf("mode after save: %v", info.Mode())
	}

	// bytes that are not UTF-8 are refused, never saved as U+FFFD
	bad := "{\"sender\":\"admin\",\"path\":\"shared.md\",\"text\":\"a\xffb\"}"
	if w := do(h, "POST", "/notes/file", bearer, bad); w.Code != 400 {
		t.Fatalf("invalid UTF-8: %d", w.Code)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "shared.md")); string(b) != "new\n" {
		t.Fatalf("invalid UTF-8 changed the note: %q", b)
	}
}

// A save never makes a note that is gone, keeps every mode bit, and an empty note still reads with its text.
func TestNotesSaveEdges(t *testing.T) {
	e := deskFixture(t)
	root := t.TempDir()
	plantNote(t, root, "x.md", "x\n", 0o644)
	plantNote(t, root, "empty.md", "", 0o644)
	if err := os.Chmod(filepath.Join(root, "x.md"), 0o755|os.ModeSetgid); err != nil {
		t.Fatal(err)
	}
	e.cfg.notesDir = root
	h := newHandler(e.cfg)
	if w := do(h, "POST", "/notes/file", bearer, saveBody("admin", "x.md", "y\n")); w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if info, _ := os.Stat(filepath.Join(root, "x.md")); info.Mode()&(os.ModePerm|os.ModeSetgid) != 0o755|os.ModeSetgid {
		t.Fatalf("mode after save: %v", info.Mode())
	}
	if _, err := writeNote(root, "gone.md", []byte("z")); err == nil {
		t.Fatal("a save made a missing note")
	}
	if _, err := os.Stat(filepath.Join(root, "gone.md")); err == nil {
		t.Fatal("gone.md exists")
	}
	if left, _ := filepath.Glob(filepath.Join(root, ".note-*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
	if w := do(h, "GET", "/notes/file"+noteURL("admin", "empty.md"), bearer, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"text":""`) {
		t.Fatalf("empty note: %d %s", w.Code, w.Body)
	}
}

// A folder above the notes folder swapped for a link after the notes folder was resolved is never followed.
func TestNotesAncestorSwapIsNotFollowed(t *testing.T) {
	base, outside := t.TempDir(), t.TempDir()
	plantNote(t, base, "a/notes/x.md", "inside\n", 0o644)
	plantNote(t, outside, "notes/x.md", "outside\n", 0o644)
	root := filepath.Join(base, "a", "notes")
	if err := os.Rename(filepath.Join(base, "a"), filepath.Join(base, "a-old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(base, "a")); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := readNote(root, "x.md", maxNoteText); ok {
		t.Fatal("read through a swapped folder above the root")
	}
	if _, err := writeNote(root, "x.md", []byte("changed\n")); err == nil {
		t.Fatal("wrote through a swapped folder above the root")
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "notes", "x.md")); string(b) != "outside\n" {
		t.Fatalf("outside changed: %q", b)
	}
}
