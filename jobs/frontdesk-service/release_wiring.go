package frontdesk

import (
	"os"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/release"
)

// releaseCommands runs factory.config's deploy, watch and rollback hooks (plugins/release), and
// config, which sets the file up and checks its connections.
func releaseCommands(home string) pluginBinding {
	return pluginBinding{descriptor: release.Plugin(), command: func(name string, args []string, emit func(factory.CommandOutput) (int, error)) int {
		if name == "config" {
			return configCommand(home, args, os.Stdin, emitWriter{emit, false}, emitWriter{emit, true})
		}
		return release.Command(home, args, emit)
	}}
}

// emitWriter writes a command's stdout or stderr through emit.
type emitWriter struct {
	emit   func(factory.CommandOutput) (int, error)
	stderr bool
}

func (w emitWriter) Write(b []byte) (int, error) {
	if w.stderr {
		return w.emit(factory.CommandOutput{Stderr: b})
	}
	return w.emit(factory.CommandOutput{Stdout: b})
}
