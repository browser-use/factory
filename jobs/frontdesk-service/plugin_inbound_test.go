package frontdesk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

func inboundRegistration(name, route string, deliver func(context.Context, factory.InboundMessage) (bool, error)) Registration {
	return NewRegistration(PluginSpec{Descriptor: factory.Plugin{Name: name, Version: "1"}, InboundRoute: route,
		Bind: func(PluginContext) Binding { return Binding{Deliver: deliver} }})
}

func TestInboundValidation(t *testing.T) {
	deliver := func(context.Context, factory.InboundMessage) (bool, error) { return false, nil }
	for _, tc := range []struct {
		name string
		regs []Registration
		want string
	}{
		{"conflict", []Registration{inboundRegistration("one", InboundCrosstalk, deliver), inboundRegistration("two", InboundCrosstalk, deliver)}, "duplicate inbound route"},
		{"unknown", []Registration{inboundRegistration("one", "unknown", deliver)}, "unsupported inbound route"},
		{"missing delivery", []Registration{inboundRegistration("one", InboundCrosstalk, nil)}, "must be declared together"},
		{"undeclared", []Registration{inboundRegistration("one", "", deliver)}, "must be declared together"},
		{"missing binding", []Registration{NewRegistration(PluginSpec{Descriptor: factory.Plugin{Name: "one", Version: "1"}, InboundRoute: InboundCrosstalk})}, "requires a binding"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := assemblePlugins(tc.regs, &registrationContext{}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
		})
	}
}

func TestInboundOwnerBrokerDelivery(t *testing.T) {
	broker := &crosstalkStub{failAck: 1}
	client := broker.start(t)
	var mu sync.Mutex
	seen := map[string]int{}
	var order []string
	committed := map[string]bool{}
	var records PluginRecords
	var closer io.Closer
	var openErr error
	var ack func(context.Context, string) error
	var fixed func(string) string
	reg := NewRegistration(PluginSpec{Descriptor: factory.Plugin{Name: "example/owner", Version: "1"}, InboundRoute: InboundCrosstalk,
		Bind: func(pc PluginContext) Binding {
			ack, fixed = pc.AckInbound, pc.FixedMessageID
			records, closer, openErr = pc.OpenRecords(context.Background())
			return Binding{Deliver: func(ctx context.Context, m factory.InboundMessage) (bool, error) {
				mu.Lock()
				seen[m.ID]++
				order = append(order, m.ID)
				count := seen[m.ID]
				broker.mu.Lock()
				for _, id := range broker.acked {
					if id == m.ID && count == 1 {
						t.Errorf("ack before consumer success: %s", id)
					}
				}
				broker.mu.Unlock()
				if m.Body == "defer" && count == 1 {
					mu.Unlock()
					return true, nil
				}
				if m.Body == "error" && count == 1 {
					mu.Unlock()
					return false, errors.New("temporary failure")
				}
				mu.Unlock()
				claimed, err := records.CompareAndSwap(ctx, m.ID, nil, json.RawMessage(`true`))
				if err != nil {
					return false, err
				}
				mu.Lock()
				if claimed {
					committed[m.ID] = true
				}
				mu.Unlock()
				return false, ack(ctx, m.ID)
			}}
		}})
	plugins := servicePlugins([]Registration{reg}, t.TempDir(), "", nil)
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer closer.Close()
	if ack == nil || fixed == nil || fixed("event") != fixedID("event") {
		t.Fatal("owner lacks scoped inbound services")
	}
	if err := ack(context.Background(), "before-setup"); err == nil {
		t.Fatal("ack succeeded before broker setup")
	}
	s := &server{}
	plugins.inbound.retry = 10 * time.Millisecond
	s.configureInbound(plugins, client)
	plugins.inbound.activate()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	first, second := brokerReply(1, "defer", time.Now()), brokerReply(2, "normal", time.Now())
	third := brokerReply(3, "error", time.Now())
	broker.deliver(first)
	broker.deliver(second)
	broker.deliver(third)
	go func() { defer close(done); s.crosstalkRegistry().loops()[0](ctx) }()
	waitFor(t, "both acknowledgements", func() bool { broker.mu.Lock(); defer broker.mu.Unlock(); return len(broker.acked) == 3 })
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("loop did not stop on cancellation")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(order) < 2 || order[0] != first.ID || order[1] != second.ID {
		t.Fatalf("deferred message blocked subsequent delivery: %v", order)
	}
	if len(committed) != 3 || seen[first.ID] < 2 || seen[second.ID] < 2 || seen[third.ID] < 2 {
		t.Fatalf("committed=%v attempts=%v", committed, seen)
	}
	broker.mu.Lock()
	defer broker.mu.Unlock()
	for _, id := range broker.acked {
		if !committed[id] {
			t.Fatalf("ack before commit: %s", id)
		}
	}
	canceled, stop := context.WithCancel(context.Background())
	stop()
	if err := ack(canceled, "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ack: %v", err)
	}
}

