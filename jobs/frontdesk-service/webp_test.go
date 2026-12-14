package frontdesk

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/webp"
)

// needWebP skips when this machine's ImageMagick cannot write WebP.
func needWebP(t *testing.T) {
	t.Helper()
	out, err := exec.Command("convert", "-list", "format").Output()
	if err != nil || !bytes.Contains(out, []byte("WEBP")) {
		t.Skip("ImageMagick with WebP is not installed")
	}
}

// screenshot is a flat UI-like PNG of the given size.
func screenshot(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{246, 244, 238, 255}
			if y < h/4 || x%50 < 3 {
				c = color.RGBA{20, 20, 20, 255}
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func webpSize(t *testing.T, data []byte) (int, int) {
	t.Helper()
	cfg, err := webp.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("not a WebP: %v", err)
	}
	return cfg.Width, cfg.Height
}

func TestWebPOfKeepsSize(t *testing.T) {
	needWebP(t)
	in := screenshot(t, 300, 200)
	out, err := webpOf(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if w, h := webpSize(t, out); w != 300 || h != 200 || len(out) >= len(in) {
		t.Errorf("got %dx%d, %d bytes from %d", w, h, len(out), len(in))
	}
	if _, err := webpOf(context.Background(), []byte("GIF89a")); err != errNotConvertible {
		t.Errorf("a GIF: %v", err)
	}
}

func TestImagesAndPreviewsAreKeptAsWebP(t *testing.T) {
	needWebP(t)
	s := testStore(t)
	blobs := dirBlobs(t.TempDir())
	s.blobs = blobs
	ctx := context.Background()
	s.update(ctx, "t1", func(t *Task) { t.Title = "T" }, nil, "")
	id, err := s.addImage(ctx, "t1", "Desktop", "", "fyi", "image/png", time.Now(), bytes.NewReader(screenshot(t, 120, 80)))
	if err != nil {
		t.Fatal(err)
	}
	if typ, _ := s.imageType(ctx, id); typ != "image/webp" {
		t.Errorf("stored as %s", typ)
	}
	data, _ := blobs.get(imageKey(id))
	webpSize(t, data)

	page, err := s.addImage(ctx, "t1", "Page", "", "fyi", "text/html", time.Now(), strings.NewReader("<p>x</p>"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.setPreview(ctx, page, bytes.NewReader(screenshot(t, 393, 852))); err != nil {
		t.Fatal(err)
	}
	data, _ = blobs.get(previewKey(page))
	if w, h := webpSize(t, data); w != 393 || h != 852 {
		t.Errorf("preview %dx%d", w, h)
	}
}

func TestConvertOldImages(t *testing.T) {
	needWebP(t)
	s := testStore(t)
	blobs := dirBlobs(t.TempDir())
	s.blobs = blobs
	ctx := context.Background()
	s.update(ctx, "t1", func(t *Task) { t.Title = "T" }, nil, "")
	old := screenshot(t, 200, 100)
	add := func(id, typ string, data []byte) {
		if _, err := s.writer.Exec("INSERT INTO task_images (id, task_id, label, kind, type, at) VALUES (?, 't1', 'x', 'fyi', ?, '2026-11-08T00:00:00Z')", id, typ); err != nil {
			t.Fatal(err)
		}
		if data != nil {
			_ = blobs.put(imageKey(id), data, typ)
		}
	}
	add("shot", "image/png", old)
	add("broken", "image/png", []byte("not a png"))
	add("page", "text/html", []byte("<p>x</p>"))
	add("pdf", "application/pdf", []byte("%PDF-1.4"))
	add("clip", "video/mp4", []byte("mp4"))
	_ = blobs.put(previewKey("page"), old, "image/png")

	images, previews, err := s.convertOldImages(ctx)
	if err != nil || images != 1 || previews != 1 {
		t.Fatalf("converted %d images and %d previews: %v", images, previews, err)
	}
	for id, want := range map[string]string{"shot": "image/webp", "broken": "image/png", "page": "text/html", "clip": "video/mp4"} {
		if typ, _ := s.imageType(ctx, id); typ != want {
			t.Errorf("%s is %s, want %s", id, typ, want)
		}
	}
	for _, key := range []string{imageKey("shot"), previewKey("page")} {
		data, _ := blobs.get(key)
		if w, h := webpSize(t, data); w != 200 || h != 100 {
			t.Errorf("%s is %dx%d", key, w, h)
		}
	}
	if data, _ := blobs.get(imageKey("clip")); string(data) != "mp4" {
		t.Error("a video was touched")
	}

	// a run that stopped after storing the WebP but before changing the row finishes the row
	if _, err := s.writer.Exec("UPDATE task_images SET type = 'image/png' WHERE id = 'shot'"); err != nil {
		t.Fatal(err)
	}
	if images, previews, err = s.convertOldImages(ctx); err != nil || images != 1 || previews != 0 {
		t.Errorf("second run: %d, %d, %v", images, previews, err)
	}
	if typ, _ := s.imageType(ctx, "shot"); typ != "image/webp" {
		t.Errorf("shot is %s", typ)
	}
}

func TestPreviewThatWillNotConvertIsKeptAsPNG(t *testing.T) {
	s := testStore(t)
	blobs := dirBlobs(t.TempDir())
	s.blobs = blobs
	ctx := context.Background()
	s.update(ctx, "t1", func(t *Task) { t.Title = "T" }, nil, "")
	page, err := s.addImage(ctx, "t1", "Page", "", "fyi", "text/html", time.Now(), strings.NewReader("<p>x</p>"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "") // no ImageMagick
	shot := screenshot(t, 40, 30)
	if err := s.setPreview(ctx, page, bytes.NewReader(shot)); err != nil {
		t.Fatal(err)
	}
	if data, _ := blobs.get(previewKey(page)); !bytes.Equal(data, shot) {
		t.Error("the PNG preview was not kept")
	}
}

// flakyBlobs reads back every WebP with one byte changed, as a store that corrupts writes would.
type flakyBlobs struct{ dirBlobs }

func (f flakyBlobs) get(key string) ([]byte, error) {
	data, err := f.dirBlobs.get(key)
	if err == nil && isWebP(data) {
		data[len(data)-1] ^= 1
	}
	return data, err
}

func TestConvertRestoresTheOriginalWhenTheWebPDoesNotReadBack(t *testing.T) {
	needWebP(t)
	s := testStore(t)
	blobs := flakyBlobs{dirBlobs(t.TempDir())}
	s.blobs = blobs
	ctx := context.Background()
	s.update(ctx, "t1", func(t *Task) { t.Title = "T" }, nil, "")
	if _, err := s.writer.Exec("INSERT INTO task_images (id, task_id, label, kind, type, at) VALUES ('shot', 't1', 'x', 'fyi', 'image/png', '2026-11-08T00:00:00Z')"); err != nil {
		t.Fatal(err)
	}
	old := screenshot(t, 60, 40)
	_ = blobs.put(imageKey("shot"), old, "image/png")
	if images, _, err := s.convertOldImages(ctx); err != nil || images != 0 {
		t.Fatalf("converted %d: %v", images, err)
	}
	if data, _ := blobs.dirBlobs.get(imageKey("shot")); !bytes.Equal(data, old) {
		t.Error("the original was not restored")
	}
	if typ, _ := s.imageType(ctx, "shot"); typ != "image/png" {
		t.Errorf("row is %s", typ)
	}
	if _, err := blobs.dirBlobs.get(originalKey(imageKey("shot"))); err == nil {
		t.Error("the copy aside was left behind")
	}
}

func TestAttachmentIsKeptAsWebP(t *testing.T) {
	needWebP(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "0-shot.png")
	if err := os.WriteFile(path, screenshot(t, 100, 50), 0o600); err != nil {
		t.Fatal(err)
	}
	f := FileRef{FileInfo: FileInfo{Name: "shot.png", Type: "image/png"}, Path: path}
	asWebP(context.Background(), &f)
	data, err := os.ReadFile(f.Path)
	if err != nil || f.Name != "shot.webp" || f.Type != "image/webp" || f.Size != int64(len(data)) || f.Path != filepath.Join(dir, "0-shot.webp") {
		t.Fatalf("got %+v: %v", f, err)
	}
	if w, h := webpSize(t, data); w != 100 || h != 50 {
		t.Errorf("%dx%d", w, h)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("the PNG was left beside it")
	}
}

func TestPictureThatTimesOutIsConvertedLater(t *testing.T) {
	needWebP(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	in := screenshot(t, 30, 20)
	out, converted, later := webpInTime(ctx, in)
	if converted || !later || !bytes.Equal(out, in) {
		t.Fatalf("converted %v later %v", converted, later)
	}
	if _, converted, later := webpInTime(context.Background(), []byte("GIF89a")); converted || later {
		t.Error("a GIF is never retried")
	}
	s := testStore(t)
	blobs := dirBlobs(t.TempDir())
	s.blobs = blobs
	s.update(context.Background(), "t1", func(t *Task) { t.Title = "T" }, nil, "")
	if _, err := s.writer.Exec("INSERT INTO task_images (id, task_id, label, kind, type, at) VALUES ('slow', 't1', 'x', 'fyi', 'image/png', '2026-11-08T00:00:00Z')"); err != nil {
		t.Fatal(err)
	}
	_ = blobs.put(imageKey("slow"), in, "image/png")
	if err := s.convertImage(context.Background(), "slow"); err != nil {
		t.Fatal(err)
	}
	if typ, _ := s.imageType(context.Background(), "slow"); typ != "image/webp" {
		t.Errorf("row is %s", typ)
	}
}

func TestAttachmentNamedWebPIsConverted(t *testing.T) {
	needWebP(t)
	path := filepath.Join(t.TempDir(), "0-shot.webp")
	if err := os.WriteFile(path, screenshot(t, 20, 10), 0o600); err != nil {
		t.Fatal(err)
	}
	f := FileRef{FileInfo: FileInfo{Name: "shot.webp", Type: "image/png"}, Path: path}
	asWebP(context.Background(), &f)
	if data, err := os.ReadFile(f.Path); err != nil || !isWebP(data) || f.Type != "image/webp" || f.Name != "shot.webp" {
		t.Fatalf("got %+v: %v", f, err)
	}
}

func TestTooLargeIsNeverRetried(t *testing.T) {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewGray(image.Rect(0, 0, 1, 1)))
	big := b.Bytes()
	big[16], big[17], big[18], big[19] = 0, 0, 0x20, 0x01 // width 8193
	big[20], big[21], big[22], big[23] = 0, 0, 0x20, 0x01 // height 8193
	if _, converted, later := webpInTime(context.Background(), big); converted || later {
		t.Errorf("converted %v later %v", converted, later)
	}
}
