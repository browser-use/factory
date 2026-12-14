package frontdesk

import (
	"io"
	"reflect"
	"testing"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/factory/wire"
)

func TestNewRegistrationRoundTrip(t *testing.T) {
	descriptor := factory.Plugin{Name: "example/plugin", Version: "1", Commands: []string{"example"}}
	policy := ProcessPolicy{ParseProcess: true, Refusal: "example refusal"}
	called := false
	registration := NewRegistration(PluginSpec{
		Descriptor: descriptor, Policy: policy,
		Worker: &Worker{Profiles: []string{"one", "two"}, Serve: func(_ io.ReadWriteCloser, profile string) *wire.Peer { called = profile == "two"; return nil }},
		Bind: func(PluginContext) Binding {
			return Binding{Descriptor: descriptor, Command: func(string, []string, func(factory.CommandOutput) (int, error)) int { return 0 }}
		},
	})
	if !reflect.DeepEqual(registration.descriptor, descriptor) || registration.policy != policy {
		t.Fatalf("descriptor or policy changed: %#v", registration)
	}
	worker, profile, ok := registeredWorker([]Registration{registration}, []string{"example/plugin", "two"})
	if !ok || profile != "two" || !reflect.DeepEqual(worker.profiles, []string{"one", "two"}) {
		t.Fatalf("worker round-trip: %v %q %#v", ok, profile, worker)
	}
	worker.serve(nil, profile)
	if !called {
		t.Fatal("worker callback was not invoked with profile")
	}
	binding := registration.construct(&registrationContext{})
	if !reflect.DeepEqual(binding.descriptor, descriptor) || binding.command == nil {
		t.Fatal("binding did not round-trip")
	}
}
