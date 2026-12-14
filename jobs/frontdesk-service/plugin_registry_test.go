package frontdesk

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

func TestPluginRegistry(t *testing.T) {
	var calls []string
	bind := func(name string, routes, ticks []string) pluginBinding {
		return pluginBinding{
			descriptor: factory.Plugin{Name: name, Routes: routes, Ticks: ticks},
			route: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}),
			run: func(_ context.Context, id string) { calls = append(calls, name+"/"+id) },
		}
	}
	first := bind("first", []string{"POST /a/{name}", "GET /b"}, []string{"two", "one"})
	second := bind("second", []string{"GET /c"}, []string{"three"})
	registry := pluginRegistry{first, second}
	mux := http.NewServeMux()
	if err := registry.mountAdmin(mux); err != nil {
		t.Fatal(err)
	}
	for _, loop := range registry.loops() {
		loop(t.Context())
	}
	if !slices.Equal(calls, []string{"first/two", "first/one", "second/three"}) {
		t.Fatalf("loop order: %v", calls)
	}
	if err := (pluginRegistry{first, bind("first", []string{"GET /unique"}, nil)}).mountAdmin(http.NewServeMux()); err == nil || !strings.Contains(err.Error(), `duplicate plugin "first"`) {
		t.Fatalf("plugin name conflict: %v", err)
	}
	conflict := bind("second", []string{"POST /a/{other}"}, nil)
	conflictMux := http.NewServeMux()
	if err := (pluginRegistry{first, conflict}).mountAdmin(conflictMux); err == nil || !strings.Contains(err.Error(), `plugin "second"`) {
		t.Fatalf("plugin route conflict or mount order: %v", err)
	}
	rec := httptest.NewRecorder()
	conflictMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/b", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("first plugin should have mounted before the conflict; got %d", rec.Code)
	}
	if err := (pluginRegistry{conflict}).mountAdmin(mux); err == nil {
		t.Fatal("route conflict with existing admin mux accepted")
	}
}

func TestAssemblePluginsRejectsDuplicates(t *testing.T) {
	for _, tc := range []struct {
		name          string
		first, second factory.Plugin
		want          string
	}{
		{"id", factory.Plugin{Name: "same"}, factory.Plugin{Name: "same"}, `duplicate plugin "same"`},
		{"command", factory.Plugin{Name: "one", Commands: []string{"run"}}, factory.Plugin{Name: "two", Commands: []string{"run"}}, `duplicate plugin command "run"`},
		{"route", factory.Plugin{Name: "one", Routes: []string{"GET /a/{x}"}}, factory.Plugin{Name: "two", Routes: []string{"GET /a/{y}"}}, `register admin route`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			constructed := false
			makeRegistration := func(descriptor factory.Plugin) Registration {
				return Registration{descriptor: descriptor, construct: func(*registrationContext) pluginBinding {
					constructed = true
					return pluginBinding{descriptor: descriptor}
				}}
			}
			_, err := assemblePlugins([]Registration{makeRegistration(tc.first), makeRegistration(tc.second)}, &registrationContext{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got error %v, want %q", err, tc.want)
			}
			if constructed {
				t.Fatal("constructed bindings before validation")
			}
		})
	}
}