// An opted-in binding is built with a host even outside the service (composition validation); it is unavailable there.
func TestEffectsHostDuringValidation(t *testing.T) {
	d := factory.Plugin{Name: "example/effects", Version: "1"}
	built := 0
	reg := NewRegistration(PluginSpec{Descriptor: d, EffectsHost: true, Bind: func(pc PluginContext) Binding {
		built++
		if pc.Effects == nil {
			t.Fatal("opted-in binding built without Effects")
		}
		if _, err := pc.Effects.MessageExists(context.Background(), "x"); !errors.Is(err, errEffectsUnavailable) {
			t.Fatalf("effects outside the service: %v", err)
		}
		return Binding{Descriptor: d}
	}})
	if err := ValidateComposition(Composition{Registrations: []Registration{reg}, Manifest: []ManifestEntry{{Descriptor: d}}}); err != nil {
		t.Fatal(err)
	}
	if built == 0 {
		t.Fatal("validation did not build the binding")
	}
}

// The owner may acknowledge from its own goroutine while startup configures the broker (run with -race).
func TestInboundAckDuringConfiguration(t *testing.T) {
	broker := &crosstalkStub{}
	client := broker.start(t)
	var ack func(context.Context, string) error
	reg := NewRegistration(PluginSpec{Descriptor: factory.Plugin{Name: "example/owner", Version: "1"}, InboundRoute: InboundCrosstalk,
		Bind: func(pc PluginContext) Binding {
			ack = pc.AckInbound
			return Binding{Deliver: func(context.Context, factory.InboundMessage) (bool, error) { return false, nil }}
		}})
	plugins := servicePlugins([]Registration{reg}, t.TempDir(), "", nil)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				_ = ack(context.Background(), "m")
			}
		}
	}()
	s := &server{}
	s.configureInbound(plugins, client)
	time.Sleep(20 * time.Millisecond)
	broker.mu.Lock()
	early := len(broker.acked)
	broker.mu.Unlock()
	if early != 0 {
		t.Fatalf("owner acknowledged %d messages before activation", early)
	}
	plugins.inbound.activate()
	waitFor(t, "an acknowledgement through the configured broker", func() bool { broker.mu.Lock(); defer broker.mu.Unlock(); return len(broker.acked) > 0 })
	close(stop)
	<-done
}

// Effects and inbound acknowledgement stay unavailable until the service activates (after the handover lock).
func TestCapabilitiesOpenAtActivation(t *testing.T) {
	broker := &crosstalkStub{}
	client := broker.start(t)
	var ack func(context.Context, string) error
	var effects factory.Effects
	reg := NewRegistration(PluginSpec{Descriptor: factory.Plugin{Name: "example/owner", Version: "1"}, InboundRoute: InboundCrosstalk, EffectsHost: true,
		Bind: func(pc PluginContext) Binding {
			ack, effects = pc.AckInbound, pc.Effects
			return Binding{Deliver: func(context.Context, factory.InboundMessage) (bool, error) { return false, nil }}
		}})
	runtime := &effectsRuntime{}
	plugins := servicePlugins([]Registration{reg}, t.TempDir(), "", runtime)
	tasks := testStore(t)
	s := &server{}
	s.configureInbound(plugins, client)
	if err := ack(context.Background(), "m"); err == nil {
		t.Fatal("acknowledged before activation")
	}
	if _, err := effects.MessageExists(context.Background(), "m"); !errors.Is(err, errEffectsUnavailable) {
		t.Fatalf("effects before activation: %v", err)
	}
	activateCapabilities(runtime, s.inbound, tasks, &deliverer{}, s)
	if err := ack(context.Background(), "m"); err != nil {
		t.Fatalf("ack after activation: %v", err)
	}
	if _, err := effects.MessageExists(context.Background(), "m"); err != nil {
		t.Fatalf("effects after activation: %v", err)
	}
	if err := serveWithCapabilities(runtime, s.inbound, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := ack(context.Background(), "m"); err == nil {
		t.Fatal("acknowledged after shutdown")
	}
	if _, err := effects.MessageExists(context.Background(), "m"); !errors.Is(err, errEffectsUnavailable) {
		t.Fatalf("effects after shutdown: %v", err)
	}
}
