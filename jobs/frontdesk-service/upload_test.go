package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// upload posts a multipart message; each file is {name, bytes}.
func upload(h http.Handler, sender, text string, files ...[2]string) *httptest.ResponseRecorder {
	return uploadTo(h, sender, "", text, files...)
}

// uploadTo is upload to a named desk.
func uploadTo(h http.Handler, sender, desk, text string, files ...[2]string) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("sender", sender)
	if desk != "" {
		mw.WriteField("desk", desk)
	}
	mw.WriteField("text", text)
	for _, f := range files {
		part, _ := mw.CreateFormFile("files", f[0])
		part.Write([]byte(f[1]))
	}
	mw.Close()
	req := httptest.NewRequest("POST", "/messages", &buf)
	req.Header.Set("Authorization", bearer)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func conversationOf(t *testing.T, h http.Handler) Conversation {
	t.Helper()
	var c Conversation
	if err := json.Unmarshal(do(h, "GET", "/conversation?as=admin", bearer, "").Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

const pngHead = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"

func TestUploadIsStoredRecordedAndServed(t *testing.T) {
	h, cfg := fixture(t)
	w := upload(h, "admin", "see these", [2]string{"../../shot one.png", pngHead + "data"}, [2]string{"<b>r.pdf", "%PDF-1.4 hello"})
	if w.Code != 202 {
		t.Fatalf("upload = %d %s", w.Code, w.Body)
	}
	var out struct{ ID string }
	json.Unmarshal(w.Body.Bytes(), &out)
	lines := cfg.store.inbox(context.Background(), primaryAdminLogin)
	if len(lines) != 1 || len(lines[0].Files) != 2 {
		t.Fatalf("inbox = %+v", lines)
	}
	a, b := lines[0].Files[0], lines[0].Files[1]
	if a.Name != "shot one.png" || a.Type != "image/png" || a.Size != int64(len(pngHead)+4) || b.Type != "application/pdf" || b.Name != "<b>r.pdf" {
		t.Errorf("files = %+v", lines[0].Files)
	}
	for _, f := range lines[0].Files {
		if rel, err := filepath.Rel(filepath.Join(cfg.filesDir, out.ID), f.Path); err != nil || strings.Contains(rel, "..") || strings.Contains(rel, "/") {
			t.Errorf("path %q is not directly under the message's directory", f.Path)
		}
		if raw, _ := os.ReadFile(f.Path); len(raw) != int(f.Size) {
			t.Errorf("stored %d bytes of %d", len(raw), f.Size)
		}
	}
	c := conversationOf(t, h)
	if len(c.Items) != 1 || len(c.Items[0].Files) != 2 {
		t.Errorf("conversation = %+v", c)
	}
	if body := do(h, "GET", "/conversation?as=admin", bearer, "").Body.String(); strings.Contains(body, cfg.filesDir) {
		t.Errorf("the conversation exposes a path on this VM: %s", body)
	}
	img := do(h, "GET", "/files/"+out.ID+"/0?as=admin", bearer, "")
	if img.Code != 200 || img.Header().Get("Content-Type") != "image/png" || !strings.HasPrefix(img.Header().Get("Content-Disposition"), "inline") || img.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("image = %d %v", img.Code, img.Header())
	}
	pdf := do(h, "GET", "/files/"+out.ID+"/1?as=admin", bearer, "")
	if pdf.Code != 200 || !strings.HasPrefix(pdf.Header().Get("Content-Disposition"), "attachment") || strings.Contains(pdf.Header().Get("Content-Disposition"), "<") {
		t.Errorf("pdf = %d %v", pdf.Code, pdf.Header())
	}
	for _, p := range []string{"/files/" + out.ID + "/2", "/files/" + out.ID + "/-1", "/files/msg_nope/0", "/files/..%2f..%2fetc/0"} {
		if got := do(h, "GET", p+"?as=admin", bearer, "").Code; got != 404 {
			t.Errorf("GET %s = %d", p, got)
		}
	}
	if got := do(h, "GET", "/files/"+out.ID+"/0", "", "").Code; got != 401 {
		t.Errorf("unauthenticated file = %d", got)
	}
}

func TestUploadSniffsTheTypeAndNeverServesHTMLInline(t *testing.T) {
	h, _ := fixture(t)
	w := upload(h, "admin", "", [2]string{"x.png", "<html><script>alert(1)</script></html>"})
	var out struct{ ID string }
	json.Unmarshal(w.Body.Bytes(), &out)
	got := do(h, "GET", "/files/"+out.ID+"/0?as=admin", bearer, "")
	if w.Code != 202 || !strings.HasPrefix(got.Header().Get("Content-Disposition"), "attachment") || strings.HasPrefix(got.Header().Get("Content-Type"), "image/") {
		t.Errorf("html named .png: %d %v", got.Code, got.Header())
	}
}

func TestUploadLimitsRefuseAndLeaveNothingStored(t *testing.T) {
	h, cfg := fixture(t)
	big := strings.Repeat("a", maxFileSize+1)
	cases := []struct {
		name string
		w    *httptest.ResponseRecorder
		want int
	}{
		{"one file over the limit", upload(h, "admin", "x", [2]string{"big.bin", big}), 413},
		{"too many files", upload(h, "admin", "x", [2]string{"1", "a"}, [2]string{"2", "a"}, [2]string{"3", "a"}, [2]string{"4", "a"}, [2]string{"5", "a"}, [2]string{"6", "a"}), 413},
		{"empty file", upload(h, "admin", "x", [2]string{"e", ""}), 400},
		{"no text and no file", upload(h, "admin", ""), 400},
		{"bad sender", upload(h, "a b", "x", [2]string{"1", "a"}), 400},
		{"text over the limit", upload(h, "admin", strings.Repeat("a", maxText+1), [2]string{"1", "a"}), 413},
	}
	for _, c := range cases {
		if c.w.Code != c.want {
			t.Errorf("%s = %d %s", c.name, c.w.Code, c.w.Body)
		}
	}
	if !strings.Contains(cases[0].w.Body.String(), "big.bin is over the 10 MB limit") {
		t.Errorf("error should name the file and limit: %s", cases[0].w.Body)
	}
	if entries, _ := os.ReadDir(cfg.filesDir); len(entries) != 0 {
		t.Errorf("refused uploads left %d directories", len(entries))
	}
	if lines := cfg.store.inbox(context.Background(), primaryAdminLogin); len(lines) != 0 {
		t.Errorf("refused uploads reached the inbox: %+v", lines)
	}
}
