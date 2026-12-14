package frontdesk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxFiles     = 5
	maxFileSize  = 10 << 20
	maxUpload    = 25 << 20 // all files of one message
	maxFormExtra = 64 << 10 // the sender and text fields and multipart framing
	maxFileName  = 120
)

// FileInfo is what the page may know about an attachment; the path on this VM stays in the inbox line.
type FileInfo struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Type string `json:"type"`
}

// FileRef is an attachment as recorded on an inbox line, where Front desk reads it by Path.
type FileRef struct {
	FileInfo
	Path string `json:"path"`
}

// inlineTypes are the only types the file route serves for display in a page; everything else is a download.
var inlineTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

const (
	overflowFilePrefix = "text_"
	overflowFileName   = "message.txt"
)

func uploadMessageText(desk, text string) (string, error) {
	return attachMessageText(newR2Blobs(env("FRONTDESK_BLOB_URL", "")), desk, text)
}

func attachMessageText(blobs blobStore, desk, text string) (string, error) {
	if !deskName.MatchString(desk) {
		return "", errors.New("invalid attachment desk")
	}
	id := overflowFilePrefix + newID() + "." + desk
	data := []byte(text)
	if err := blobs.put("files/"+id+"/"+overflowFileName, data, "text/plain"); err != nil {
		return "", fmt.Errorf("attach full message: %w", err)
	}
	end := 1 << 10
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	// The link comes first, so nothing in the preview (an open code fence) can hide it.
	return fmt.Sprintf("[Download full text](%s/files/%s/0)\nSHA-256: %x\n\n%s", frontDeskPage, id, sha256.Sum256(data), text[:end]), nil
}

