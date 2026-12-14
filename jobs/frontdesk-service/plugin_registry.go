package frontdesk

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"slices"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

type pluginBinding struct {
	descriptor factory.Plugin
	route      http.Handler
	adminRoute http.Handler
	run        func(context.Context, string)
	command    func(string, []string, func(factory.CommandOutput) (int, error)) int
	deliver    func(context.Context, factory.InboundMessage) (bool, error)
}

func nilHandler(h http.Handler) bool {
	if h == nil {
		return true
	}
	v := reflect.ValueOf(h)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

func (b pluginBinding) validRoutes() bool {
	if (b.route != nil && nilHandler(b.route)) || (b.adminRoute != nil && nilHandler(b.adminRoute)) {
		return false
	}
	return (b.route == nil || b.adminRoute == nil) && (b.route != nil || b.adminRoute != nil) == (len(b.descriptor.Routes) > 0)
}

type pluginRegistry []pluginBinding

// assemblePlugins validates the registered plugins (ids, commands and routes)
// before constructing any bindings; plugins wired outside registrations are not checked here.
func assemblePlugins(registrations []Registration, context *registrationContext) (pluginRegistry, error) {
	if err := validatePluginDeclarations(registrations); err != nil {
		return nil, err
	}
	registry := make(pluginRegistry, 0, len(registrations))
	for _, registration := range registrations {
		if registration.construct == nil {
			continue
		}
		binding := registration.construct(context)
		if (binding.route != nil && nilHandler(binding.route)) || (binding.adminRoute != nil && nilHandler(binding.adminRoute)) {
			return nil, fmt.Errorf("plugin %q: nil route handler", registration.descriptor.Name)
		}
		if binding.route != nil && binding.adminRoute != nil {
			return nil, fmt.Errorf("plugin %q: Route and AdminRoute are mutually exclusive", registration.descriptor.Name)
		}
		if len(registration.descriptor.Routes) > 0 && binding.route == nil && binding.adminRoute == nil {
			return nil, fmt.Errorf("plugin %q: missing route handler", registration.descriptor.Name)
		}
		if (registration.inboundRoute != "") != (binding.deliver != nil) {
			return nil, fmt.Errorf("plugin %q: inbound route and Deliver must be declared together", registration.descriptor.Name)
		}
		binding.descriptor = registration.descriptor
		registry = append(registry, binding)
	}
	return registry, nil
}

func validatePluginDeclarations(registrations []Registration) error {
	ids := make(map[string]bool)
	commands := make(map[string]bool)
	routes := http.NewServeMux()
	inbound := make(map[string]string)
	for _, registration := range registrations {
		descriptor := registration.descriptor
		if route := registration.inboundRoute; route != "" {
			if route != InboundCrosstalk {
				return fmt.Errorf("plugin %q: unsupported inbound route %q", descriptor.Name, route)
			}
			if owner, exists := inbound[route]; exists {
				return fmt.Errorf("plugins %q and %q: duplicate inbound route %q", owner, descriptor.Name, route)
			}
			if registration.construct == nil {
				return fmt.Errorf("plugin %q: inbound route requires a binding", descriptor.Name)
			}
			inbound[route] = descriptor.Name
		}
		if ids[descriptor.Name] {
			return fmt.Errorf("duplicate plugin %q", descriptor.Name)
		}
		ids[descriptor.Name] = true
		for _, command := range descriptor.Commands {
			if commands[command] {
				return fmt.Errorf("duplicate plugin command %q", command)
			}
			commands[command] = true
		}
		for _, route := range descriptor.Routes {
			if err := mountPluginRoute(routes, route, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})); err != nil {
				return fmt.Errorf("plugin %q: %w", descriptor.Name, err)
			}
		}
	}
	return nil
}

type commandErrorWriter func(factory.CommandOutput) (int, error)

func (emit commandErrorWriter) Write(body []byte) (int, error) {
	return emit(factory.CommandOutput{Stderr: body})
}

func (registry pluginRegistry) commands() map[string]func([]string, func(factory.CommandOutput) (int, error)) int {
	commands := make(map[string]func([]string, func(factory.CommandOutput) (int, error)) int)
	for _, plugin := range registry {
		for _, name := range plugin.descriptor.Commands {
			if _, exists := commands[name]; exists {
				panic(fmt.Sprintf("duplicate plugin command %q", name))
			}
			commands[name] = func(args []string, emit func(factory.CommandOutput) (int, error)) int {
				return plugin.command(name, slices.Clone(args), emit)
			}
		}
	}
	return commands
}

func (registry pluginRegistry) mountAdmin(mux *http.ServeMux, keys ...string) error {
	names := make(map[string]bool, len(registry))
	for _, plugin := range registry {
		name := plugin.descriptor.Name
		if names[name] {
			return fmt.Errorf("duplicate plugin %q", name)
		}
		names[name] = true
	}
	for _, plugin := range registry {
		if (plugin.route != nil && nilHandler(plugin.route)) || (plugin.adminRoute != nil && nilHandler(plugin.adminRoute)) {
			return fmt.Errorf("plugin %q: nil route handler", plugin.descriptor.Name)
		}
		handler := plugin.route
		if plugin.adminRoute != nil {
			if handler != nil || len(keys) != 1 {
				return fmt.Errorf("plugin %q: invalid authenticated route", plugin.descriptor.Name)
			}
			handler = needsKey(keys[0], func(w http.ResponseWriter, r *http.Request) {
				// Authentication belongs to the host; do not pass its credential to the plugin.
				r = r.Clone(r.Context())
				r.Header.Del("Authorization")
				plugin.adminRoute.ServeHTTP(w, r)
			})
		}
		for _, pattern := range plugin.descriptor.Routes {
			if err := mountPluginRoute(mux, pattern, handler); err != nil {
				return fmt.Errorf("plugin %q: %w", plugin.descriptor.Name, err)
			}
		}
	}
	return nil
}

func mountPluginRoute(mux *http.ServeMux, pattern string, handler http.Handler) (err error) {
	defer func() {
		if problem := recover(); problem != nil {
			err = fmt.Errorf("register admin route %q: %v", pattern, problem)
		}
	}()
	mux.Handle(pattern, handler)
	return nil
}

func (registry pluginRegistry) loops() []func(context.Context) {
	var loops []func(context.Context)
	for _, plugin := range registry {
		for _, id := range plugin.descriptor.Ticks {
			loops = append(loops, func(ctx context.Context) { plugin.run(ctx, id) })
		}
	}
	return loops
}
