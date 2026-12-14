package frontdesk

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg" // inputs may be JPEG
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // screenshots are WebP
)

// annotate draws one rounded accent box around each box and one thick arrow to the biggest box (or to point), placed
// where it covers the least content, the same on-screen size in every frame: a unit is one screen pixel in the
// standard frames (680 px phone height, 540 px desktop width). It replaced jobs/annotate/annotate (Python, Pillow):
// the arrow's placement is computed exactly as there.
//
//	frontdesk-service annotate in.webp out.webp phone|desktop x,y,w,h [more boxes] [--point x,y]
func annotate(args []string) error {
	var point []float64
	for i := 0; i < len(args); i++ {
		if args[i] == "--point" && i+1 < len(args) {
			p, err := floats(args[i+1], 2)
			if err != nil {
				return err
			}
			point = p
			args = append(args[:i:i], args[i+2:]...)
			break
		}
	}
	if len(args) < 3 || len(args) == 3 && point == nil { // any frame but desktop is phone, as in the Python
		return errors.New("usage: frontdesk-service annotate in out phone|desktop x,y,w,h [more boxes] [--point x,y]")
	}
	var boxes [][]float64
	for _, a := range args[3:] { // none with --point only
		b, err := floats(a, 4)
		if err != nil {
			return err
		}
		boxes = append(boxes, b)
	}
	return drawAnnotation(args[0], args[1], boxes, point, args[2])
}

func floats(s string, n int) ([]float64, error) {
	parts := strings.Split(s, ",")
	if len(parts) != n {
		return nil, fmt.Errorf("%q: want %d numbers", s, n)
	}
	out := make([]float64, n)
	for i, p := range parts {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return nil, err
		}
		out[i] = f
	}
	return out, nil
}

var (
	accent = color.NRGBA{255, 45, 120, 255}
	dark   = color.NRGBA{10, 10, 12, 235}
)

const ss = 3 // supersampling of the overlay

type pt struct{ x, y float64 }

func drawAnnotation(in, out string, boxes [][]float64, point []float64, frame string) error {
	f, err := os.Open(in) //nolint:gosec // The screenshot the operator named.
	if err != nil {
		return err
	}
	src, _, err := image.Decode(f)
	_ = f.Close()
	if err != nil {
		return err
	}
	b := src.Bounds()
	img := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	if n, isNRGBA := src.(*image.NRGBA); isNRGBA { // straight colours, so a transparent pixel keeps its colour as in Pillow
		for y := range b.Dy() {
			copy(img.Pix[y*img.Stride:y*img.Stride+4*b.Dx()], n.Pix[(y+b.Min.Y-n.Rect.Min.Y)*n.Stride+4*(b.Min.X-n.Rect.Min.X):])
		}
	} else {
		draw.Draw(img, img.Bounds(), src, b.Min, draw.Src)
	}
	W, H := img.Bounds().Dx(), img.Bounds().Dy()
	u := float64(H) / 680
	if frame == "desktop" {
		u = float64(W) / 540
	}
	st, ol, rad, pad, length, aw := 3*u, 1*u, 7*u, 3*u, 52*u, 5*u
	var targets [][4]float64
	for _, bx := range boxes {
		targets = append(targets, [4]float64{bx[0] - pad, bx[1] - pad, bx[2] + 2*pad, bx[3] + 2*pad})
	}
	edges := edgeMap(img)
	var tip, tail pt
	var found bool
	if point != nil {
		tip, tail, found = tailFor(edges, W, H, [4]float64{point[0], point[1], 0, 0}, length, aw)
	} else {
		if len(targets) == 0 {
			return errors.New("no box and no point")
		}
		big := targets[0]
		for _, t := range targets[1:] {
			if t[2]*t[3] > big[2]*big[3] {
				big = t
			}
		}
		tip, tail, found = tailFor(edges, W, H, big, length, aw)
	}
	if !found {
		return errors.New("no room for the arrow")
	}
	if os.Getenv("ANNOTATE_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "tip %.6f,%.6f tail %.6f,%.6f\n", tip.x, tip.y, tail.x, tail.y)
	}
	ov := image.NewNRGBA(image.Rect(0, 0, W*ss, H*ss))
	for _, t := range targets {
		roundedOutline(ov, t, ol, rad, st+2*ol, dark)
	}
	for _, t := range targets {
		roundedOutline(ov, t, 0, rad, st, accent)
	}
	s := func(p pt) pt { return pt{p.x * ss, p.y * ss} }
	arrow(ov, s(tip), s(tail), (aw+2*ol)*ss, dark)
	arrow(ov, s(tip), s(tail), aw*ss, accent)
	small := image.NewRGBA(image.Rect(0, 0, W, H))
	lanczos.Scale(small, small.Bounds(), ov, ov.Bounds(), xdraw.Src, nil)
	return save(composite(img, small), out)
}

