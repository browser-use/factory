package frontdesk

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

var chatPNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00")

func mediaServer(t *testing.T) *server {
	t.Helper()
	cfg := config{store: testStore(t), blobs: dirBlobs(t.TempDir())}
	return &server{cfg: cfg, copier: newMediaCopier()}
}

func TestMediaServesRangesAndRefusesUnknownFiles(t *testing.T) {
	s := mediaServer(t)
	f := filepath.Join(t.TempDir(), "clip.mp4")
	body := append([]byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"), make([]byte, 100)...)
	os.WriteFile(f, body, 0o600)
	if err := copyMedia(context.Background(), s.cfg, Media{ID: "call_2", Name: "clip.mp4", path: f}); err != nil {
		t.Fatal(err)
	}
	get := func(id, n, rng string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/chat-media/"+id+"/"+n, nil)
		r.SetPathValue("id", id)
		r.SetPathValue("n", n)
		if rng != "" {
			r.Header.Set("Range", rng)
		}
		s.chatMedia(w, r)
		return w
	}
	if w := get("call_2", "0", "bytes=0-9"); w.Code != http.StatusPartialContent || w.Body.Len() != 10 || w.Header().Get("Content-Type") != "video/mp4" {
		t.Errorf("range: %d %d %v", w.Code, w.Body.Len(), w.Header())
	}
	for _, c := range [][2]string{{"call_2", "1"}, {"call_3", "0"}, {"call_2", "-1"}, {"../x", "0"}} {
		if w := get(c[0], c[1], ""); w.Code != 404 {
			t.Errorf("%v = %d", c, w.Code)
		}
	}
}

func TestMediaRefusesWhatIsNotARegularSmallFile(t *testing.T) {
	s := mediaServer(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "secret.png")
	os.WriteFile(target, chatPNG, 0o600)
	link := filepath.Join(dir, "link.png")
	os.Symlink(target, link)
	empty := filepath.Join(dir, "empty.png")
	os.WriteFile(empty, nil, 0o600)
	for _, p := range []string{link, empty, dir} {
		if err := copyMedia(context.Background(), s.cfg, Media{ID: "call_4", Name: "x.png", path: p}); err == nil {
			t.Errorf("%s was copied", p)
		}
	}
	if rows, _ := s.cfg.store.mediaRows(context.Background()); len(rows) != 0 {
		t.Errorf("rows: %v", rows)
	}
	// a name that claims to be an image but is not one downloads
	if got := mediaType("x.png", []byte("<html><script>")); got != "application/octet-stream" {
		t.Errorf("type: %s", got)
	}
}
