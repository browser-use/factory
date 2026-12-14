package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// The dashboard reads attachments from the bucket, so a deleted local copy changes nothing, and a path outside the files
// directory has no key at all.
func TestFilesComeFromTheBucketNotTheLocalCopy(t *testing.T) {
	h, cfg := fixture(t)
	w := upload(h, "admin", "x", [2]string{"a.txt", "inside"})
	var out struct{ ID string }
	json.Unmarshal(w.Body.Bytes(), &out)
	ref := cfg.store.inbox(context.Background(), primaryAdminLogin)[0].Files[0]
	os.RemoveAll(filepath.Dir(ref.Path))
	if got := do(h, "GET", "/files/"+out.ID+"/0?as=admin", bearer, ""); got.Code != 200 || got.Body.String() != "inside" {
		t.Errorf("file after the local copy was removed = %d %s", got.Code, got.Body)
	}
	for _, p := range []string{"/etc/passwd", filepath.Join(cfg.filesDir, "..", "x"), cfg.filesDir + "/../../x"} {
		if key, ok := fileKey(cfg.filesDir, p); ok {
			t.Errorf("%s got key %s", p, key)
		}
	}
}

func TestUploadRefusesDuplicateFields(t *testing.T) {
	h, cfg := fixture(t)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("sender", "admin")
	mw.WriteField("sender", "admin")
	mw.WriteField("text", "hi")
	mw.Close()
	req := httptest.NewRequest("POST", "/messages", &buf)
	req.Header.Set("Authorization", bearer)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 400 || len(cfg.store.inbox(context.Background(), primaryAdminLogin)) != 0 {
		t.Errorf("duplicate sender = %d %s", w.Code, w.Body)
	}
}
