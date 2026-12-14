package frontdesk

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Images posted for a task: mock-ups, palettes, before/after pairs and recordings. ask hands each one to the admin
// socket as it posts; the page reads them through the general route, like every other read.

const imageSchema = `
CREATE TABLE IF NOT EXISTS task_images (
	id      TEXT PRIMARY KEY,
	task_id TEXT NOT NULL REFERENCES tasks(id),
	label   TEXT NOT NULL,
	about   TEXT NOT NULL DEFAULT '',
	kind    TEXT NOT NULL,
	type    TEXT NOT NULL,
	at      TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS task_images_by_task ON task_images(task_id, at DESC);`

func migrateImageAbout(ctx context.Context, db *sql.DB) error {
	return inTx(ctx, db, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pragma_table_info('task_images') WHERE name = 'about')`).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return nil
		}
		_, err := tx.ExecContext(ctx, `ALTER TABLE task_images ADD COLUMN about TEXT NOT NULL DEFAULT ''`)
		return err
	})
}

// fileTypes are the files the factory keeps and shows, by name: the files ask posts on a card and those Front desk sends.
var fileTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
	".mp4": "video/mp4", ".webm": "video/webm", ".pdf": "application/pdf", ".html": "text/html", ".htm": "text/html",
	".md": "text/markdown", ".txt": "text/plain",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".wav": "audio/wave", ".ogg": "audio/ogg", ".opus": "audio/ogg"}

// imageTypes are how the page shows each kept type: a video or voice clip plays in place, a still or animated image is an <img>, a PDF
// shows its pages, an HTML page shows in a sandboxed frame, and Markdown and plain text show as text.
var imageTypes = map[string]string{
	"image/png": "image", "image/jpeg": "image", "image/gif": "image", "image/webp": "image",
	"video/mp4": "video", "video/webm": "video",
	"audio/mpeg": "audio", "audio/mp4": "audio", "audio/wave": "audio", "audio/ogg": "audio",
	"application/pdf": "pdf",
	"text/html":       "html",
	"text/markdown":   "markdown",
	"text/plain":      "text",
}

// filePolicy is the one policy every stored file is served with. Sandboxed: no scripts, forms, popups or same-origin
// access; no network: nothing loads from anywhere (no http(s), no connect, no frames). A page may show its inline styles,
// inline SVG and data: or blob: images, fonts and clips.
const filePolicy = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data: blob:; media-src data: blob:; font-src data:"

// serveFile writes one stored file with the header set every file gets, with Range for video; false when it is missing.
func serveFile(w http.ResponseWriter, r *http.Request, blobs blobStore, key, typ string) bool {
	h := w.Header()
	if strings.HasPrefix(typ, "text/") {
		typ += "; charset=utf-8"
	}
	h.Set("Content-Type", typ)
	h.Set("Content-Disposition", "inline")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", filePolicy)
	h.Set("Cache-Control", "private, max-age=86400, immutable") // a stored file never changes under its key
	if blobs.serve(w, r, key) {
		return true
	}
	for _, k := range []string{"Content-Type", "Content-Disposition", "Cache-Control"} {
		h.Del(k)
	}
	return false
}

// maxTaskImages bounds what one task can store: at 10 MiB each, about a gigabyte.
const maxTaskImages = 100

var imageKinds = map[string]bool{"approval": true, "fyi": true}

// TaskImage is what the page may know about an image; it reads the bytes from /task-images/{id}.
type TaskImage struct {
	ID    string    `json:"id"`
	Label string    `json:"label"`
	About string    `json:"about,omitempty"`
	Kind  string    `json:"kind"`
	Media string    `json:"media"` // image, video, audio, pdf, html, markdown or text
	At    time.Time `json:"at"`
}

// Version is the set of files posted together on one card; N counts the task's cards from 1. Version 0 holds the files no
// card came with: earlier files, and what FYI posts sent.
type Version struct {
	N       int         `json:"n"`
	At      time.Time   `json:"at"`
	Changes string      `json:"changes,omitempty"` // what the card says changed since the version before
	Images  []TaskImage `json:"images"`
}

// cardNumbers numbers each task's posts from 1 in the order they were posted, by post timestamp. A post counts when it
// is not a to-do and at least one of its images is still kept.
func cardNumbers(posts []postLine, taskOf func(string) string, kept func(string) bool) map[string]int {
	next := map[string]int{}
	out := map[string]int{}
	for _, p := range posts {
		if p.TS == "" || p.isTodo() || !slices.ContainsFunc(p.Images, kept) {
			continue
		}
		task := taskOf(p.taskName())
		next[task]++
		out[p.TS] = next[task]
	}
	return out
}

// versionsOf groups a task's images by the post that brought them, newest version first, then the files without one. posts
// are the task's own numbered posts, oldest first.
func versionsOf(images []TaskImage, posts []postLine, numbers map[string]int) []Version {
	byID := map[string]TaskImage{}
	for _, im := range images {
		byID[im.ID] = im
	}
	var out []Version
	for _, p := range posts {
		v := Version{N: numbers[p.TS], At: time.Unix(int64(p.At), 0).UTC(), Changes: p.Changes, Images: []TaskImage{}}
		for _, id := range p.Images {
			if im, ok := byID[id]; ok {
				v.Images = append(v.Images, im)
				delete(byID, id)
			}
		}
		out = append(out, v)
	}
	slices.Reverse(out)
	if len(byID) > 0 {
		rest := Version{Images: []TaskImage{}}
		for _, im := range images { // newest first, as they came
			if _, ok := byID[im.ID]; ok {
				rest.Images = append(rest.Images, im)
			}
		}
		rest.At = rest.Images[0].At
		out = append(out, rest)
	}
	return out
}

// loadImages fills the images of the given tasks, newest first, and their versions from the card records.
func loadImages(ctx context.Context, tx *sql.Tx, tasks []Task, cache *postsCache) error {
	index := map[string]*Task{}
	all := map[string]bool{}
	for i := range tasks {
		index[tasks[i].ID] = &tasks[i]
	}
	rows, err := tx.QueryContext(ctx, "SELECT id, task_id, label, about, kind, type, at FROM task_images ORDER BY at DESC, rowid DESC")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var im TaskImage
		var taskID, typ, at string
		if err := rows.Scan(&im.ID, &taskID, &im.Label, &im.About, &im.Kind, &typ, &at); err != nil {
			return err
		}
		im.Media = imageTypes[typ]
		if im.At = storedTime("image "+im.ID, at); im.At.IsZero() {
			continue
		}
		all[im.ID] = true // every task's: a card counts as a version when any image it shows is kept, whichever task holds it
		if t := index[taskID]; t != nil {
			t.Images = append(t.Images, im)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	posts, err := cache.read(ctx, tx)
	if err != nil {
		return err
	}
	if len(posts) == 0 {
		for i := range tasks {
			if len(tasks[i].Images) > 0 {
				tasks[i].Versions = versionsOf(tasks[i].Images, nil, nil)
			}
		}
		return nil
	}
	alias, err := aliasesOf(ctx, tx)
	if err != nil {
		return err
	}
	taskOf := func(name string) string {
		if id, ok := alias[name]; ok {
			return id
		}
		return name
	}
	numbers := cardNumbers(posts, taskOf, func(id string) bool { return all[id] })
	// each task's numbered posts, sorted out once: going through every post for every task with images took most of a
	// snapshot's read of the images
	own := map[string][]postLine{}
	for _, p := range posts {
		if numbers[p.TS] > 0 {
			task := taskOf(p.taskName())
			own[task] = append(own[task], p)
		}
	}
	for i := range tasks {
		if len(tasks[i].Images) > 0 {
			tasks[i].Versions = versionsOf(tasks[i].Images, own[tasks[i].ID], numbers)
		}
	}
	return nil
}

// aliasesOf is every alias a task answers to, mapped to the task's id.
func aliasesOf(ctx context.Context, db dbReader) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT alias, task_id FROM aliases")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var a, id string
		if err := rows.Scan(&a, &id); err != nil {
			return nil, err
		}
		out[a] = id
	}
	return out, rows.Err()
}

var errNoTask = errors.New("no task with that id")

// addImage keeps one image for a task, named by its id or an alias, and announces the task; a PNG or JPEG is kept as
// WebP. A name that matches no task is refused, never guessed.
func (s *store) addImage(ctx context.Context, name, label, about, kind, typ string, at time.Time, body io.Reader) (string, error) {
	if imageTypes[typ] == "" {
		return "", fmt.Errorf("type %q is not a kept file type", typ)
	}
	if !imageKinds[kind] {
		return "", errors.New("kind must be approval or fyi")
	}
	if label = strings.TrimSpace(label); label == "" || len(label) > maxFileName*2 {
		return "", errors.New("label must be 1 to 240 bytes")
	}
	about = strings.Join(strings.Fields(about), " ")
	if len(about) > aboutMax {
		about = strings.TrimSpace(strings.ToValidUTF8(about[:aboutMax], ""))
	}
	data, err := io.ReadAll(io.LimitReader(body, maxFileSize+1))
	if err == nil && len(data) > maxFileSize {
		err = fmt.Errorf("image is over %d MiB", maxFileSize>>20)
	}
	if err == nil && len(data) == 0 {
		err = errors.New("empty image")
	}
	if err != nil {
		return "", err
	}
	later := false
	if typ == "image/png" || typ == "image/jpeg" {
		// a picture that does not convert in time is stored as it came and converted after: the post matters more
		var converted bool
		if data, converted, later = webpInTime(ctx, data); converted {
			typ = "image/webp"
		}
	}
	s.workers.Lock()
	defer s.workers.Unlock()
	id := name
	if t := s.taskID(ctx, name); t != "" {
		id = t
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks WHERE id = ?", id).Scan(&exists); err != nil {
		return "", err
	}
	if exists == 0 {
		return "", errNoTask
	}
	var kept int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM task_images WHERE task_id = ?", id).Scan(&kept); err != nil {
		return "", err
	}
	if kept >= maxTaskImages {
		return "", fmt.Errorf("a task keeps at most %d images", maxTaskImages)
	}
	raw := make([]byte, 12)
	rand.Read(raw)
	img := hex.EncodeToString(raw)
	if err := s.blobs.put(imageKey(img), data, typ); err != nil {
		return "", err
	}
	if err := s.recordImage(ctx, id, img, label, about, kind, typ, at); err != nil {
		s.blobs.remove(imageKey(img))
		return "", err
	}
	if later {
		s.convertLater(ctx, img, false)
	}
	drawMediaLater(ctx, s.blobs, imageKey(img), typ, data)
	if typ == "application/pdf" {
		// off the request: drawing can take seconds, and a page that cannot be drawn is drawn again when asked for
		go func(ctx context.Context, img string, data []byte) { _ = s.storePreview(ctx, img, data) }(ctx, img, data)
	}
	return img, nil
}

// recordImage adds the row and marks the task updated in one transaction, then announces it before any other write can,
// so subscribers see changes in commit order.
func (s *store) recordImage(ctx context.Context, task, img, label, about, kind, typ string, at time.Time) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "INSERT INTO task_images (id, task_id, label, about, kind, type, at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		img, task, label, about, kind, typ, at.UTC().Format(timeFormat)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE tasks SET updated = ? WHERE id = ?", time.Now().UTC().Format(timeFormat), task); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.announce(ctx, task)
	return nil
}

// imageType is the stored type of an image, or false when there is none.
func (s *store) imageType(ctx context.Context, id string) (string, bool) {
	var typ string
	err := s.db.QueryRowContext(ctx, "SELECT type FROM task_images WHERE id = ?", id).Scan(&typ)
	return typ, err == nil
}

// imageTask is the id of the task an image belongs to.
func (s *store) imageTask(ctx context.Context, id string) string {
	var task string
	_ = s.db.QueryRowContext(ctx, "SELECT task_id FROM task_images WHERE id = ?", id).Scan(&task)
	return task
}

// authorizeImage resolves the id of an image request to its stored type, and answers the request itself when it can't.
// Every signed-in member sees every image but a test desk's: the dashboard names only verified staff logins as the viewer. The id is looked up in the database before it names a file, so no request path reaches
// the disk.
func (s *server) authorizeImage(w http.ResponseWriter, r *http.Request) (id, typ string, ok bool) {
	if s.cfg.store == nil {
		fail(w, 503, "tasks unavailable")
		return "", "", false
	}
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return "", "", false
	}
	id = r.PathValue("id")
	typ, ok = s.cfg.store.imageType(context.WithoutCancel(r.Context()), id)
	if !ok {
		fail(w, 404, "no such image")
		return "", "", false
	}
	if !s.seesTask(context.WithoutCancel(r.Context()), who, s.cfg.store.imageTask(context.WithoutCancel(r.Context()), id)) {
		fail(w, 403, "not your image")
		return "", "", false
	}
	return id, typ, true
}

// taskImage serves one image. Range requests work, which a video needs.
func (s *server) taskImage(w http.ResponseWriter, r *http.Request) {
	id, typ, ok := s.authorizeImage(w, r)
	if !ok {
		return
	}
	if !serveFile(w, r, s.cfg.store.blobs, imageKey(id), typ) {
		fail(w, 404, "no such image")
	}
}

func imageKey(id string) string { return "task-images/" + id }

// postsCache is every posted card as of the last new one: every task read needs them, and a post never changes once written.
type postsCache struct {
	sync.Mutex
	count, last int64
	posts       []postLine
}

func (c *postsCache) read(ctx context.Context, tx *sql.Tx) ([]postLine, error) {
	var count, last int64
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*), COALESCE(MAX(rowid), 0) FROM cards WHERE post != ''").Scan(&count, &last); err != nil {
		return nil, err
	}
	c.Lock()
	defer c.Unlock()
	if c.posts == nil || c.count != count || c.last != last {
		posts, err := cardPosts(ctx, tx)
		if err != nil {
			return nil, err
		}
		c.count, c.last, c.posts = count, last, posts
	}
	return c.posts, nil
}
