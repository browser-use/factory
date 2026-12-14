package frontdesk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // registers JPEG for image.DecodeConfig
	_ "image/png"  // registers PNG for image.DecodeConfig
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"time"

	"golang.org/x/image/webp"
)

// Every picture the factory keeps is WebP: a PNG or JPEG is re-encoded when it is stored, so the dashboard's grids load a
// fraction of the bytes. GIFs, videos, PDFs and pages are kept as they come.

// webpSlots bounds the encoders running at once.
// webpWait bounds converting one upload, waiting for a slot included, leaving most of the admin socket's 30-second write
// timeout for storing it; an upload that takes longer is kept as it came. A screenshot converts in under a second.
const webpWait = 10 * time.Second

var webpSlots = make(chan struct{}, 2)

// maxWebPPixels refuses a picture declared enormous before any encoder sees it.
const maxWebPPixels = 64 << 20

var errNotConvertible = errors.New("not a PNG or JPEG")

// webpOf re-encodes a PNG or JPEG as WebP: the smaller of a lossy encoding at quality 85 and a lossless one, which wins
// for flat UI shots. The result is decoded in full and must have the input's width and height (either way round, since a
// JPEG is first turned upright).
func webpOf(ctx context.Context, data []byte) ([]byte, error) {
	in, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "png" && format != "jpeg" {
		return nil, errNotConvertible
	}
	if in.Width*in.Height > maxWebPPixels {
		return nil, fmt.Errorf("%w: %dx%d is too large to convert", errNotConvertible, in.Width, in.Height)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	select {
	case webpSlots <- struct{}{}:
		defer func() { <-webpSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	var best []byte
	for _, quality := range [][]string{{"-quality", "85"}, {"-define", "webp:lossless=true"}} {
		args := append([]string{format + ":-", "-auto-orient", "-strip"}, quality...)
		cmd := exec.CommandContext(ctx, "convert", append(args, "webp:-")...) //nolint:gosec // Arguments are constants; the picture goes in on stdin.
		cmd.Stdin = bytes.NewReader(data)
		var msg cappedBuffer
		cmd.Stderr = &msg
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("convert: %w: %s", err, msg.String())
		}
		if best == nil || len(out) < len(best) {
			best = out
		}
	}
	got, err := webp.Decode(bytes.NewReader(best))
	if err != nil {
		return nil, fmt.Errorf("the WebP does not open: %w", err)
	}
	if w, h := got.Bounds().Dx(), got.Bounds().Dy(); (w != in.Width || h != in.Height) && (w != in.Height || h != in.Width) {
		return nil, fmt.Errorf("the WebP is %dx%d, not %dx%d", w, h, in.Width, in.Height)
	}
	return best, nil
}

// isWebP reports whether the bytes are a WebP file.
func isWebP(data []byte) bool {
	return len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP"
}

// converting lets one backfill run at a time.
var converting sync.Mutex

// convertOldImages re-encodes, once, the PNG and JPEG images and the PNG previews stored before every picture was WebP.
// Each image keeps its id and blob key, so every link stays valid; the row's type changes once the WebP is stored and
// read back unchanged, which also replaces the old bytes. It can stop and run again at any point.
func (s *store) convertOldImages(ctx context.Context) (images, previews int, err error) {
	ids := func(query string) ([]string, error) {
		rows, err := s.db.QueryContext(ctx, query)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			out = append(out, id)
		}
		return out, rows.Err()
	}
	old, err := ids("SELECT id FROM task_images WHERE type IN ('image/png', 'image/jpeg') ORDER BY at DESC")
	if err != nil {
		return 0, 0, err
	}
	for _, id := range old {
		if err := s.convertImage(ctx, id); err != nil {
			slog.Error(fmt.Sprintf("webp backfill of image %s: %v", id, err))
			continue
		}
		images++
	}
	pages, err := ids("SELECT id FROM task_images WHERE type IN ('application/pdf', 'text/html') ORDER BY at DESC")
	if err != nil {
		return images, previews, err
	}
	for _, id := range pages {
		switch err := s.convertBlob(ctx, previewKey(id)); {
		case errors.Is(err, errAlreadyWebP), errors.Is(err, os.ErrNotExist):
		case err != nil:
			slog.Error(fmt.Sprintf("webp backfill of the preview of %s: %v", id, err))
		default:
			previews++
		}
	}
	return images, previews, nil
}

var errAlreadyWebP = errors.New("already WebP")

// convertLater converts, off the request, a picture stored as it came because it did not convert in time: an image (its
// row changes too) or, with preview, a page's preview. A picture that never converts stays as it is, and says so.
func (s *store) convertLater(ctx context.Context, id string, preview bool) {
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		var err error
		if preview {
			if err = s.convertBlob(ctx, previewKey(id)); errors.Is(err, errAlreadyWebP) {
				err = nil
			}
		} else {
			err = s.convertImage(ctx, id)
		}
		if err != nil {
			slog.Error(fmt.Sprintf("webp conversion of %s (preview %v) kept the original: %v", id, preview, err))
		}
	}()
}

