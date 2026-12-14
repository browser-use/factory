package frontdesk

import (
	"net/http"
	"regexp"
	"strings"
)

// videoID names a stored video: its SHA-256 and its type.
var videoID = regexp.MustCompile(`^[0-9a-f]{64}\.(?:mp4|webm)$`)

func videoKey(id string) string { return "pr-videos/" + id }

// releaseVideo serves one stored video, with Range so it plays and seeks in place.
func (s *server) releaseVideo(w http.ResponseWriter, r *http.Request) {
	id, ok := s.videoFor(w, r)
	if ok && !serveFile(w, r, s.cfg.blobs, videoKey(id), videoTypeOf(id)) {
		fail(w, 404, "no such video")
	}
}

// releaseVideoPreview serves a stored video's still, drawn the first time it is asked for.
func (s *server) releaseVideoPreview(w http.ResponseWriter, r *http.Request) {
	if id, ok := s.videoFor(w, r); ok {
		serveMediaPart(w, r, s.cfg.blobs, videoKey(id), videoTypeOf(id), "preview")
	}
}

func (s *server) videoFor(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !videoID.MatchString(id) || s.cfg.blobs == nil {
		fail(w, 404, "no such video")
		return "", false
	}
	return id, true
}

func videoTypeOf(id string) string {
	if strings.HasSuffix(id, ".webm") {
		return "video/webm"
	}
	return "video/mp4"
}
