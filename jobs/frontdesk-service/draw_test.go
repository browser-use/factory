package frontdesk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/image/webp"
)

func needTool(t *testing.T, name string, args ...string) {
	t.Helper()
	if err := exec.Command(name, args...).Run(); err != nil { //nolint:gosec // The tests' own constants.
		t.Skipf("%s is not usable here: %v", name, err)
	}
}

func needSandbox(t *testing.T) {
	t.Helper()
	if _, err := runSandboxed(context.Background(), nil, "python3", "-I", "-c", "import matplotlib"); err != nil {
		t.Skipf("the chart sandbox is not usable here: %v", err)
	}
}

const plainSVG = `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 200 100">
<defs><linearGradient id="g"><stop offset="0" stop-color="#f84"/></linearGradient><path id="p" d="M0 0h10"/></defs>
<rect width="200" height="100" fill="url(#g)"/><use xlink:href="#p"/><use href="#p"/><text x="10" y="50">Roll out</text></svg>`

func TestCheckSVG(t *testing.T) {
	if err := checkSVG([]byte(plainSVG)); err != nil {
		t.Fatalf("a drawing linking only to itself: %v", err)
	}
	for name, svg := range map[string]string{
		"script":          `<svg><script>alert(1)</script></svg>`,
		"script, capital": `<svg><SCRIPT>alert(1)</SCRIPT></svg>`,
		"foreign object":  `<svg><foreignObject><div/></foreignObject></svg>`,
		"image":           `<svg><image href="#x"/></svg>`,
		"entity":          `<?xml version="1.0"?><!DOCTYPE svg [<!ENTITY x SYSTEM "file:///etc/passwd">]><svg>&x;</svg>`,
		"file link":       `<svg><use href="/etc/passwd#a"/></svg>`,
		"web link":        `<svg><use xlink:href='https://example.com/a.svg#a'/></svg>`,
		"css url":         `<svg><rect style="fill:url(https://example.com/x)"/></svg>`,
		"css url, quoted": `<svg><rect style='fill:url("file:///etc/passwd")'/></svg>`,
		"css import":      `<svg><style>@import "x.css";</style></svg>`,
		"stylesheet":      `<?xml-stylesheet href="x.css"?><svg/>`,
		"not svg":         `<html><body/></html>`,
		"char reference":  `<svg><rect style="fill:u&#114;l(https://example.com/x)"/></svg>`,
		"href reference":  `<svg><use h&#114;ef="x"/></svg>`,
		"css escape":      `<svg><rect style="fill:u\72 l(https://example.com/x)"/></svg>`,
		"style element":   `<svg><style>rect{fill:url(https://example.com/x)}</style></svg>`,
		"xml base":        `<svg xml:base="https://example.com/"><use href="#a"/></svg>`,
		"fe image":        `<svg><filter><feImage href="#a"/></filter></svg>`,
		"not well formed": `<svg><rect></svg>`,
		"style cdata":     `<svg><style>rect{fill:u<![CDATA[rl(https://example.com/x)]]>}</style></svg>`,
		"style comment":   `<svg><style>@imp<!-- -->ort "x.css";</style></svg>`,
		"style child":     `<svg><style><x/>@import url(x.css);</style></svg>`,
	} {
		if err := checkSVG([]byte(svg)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestImagePutDrawsSVG(t *testing.T) {
	needWebP(t)
	needTool(t, "rsvg-convert", "--version")
	needTool(t, "prlimit", "--version")
	blobs := dirBlobs(t.TempDir())
	path := filepath.Join(t.TempDir(), "diagram.svg")
	putTestFile(t, path, []byte(plainSVG))
	var out bytes.Buffer
	if err := runImagePut(context.Background(), blobs, []string{path}, &out); err != nil {
		t.Fatal(err)
	}
	id, _ := strings.CutPrefix(strings.TrimSpace(out.String()), imageLinkBase)
	data, err := blobs.get(prImageKey(id))
	if err != nil {
		t.Fatal(err)
	}
	img, err := webp.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("stored drawing is not a WebP: %v", err)
	}
	if w, h := img.Bounds().Dx(), img.Bounds().Dy(); w != 1600 || h != 800 {
		t.Errorf("drawn at %dx%d, want 1600x800", w, h)
	}

	named := filepath.Join(t.TempDir(), "shot.svg")
	putTestFile(t, named, pngBytes(t, color.RGBA{10, 200, 10, 255}))
	if err := runImagePut(context.Background(), blobs, []string{named}, &out); err != nil {
		t.Errorf("a PNG named .svg: %v", err)
	}

	bad := filepath.Join(t.TempDir(), "bad.svg")
	putTestFile(t, bad, []byte(`<svg><image href="file:///etc/passwd"/></svg>`))
	if err := runImagePut(context.Background(), blobs, []string{bad}, &out); !errors.Is(err, errUnsafeSVG) {
		t.Errorf("a drawing with an outside picture: %v", err)
	}
}

// TestChartArtifactLink checks that chart prints a link to the task's saved PNG.
func TestChartArtifactLink(t *testing.T) {
	env := deskFixture(t)
	client, out, _ := askWithServer(t, env.srv)
	script := filepath.Join(t.TempDir(), "chart.py")
	putTestFile(t, script, []byte("# test chart"))
	draw := func(context.Context, []byte, ...string) ([]byte, error) {
		return pngBytes(t, color.RGBA{10, 200, 10, 255}), nil
	}
	if err := client.chart(t.Context(), []string{"--task", "t1", script}, draw); err != nil {
		t.Fatal(err)
	}
	id, ok := strings.CutPrefix(strings.TrimSpace(out.String()), artifactLinkBase)
	if !ok || !taskImageID.MatchString(id) {
		t.Fatalf("bad chart link: %q", out)
	}
	var label string
	if err := env.cfg.store.db.QueryRow("SELECT label FROM task_images WHERE id = ? AND task_id = 't1'", id).Scan(&label); err != nil || label != "chart.png" {
		t.Fatalf("chart label: %q (%v)", label, err)
	}
}

// TestChartRunsInSandbox checks rendering, isolation and invalid chart output.
func TestChartRunsInSandbox(t *testing.T) {
	needSandbox(t)
	env := deskFixture(t)
	client, _, _ := askWithServer(t, env.srv)
	chart := func(ctx context.Context, path string) error {
		return client.chart(ctx, []string{"--task", "t1", path}, runSandboxed)
	}
	home, _ := os.UserHomeDir()
	script := filepath.Join(t.TempDir(), "errors.py")
	putTestFile(t, script, []byte(fmt.Sprintf(`import os, socket
import matplotlib.pyplot as plt
assert not os.path.exists(%q), "the home folder is visible"
assert not os.environ.get("SECRET"), "the environment leaked"
import errno
# a namespace of its own with no routes: nothing but loopback can be reached
assert open("/proc/net/route").read().count("\n") == 1, open("/proc/net/route").read()
assert all(line.split()[-1] == "lo" for line in open("/proc/net/ipv6_route")), open("/proc/net/ipv6_route").read()
try:
    socket.create_connection(("1.1.1.1", 80), 2)
    raise SystemExit("the network is reachable")
except OSError as e:
    assert e.errno == errno.ENETUNREACH, e
plt.plot([1, 2, 3], [4, 1, 5])
plt.savefig("chart.png")
`, home)))
	t.Setenv("SECRET", "x")
	if err := chart(t.Context(), script); err != nil {
		t.Fatal(err)
	}

	noisy := filepath.Join(t.TempDir(), "noisy.py")
	putTestFile(t, noisy, []byte("import sys\nsys.stderr.write('x' * (8 << 20))\nraise SystemExit(1)\n"))
	if err := chart(t.Context(), noisy); err == nil || len(err.Error()) > 4096 {
		t.Errorf("a script that prints 8 MiB: %d bytes of error", len(fmt.Sprint(err)))
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := chart(cancelled, script); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled chart: %v", err)
	}

	none := filepath.Join(t.TempDir(), "none.py")
	putTestFile(t, none, []byte("print('no chart')\n"))
	if err := chart(t.Context(), none); err == nil || !strings.Contains(err.Error(), "saved no chart.png") {
		t.Errorf("a script that saves nothing: %v", err)
	}
	link := filepath.Join(t.TempDir(), "link.py")
	putTestFile(t, link, []byte("import os\nos.symlink('/etc/hostname', 'chart.png')\n"))
	if err := chart(t.Context(), link); err == nil || !strings.Contains(err.Error(), "saved no chart.png") {
		t.Errorf("a chart.png link: %v", err)
	}
	pipe := filepath.Join(t.TempDir(), "pipe.py")
	putTestFile(t, pipe, []byte("import os\nos.mkfifo('chart.png')\n"))
	if err := chart(t.Context(), pipe); err == nil || !strings.Contains(err.Error(), "saved no chart.png") {
		t.Errorf("a chart.png pipe: %v", err)
	}
	for name, py := range map[string]string{
		"a full /tmp":       "open('/tmp/big', 'wb').write(b'x' * (300 << 20))\n",
		"a write to /":      "open('/x', 'w').write('x')\n",
		"a big chart.png":   "open('chart.png', 'wb').write(b'x' * (20 << 20))\n",
		"too many children": "import os, time\nfor _ in range(100):\n    if os.fork() == 0:\n        time.sleep(5); os._exit(0)\n",
	} {
		f := filepath.Join(t.TempDir(), "limit.py")
		putTestFile(t, f, []byte(py))
		if err := chart(t.Context(), f); err == nil || strings.Contains(err.Error(), "is not a PNG") {
			t.Errorf("%s: %v", name, err)
		}
	}
	fails := filepath.Join(t.TempDir(), "fails.py")
	putTestFile(t, fails, []byte("raise SystemExit('broken')\n"))
	if err := chart(t.Context(), fails); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("a failing script: %v", err)
	}
}