// convertImage converts one stored image and marks its row WebP.
func (s *store) convertImage(ctx context.Context, id string) error {
	if err := s.convertBlob(ctx, imageKey(id)); err != nil && !errors.Is(err, errAlreadyWebP) {
		return err
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	_, err := s.writer.ExecContext(ctx, "UPDATE task_images SET type = 'image/webp' WHERE id = ? AND type IN ('image/png', 'image/jpeg')", id)
	return err
}

// webpInTime is the picture as WebP when it converts within webpWait. Otherwise it is the picture as it came, and later
// is true when a second try off the request may still convert it.
func webpInTime(ctx context.Context, data []byte) (out []byte, converted, later bool) {
	ctx, cancel := context.WithTimeout(ctx, webpWait)
	defer cancel()
	webp, err := webpOf(ctx, data)
	switch {
	case err == nil:
		return webp, true, false
	case errors.Is(err, errNotConvertible):
		return data, false, false
	default:
		slog.Warn(fmt.Sprintf("picture stored as it came for now: %v", err))
		return data, false, true
	}
}

// convertBlob replaces the PNG or JPEG under key with its WebP, and checks the store gives back exactly that, or puts
// the original back; meanwhile the original is kept under originalKey. A blob that is already WebP (an image whose run
// stopped before its row changed, or a preview done before) is errAlreadyWebP once it opens.
func (s *store) convertBlob(ctx context.Context, key string) error {
	data, err := s.blobs.get(key)
	if err != nil {
		return err
	}
	if isWebP(data) {
		// written by a run that stopped before its row changed: accepted only if it opens
		if _, err := webp.Decode(bytes.NewReader(data)); err != nil {
			return fmt.Errorf("the stored WebP does not open (the original is at %s): %w", originalKey(key), err)
		}
		s.blobs.remove(originalKey(key))
		return errAlreadyWebP
	}
	out, err := webpOf(ctx, data)
	if err != nil {
		return err
	}
	typ := "image/png"
	if bytes.HasPrefix(data, []byte("\xff\xd8")) {
		typ = "image/jpeg"
	}
	// a picture replaced while this one converted (a new preview) is left alone
	if now, err := s.blobs.get(key); err != nil || !bytes.Equal(now, data) {
		return fmt.Errorf("%s changed while it converted", key)
	}
	// the original is copied aside and read back first, so no failure or crash below can lose it
	if err := s.putChecked(originalKey(key), data, typ); err != nil {
		return fmt.Errorf("could not keep the original aside: %w", err)
	}
	if err := s.putChecked(key, out, "image/webp"); err != nil {
		if err := s.putChecked(key, data, typ); err != nil {
			return fmt.Errorf("the WebP did not read back and the original could not be put back (it is at %s): %w", originalKey(key), err)
		}
		s.blobs.remove(originalKey(key))
		return fmt.Errorf("the WebP did not read back unchanged (%w); the original is back", err)
	}
	s.blobs.remove(originalKey(key))
	return nil
}

// originalKey is where convertBlob keeps a picture's original while its WebP replaces it.
func originalKey(key string) string { return key + "-original" }

// putChecked stores the bytes and reads them back unchanged.
func (s *store) putChecked(key string, data []byte, typ string) error {
	return putReadBack(s.blobs, key, data, typ)
}
