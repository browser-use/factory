package frontdesk

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

func TestHomePlugins(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	a := Registration{descriptor: factory.Plugin{Name: "test/a"}}
	b := Registration{descriptor: factory.Plugin{Name: "test/b"}}
	for _, registrations := range [][]Registration{{a}, {a}, {a, b}, {b, a}} {
		if err := checkHomePlugins(ctx, home, registrations); err != nil {
			t.Fatalf("compatible composition: %v", err)
		}
	}
	if err := checkHomePlugins(ctx, home, []Registration{a}); err == nil || !strings.Contains(err.Error(), "test/b") {
		t.Fatalf("missing plugin: %v", err)
	}
}

func TestServeRejectsMissingHomePlugins(t *testing.T) {
	if os.Getenv("FRONTDESK_HOME_PLUGINS_CHILD") == "1" {
		os.Args = []string{"frontdesk-service", "serve"}
		MainComposition(OpenComposition())
		return
	}
	home := t.TempDir()
	registrations := append(DefaultPlugins(), Registration{descriptor: factory.Plugin{Name: "test/previous-plugin"}})
	if err := checkHomePlugins(t.Context(), home, registrations); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "/proc/self/exe", "-test.run=^TestServeRejectsMissingHomePlugins$")
	cmd.Env = append(cmd.Environ(), "HOME="+home, "FRONTDESK_HOME_PLUGINS_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "previously registered plugins missing: test/previous-plugin") {
		t.Fatalf("serve should refuse missing plugin: %v; output: %s", err, out)
	}
}
