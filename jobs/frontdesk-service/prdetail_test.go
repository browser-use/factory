package frontdesk

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testImageID = "00000000-0000-4000-8000-abcde0000042"

var testPNG = "\x89PNG\r\n\x1a\n" + strings.Repeat("x", 32)

func prDetailServer(t *testing.T) *server {
	t.Helper()
	blobs := dirBlobs(t.TempDir())
	blobs.put(prImageKey(testImageID), []byte(testPNG), "image/png")
	blobs.put(prImageKey(strings.Repeat("a", 64)), []byte("<svg onload=x>"), "image/png")
	return &server{cfg: config{blobs: blobs}}
}

func prGet(h http.HandlerFunc, name, value string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/x", nil)
	r.SetPathValue(name, value)
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

func TestReleaseImageServesOnlyStoredImagesAndLetsTheBrowserKeepThem(t *testing.T) {
	s := prDetailServer(t)
	w := prGet(s.releaseImage, "id", testImageID)
	if w.Code != 200 || w.Body.String() != testPNG || w.Header().Get("Content-Type") != "image/png" ||
		!strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	for _, id := range []string{"../../etc", "11111111-1111-1111-1111-11111111111a", strings.Repeat("a", 64)} { // not an id, none stored, not an image
		if w := prGet(s.releaseImage, "id", id); w.Code != 404 {
			t.Errorf("%s = %d", id, w.Code)
		}
	}
}
