package frontdesk

import (
	"context"
	"os"
	"os/exec"
	"testing"
)

func TestPluginAdmissionReleasesOnPanic(t *testing.T) {
	launch := func(context.Context, *exec.Cmd, *os.File, *os.File, int) error { panic("launcher") }
	func() {
		defer func() { _ = recover() }()
		_, _ = startAdmittedPlugin(t.Context(), exec.Command("true"), nil, nil, launch, 0)
	}()
	if held := len(pluginLaunchSlots); held != 0 {
		t.Fatalf("a panicking launch kept %d admission slots", held)
	}
}