// lanczos is Pillow's LANCZOS resampling filter (a = 3).
var lanczos = &xdraw.Kernel{Support: 3, At: func(t float64) float64 {
	if t == 0 {
		return 1
	}
	if t >= 3 || t <= -3 {
		return 0
	}
	return 3 * math.Sin(math.Pi*t) * math.Sin(math.Pi*t/3) / (math.Pi * math.Pi * t * t)
}}

// composite is Pillow's alpha_composite of the overlay onto the screenshot followed by convert("RGB"): where the
// overlay is transparent the screenshot's colour is kept whatever its alpha, and the result is opaque.
func composite(img *image.NRGBA, overlay *image.RGBA) *image.NRGBA {
	out := image.NewNRGBA(img.Bounds())
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			dst := img.NRGBAAt(x, y)
			src := color.NRGBAModel.Convert(overlay.RGBAAt(x, y)).(color.NRGBA)
			if src.A == 0 {
				dst.A = 255
				out.SetNRGBA(x, y, dst)
				continue
			}
			const precision = 7
			div255 := func(a uint32) uint32 { return ((a >> 8) + a) >> 8 }
			blend := uint32(dst.A) * (255 - uint32(src.A))
			outa255 := uint32(src.A)*255 + blend
			coef1 := uint32(src.A) * 255 * 255 * (1 << precision) / outa255
			coef2 := 255*(1<<precision) - coef1
			mix := func(s, d uint8) uint8 {
				return uint8(div255(uint32(s)*coef1+uint32(d)*coef2+(0x80<<precision)) >> precision)
			}
			out.SetNRGBA(x, y, color.NRGBA{mix(src.R, dst.R), mix(src.G, dst.G), mix(src.B, dst.B), 255})
		}
	}
	return out
}

