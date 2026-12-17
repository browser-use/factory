package frontdesk

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/factory/wire"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/slack"
)

type builtins struct {
	pluginRegistry
	inbound *inboundRuntime
}

func servicePlugins(registrations []Registration, home, path string, effects *effectsRuntime) builtins {
	inbound := &inboundRuntime{}
	registry, err := assemblePlugins(registrations, &registrationContext{registrations: registrations, home: home, path: path, effects: effects, inbound: inbound})
	if err != nil {
		panic(err)
	}
	return builtins{pluginRegistry: registry, inbound: inbound}
}

// Registration describes a built-in plugin and how frontdesk constructs its binding.
// Its fields are private; callers can use NewRegistration or the wiring package.
// For now a registration carries a plugin's descriptor, commands, process-mode
// policy and worker; frontdesk still wires its loops, routes and health probes,
// so Main checks the required composition until those move into registrations.
type Registration struct {
	descriptor   factory.Plugin
	policy       ProcessPolicy
	worker       *workerRegistration
	inboundRoute string
	construct    func(*registrationContext) pluginBinding
	adminBind    func(http.Handler) Binding
	process      *ProcessSpec
	bind         func(PluginContext) Binding
}

type workerRegistration struct {
	profiles []string
	serve    func(io.ReadWriteCloser, string) *wire.Peer
}

// ProcessPolicy describes whether a process mode can be parsed and admitted.
type ProcessPolicy struct {
	ParseProcess bool
	Refusal      string
}

type registrationContext struct {
	registrations []Registration
	home, path    string
	effects       *effectsRuntime
	inbound       *inboundRuntime
}

// storeCloser keeps store ownership in core while exposing only io.Closer.
type storeCloser struct{ store *store }

func (c storeCloser) Close() error { return c.store.close() }

func (c *registrationContext) pluginContext(id string) PluginContext {
	pc := PluginContext{
		OpenRecords: func(ctx context.Context) (PluginRecords, io.Closer, error) {
			if id == "" {
				return nil, nil, fmt.Errorf("records unavailable for empty registration name")
			}
			st, err := openHomeStore(c.registrations, ctx, c.home)
			if err != nil {
				return nil, nil, err
			}
			return scopedRecords{store: st, plugin: id}, storeCloser{st}, nil
		},
		Home: c.home,
	}
	return pc
}

func BasePlugins() []Registration {
	return makeRegistrations([]func(*registrationContext) pluginBinding{
		func(c *registrationContext) pluginBinding { return slackCommands(c.home) },
		func(c *registrationContext) pluginBinding {
			socket := filepath.Join(c.home, ".local", "state", "front-desk", "admin.sock")
			return usageCommand(func(route string, out io.Writer) error { return getAdmin(socket, route, out) }, time.Now)
		},
		func(c *registrationContext) pluginBinding {
			return exevmsCommands(c.home, filepath.Join(c.home, ".local", "state", "front-desk", "admin.sock"))
		},
		func(c *registrationContext) pluginBinding { return alertCommands(c.home, c.path) },
		func(c *registrationContext) pluginBinding { return releaseCommands(c.home) },
	})
}

// makeRegistrations attaches the existing mode policy and adapter metadata.
func makeRegistrations(constructors []func(*registrationContext) pluginBinding) []Registration {
	registrations := make([]Registration, 0, len(constructors))
	for _, construct := range constructors {
		descriptor := construct(&registrationContext{}).descriptor
		registration, ok := registrationMetadata(descriptor.Name)
		if !ok {
			registration.policy = ProcessPolicy{Refusal: "process mode is unsupported"}
		}
		registration.descriptor = descriptor
		registration.construct = construct
		registrations = append(registrations, registration)
	}
	return registrations
}

// registrationMetadata supplies temporary adapter policy and worker wiring at construction time.
func registrationMetadata(id string) (Registration, bool) {
	allow := ProcessPolicy{ParseProcess: true}
	unsupported := ProcessPolicy{Refusal: "process mode is unsupported"}
	r := Registration{descriptor: factory.Plugin{Name: id}}
	switch id {
	case slack.ID:
		r.policy, r.worker = allow, &workerRegistration{[]string{slackCLI, slackDaemon}, serveSlackWorker}
	case "plugins/crosstalk", "plugins/usage", "plugins/exevms", "plugins/github", "plugins/alerts", "plugins/release":
		r.policy = unsupported
	default:
		return Registration{}, false
	}
	return r, true
}

func commandPlugins(registrations []Registration, home, path string) builtins {
	registry, err := assemblePlugins(registrations, &registrationContext{registrations: registrations, home: home, path: path})
	if err != nil {
		panic(err)
	}
	return builtins{pluginRegistry: registry}
}

func commandOutput(stdout, stderr io.Writer) func(factory.CommandOutput) (int, error) {
	return func(output factory.CommandOutput) (int, error) {
		var written int
		if len(output.Stdout) != 0 {
			var err error
			written, err = stdout.Write(output.Stdout)
			if err != nil {
				return written, err
			}
		}
		if len(output.Stderr) != 0 {
			count, err := stderr.Write(output.Stderr)
			return written + count, err
		}
		return written, nil
	}
}

// compositionManifest is owned by core, independent of the default constructor.
// Entries without a version are policy/worker-only and must not be CLI bindings.
