package frontdesk

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/factory/wire"
)

// Command runs a named plugin command and emits its output.
type Command func(name string, args []string, emit func(factory.CommandOutput) (int, error)) int

// Binding contains the runtime handlers for a plugin descriptor.
type Binding struct {
	Descriptor factory.Plugin
	// AdminRoute is mounted on the admin socket with service-key authentication.
	// It is mutually exclusive with Route.
	AdminRoute http.Handler
	Route      http.Handler
	Run        func(context.Context, string)
	Command    Command
	// Deliver handles the declared inbound route. Commit and deduplicate before
	// acknowledging; return errors for retry. A deferred message is retried later
	// without blocking subsequent messages. Honor context cancellation.
	Deliver func(context.Context, factory.InboundMessage) (deferred bool, err error)
}

// InboundCrosstalk identifies the configured crosstalk inbound stream.
const InboundCrosstalk = "crosstalk"

// Worker declares the supported process profiles and serves a worker connection.
type Worker struct {
	Profiles []string
	Serve    func(io.ReadWriteCloser, string) *wire.Peer
}

// PluginRecords provides durable records isolated to one registration.
// A nil expected value in CompareAndSwap means the key must be absent; a nil
// replacement deletes the key. Non-nil values must contain valid JSON;
// comparisons use the exact stored bytes.
type PluginRecords interface {
	Read(context.Context, string) ([][]byte, error)
	Append(context.Context, string, json.RawMessage) error
	Load(context.Context, string) (json.RawMessage, bool, error)
	CompareAndSwap(context.Context, string, json.RawMessage, json.RawMessage) (bool, error)
}

// PluginContext supplies scoped resources to plugin callbacks.
type PluginContext struct {
	// AckInbound acknowledges a message on the declared inbound route.
	AckInbound func(context.Context, string) error
	// FixedMessageID returns the historical deterministic channel message ID.
	FixedMessageID func(string) string
	// OpenRecords opens registration-scoped records. Close the returned closer when done.
	OpenRecords func(context.Context) (PluginRecords, io.Closer, error)
	Home        string
	Effects     factory.Effects
}

// ProcessSpec provides profile-specific process initialization and handling.
type ProcessSpec struct {
	// CancelGrace is the time allowed for a sign-in worker to drain after cancellation.
	CancelGrace time.Duration
	Init        func(profile string, c PluginContext) any
	CoreHandler func(profile string, c PluginContext) wire.Handler
	Descriptor  func(profile string) factory.Plugin
}

// PluginSpec describes a plugin and its lazily constructed capabilities.
type PluginSpec struct {
	Descriptor factory.Plugin
	Policy     ProcessPolicy
	Worker     *Worker
	Bind       func(PluginContext) Binding
	// EffectsHost grants the service binding the configured Effects capability.
	EffectsHost bool
	// InboundRoute opts into consuming one configured inbound route.
	InboundRoute string
	AdminBind    func(http.Handler) Binding
	Process      *ProcessSpec
}

// NewRegistration constructs an opaque registration from a plugin specification.
func NewRegistration(spec PluginSpec) Registration {
	r := Registration{descriptor: spec.Descriptor, policy: spec.Policy, adminBind: spec.AdminBind, process: spec.Process, bind: spec.Bind, inboundRoute: spec.InboundRoute}
	if spec.Worker != nil {
		r.worker = &workerRegistration{profiles: spec.Worker.Profiles, serve: spec.Worker.Serve}
	}
	if spec.Bind != nil && spec.Descriptor.Version != "" {
		r.construct = func(c *registrationContext) pluginBinding {
			pc := c.pluginContext(spec.Descriptor.Name)
			if spec.EffectsHost {
				// Every opted-in binding gets a host; outside the service (validation, commands) it stays unavailable.
				runtime := c.effects
				if runtime == nil {
					runtime = &effectsRuntime{}
				}
				pc.Effects = runtime.newHost()
			}
			if spec.InboundRoute != "" {
				pc.FixedMessageID = fixedID
				pc.AckInbound = func(ctx context.Context, id string) error {
					if err := ctx.Err(); err != nil {
						return err
					}
					client := c.inbound.brokerClient()
					if client == nil {
						return fmt.Errorf("inbound broker unavailable")
					}
					return client.Ack(ctx, id)
				}
			}
			var b Binding
			if spec.Bind != nil {
				b = spec.Bind(pc)
			}
			return pluginBinding{descriptor: b.Descriptor, route: b.Route, adminRoute: b.AdminRoute, run: b.Run, command: b.Command, deliver: b.Deliver}
		}
	}
	return r
}