// roundedOutline is Pillow's rounded_rectangle outline at the overlay scale: box grown by e, radius rad+e, width wd.
func roundedOutline(ov *image.NRGBA, box [4]float64, e, rad, wd float64, c color.NRGBA) {
	x0, y0, x1, y1 := (box[0]-e)*ss, (box[1]-e)*ss, (box[0]+box[2]+e)*ss, (box[1]+box[3]+e)*ss
	r, w := (rad+e)*ss, math.Floor(wd*ss)
	inside := func(x, y, x0, y0, x1, y1, r float64) bool {
		if x < x0 || x > x1 || y < y0 || y > y1 {
			return false
		}
		cx, cy := math.Max(x0+r, math.Min(x, x1-r)), math.Max(y0+r, math.Min(y, y1-r))
		return (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r
	}
	fill(ov, x0, y0, x1, y1, c, func(x, y float64) bool {
		return inside(x, y, x0, y0, x1, y1, r) && !inside(x, y, x0+w, y0+w, x1-w, y1-w, math.Max(0, r-w))
	})
}

// arrow is a line from tail to the head's base, a round tail end and a triangular head, as the Python drew it.
func arrow(ov *image.NRGBA, tip, tail pt, w float64, c color.NRGBA) {
	ang := math.Atan2(tip.y-tail.y, tip.x-tail.x)
	hl, hw := w*2.8, w*1.9
	base := pt{tip.x - hl*math.Cos(ang), tip.y - hl*math.Sin(ang)}
	lw := math.Floor(w) / 2
	nx, ny := -math.Sin(ang)*lw, math.Cos(ang)*lw
	polygon(ov, []pt{{tail.x + nx, tail.y + ny}, {base.x + nx, base.y + ny}, {base.x - nx, base.y - ny}, {tail.x - nx, tail.y - ny}}, c)
	r := w / 2
	fill(ov, tail.x-r, tail.y-r, tail.x+r, tail.y+r, c, func(x, y float64) bool { return (x-tail.x)*(x-tail.x)+(y-tail.y)*(y-tail.y) <= r*r })
	p := func(a, l float64) pt { return pt{base.x + l*math.Cos(a), base.y + l*math.Sin(a)} }
	polygon(ov, []pt{tip, p(ang+math.Pi/2, hw), p(ang-math.Pi/2, hw)}, c)
}

func polygon(ov *image.NRGBA, ps []pt, c color.NRGBA) {
	x0, y0, x1, y1 := ps[0].x, ps[0].y, ps[0].x, ps[0].y
	for _, p := range ps {
		x0, y0, x1, y1 = math.Min(x0, p.x), math.Min(y0, p.y), math.Max(x1, p.x), math.Max(y1, p.y)
	}
	fill(ov, x0, y0, x1, y1, c, func(x, y float64) bool {
		in := false
		for i, j := 0, len(ps)-1; i < len(ps); j, i = i, i+1 {
			if (ps[i].y > y) != (ps[j].y > y) && x < (ps[j].x-ps[i].x)*(y-ps[i].y)/(ps[j].y-ps[i].y)+ps[i].x {
				in = !in
			}
		}
		return in
	})
}

// fill sets every overlay pixel in the bounds whose centre is in the shape, without blending, as Pillow's draw does.
func fill(ov *image.NRGBA, x0, y0, x1, y1 float64, c color.NRGBA, in func(x, y float64) bool) {
	r := ov.Bounds()
	for y := max(r.Min.Y, int(math.Floor(y0))); y <= min(r.Max.Y-1, int(math.Ceil(y1))); y++ {
		for x := max(r.Min.X, int(math.Floor(x0))); x <= min(r.Max.X-1, int(math.Ceil(x1))); x++ {
			if in(float64(x)+0.5, float64(y)+0.5) {
				ov.SetNRGBA(x, y, c)
			}
		}
	}
}

// edgeMap is Pillow's gray.filter(FIND_EDGES).filter(MaxFilter(5)) of the screenshot, which the arrow avoids.
func edgeMap(img *image.NRGBA) *image.Gray {
	W, H := img.Bounds().Dx(), img.Bounds().Dy()
	gray := image.NewGray(image.Rect(0, 0, W, H))
	for y := range H {
		for x := range W {
			c := img.NRGBAAt(x, y)
			gray.Pix[y*W+x] = uint8((uint32(c.R)*19595 + uint32(c.G)*38470 + uint32(c.B)*7471 + 0x8000) >> 16) // Pillow's L
		}
	}
	edges := image.NewGray(image.Rect(0, 0, W, H))
	copy(edges.Pix, gray.Pix) // Pillow leaves the border rows and columns unfiltered
	for y := 1; y < H-1; y++ {
		for x := 1; x < W-1; x++ {
			sum := 8 * int(gray.Pix[y*W+x])
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					if dx != 0 || dy != 0 {
						sum -= int(gray.Pix[(y+dy)*W+x+dx])
					}
				}
			}
			edges.Pix[y*W+x] = uint8(min(255, max(0, sum)))
		}
	}
	// MaxFilter(5) over an image expanded by 2 pixels with its edge pixels copied
	at := func(x, y int) uint8 { return edges.Pix[min(H-1, max(0, y))*W+min(W-1, max(0, x))] }
	rows := image.NewGray(image.Rect(0, 0, W, H))
	for y := range H {
		for x := range W {
			m := uint8(0)
			for dx := -2; dx <= 2; dx++ {
				m = max(m, at(x+dx, y))
			}
			rows.Pix[y*W+x] = m
		}
	}
	out := image.NewGray(image.Rect(0, 0, W, H))
	for y := range H {
		for x := range W {
			m := uint8(0)
			for dy := -2; dy <= 2; dy++ {
				m = max(m, rows.Pix[min(H-1, max(0, y+dy))*W+x])
			}
			out.Pix[y*W+x] = m
		}
	}
	return out
}

