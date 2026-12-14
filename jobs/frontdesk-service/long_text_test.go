package frontdesk

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestCLIOverflowText(t *testing.T) {
	blobs := dirBlobs(t.TempDir())
	attach := func(desk, text string) (string, error) { return attachMessageText(blobs, desk, text) }
	text := "Preview: " + strings.Repeat("é", maxText) + " end"
	check := func(t *testing.T, s *server, sent string) {
		t.Helper()
		if len(sent) > 1600 || !utf8.ValidString(sent) || !strings.Contains(sent, text[:1001]) || !strings.Contains(sent, fmt.Sprintf("%x", sha256.Sum256([]byte(text)))) {
			t.Fatalf("bad preview or hash: %q", sent)
		}
		link := regexp.MustCompile(`https://[^\s)]+`).FindString(sent)
		u, err := url.Parse(link)
		if err != nil || !strings.Contains(u.Path, "/factory/files/") {
			t.Fatalf("invalid attachment link %q", link)
		}
		_, path, _ := strings.Cut(u.Path, "/factory")
		s.cfg.blobs = blobs
		resp := httptest.NewRecorder()
		s.routes().ServeHTTP(resp, httptest.NewRequest(http.MethodGet, path+"?as=admin", nil))
		if resp.Code != http.StatusOK || resp.Body.String() != text || !strings.HasPrefix(resp.Header().Get("Content-Disposition"), "attachment") {
			t.Fatalf("attachment: HTTP %d, %d bytes, %v", resp.Code, resp.Body.Len(), resp.Header())
		}
		resp = httptest.NewRecorder()
		s.routes().ServeHTTP(resp, httptest.NewRequest(http.MethodGet, path+"?as=someone-else@example.com", nil))
		if resp.Code != http.StatusForbidden {
			t.Fatalf("another desk read overflow: HTTP %d", resp.Code)
		}
	}
	t.Run("desk say", func(t *testing.T) {
		for _, args := range [][]string{{"general"}, {"new", "fresh", "Fresh"}} {
			st := testStore(t)
			dir := t.TempDir()
			s := newServer(config{store: st, desksDir: dir, filesDir: filepath.Join(dir, "files")})
			view := &deskView{st: st, now: time.Now(), out: io.Discard, attach: attach,
				items: func(string) ([]Item, error) { return nil, nil },
				write: func(id string, write taskWrite) error {
					_, err := st.createTask(context.Background(), id, *write.Title, nil)
					return err
				},
			}
			if err := view.run(t.Context(), append(append([]string{"admin", "say"}, args...), text)); err != nil {
				t.Fatal(err)
			}
			items, err := st.says(t.Context(), "admin")
			if err != nil || len(items) != 1 {
				t.Fatalf("desk said %d items: %v", len(items), err)
			}
			check(t, s, items[0].Text)
		}
	})
}

func TestAttachMessageTextOddBytes(t *testing.T) {
	for _, text := range []string{strings.Repeat("\x80", maxText+1), "```\n" + strings.Repeat("x", maxText)} {
		got, err := attachMessageText(dirBlobs(t.TempDir()), "admin", text)
		if err != nil || !strings.HasPrefix(got, "[Download full text](") {
			t.Fatalf("want the link first: %q, %v", got[:min(len(got), 80)], err)
		}
	}
}
