package frontdesk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// A PDF's card shows its first page, and an HTML page's its first screen, as WebP. The page is drawn right after the PDF is stored; a PDF stored before that, or one
// whose drawing failed, is drawn the first time its preview is asked for, and kept.

func previewKey(id string) string { return imageKey(id) + "-page1" }

// renderSlots bounds the Ghostscript processes running at once.
var renderSlots = make(chan struct{}, 2)

const (
	renderTime   = 30 * time.Second
	queueTime    = 90 * time.Second
	renderMemory = 1 << 30 // address space for one Ghostscript, so a page declared enormous fails instead of filling the machine
)

// cappedBuffer keeps the first bytes written and drops the rest, so a program that prints forever costs nothing.
type cappedBuffer struct{ bytes.Buffer }

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := 2048 - c.Len(); room > 0 {
		c.Buffer.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// ReadFrom keeps io.Copy (and so os/exec) going through Write's cap instead of the embedded buffer's own ReadFrom.
func (c *cappedBuffer) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(struct{ io.Writer }{c}, r)
}

// renderPreview returns page 1 of a PDF as a PNG. Ghostscript also runs PostScript, so only a file that says it is a PDF
// is handed over.
func renderPreview(ctx context.Context, pdf []byte) ([]byte, error) {
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		return nil, errors.New("not a PDF")
	}
	ctx, stop := context.WithTimeout(ctx, queueTime+renderTime) // waiting for a slot is bounded too, so uploads cannot pile up
	defer stop()
	select {
	case renderSlots <- struct{}{}:
		defer func() { <-renderSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	dir, err := os.MkdirTemp("", "pdf-preview")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	in, out := filepath.Join(dir, "in.pdf"), filepath.Join(dir, "page1.png")
	if err := os.WriteFile(in, pdf, 0o600); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, renderTime)
	defer cancel()
	cmd := exec.CommandContext(ctx, "prlimit", fmt.Sprintf("--as=%d", renderMemory), "--fsize=67108864", "gs", "-q", "-dSAFER", "-dBATCH", "-dNOPAUSE", //nolint:gosec // Renderer arguments are constants and paths generated in a temporary directory.
		"-sDEVICE=png16m", "-r110", "-dTextAlphaBits=4", "-dGraphicsAlphaBits=4", "-dFirstPage=1", "-dLastPage=1", "-sOutputFile="+out, in)
	var msg cappedBuffer
	cmd.Stdout, cmd.Stderr = &msg, &msg
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("gs: %w: %s", err, msg.String())
	}
	return os.ReadFile(out) //nolint:gosec // The output path is generated in the renderer temporary directory.
}

// storePreview draws and keeps the first page of a stored PDF.
func (s *store) storePreview(ctx context.Context, id string, pdf []byte) error {
	png, err := renderPreview(ctx, pdf)
	if err == nil {
		data, converted, later := webpInTime(ctx, png)
		if err = s.blobs.put(previewKey(id), data, pictureType(converted)); err != nil {
			err = storageErr{err}
		} else if later {
			s.convertLater(ctx, id, true)
		}
	}
	if err != nil {
		slog.Error(fmt.Sprintf("pdf preview of %s: %v", id, err))
	}
	return err
}

// storageErr marks a failure of the blob store, as opposed to a page that cannot be drawn.
type storageErr struct{ error }

// setPreview keeps the first screen ask drew of a card's HTML page, as WebP; only a browser can draw one, so the service
// never does.
func (s *store) setPreview(ctx context.Context, id string, body io.Reader) error {
	if typ, ok := s.imageType(ctx, id); !ok || typ != "text/html" {
		return errors.New("no such page")
	}
	data, err := io.ReadAll(io.LimitReader(body, maxFileSize+1))
	if err != nil {
		return err
	}
	if len(data) > maxFileSize || !bytes.HasPrefix(data, []byte("\x89PNG")) {
		return errors.New("a preview is one PNG of at most 10 MiB")
	}
	data, converted, later := webpInTime(ctx, data)
	if err := s.blobs.put(previewKey(id), data, pictureType(converted)); err != nil {
		return err
	}
	if later {
		s.convertLater(ctx, id, true)
	}
	return nil
}

// pictureType is a preview's stored type: WebP, or the PNG it was drawn as.
func pictureType(webp bool) string {
	if webp {
		return "image/webp"
	}
	return "image/png"
}

// taskImageFacts serves a video's or voice clip's length and a clip's peaks (mediafacts.go), under the same access rule as
// the file.
func (s *server) taskImageFacts(w http.ResponseWriter, r *http.Request) {
	if id, typ, ok := s.authorizeImage(w, r); ok {
		serveMediaPart(w, r, s.cfg.store.blobs, imageKey(id), typ, "facts")
	}
}

// taskImagePreview serves a PDF's first page, an HTML page's first screen or a video's still, under the same access rule as the file. It
// goes out as the type it was stored as: WebP, or PNG for one stored before or one that would not convert.
func (s *server) taskImagePreview(w http.ResponseWriter, r *http.Request) {
	id, typ, ok := s.authorizeImage(w, r)
	if !ok {
		return
	}
	if mediaKind(typ) == "video" {
		serveMediaPart(w, r, s.cfg.store.blobs, imageKey(id), typ, "preview")
		return
	}
	if typ != "application/pdf" && typ != "text/html" {
		fail(w, 404, "no preview")
		return
	}
	blobs := s.cfg.store.blobs
	h := w.Header()
	h.Set("Content-Disposition", "inline")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Cache-Control", "private, max-age=86400, immutable")
	if blobs.serve(w, r, previewKey(id)) {
		return
	}
	for _, k := range []string{"Content-Type", "Content-Disposition", "Cache-Control"} {
		h.Del(k)
	}
	if typ == "text/html" {
		fail(w, 404, "no preview")
		return
	}
	pdf, err := blobs.get(imageKey(id))
	if err == nil {
		if err := s.cfg.store.storePreview(r.Context(), id, pdf); errors.As(err, new(storageErr)) {
			fail(w, 502, "image storage unavailable")
			return
		}
		h.Set("Content-Disposition", "inline")
		h.Set("Cache-Control", "private, max-age=86400, immutable")
		if blobs.serve(w, r, previewKey(id)) {
			return
		}
		for _, k := range []string{"Content-Type", "Content-Disposition", "Cache-Control"} {
			h.Del(k)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		slog.Error(fmt.Sprintf("pdf preview of %s: %v", id, err))
		fail(w, 502, "image storage unavailable")
		return
	}
	fail(w, 404, "no preview")
}
