package frontdesk

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// SVG drawings and matplotlib scripts become pictures in a sandbox with no network, home folder or secrets, and
// limits on memory, processes, time and output.

// drawWait bounds drawing one SVG or running one chart script.
const drawWait = 60 * time.Second

// maxDrawOut bounds the picture a drawing or a chart script hands back.
const maxDrawOut = 16 << 20

// svgWidth is the width an SVG is drawn at: sharp on a phone at 3x and in the web chat's column.
const svgWidth = "1600"

// maxScript bounds a chart script's size.
const maxScript = 64 << 10

var errUnsafeSVG = errors.New("the drawing reaches outside itself")

// svgRefs finds CSS url(...) in a decoded attribute value or style text.
var svgRefs = regexp.MustCompile(`(?i)url\(\s*["']?\s*([^"')\s]*)`)

// svgRefused are the elements that load or run something beyond the drawing.
var svgRefused = map[string]bool{"script": true, "foreignobject": true, "image": true, "iframe": true, "object": true,
	"embed": true, "audio": true, "video": true, "feimage": true}

// checkSVG refuses a drawing that could load anything beyond itself. It reads the drawing as XML, so character
// references are decoded before anything is checked, and a style element's text is checked whole: no DOCTYPE or
// entities, no processing instruction but the XML declaration, none of svgRefused, no CSS escapes or @import, nothing
// but text inside a style, and every href and url() points at an element of the drawing (#id). rsvg-convert, reading
// the drawing from stdin with no base, also loads nothing outside it; this check keeps that true if that ever changes.
func checkSVG(data []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	refuse := func(what string) error { return fmt.Errorf("%w: it has %s", errUnsafeSVG, what) }
	checkText := func(text string) error {
		if strings.Contains(strings.ToLower(text), "@import") || strings.Contains(text, `\`) {
			return refuse("a CSS import or escape")
		}
		for _, m := range svgRefs.FindAllStringSubmatch(text, -1) {
			if !strings.HasPrefix(m[1], "#") {
				return fmt.Errorf("%w: it links to %q", errUnsafeSVG, m[1])
			}
		}
		return nil
	}
	sawSVG := false
	var style *strings.Builder // the open style element's text, checked whole at its end
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("not a well-formed SVG drawing: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if style != nil {
				return refuse("an element inside a style")
			}
			name := strings.ToLower(t.Name.Local)
			if svgRefused[name] {
				return refuse("<" + t.Name.Local + ">")
			}
			sawSVG = sawSVG || name == "svg"
			if name == "style" {
				style = &strings.Builder{}
			}
			for _, at := range t.Attr {
				switch strings.ToLower(at.Name.Local) {
				case "href":
					if !strings.HasPrefix(strings.TrimSpace(at.Value), "#") {
						return fmt.Errorf("%w: it links to %q", errUnsafeSVG, at.Value)
					}
				case "base":
					return refuse("xml:base")
				}
				if err := checkText(at.Value); err != nil {
					return err
				}
			}
		case xml.EndElement:
			if style != nil {
				if err := checkText(style.String()); err != nil {
					return err
				}
				style = nil
			}
		case xml.CharData:
			if style != nil {
				style.Write(t)
			}
		case xml.Comment:
			if style != nil {
				return refuse("a comment inside a style")
			}
		case xml.Directive:
			return refuse("a DOCTYPE or entity")
		case xml.ProcInst:
			if t.Target != "xml" {
				return refuse("<?" + t.Target + "?>")
			}
		}
	}
	if !sawSVG {
		return errors.New("not an SVG drawing")
	}
	return nil
}

// pngOfSVG draws a checked SVG as a PNG svgWidth pixels wide on white, with rsvg-convert in the sandbox.
func pngOfSVG(ctx context.Context, data []byte) ([]byte, error) {
	if err := checkSVG(data); err != nil {
		return nil, err
	}
	out, err := runSandboxed(ctx, data, "rsvg-convert", "--format=png", "--width="+svgWidth, "--keep-aspect-ratio",
		"--background-color=white")
	if err != nil {
		return nil, fmt.Errorf("rsvg-convert: %w", err)
	}
	return out, nil
}

// chartRun runs the script from stdin with its output on stderr, then hands back chart.png if it is a plain file.
const chartRun = `/usr/bin/python3 -I - >&2 || exit 1
[ -f chart.png ] && [ ! -L chart.png ] || { echo "saved no chart.png" >&2; exit 3; }
cat chart.png`

// chart runs a matplotlib script in the sandbox and stores the chart.png it saves, printing its link.
func (a *asker) chart(ctx context.Context, args []string, draw func(context.Context, []byte, ...string) ([]byte, error)) error {
	flags := flag.NewFlagSet("chart", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	task := flags.String("task", "", "task id")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*task) == "" || flags.NArg() != 1 {
		return errors.New("usage: frontdesk-service chart --task <id> <script.py> (the script saves chart.png; prints the file link)")
	}
	path := flags.Arg(0)
	script, err := readMediaInput(path, maxScript)
	if err != nil {
		return err
	}
	if len(script) > maxScript {
		return fmt.Errorf("%s is over %d KiB", path, maxScript>>10)
	}
	png, err := draw(ctx, script, "sh", "-c", chartRun)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if http.DetectContentType(png) != "image/png" {
		return errors.New("chart.png is not a PNG")
	}
	return a.putArtifact(ctx, *task, "chart.png", "", "image/png", png)
}

// sandboxBinds are bubblewrap's view of the system: its programs and libraries read-only, and from /etc only the
// library links numpy loads, fonts and matplotlib's settings. The root, /tmp, /work and /dev/shm are small in-memory
// folders, and the root is made read-only once the rest is mounted.
var sandboxBinds = []string{
	"--ro-bind", "/usr", "/usr", "--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64", "--symlink", "usr/bin", "/bin",
	"--ro-bind-try", "/etc/alternatives", "/etc/alternatives", "--ro-bind-try", "/etc/fonts", "/etc/fonts",
	"--ro-bind-try", "/etc/matplotlibrc", "/etc/matplotlibrc",
	"--proc", "/proc", "--dev", "/dev", "--size", "1048576", "--tmpfs", "/dev/shm",
	"--size", "268435456", "--tmpfs", "/tmp", "--size", "268435456", "--tmpfs", "/work", "--chdir", "/work",
	"--remount-ro", "/",
}

// runSandboxed runs a command with bubblewrap inside its own systemd scope, feeding it stdin and returning its stdout:
// no network, other processes, user namespaces, home folder, environment or secrets; at most 1 GiB of memory (its
// in-memory folders included), 64 processes and one CPU in all, 30 s of CPU each, drawWait in time and maxDrawOut of
// output.
func runSandboxed(parent context.Context, stdin []byte, command ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, drawWait)
	defer cancel()
	args := []string{"--user", "--scope", "--quiet", "--collect",
		"-p", "MemoryMax=1G", "-p", "MemorySwapMax=0", "-p", "TasksMax=64", "-p", "CPUQuota=100%", "--", "bwrap"}
	args = append(args, sandboxBinds...)
	args = append(args, "--unshare-all", "--unshare-user", "--disable-userns", "--die-with-parent", "--new-session",
		"--clearenv", "--setenv", "HOME", "/work", "--setenv", "MPLBACKEND", "Agg", "--setenv", "MPLCONFIGDIR", "/tmp",
		"--", "prlimit", "--cpu=30", "--")
	cmd := exec.CommandContext(ctx, "systemd-run", append(args, command...)...) //nolint:gosec // The sandbox arguments are constants; the command is one of this file's own.
	// systemd-run reaches the user's service manager through its runtime folder, which a session may not have set
	cmd.Env = append(os.Environ(), "XDG_RUNTIME_DIR=/run/user/"+strconv.Itoa(os.Getuid()))
	cmd.Stdin = bytes.NewReader(stdin)
	var out cappedOutput
	var msg cappedBuffer
	cmd.Stdout, cmd.Stderr = &out, &msg
	err := cmd.Run()
	switch {
	case parent.Err() != nil:
		return nil, parent.Err()
	case ctx.Err() != nil:
		return nil, fmt.Errorf("stopped after %s: %w", drawWait, ctx.Err())
	case out.over:
		return nil, fmt.Errorf("its picture is over %d MiB", maxDrawOut>>20)
	case err != nil && strings.TrimSpace(msg.String()) == "":
		return nil, fmt.Errorf("%w (over its CPU or memory limit?)", err)
	case err != nil:
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(msg.String()))
	}
	return out.buf.Bytes(), nil
}

// cappedOutput keeps up to maxDrawOut bytes and notes when more came. It holds its buffer rather than embedding it, so
// io.Copy can't reach the buffer's own ReadFrom past the cap.
type cappedOutput struct {
	buf  bytes.Buffer
	over bool
}

func (c *cappedOutput) Write(p []byte) (int, error) {
	if c.buf.Len()+len(p) > maxDrawOut {
		c.over = true
		return 0, errors.New("output over its limit")
	}
	return c.buf.Write(p)
}