// displayName is the sender's file name without any path or control characters.
func displayName(raw string) string {
	raw = raw[strings.LastIndexAny(raw, `/\`)+1:]
	raw = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, raw)
	raw = strings.TrimSpace(raw)
	if len(raw) > maxFileName {
		raw = raw[:maxFileName]
		for !utf8.ValidString(raw) {
			raw = raw[:len(raw)-1]
		}
	}
	if raw == "" || raw == "." || raw == ".." {
		return "file"
	}
	return raw
}

type uploadError struct {
	code int
	msg  string
}

func (e *uploadError) Error() string { return e.msg }

type factoryUploadKey struct{}

type factoryUpload struct {
	sender, desk string
	withRef      bool
}

const invalidFactoryUpload = "body must be multipart form data with text and files"

// readUpload streams a multipart message to disk under dir, which is removed again on any error. A refused
// message therefore leaves nothing behind.
func readUpload(w http.ResponseWriter, r *http.Request, dir string) (sender, desk, text string, ref json.RawMessage, files []FileRef, err error) {
	verified, factory := r.Context().Value(factoryUploadKey{}).(factoryUpload)
	extra := maxFormExtra
	if factory {
		sender, desk = verified.sender, verified.desk
		extra = 256 << 10
	}
	r.Body = http.MaxBytesReader(w, r.Body, int64(maxUpload+extra))
	mr, err := r.MultipartReader()
	if err != nil {
		return "", "", "", nil, nil, &uploadError{400, "body must be multipart form data"}
	}
	var total int64
	seen := map[string]bool{}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	for {
		part, perr := mr.NextPart()
		if perr == io.EOF {
			if factory && strings.TrimSpace(text) == "" && len(files) == 0 {
				return "", "", "", nil, nil, &uploadError{422, "text is required"}
			}
			return sender, desk, text, ref, files, nil
		}
		if perr != nil {
			var tooBig *http.MaxBytesError
			if errors.As(perr, &tooBig) {
				return "", "", "", nil, nil, &uploadError{413, fmt.Sprintf("files must total at most %d MB", maxUpload>>20)}
			}
			if factory {
				return "", "", "", nil, nil, &uploadError{422, invalidFactoryUpload}
			}
			return "", "", "", nil, nil, &uploadError{400, "malformed multipart body"}
		}
		name := part.FormName()
		if factory {
			file := part.FileName() != ""
			if !file && factoryIdentityField(name) {
				continue
			}
			if file && name != "files" || !file && name != "text" && (name != "ref" || !verified.withRef) || seen[name] {
				return "", "", "", nil, nil, &uploadError{422, invalidFactoryUpload}
			}
		}
		switch name {
		case "sender", "desk", "text", "ref":
			if seen[part.FormName()] {
				return "", "", "", nil, nil, &uploadError{400, "duplicate " + part.FormName() + " field"}
			}
			seen[part.FormName()] = true
			limit := maxText
			if part.FormName() == "ref" {
				limit = 1024
			}
			b, rerr := io.ReadAll(io.LimitReader(part, int64(limit+1)))
			if factory && name == "ref" && rerr == nil && !validUploadRef(string(b)) {
				return "", "", "", nil, nil, &uploadError{422, invalidRef}
			}
			if rerr != nil || len(b) > limit {
				return "", "", "", nil, nil, &uploadError{413, part.FormName() + " must be at most " + strconv.Itoa(limit) + " bytes"}
			}
			switch part.FormName() {
			case "sender":
				sender = string(b)
			case "desk":
				desk = string(b)
			case "ref":
				ref = b
			default:
				text = string(b)
				if factory && (!utf8.Valid(b) || strings.ContainsRune(text, 0)) {
					return "", "", "", nil, nil, &uploadError{422, "text must be valid UTF-8 without NUL"}
				}
			}
		case "files":
			if len(files) == maxFiles {
				return "", "", "", nil, nil, &uploadError{413, fmt.Sprintf("at most %d files per message", maxFiles)}
			}
			ref, ferr := saveFile(part, dir, len(files), maxUpload-total, factory)
			if ferr != nil {
				return "", "", "", nil, nil, ferr
			}
			total += ref.Size
			files = append(files, ref)
		default:
			return "", "", "", nil, nil, &uploadError{400, "unknown form field"}
		}
	}
}

func saveFile(part *multipart.Part, dir string, n int, room int64, factory bool) (FileRef, error) {
	name := displayName(part.FileName())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return FileRef{}, &uploadError{503, "could not store the file"}
	}
	path := filepath.Join(dir, strconv.Itoa(n)+"-"+unsafeName.ReplaceAllString(name, "_"))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // The upload path uses a server-selected directory and sanitized multipart filename.
	if err != nil {
		return FileRef{}, &uploadError{503, "could not store the file"}
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, 512)
	h, _ := io.ReadFull(part, head)
	head = head[:h]
	// nothing past what this message may still hold is ever written, so a refused upload never exceeds the limit on disk
	limit := min(maxFileSize, room)
	size, err := io.Copy(f, io.LimitReader(io.MultiReader(strings.NewReader(string(head)), part), limit+1))
	switch {
	case err != nil:
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return FileRef{}, &uploadError{413, fmt.Sprintf("files must total at most %d MB", maxUpload>>20)}
		}
		return FileRef{}, &uploadError{400, "could not read the file"}
	case size > maxFileSize:
		return FileRef{}, &uploadError{413, fmt.Sprintf("%s is over the %d MB limit", name, maxFileSize>>20)}
	case size > room:
		return FileRef{}, &uploadError{413, fmt.Sprintf("files must total at most %d MB", maxUpload>>20)}
	case size == 0:
		if factory {
			return FileRef{}, &uploadError{422, part.FileName() + " is empty"}
		}
		return FileRef{}, &uploadError{400, name + " is empty"}
	}
	// the type is sniffed from the bytes; what the sender claims is not trusted
	ctype, _, _ := strings.Cut(http.DetectContentType(head), ";")
	return FileRef{FileInfo: FileInfo{Name: name, Size: size, Type: ctype}, Path: path}, nil
}

func infos(refs []FileRef) []FileInfo {
	if len(refs) == 0 {
		return nil
	}
	out := make([]FileInfo, len(refs))
	for i, r := range refs {
		out[i] = r.FileInfo
	}
	return out
}

// file serves one attachment to the dashboard, which only forwards it to a signed-in session. Images display inline;
// everything else downloads, and nothing is ever rendered as a page.
func (s *server) file(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 {
		fail(w, 404, "no such file")
		return
	}
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	id := r.PathValue("id")
	if overflow, ok := strings.CutPrefix(id, overflowFilePrefix); ok {
		token, desk, _ := strings.Cut(overflow, ".")
		if n != 0 || !messageID.MatchString(token) || !deskName.MatchString(desk) || s.cfg.blobs == nil {
			fail(w, 404, "no such file")
			return
		}
		if !s.desks.mayRead(who, desk) {
			fail(w, 403, "not your desk")
			return
		}
		s.serveFile(w, r, FileRef{FileInfo: FileInfo{Name: overflowFileName, Type: "text/plain"}, Path: filepath.Join(s.cfg.filesDir, id, overflowFileName)})
		return
	}
	// a card chat's attachments: every signed-in member reads every card chat but a test desk's
	if row, isChat := strings.CutPrefix(id, chatFilePrefix); isChat {
		rowID, err := strconv.ParseInt(row, 10, 64)
		if err != nil || rowID <= 0 {
			fail(w, 404, "no such file")
			return
		}
		files, card, found, err := s.cfg.store.chatRowFiles(r.Context(), rowID)
		if err != nil {
			slog.Error(fmt.Sprintf("card chat file %s: %v", id, err))
		}
		if found && !s.seesCard(r.Context(), who, card) {
			fail(w, 404, "no such file")
			return
		}
		if found && n < len(files) {
			s.serveFile(w, r, files[n])
			return
		}
		fail(w, 404, "no such file")
		return
	}
	if m, deskID, found := s.findMessage(r.Context(), id); found {
		if !s.desks.mayRead(who, deskID) {
			fail(w, 403, "not your desk")
			return
		}
		if n >= len(m.Files) {
			fail(w, 404, "no such file")
			return
		}
		s.serveFile(w, r, m.Files[n])
		return
	}
	fail(w, 404, "no such file")
}

// serveFile sends one stored attachment: images inline, everything else as a download, never rendered as a page.
func (s *server) serveFile(w http.ResponseWriter, r *http.Request, ref FileRef) {
	key, ok := fileKey(s.cfg.filesDir, ref.Path)
	if !ok {
		fail(w, 404, "no such file")
		return
	}
	disposition := "attachment"
	if inlineTypes[ref.Type] {
		disposition = "inline"
	}
	w.Header().Set("Content-Type", ref.Type)
	w.Header().Set("Content-Disposition", disposition+"; filename*=UTF-8''"+encodeFilename(ref.Name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	if !s.cfg.blobs.serve(w, r, key) {
		fail(w, 404, "no such file")
	}
}

func encodeFilename(name string) string {
	var b strings.Builder
	for _, c := range []byte(name) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("._-", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// fileKey is where an attachment lives in the bucket: its path under the files directory. A path outside it has none.
func fileKey(root, path string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return "files/" + filepath.ToSlash(rel), true
}

// storeFiles copies the attachments just saved on this VM into the bucket, which is where the dashboard reads them from;
// the local copies are only for Front desk to open and are swept after a while. On failure nothing is left in the bucket.
func (s *server) storeFiles(ctx context.Context, files []FileRef) error {
	var stored []string
	for i := range files {
		asWebP(ctx, &files[i])
		f := files[i]
		key, ok := fileKey(s.cfg.filesDir, f.Path)
		if !ok {
			return errors.New("attachment outside the files directory")
		}
		data, err := os.ReadFile(f.Path)
		if err == nil {
			err = s.cfg.blobs.put(key, data, f.Type)
		}
		if err != nil {
			// a lost response may still have stored this one
			for _, k := range append(stored, key) {
				s.cfg.blobs.remove(k)
			}
			return err
		}
		stored = append(stored, key)
	}
	return nil
}

// sweepFiles removes each entry of dir older than maxAge.
func sweepFiles(dir string, maxAge time.Duration, now time.Time) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > maxAge {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// watchKeep is how long the watcher's samples and Monitor's comparison log are kept.
const watchKeep = 14 * 24 * time.Hour

// trimLog drops the lines of a JSON-lines log whose "at" is older than maxAge, replacing the file in one rename; a line
// without a readable time is kept. It acts only once a line is a day past maxAge, so about once a day: a line appended
// between its read and its rename is lost, and that window should be rare. A missing file is left alone.
func trimLog(path string, maxAge time.Duration, now time.Time) {
	raw, err := os.ReadFile(path) //nolint:gosec // The log path is fixed under the operator home.
	if err != nil {
		return
	}
	var kept bytes.Buffer
	dropped, due := false, false
	for line := range bytes.Lines(raw) {
		var l struct {
			At time.Time `json:"at"`
		}
		if json.Unmarshal(line, &l) == nil && !l.At.IsZero() && now.Sub(l.At) > maxAge {
			dropped, due = true, due || now.Sub(l.At) > maxAge+24*time.Hour
			continue
		}
		kept.Write(line)
	}
	if !dropped || !due {
		return
	}
	if err := writeAtomic(path, kept.Bytes()); err != nil {
		slog.Error(fmt.Sprintf("trim %s: %v", path, err))
	}
}

// asWebP replaces a PNG or JPEG attachment with its WebP, beside it on this VM under the same name with .webp, so Front
// desk reads and the page shows the WebP. One that does not convert in time is kept as it came.
func asWebP(ctx context.Context, f *FileRef) {
	if f.Type != "image/png" && f.Type != "image/jpeg" {
		return
	}
	data, err := os.ReadFile(f.Path)
	if err != nil {
		return
	}
	webp, converted, _ := webpInTime(ctx, data)
	if !converted {
		return
	}
	path := strings.TrimSuffix(f.Path, filepath.Ext(f.Path)) + ".webp"
	if path == f.Path { // a PNG or JPEG named .webp
		path += ".webp"
	}
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // The path is the upload's own, server-chosen path with its extension changed.
	if err != nil {
		return
	}
	_, err = out.Write(webp)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return
	}
	_ = os.Remove(f.Path)
	f.Path, f.Type, f.Size = path, "image/webp", int64(len(webp))
	f.Name = strings.TrimSuffix(f.Name, filepath.Ext(f.Name)) + ".webp"
}
