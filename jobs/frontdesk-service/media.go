package frontdesk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Files Front desk sends with SendUserFile. The call names local paths that may be deleted later, so the service copies
// each named file into the blob store the first time it sees the call, and serves the copy. Only files a call names are
// ever read, and never anything but a regular file under the size limit.

const (
	maxChatMedia    = 50 << 20
	maxMediaPerCall = 20
	mediaRetryAfter = 30 * time.Second
	// mediaGoneRetryAfter is the pause before looking again for a file that was missing or not a plain file
	mediaGoneRetryAfter = 10 * time.Minute
	mediaCopiesAtOnce   = 2

	chatMediaSchema = `
CREATE TABLE IF NOT EXISTS chat_media (
	call_id TEXT NOT NULL,
	n       INTEGER NOT NULL,
	name    TEXT NOT NULL,
	type    TEXT NOT NULL,
	size    INTEGER NOT NULL,
	key     TEXT NOT NULL,
	PRIMARY KEY (call_id, n)
);`
)

// Media is a file Front desk sent with its reply; the page reads the bytes from /chat-media/{id}/{n}.
type Media struct {
	ID      string `json:"id"` // the SendUserFile call
	N       int    `json:"n"`  // the file's place in that call
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Type    string `json:"type"`
	Caption string `json:"caption,omitempty"`

	path string
}

// mediaType is the type the file is served as: its name's kept type when the first bytes agree (any text for a text type),
// otherwise a download.
func mediaType(name string, head []byte) string {
	want := fileTypes[strings.ToLower(filepath.Ext(name))]
	got, _, _ := strings.Cut(http.DetectContentType(head), ";")
	if want != "" && (got == want || sniffedAs[want] == got || strings.HasPrefix(want, "text/") && strings.HasPrefix(got, "text/")) {
		return want
	}
	return "application/octet-stream"
}

// sniffedAs is what the sniffer calls a kept type it names otherwise: an Ogg clip by its container, an M4A clip as MP4.
var sniffedAs = map[string]string{"audio/ogg": "application/ogg", "audio/mp4": "video/mp4"}

// sentFiles are the files a SendUserFile call names, or none for any other call or a malformed one.
func sentFiles(c *ToolCall) []Media {
	if c.Name != "SendUserFile" {
		return nil
	}
	var in struct {
		Files   []string `json:"files"`
		Caption string   `json:"caption"`
	}
	if json.Unmarshal([]byte(c.Input), &in) != nil {
		return nil
	}
	var out []Media
	for i, p := range in.Files {
		if i == maxMediaPerCall {
			break
		}
		if !filepath.IsAbs(p) {
			continue
		}
		p = filepath.Clean(p)
		out = append(out, Media{ID: c.ID, N: i, Name: displayName(filepath.Base(p)), Caption: strings.TrimSpace(in.Caption), path: p})
	}
	return out
}

type mediaRow struct {
	name, typ, key string
	size           int64
}

func (s *store) mediaRows(ctx context.Context) (map[string]mediaRow, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT call_id, n, name, type, size, key FROM chat_media")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]mediaRow{}
	for rows.Next() {
		var id string
		var n int
		var r mediaRow
		if err := rows.Scan(&id, &n, &r.name, &r.typ, &r.size, &r.key); err != nil {
			return nil, err
		}
		out[id+"/"+strconv.Itoa(n)] = r
	}
	return out, rows.Err()
}

func (s *store) mediaRow(ctx context.Context, id string, n int) (mediaRow, bool) {
	var r mediaRow
	err := s.db.QueryRowContext(ctx, "SELECT name, type, size, key FROM chat_media WHERE call_id = ? AND n = ?", id, n).Scan(&r.name, &r.typ, &r.size, &r.key)
	return r, err == nil
}

func (s *store) addMedia(ctx context.Context, id string, n int, r mediaRow) error {
	_, err := s.writer.ExecContext(ctx, "INSERT OR IGNORE INTO chat_media (call_id, n, name, type, size, key) VALUES (?, ?, ?, ?, ?, ?)", id, n, r.name, r.typ, r.size, r.key)
	return err
}

// mediaCopier copies files as their calls are first seen, a few at a time and off the request path, since a video can
// take seconds to store. A file that is not there yet or fails is tried again after a pause; one that is gone for good
// is skipped quietly.
type mediaCopier struct {
	mu    sync.Mutex
	next  map[string]time.Time // when each file may be tried again; absent once it is stored
	busy  map[string]bool
	slots chan struct{}
}

func newMediaCopier() *mediaCopier {
	return &mediaCopier{next: map[string]time.Time{}, busy: map[string]bool{}, slots: make(chan struct{}, mediaCopiesAtOnce)}
}

// attachMedia fills the type and size of every file whose copy is stored and drops the rest, which are copied for the
// next read. It reports whether any file was dropped because its copy is not stored yet.
func (s *server) attachMedia(ctx context.Context, items []Item) (pending bool) {
	if s.cfg.store == nil || s.cfg.blobs == nil {
		for i := range items {
			items[i].Media = nil
		}
		return false
	}
	var rows map[string]mediaRow
	for i := range items {
		if len(items[i].Media) == 0 {
			continue
		}
		if rows == nil {
			var err error
			if rows, err = s.cfg.store.mediaRows(ctx); err != nil {
				slog.Error(fmt.Sprintf("chat media: %v", err))
				rows = map[string]mediaRow{}
			}
		}
		kept := items[i].Media[:0]
		for _, m := range items[i].Media {
			r, ok := rows[m.ID+"/"+strconv.Itoa(m.N)]
			if !ok {
				if s.copier != nil {
					s.copier.start(ctx, s.cfg, m)
				}
				pending = true
				continue
			}
			m.Name, m.Type, m.Size = r.name, r.typ, r.size
			kept = append(kept, m)
		}
		items[i].Media = kept
	}
	return pending
}

