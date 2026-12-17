package frontdesk

import (
	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/release"
)

// releaseCommands runs factory.config's deploy, watch and rollback hooks (plugins/release).
func releaseCommands(home string) pluginBinding {
	return pluginBinding{descriptor: release.Plugin(), command: func(_ string, args []string, emit func(factory.CommandOutput) (int, error)) int {
		return release.Command(home, args, emit)
	}}
}
