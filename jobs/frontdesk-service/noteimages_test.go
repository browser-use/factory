package frontdesk

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func pngBytes(t *testing.T, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 6))
	for x := range 8 {
		for y := range 6 {
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func putTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestImagePutStoresWebPByContent(t *testing.T) {
	needWebP(t)
	blobs := dirBlobs(t.TempDir())
	path := filepath.Join(t.TempDir(), "shot.png")
	putTestFile(t, path, pngBytes(t, color.RGBA{200, 10, 10, 255}))
	var out bytes.Buffer
	if err := runImagePut(context.Background(), blobs, []string{path}, &out); err != nil {
		t.Fatal(err)
	}
	id, ok := strings.CutPrefix(strings.TrimSpace(out.String()), imageLinkBase)
	if !ok || !prImageID.MatchString(id) {
		t.Fatalf("link %q", out.String())
	}
	data, err := blobs.get(prImageKey(id))
	if err != nil || !isWebP(data) {
		t.Fatalf("stored %d bytes, webp %v, err %v", len(data), isWebP(data), err)
	}
	txt := filepath.Join(t.TempDir(), "a.txt")
	putTestFile(t, txt, []byte("not an image"))
	if err := runImagePut(context.Background(), blobs, []string{txt}, &out); err == nil {
		t.Fatal("a text file was stored")
	}
}

func TestDropAttachments(t *testing.T) {
	dir := t.TempDir()
	blobs := dirBlobs(t.TempDir())
	now := time.Now()
	old := filepath.Join(dir, "msg_a", "0-image.webp")
	missing := filepath.Join(dir, "bob", "msg_b", "0-x.webp")
	differs := filepath.Join(dir, "msg_d", "0-z.webp")
	fresh := filepath.Join(dir, "msg_c", "0-y.webp")
	for _, p := range []string{old, missing, differs, fresh} {
		putTestFile(t, p, []byte("bytes of "+p))
	}
	_ = blobs.put("files/msg_a/0-image.webp", []byte("bytes of "+old), "image/webp")
	_ = blobs.put("files/msg_d/0-z.webp", []byte("other"), "image/webp")
	for _, p := range []string{old, missing, differs} {
		_ = os.Chtimes(p, now.Add(-48*time.Hour), now.Add(-48*time.Hour))
	}
	if freed := dropAttachments(dir, blobs, attachmentKeep, now); freed == 0 {
		t.Error("nothing freed")
	}
	for _, p := range []string{old, missing, filepath.Dir(old), filepath.Dir(missing)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s still there", p)
		}
	}
	for _, p := range []string{differs, fresh} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s removed", p)
		}
	}
	if got, _ := blobs.get("files/bob/msg_b/0-x.webp"); string(got) != "bytes of "+missing {
		t.Errorf("missing attachment stored as %q", got)
	}
}

func regexpLinks(text string) []string {
	var ids []string
	for _, part := range strings.Split(text, imageLinkBase)[1:] {
		if len(part) >= 64 {
			ids = append(ids, part[:64])
		}
	}
	return ids
}
