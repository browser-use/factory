package frontdesk

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/slack"
)

func TestFactorySwitch(t *testing.T) {
	for _, test := range []struct{ name, text, problem string }{
		{name: "absent"},
		{name: "empty", text: "# empty\n"},
		{name: "off", text: "[plugins.\"plugins/slack\"]\nmode = 'in-process' # off\n[plugins.\"plugins/github\"]"},
		{name: "process", text: "[plugins.\"plugins/slack\"]\nmode = \"process\"\n"},
		{name: "malformed", text: "[plugins.\"plugins/slack']\nmode = \"process\"\n", problem: "expected"},
		{name: "unknown", text: "[plugins.\"bu/nope\"]\nmode = \"process\"\n", problem: "unknown plugin"},
		{name: "unsupported", text: "[plugins.\"plugins/github\"]\nmode = \"process\"\n", problem: "unsupported"},
		{name: "duplicate", text: "[plugins.\"plugins/slack\"]\nmode = \"process\"\nmode = \"in-process\"\n", problem: "expected"},
	} {
		t.Run(test.name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, "factory.toml")
			t.Setenv("FRONTDESK_FACTORY_CONFIG", path)
			if test.name != "absent" {
				if err := os.WriteFile(path, []byte(test.text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			modes, err := loadFactoryModes(DefaultPlugins(), factoryConfigPath(home))
			if test.problem != "" {
				if err == nil || !strings.Contains(err.Error(), path+":") || !strings.Contains(err.Error(), test.problem) {
					t.Fatalf("expected %s mentioning config, got %v", test.problem, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if (modes[slack.ID] == "process") != (test.name == "process") {
				t.Fatalf("unexpected modes: %v", modes)
			}
			plugins := servicePlugins(DefaultPlugins(), home, filepath.Join(home, "tasks.db"), nil)
			want := builtinPlugins(DefaultPlugins(), home, "").pluginRegistry
			for index, binding := range plugins.pluginRegistry {
				if !reflect.DeepEqual(binding.descriptor, want[index].descriptor) {
					t.Fatalf("changed descriptor %d: %+v", index, binding.descriptor)
				}
			}
		})
	}
}
