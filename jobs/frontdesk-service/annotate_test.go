package frontdesk

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The arrow keeps clear of busy content: text-like noise fills the left of the screen, and the arrow's path covers none.
func TestAnnotateAvoidsContent(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 540, 600))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	for y := 100; y < 500; y += 3 {
		for x := 0; x < 200; x += 2 {
			img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 255})
		}
	}
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in.png"), filepath.Join(dir, "out.png")
	f, err := os.Create(in) //nolint:gosec // A test file.
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	edges := edgeMap(img)
	tip, tail, found := tailFor(edges, 540, 600, [4]float64{220, 250, 60, 40}, 52, 5)
	if !found || corridor(edges, tip, tail, 5) != 0 {
		t.Errorf("tip %v tail %v found %v: the arrow should cover no content", tip, tail, found)
	}
	if err := annotate([]string{in, out, "desktop", "220,250,60,40", "--point", "300,100"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.Open(out) //nolint:gosec // A test file.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = got.Close() }()
	res, err := png.Decode(got)
	if err != nil {
		t.Fatal(err)
	}
	accentSeen := false // along the box's left edge, inside its dark outline
	for x := 210; x < 226; x++ {
		r, g, b, _ := res.At(x, 280).RGBA()
		accentSeen = accentSeen || r>>8 > 240 && g>>8 < 80 && b>>8 > 100
	}
	if !accentSeen {
		t.Error("no accent colour on the box's left edge")
	}
	if err := annotate([]string{in, filepath.Join(dir, "x.jpg"), "desktop", "1,1,2,2"}); err == nil {
		t.Error("wrote a format other than PNG or WebP")
	}
}

// A transparent screenshot keeps its colours, --point alone works, and WebP output leaves files beside it alone.
func TestAnnotateEdges(t *testing.T) {
	dir := t.TempDir()
	img := image.NewNRGBA(image.Rect(0, 0, 600, 400))
	for i := 0; i < len(img.Pix); i += 4 {
		copy(img.Pix[i:], []byte{200, 100, 50, 0})
	}
	in := filepath.Join(dir, "in.png")
	f, err := os.Create(in) //nolint:gosec // A test file.
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	out := filepath.Join(dir, "out.png")
	if err := annotate([]string{in, out, "desktop", "--point", "300,100"}); err != nil {
		t.Fatal(err)
	}
	g, err := os.Open(out) //nolint:gosec // A test file.
	if err != nil {
		t.Fatal(err)
	}
	res, err := png.Decode(g)
	_ = g.Close()
	if err != nil {
		t.Fatal(err)
	}
	if r, gg, b, a := res.At(0, 0).RGBA(); r>>8 != 200 || gg>>8 != 100 || b>>8 != 50 || a>>8 != 255 {
		t.Errorf("corner %d,%d,%d,%d", r>>8, gg>>8, b>>8, a>>8)
	}
	keep := filepath.Join(dir, "x.webp.png")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("convert"); err == nil {
		if err := annotate([]string{in, filepath.Join(dir, "x.webp"), "phone", "10,10,50,50"}); err != nil {
			t.Fatal(err)
		}
	}
	if raw, err := os.ReadFile(keep); err != nil || string(raw) != "keep" {
		t.Errorf("a file beside the output changed: %q %v", raw, err)
	}
}
