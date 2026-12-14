package frontdesk

import (
	"context"
	"errors"

	"fmt"
	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"log/slog"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/crosstalk"
)

const crosstalkTokenFile = "front-desk.token"

// loadCrosstalk reads the agent token; with no token file the route is off.
func loadCrosstalk(path, base string) *crosstalk.Client {
	if base == "" {
		return nil
	}
	client, err := crosstalk.Open(crosstalk.Config{BaseURL: base, TokenFile: path})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Error(fmt.Sprintf("crosstalk: %v", err))
	}
	return client
}

type inboundRuntime struct {
	retry   time.Duration
	broker  *crosstalk.Client                // the configured client, for the delivery loop
	client  atomic.Pointer[crosstalk.Client] // set at activation; read by the owner's AckInbound from any goroutine
	deliver func(context.Context, factory.InboundMessage) (bool, error)
}

// deactivate revokes the owner's acknowledgement at shutdown.
func (r *inboundRuntime) deactivate() {
	if r != nil {
		r.client.Store(nil)
	}
}

// activate lets the owner acknowledge, once this process holds the service lock.
func (r *inboundRuntime) activate() {
	if r != nil && r.broker != nil {
		r.client.Store(r.broker)
	}
}

func (r *inboundRuntime) brokerClient() *crosstalk.Client {
	if r == nil {
		return nil
	}
	return r.client.Load()
}

// configureInbound selects the registered owner after binding and broker setup.
func (s *server) configureInbound(plugins builtins, broker *crosstalk.Client) {
	plugins.inbound.broker = broker
	s.inbound = plugins.inbound
	for _, binding := range plugins.pluginRegistry {
		if binding.deliver == nil {
			continue
		}
		if plugins.inbound.deliver != nil {
			panic("multiple inbound consumers")
		}
		plugins.inbound.deliver = binding.deliver
	}
}

func (s *server) crosstalkRegistry() pluginRegistry {
	var client *crosstalk.Client
	var retry time.Duration
	var deliver func(context.Context, factory.InboundMessage) (bool, error)
	if s.inbound != nil {
		client, deliver, retry = s.inbound.broker, s.inbound.deliver, s.inbound.retry
	}
	descriptor, runtime := crosstalk.Plugin(client, pluginHost{deliverMessage: deliver}, retry)
	if deliver == nil {
		descriptor.Ticks = nil
	}
	return pluginRegistry{{descriptor: descriptor, route: runtime.Redact(crosstalkReadAccess(runtime)), run: runtime.Run}}
}

func crosstalkReadAccess(handler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if who, ok := viewer(r); !ok || who != primaryAdminLogin {
			fail(w, 403, "the crosstalk agents are Admin's only")
			return
		}
		handler.ServeHTTP(w, r)
	})
}

// CrosstalkRef is the crosstalk message an agent's answer answers.
type CrosstalkRef struct {
	Agent   string `json:"agent"`
	Message string `json:"message"`
}
