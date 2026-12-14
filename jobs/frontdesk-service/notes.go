package frontdesk

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// The notes viewer: a Markdown file under ~/factory-notes (blog drafts live in its content/ folder), opened from a link
// in Front desk's chat, read and edited in the dashboard's right sidebar. Notes and briefs instruct the factory's
// workers, so the files are Admin's alone: only his verified login reads or writes them. Nothing outside the notes
// folder is reached: a path is relative with no dot folder, every folder is opened one name at a time without following
// a link, and the file must be a plain one (no link, pipe, device or second hard link).

const (
	maxNoteText  = 1 << 20 // a note or a draft
	maxNoteImage = 8 << 20 // a picture a draft shows
)

// noteImageTypes are the pictures a note may show, by extension. An SVG is only ever shown as an image, which runs no
// script, and is served sandboxed besides.
var noteImageTypes = map[string]string{
	".svg": "image/svg+xml", ".webp": "image/webp", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
}

// notesMu serialises writes, so two quick saves of one file land in order.
var notesMu sync.Mutex

// Note is one Markdown file as the viewer shows it.
type Note struct {
	Path     string    `json:"path"`
	Text     string    `json:"text"`
	Modified time.Time `json:"modified"`
}

// unchangedNote answers a poll whose modified matches the file: the text is left out, so the page can ask every second
// or so and a worker's edit shows within one or two.
type unchangedNote struct {
	Path      string    `json:"path"`
	Modified  time.Time `json:"modified"`
	Unchanged bool      `json:"unchanged"`
}

// notePath checks a requested path: relative, clean, below the root, with no dot folder (such as .git), no archive and
// the wanted kind of file.
func notePath(rel string, ext func(string) bool) bool {
	if rel == "" || len(rel) > 512 || strings.ContainsAny(rel, "\\\x00") || path.IsAbs(rel) || path.Clean(rel) != rel {
		return false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == ".." || strings.HasPrefix(seg, ".") {
			return false
		}
	}
	return !strings.HasPrefix(rel, "archive/") && ext(strings.ToLower(path.Ext(rel)))
}

func isMarkdown(ext string) bool { return ext == ".md" }

func isNoteImage(ext string) bool { _, ok := noteImageTypes[ext]; return ok }

// notesRoot is the notes folder with any link to it followed once; nothing below it is ever followed.
func (s *server) notesRoot() (string, bool) { return docRoot(s.cfg.notesDir) }

// noteReader is Admin: the only login a note opens for.
func noteReader(w http.ResponseWriter, r *http.Request) bool {
	who, ok := viewer(r)
	if !ok || who != primaryAdminLogin {
		fail(w, 403, "notes open for Admin only")
		return false
	}
	return true
}

// noteFile serves a Markdown note as JSON: its text and when it last changed.
func (s *server) noteFile(w http.ResponseWriter, r *http.Request) {
	if !noteReader(w, r) {
		return
	}
	rel := r.URL.Query().Get("path")
	root, ok := s.notesRoot()
	if !ok || !notePath(rel, isMarkdown) {
		fail(w, 404, "no such note")
		return
	}
	data, mod, ok := readNote(root, rel, maxNoteText)
	if !ok || !utf8.Valid(data) || secretShaped.Match(data) {
		fail(w, 404, "no such note")
		return
	}
	if since, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get("modified")); err == nil && since.Equal(mod) {
		respond(w, 200, unchangedNote{Path: rel, Modified: mod, Unchanged: true})
		return
	}
	respond(w, 200, Note{Path: rel, Text: string(data), Modified: mod})
}

// noteImage serves a picture a note shows, sandboxed and never sniffed.
func (s *server) noteImage(w http.ResponseWriter, r *http.Request) {
	if !noteReader(w, r) {
		return
	}
	rel := r.URL.Query().Get("path")
	root, ok := s.notesRoot()
	if !ok || !notePath(rel, isNoteImage) {
		fail(w, 404, "no such image")
		return
	}
	data, _, ok := readNote(root, rel, maxNoteImage)
	if !ok {
		fail(w, 404, "no such image")
		return
	}
	h := w.Header()
	h.Set("Content-Type", noteImageTypes[strings.ToLower(path.Ext(rel))])
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
	h.Set("Content-Disposition", "inline")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// saveNote replaces a note's text, Admin's word only. The note must exist already: the viewer edits notes, it never
// makes new ones. Last write wins; the answer carries the new time, which the page shows.
func (s *server) saveNote(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sender string `json:"sender"`
		Path   string `json:"path"`
		Text   string `json:"text"`
	}
	// the JSON decoder would turn bytes that are not UTF-8 into U+FFFD and save them changed, so they are refused first
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 6*maxNoteText+64<<10))
	if err != nil {
		fail(w, 413, "a note is at most 1 MiB")
		return
	}
	if !utf8.Valid(raw) {
		fail(w, 400, "a note is UTF-8 text")
		return
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		fail(w, 400, "body must be {\"sender\", \"path\", \"text\"}")
		return
	}
	if body.Sender != primaryAdminLogin {
		fail(w, 403, "notes are Admin's to change")
		return
	}
	root, ok := s.notesRoot()
	if !ok || !notePath(body.Path, isMarkdown) {
		fail(w, 404, "no such note")
		return
	}
	data := []byte(body.Text)
	switch {
	case len(data) > maxNoteText:
		fail(w, 413, "a note is at most 1 MiB")
		return
	case !utf8.Valid(data):
		fail(w, 400, "a note is UTF-8 text")
		return
	case secretShaped.Match(data):
		fail(w, 422, "this text looks like it holds a secret; notes never keep one")
		return
	}
	notesMu.Lock()
	defer notesMu.Unlock()
	mod, err := writeNote(root, body.Path, data)
	if err != nil {
		fail(w, 404, "no such note")
		return
	}
	respond(w, 200, Note{Path: body.Path, Modified: mod})
}