// start copies the file in the background unless it is already being copied or was tried lately. A file that is gone or
// not a plain file is tried again only rarely, in case it appears later.
func (c *mediaCopier) start(ctx context.Context, cfg config, m Media) {
	key := m.ID + "/" + strconv.Itoa(m.N)
	c.mu.Lock()
	if c.busy[key] || time.Now().Before(c.next[key]) {
		c.mu.Unlock()
		return
	}
	c.busy[key] = true
	c.mu.Unlock()
	go func() {
		c.slots <- struct{}{}
		err := copyMedia(ctx, cfg, m)
		<-c.slots
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.busy, key)
		switch {
		case err == nil:
			delete(c.next, key)
		case errors.Is(err, os.ErrNotExist) || errors.Is(err, errNotMedia):
			c.next[key] = time.Now().Add(mediaGoneRetryAfter)
		default:
			slog.Error(fmt.Sprintf("chat media %s: %v", key, err))
			c.next[key] = time.Now().Add(mediaRetryAfter)
		}
	}()
}

var errNotMedia = errors.New("not a regular file within the size limit")

// copyMedia stores the file the call named, once. The copy is addressed by its content, so the same file sent again
// shares one object.
func copyMedia(ctx context.Context, cfg config, m Media) error {
	// O_NOFOLLOW refuses a final symlink and O_NONBLOCK keeps a pipe from holding the slot; the check is on the opened
	// file, so the path cannot be swapped between the check and the read
	f, err := os.OpenFile(m.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return errNotMedia
		}
		return err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Size() == 0 || fi.Size() > maxChatMedia {
		return errNotMedia
	}
	data, err := io.ReadAll(io.LimitReader(f, maxChatMedia+1))
	if err != nil {
		return err
	}
	if len(data) == 0 || len(data) > maxChatMedia {
		return errNotMedia
	}
	typ := mediaType(m.Name, data[:min(len(data), 512)])
	name := m.Name
	if typ == "image/png" || typ == "image/jpeg" {
		// off any request, so it may take as long as a conversion does
		if webp, err := webpOf(ctx, data); err == nil {
			data, typ = webp, "image/webp"
			name = strings.TrimSuffix(name, filepath.Ext(name)) + ".webp"
		} else {
			slog.Warn(fmt.Sprintf("chat media %s kept as %s: %v", m.Name, typ, err))
		}
	}
	sum := sha256.Sum256(data)
	key := "chat-media/" + hex.EncodeToString(sum[:])
	if err := cfg.blobs.put(key, data, typ); err != nil {
		return err
	}
	if err := cfg.store.addMedia(ctx, m.ID, m.N, mediaRow{name: name, typ: typ, size: int64(len(data)), key: key}); err != nil {
		return err
	}
	// already off any request; a failed drawing is drawn again when the page asks for it
	if mediaKind(typ) != "" {
		_ = storeMediaFacts(ctx, cfg.blobs, key, typ, data)
	}
	return nil
}

var mediaID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)

// chatMedia serves a stored copy like every other stored file.
func (s *server) chatMedia(w http.ResponseWriter, r *http.Request) {
	if row, ok := s.chatMediaRow(w, r); ok && !serveFile(w, r, s.cfg.blobs, row.key, row.typ) {
		fail(w, 404, "no such file")
	}
}

// chatMediaPart serves a sent video's still (preview) or a sent video's or clip's facts (mediafacts.go).
func (s *server) chatMediaPart(what string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if row, ok := s.chatMediaRow(w, r); ok {
			serveMediaPart(w, r, s.cfg.blobs, row.key, row.typ, what)
		}
	}
}

// chatMediaRow is the stored copy a request names, or false once it has answered that there is none.
func (s *server) chatMediaRow(w http.ResponseWriter, r *http.Request) (mediaRow, bool) {
	n, err := strconv.Atoi(r.PathValue("n"))
	id := r.PathValue("id")
	if err != nil || n < 0 || !mediaID.MatchString(id) || s.cfg.store == nil {
		fail(w, 404, "no such file")
		return mediaRow{}, false
	}
	ctx := context.WithoutCancel(r.Context())
	if user, _ := gateUserFrom(r); user.Key {
		x, ok := s.resolveDesk(w, factoryViewer(r), "")
		if !ok {
			return mediaRow{}, false
		}
		if !x.exists || !s.deskHasMedia(ctx, x, id, n) {
			fail(w, 404, "no such file")
			return mediaRow{}, false
		}
	}
	row, ok := s.cfg.store.mediaRow(ctx, id, n)
	if !ok {
		fail(w, 404, "no such file")
	}
	return row, ok
}

func (s *server) deskHasMedia(ctx context.Context, x *desk, id string, n int) bool {
	items, _, _ := s.itemsPending(ctx, x, true, true)
	for _, item := range items {
		for _, file := range item.Media {
			if file.ID == id && file.N == n {
				return true
			}
		}
	}
	return false
}
