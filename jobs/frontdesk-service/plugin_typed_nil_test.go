package frontdesk

import (
	"net/http"
	"strings"
	"testing"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

type nilPointerHandler struct{}

func (*nilPointerHandler) ServeHTTP(http.ResponseWriter, *http.Request) {}

type nilMapHandler map[string]string

func (nilMapHandler) ServeHTTP(http.ResponseWriter, *http.Request) {}

type nilChanHandler chan struct{}

func (nilChanHandler) ServeHTTP(http.ResponseWriter, *http.Request) {}

type nilSliceHandler []string

func (nilSliceHandler) ServeHTTP(http.ResponseWriter, *http.Request) {}

func TestPluginTypedNilHandlersRejected(t *testing.T) {
	var pointer *nilPointerHandler
	var mapping nilMapHandler
	var channel nilChanHandler
	var slice nilSliceHandler
	cases := []struct {
		name    string
		handler http.Handler
	}{
		{"func", http.HandlerFunc(nil)}, {"pointer", pointer}, {"map", mapping},
		{"chan", channel}, {"slice", slice},
	}
	for _, tc := range cases {
		for _, admin := range []bool{false, true} {
			t.Run(tc.name+map[bool]string{false: "/route", true: "/admin"}[admin], func(t *testing.T) {
				d := factory.Plugin{Name: "example", Version: "1", Routes: []string{"POST /example"}}
				b := Binding{Descriptor: d}
				if admin {
					b.AdminRoute = tc.handler
				} else {
					b.Route = tc.handler
				}
				r := NewRegistration(PluginSpec{Descriptor: d, Bind: func(PluginContext) Binding { return b }})
				if _, err := assemblePlugins([]Registration{r}, &registrationContext{}); err == nil || !strings.Contains(err.Error(), "nil route handler") {
					t.Fatalf("assembly error = %v", err)
				}
				internal := pluginBinding{descriptor: d, route: b.Route, adminRoute: b.AdminRoute}
				if internal.validRoutes() {
					t.Fatal("validRoutes accepted typed nil")
				}
				if err := (pluginRegistry{internal}).mountAdmin(http.NewServeMux(), "key"); err == nil {
					t.Fatal("mountAdmin accepted typed nil")
				}
			})
		}
	}
}

func TestPluginNonNilHandlersAccepted(t *testing.T) {
	for _, h := range []http.Handler{http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), &nilPointerHandler{}, nilMapHandler{}, make(nilChanHandler), nilSliceHandler{}} {
		if nilHandler(h) {
			t.Errorf("non-nil %T rejected", h)
		}
	}
}
