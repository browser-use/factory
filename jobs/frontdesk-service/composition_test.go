package frontdesk

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

func TestOpenComposition(t *testing.T) {
	if err := ValidateComposition(OpenComposition()); err != nil {
		t.Fatal(err)
	}
	for i := range OpenComposition().Registrations {
		c := OpenComposition()
		c.Registrations = append(c.Registrations[:i], c.Registrations[i+1:]...)
		if ValidateComposition(c) == nil {
			t.Fatalf("missing entry %d accepted", i)
		}
	}
	for name, mutate := range map[string]func(*Composition){
		"empty":     func(c *Composition) { c.Manifest = nil; c.Registrations = nil },
		"swap":      func(c *Composition) { c.Registrations[0], c.Registrations[1] = c.Registrations[1], c.Registrations[0] },
		"duplicate": func(c *Composition) { c.Registrations[1] = c.Registrations[0] },
		"duplicate IDs": func(c *Composition) {
			c.Registrations[1] = c.Registrations[0]
			c.Manifest[1] = c.Manifest[0]
		},
		"extra":          func(c *Composition) { c.Registrations = append(c.Registrations, c.Registrations[0]) },
		"descriptor":     func(c *Composition) { c.Registrations[0].descriptor.Version = "2" },
		"policy":         func(c *Composition) { c.Registrations[0].policy = ProcessPolicy{} },
		"profiles":       func(c *Composition) { c.Registrations[0].worker = &workerRegistration{} },
		"empty profiles": func(c *Composition) { c.Manifest[1].WorkerProfiles = []string{} },
		"binding": func(c *Composition) {
			c.Registrations[0].construct = func(*registrationContext) pluginBinding { return pluginBinding{} }
		},
		"duplicate command": func(c *Composition) {
			c.Registrations[1].descriptor.Commands = []string{"slack"}
			c.Manifest[1].Descriptor.Commands = []string{"slack"}
		},
		"invalid route": func(c *Composition) {
			c.Registrations[1].descriptor.Routes = []string{"["}
			c.Manifest[1].Descriptor.Routes = []string{"["}
		},
		"empty name": func(c *Composition) { c.Registrations[1].descriptor.Name = ""; c.Manifest[1].Descriptor.Name = "" },
	} {
		t.Run(name, func(t *testing.T) {
			c := OpenComposition()
			mutate(&c)
			if err := ValidateComposition(c); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	a, b := OpenManifest(), OpenManifest()
	a[0].Descriptor.Commands[0] = "changed"
	a[0].WorkerProfiles[0] = "changed"
	if b[0].Descriptor.Commands[0] == "changed" || b[0].WorkerProfiles[0] == "changed" {
		t.Fatal("manifest shares slices")
	}
}

func TestMainCompositionDispatch(t *testing.T) {
	if mode := os.Getenv("COMPOSITION_TEST_CHILD"); mode != "" {
		os.Args = []string{"frontdesk-service", "handover-capable"}
		c := OpenComposition()
		if mode == "invalid" {
			c.Registrations = c.Registrations[1:]
		}
		MainComposition(c)
		return
	}
	for _, mode := range []string{"valid", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "/proc/self/exe", "-test.run=^TestMainCompositionDispatch$")
			cmd.Env = append(os.Environ(), "COMPOSITION_TEST_CHILD="+mode)
			out, err := cmd.CombinedOutput()
			if mode == "valid" && (err != nil || !strings.Contains(string(out), "yes")) {
				t.Fatalf("%v: %s", err, out)
			}
			if mode == "invalid" && (err == nil || !strings.Contains(string(out), "frontdesk: invalid required composition:") || strings.Contains(string(out), "yes")) {
				t.Fatalf("%v: %s", err, out)
			}
		})
	}
}

func TestOpenCompositionHomeGuard(t *testing.T) {
	if os.Getenv("OPEN_COMPOSITION_HOME_CHILD") == "1" {
		os.Args = []string{"frontdesk-service", "serve"}
		MainComposition(OpenComposition())
		return
	}
	home := t.TempDir()
	c := OpenComposition()
	c.Registrations = append(c.Registrations, Registration{descriptor: factory.Plugin{Name: "test/private"}})
	c.Manifest = append(c.Manifest, ManifestEntry{Descriptor: factory.Plugin{Name: "test/private"}})
	if err := ValidateComposition(c); err != nil {
		t.Fatal(err)
	}
	if err := checkHomePlugins(t.Context(), home, c.Registrations); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "/proc/self/exe", "-test.run=^TestOpenCompositionHomeGuard$")
	cmd.Env = append(cmd.Environ(), "HOME="+home, "OPEN_COMPOSITION_HOME_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "previously registered plugins missing: test/private") {
		t.Fatalf("serve should refuse missing plugin: %v; %s", err, out)
	}
}