// corridor is the mean edge strength along the arrow's own path, so only what it would really cover counts.
func corridor(edges *image.Gray, tip, tail pt, w float64) float64 {
	W, H := edges.Bounds().Dx(), edges.Bounds().Dy()
	n := int(math.Max(8, math.Hypot(tail.x-tip.x, tail.y-tip.y)/4))
	px, py := -(tail.y - tip.y), tail.x-tip.x
	l := math.Hypot(px, py)
	if l == 0 {
		l = 1
	}
	px, py = px/l, py/l
	t, c := 0, 0
	for i := 0; i <= n; i++ {
		for _, o := range []float64{-w, 0, w} {
			x := tip.x + (tail.x-tip.x)*float64(i)/float64(n) + px*o
			y := tip.y + (tail.y-tip.y)*float64(i)/float64(n) + py*o
			if 0 <= x && x < float64(W) && 0 <= y && y < float64(H) {
				t += int(edges.Pix[int(y)*W+int(x)])
				c++
			}
		}
	}
	return float64(t) / float64(max(c, 1))
}

// tailFor tries anchors along every side and several angles and lengths, and keeps the path that covers the least.
func tailFor(edges *image.Gray, width, height int, box [4]float64, length, aw float64) (pt, pt, bool) {
	x, y, w, h := box[0], box[1], box[2], box[3]
	m := aw * 1.2
	type anchor struct{ ax, ay, dx, dy float64 }
	var anchors []anchor
	if w == 0 && h == 0 {
		for _, d := range [][2]float64{{1, 1}, {-1, 1}, {1, -1}, {-1, -1}, {1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
			anchors = append(anchors, anchor{x, y, d[0], d[1]})
		}
	} else {
		for _, f := range []float64{.5, .2, .8, .05, .95} {
			for _, dx := range []float64{-1, 0, 1} {
				anchors = append(anchors, anchor{x + w*f, y, dx, -1}, anchor{x + w*f, y + h, dx, 1})
			}
			for _, dy := range []float64{-1, 0, 1} {
				anchors = append(anchors, anchor{x, y + h*f, -1, dy}, anchor{x + w, y + h*f, 1, dy})
			}
		}
	}
	best, found := math.Inf(1), false
	var bestTip, bestTail pt
	for _, a := range anchors {
		n := math.Hypot(a.dx, a.dy)
		ux, uy := a.dx/n, a.dy/n
		tip := pt{a.ax + ux*m, a.ay + uy*m}
		for _, lp := range [][2]float64{{length, 0}, {length * .75, 3}, {length * .6, 6}} {
			tail := pt{tip.x + ux*lp[0], tip.y + uy*lp[0]}
			if !(m < tail.x && tail.x < float64(width)-m && m < tail.y && tail.y < float64(height)-m) {
				continue
			}
			if sc := corridor(edges, tip, tail, aw) + lp[1]; !found || sc < best {
				best, bestTip, bestTail, found = sc, tip, tail, true
			}
		}
	}
	return bestTip, bestTail, found
}

// save writes PNG, or WebP through ImageMagick as the factory's other conversions do.
func save(img image.Image, out string) error {
	ext := strings.ToLower(filepath.Ext(out))
	var f *os.File
	var err error
	switch ext {
	case ".png":
		f, err = os.Create(out) //nolint:gosec // The output the operator named.
	case ".webp": // a PNG of its own beside the output, for ImageMagick
		f, err = os.CreateTemp(filepath.Dir(out), ".annotate-*.png")
	default:
		return fmt.Errorf("%s: write .webp or .png", out)
	}
	if err != nil {
		return err
	}
	target := f.Name()
	err = errors.Join(png.Encode(f, img), f.Close())
	if err != nil || ext != ".webp" {
		return err
	}
	defer func() { _ = os.Remove(target) }()
	if msg, err := exec.CommandContext(context.Background(), "convert", target, "-quality", "80", out).CombinedOutput(); err != nil { //nolint:gosec // Paths the operator named.
		return fmt.Errorf("convert: %w: %s", err, msg)
	}
	return nil
}