// openNoteDir opens rel's folder by walking down from / through root (already resolved, so it has no link) and rel one
// name at a time, never following a link, and returns it with the file's name. Everything after works relative to that
// open folder, so a folder renamed or swapped for a link meanwhile, at or above the notes folder, cannot redirect the read
// or the write.
func openNoteDir(root, rel string) (int, string, error) {
	if !filepath.IsAbs(root) {
		return -1, "", errors.New("the notes folder is not absolute")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, "", err
	}
	segs := append(strings.Split(strings.Trim(filepath.ToSlash(filepath.Clean(root)), "/"), "/"), strings.Split(rel, "/")...)
	if segs[0] == "" { // root is / itself
		segs = segs[1:]
	}
	for _, seg := range segs[:len(segs)-1] {
		next, err := unix.Openat(fd, seg, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(fd)
		if err != nil {
			return -1, "", err
		}
		fd = next
	}
	return fd, segs[len(segs)-1], nil
}

// plainFile is a regular file with one name: not a link, pipe or device, and not a hard link to a file elsewhere.
func plainFile(st *unix.Stat_t) bool {
	return st.Mode&unix.S_IFMT == unix.S_IFREG && st.Nlink == 1
}

// readNote reads a plain file below root, up to limit bytes, with its time. It opens without blocking, so a pipe planted
// under a note's name is refused at once instead of holding the request.
func readNote(root, rel string, limit int64) ([]byte, time.Time, bool) {
	dir, name, err := openNoteDir(root, rel)
	if err != nil {
		return nil, time.Time{}, false
	}
	defer func() { _ = unix.Close(dir) }()
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, time.Time{}, false
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { _ = f.Close() }()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || !plainFile(&st) || st.Size > limit {
		return nil, time.Time{}, false
	}
	info, err := f.Stat()
	if err != nil {
		return nil, time.Time{}, false
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, time.Time{}, false
	}
	return data, info.ModTime().UTC(), true
}

// writeNote replaces a plain file below root with a temporary file written beside it and exchanged with it in one step,
// so a reader never sees half a note and a note deleted meanwhile is not made again. The mode is kept exactly, whatever
// the umask. The file is checked to be the one written before and after the exchange, so a file swapped in under the
// temporary name is never installed. It returns the new time.
func writeNote(root, rel string, data []byte) (time.Time, error) {
	dir, name, err := openNoteDir(root, rel)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = unix.Close(dir) }()
	var st unix.Stat_t
	if err := unix.Fstatat(dir, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil || !plainFile(&st) {
		return time.Time{}, errors.New("not a plain note")
	}
	var tag [8]byte
	_, _ = rand.Read(tag[:])
	tmp := ".note-" + hex.EncodeToString(tag[:]) + ".tmp"
	fd, err := unix.Openat(dir, tmp, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return time.Time{}, err
	}
	// after the exchange the temporary name holds the old note; either way it goes
	defer func() { _ = unix.Unlinkat(dir, tmp, 0) }()
	f := os.NewFile(uintptr(fd), tmp)
	defer func() { _ = f.Close() }()
	var mine unix.Stat_t
	if err := writeAll(f, st.Mode&0o7777, data, &mine); err != nil {
		return time.Time{}, err
	}
	if !sameFile(dir, tmp, &mine) {
		return time.Time{}, errors.New("the temporary file was replaced")
	}
	if err := unix.Renameat2(dir, tmp, dir, name, unix.RENAME_EXCHANGE); err != nil {
		return time.Time{}, err
	}
	if !sameFile(dir, name, &mine) || !holds(f, data) {
		return time.Time{}, errors.New("the note was changed while saving")
	}
	return time.Unix(mine.Mtim.Unix()).UTC(), nil
}

// writeAll writes data to disk, then sets f's mode (last, as a write clears the setuid and setgid bits), and reads back
// what f then is.
func writeAll(f *os.File, mode uint32, data []byte, st *unix.Stat_t) error {
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := unix.Fchmod(int(f.Fd()), mode); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	return unix.Fstat(int(f.Fd()), st)
}

// holds reports whether f's bytes are exactly data, read back through the handle that wrote them, so a save never answers
// success for text it did not check.
func holds(f *os.File, data []byte) bool {
	got := make([]byte, len(data)+1)
	n, err := f.ReadAt(got, 0)
	return (err == nil || errors.Is(err, io.EOF)) && n == len(data) && bytes.Equal(got[:n], data)
}

// sameFile reports whether name in dir is, without following a link, the file st describes.
func sameFile(dir int, name string, st *unix.Stat_t) bool {
	var now unix.Stat_t
	return unix.Fstatat(dir, name, &now, unix.AT_SYMLINK_NOFOLLOW) == nil && now.Dev == st.Dev && now.Ino == st.Ino
}
