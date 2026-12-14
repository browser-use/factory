package frontdesk

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"regexp"
)

// prImageID is what a description names an image by: its SHA-256 as workers upload it, or the id of an older GitHub attachment
// copied over once.
var prImageID = regexp.MustCompile(`^(?:[0-9a-f]{64}|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)

func prImageKey(id string) string { return "pr-images/" + id }

// releaseImage serves one evidence image from the private bucket. An id never changes its bytes, so the browser may keep it.
func (s *server) releaseImage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !prImageID.MatchString(id) || s.cfg.blobs == nil {
		fail(w, 404, "no such image")
		return
	}
	data, err := s.cfg.blobs.get(prImageKey(id))
	if errors.Is(err, os.ErrNotExist) {
		fail(w, 404, "no such image")
		return
	}
	if err != nil {
		slog.Error(fmt.Sprintf("release image %s: %v", id, err))
		fail(w, 503, "the image can't be read")
		return
	}
	kind := http.DetectContentType(data)
	switch kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		fail(w, 404, "no such image")
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	_, _ = w.Write(data)
}