// TestCompositionIsolatedConditions changes one contract condition at a time.
func TestCompositionIsolatedConditions(t *testing.T) {
	check := func(name string, c Composition) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			if err := ValidateComposition(c); err == nil {
				t.Fatal("accepted invalid composition")
			}
		})
	}
	single := func() Composition {
		d := factory.Plugin{Name: "test/isolated"}
		return Composition{[]Registration{{descriptor: d}}, []ManifestEntry{{Descriptor: d}}}
	}
	c := single()
	c.Registrations[0].descriptor.Name = ""
	c.Manifest[0].Descriptor.Name = ""
	check("empty name", c)
	for _, cmd := range []string{"", "bad command"} {
		c := single()
		c.Registrations[0].descriptor.Commands = []string{cmd}
		c.Manifest[0].Descriptor.Commands = []string{cmd}
		check("invalid command/"+cmd, c)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*Composition)
	}{
		{"constructor unexpected", func(c *Composition) {
			d := c.Registrations[0].descriptor
			c.Registrations[0].construct = func(*registrationContext) pluginBinding { return pluginBinding{descriptor: d} }
		}},
		{"worker expected empty profiles", func(c *Composition) { c.Manifest[0].WorkerProfiles = []string{} }},
	} {
		c := single()
		tc.mutate(&c)
		check(tc.name, c)
	}
	d := factory.Plugin{Name: "test/duplicate"}
	c = Composition{Registrations: []Registration{{descriptor: d}, {descriptor: d}}, Manifest: []ManifestEntry{{Descriptor: d}, {Descriptor: d}}}
	check("duplicate IDs", c)
	d1 := factory.Plugin{Name: "test/a", Commands: []string{"duplicate"}}
	d2 := factory.Plugin{Name: "test/b", Commands: []string{"duplicate"}}
	c = Composition{Registrations: []Registration{{descriptor: d1}, {descriptor: d2}}, Manifest: []ManifestEntry{{Descriptor: d1}, {Descriptor: d2}}}
	check("duplicate commands", c)
	c = Composition{Registrations: []Registration{{descriptor: factory.Plugin{Name: "test/a", Routes: []string{"/same"}}}, {descriptor: factory.Plugin{Name: "test/b", Routes: []string{"/same"}}}}, Manifest: []ManifestEntry{{Descriptor: factory.Plugin{Name: "test/a", Routes: []string{"/same"}}}, {Descriptor: factory.Plugin{Name: "test/b", Routes: []string{"/same"}}}}}
	check("duplicate route", c)
	c = single()
	for _, kind := range []string{"command", "route", "run"} {
		for _, declared := range []bool{false, true} {
			c := single()
			d := c.Manifest[0].Descriptor
			d.Version = "1"
			if declared {
				switch kind {
				case "command":
					d.Commands = []string{"test"}
				case "route":
					d.Routes = []string{"/test"}
				case "run":
					d.Ticks = []string{"test"}
				}
			}
			c.Manifest[0].Descriptor = d
			c.Registrations[0].descriptor = d
			b := pluginBinding{descriptor: d}
			if !declared {
				switch kind {
				case "command":
					b.command = func(string, []string, func(factory.CommandOutput) (int, error)) int { return 0 }
				case "route":
					b.route = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
				case "run":
					b.run = func(context.Context, string) {}
				}
			}
			c.Registrations[0].construct = func(*registrationContext) pluginBinding { return b }
			direction := "unexpected"
			if declared {
				direction = "missing"
			}
			check("binding/"+kind+"/"+direction, c)
		}
	}
	c = single()
	d = c.Manifest[0].Descriptor
	d.Version = "1"
	c.Manifest[0].Descriptor = d
	c.Registrations[0].descriptor = d
	c.Registrations[0].construct = func(*registrationContext) pluginBinding {
		b := pluginBinding{descriptor: d}
		b.descriptor.Name = "test/other"
		return b
	}
	check("binding descriptor", c)
}
