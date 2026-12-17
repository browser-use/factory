package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The public command validates its open composition and lists only open plugin commands.
func TestPublicCommandIsOpenComposition(t *testing.T) {
	if os.Getenv("PUBLIC_COMMAND_CHILD") == "1" {
		os.Args = []string{"frontdesk-service", "help"}
		main()
		return
	}
	home := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "/proc/self/exe", "-test.run=^TestPublicCommandIsOpenComposition$")
	cmd.Env = append(cmd.Environ(), "PUBLIC_COMMAND_CHILD=1", "HOME="+home, "FRONTDESK_FACTORY_CONFIG="+filepath.Join(home, "factory.toml"))
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 || !strings.HasPrefix(string(out), "usage: frontdesk-service") {
		t.Fatalf("help: %v; output: %s", err, out)
	}
	words := strings.Fields(string(out))
	for _, open := range []string{"slack", "tokens", "vm-facts", "alert", "release", "config"} {
		if !slices.Contains(words, open) {
			t.Errorf("open command %q missing from %s", open, out)
		}
	}
	for _, bu := range []string{"bot-signin", "delegate", "codex-ask", "reply-clock", "customer-notify", "release-switch", "lane", "promote"} {
		if slices.Contains(words, bu) {
			t.Errorf("software factory command %q listed by the public command: %s", bu, out)
		}
	}
}
