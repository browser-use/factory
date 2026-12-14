package frontdesk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Images workers save (screenshots, mock-ups, before/after pairs) live in the bucket, never on this VM's disk: image-put
// stores one and prints the link the team opens, which is what notes keep. Chat attachments keep a local copy only for a day, for Front desk to open (dropAttachments).

// imageLinkBase serves pr-images/<id> to signed-in staff through the dashboard (releaseImage).
var imageLinkBase = frontDeskPage + "/images/"

// readMediaInput reads at most one byte over the limit so callers can reject oversized inputs.
func readMediaInput(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // The caller names the file to store.
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, limit+1))
}

// putImage stores a picture under its content's hash, a PNG or JPEG as WebP, reads it back and returns its link.
func putImage(ctx context.Context, blobs blobStore, path string) (string, error) {
	data, err := readMediaInput(path, 4*maxFileSize)
	if err != nil {
		return "", err
	}
	// a drawing is stored as its picture (draw.go); a picture that only has an .svg name is stored as itself
	if strings.EqualFold(filepath.Ext(path), ".svg") && !strings.HasPrefix(http.DetectContentType(data), "image/") {
		if data, err = pngOfSVG(ctx, data); err != nil {
			return "", fmt.Errorf("%s: %w", path, err)
		}
	}
	typ, _, _ := strings.Cut(http.DetectContentType(data), ";")
	switch typ {
	case "image/png", "image/jpeg":
		if data, err = webpOf(ctx, data); err != nil {
			return "", fmt.Errorf("%s: %w", path, err)
		}
		typ = "image/webp"
	case "image/webp", "image/gif":
	default:
		return "", fmt.Errorf("%s is not a PNG, JPEG, GIF, WebP or SVG image", path)
	}
	if len(data) > maxFileSize {
		return "", fmt.Errorf("%s is over %d MiB", path, maxFileSize>>20)
	}
	sum := sha256.Sum256(data)
	id := hex.EncodeToString(sum[:])
	if err := putReadBack(blobs, prImageKey(id), data, typ); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return imageLinkBase + id, nil
}

// putReadBack stores the bytes and reads them back unchanged.
func putReadBack(blobs blobStore, key string, data []byte, typ string) error {
	if err := blobs.put(key, data, typ); err != nil {
		return err
	}
	back, err := blobs.get(key)
	if err != nil {
		return err
	}
	if !bytes.Equal(back, data) {
		return errors.New("read back changed")
	}
	return nil
}

func runImagePut(ctx context.Context, blobs blobStore, args []string, out io.Writer) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: frontdesk-service image-put <file>... (PNG, JPEG, GIF, WebP or SVG; prints one link per file, in order)")
	}
	for _, p := range args {
		link, err := putImage(ctx, blobs, p)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintln(out, link)
	}
	return nil
}

// attachmentKeep is how long a chat attachment's local copy stays for Front desk to open; the chat reads the bucket.
const attachmentKeep = 24 * time.Hour

// dropAttachments deletes each chat attachment's local copy older than keep once the bucket holds the same bytes, storing
// it first if it is missing, then the folders left empty. It returns how many bytes it freed.
func dropAttachments(dir string, blobs blobStore, keep time.Duration, now time.Time) int64 {
	var freed int64
	var dirs []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
		case d.IsDir():
			dirs = append(dirs, p)
		default:
			n, err := dropAttachment(dir, p, blobs, keep, now)
			freed += n
			if err != nil {
				slog.Error(fmt.Sprintf("chat attachment %s kept: %v", p, err))
			}
		}
		return nil //nolint:nilerr // One unreadable entry or attachment never stops the others; the next sweep tries again.
	})
	slices.Reverse(dirs) // deepest first
	for _, d := range dirs {
		if d != dir {
			_ = os.Remove(d) // only when empty
		}
	}
	return freed
}

// dropAttachment deletes one attachment's local copy if it is older than keep and the bucket holds the same bytes, and
// returns the bytes freed.
func dropAttachment(dir, p string, blobs blobStore, keep time.Duration, now time.Time) (int64, error) {
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() || now.Sub(fi.ModTime()) < keep {
		return 0, err
	}
	key, ok := fileKey(dir, p)
	if !ok {
		return 0, nil
	}
	data, err := os.ReadFile(p) //nolint:gosec // An attachment under the files folder.
	if err != nil {
		return 0, err
	}
	stored, err := blobs.get(key)
	switch {
	case errors.Is(err, os.ErrNotExist):
		typ, _, _ := strings.Cut(http.DetectContentType(data), ";")
		err = putReadBack(blobs, key, data, typ)
	case err == nil && !bytes.Equal(stored, data):
		err = errors.New("the bucket holds different bytes")
	}
	if err != nil {
		return 0, err
	}
	if err := os.Remove(p); err != nil {
		return 0, err
	}
	return fi.Size(), nil
}
