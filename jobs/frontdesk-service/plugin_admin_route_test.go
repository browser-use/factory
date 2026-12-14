package frontdesk

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

func TestPluginAdminRoute(t *testing.T) {
	calls := 0
	d := factory.Plugin{Name: "example/one", Version: "1", Routes: []string{"POST /example/one", "POST /example/two"}}
	r := NewRegistration(PluginSpec{Descriptor: d, Bind: func(PluginContext) Binding {
		return Binding{Descriptor: d, AdminRoute: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			calls++
			if _, ok := req.Header["Authorization"]; ok {
				t.Error("plugin received service key")
			}
			if req.Header.Get("X-Fixture") != "preserved" {
				t.Error("other headers lost")
			}
			if req.Context().Err() != nil {
				w.WriteHeader(499)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})}
	}})
	registry, err := assemblePlugins([]Registration{r}, &registrationContext{})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	if err := registry.mountAdmin(mux, "secret"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/example/one", "/example/two"} {
		for _, tc := range []struct {
			key  string
			want int
		}{{"", 403}, {"wrong", 403}, {"secret", 204}} {
			req := httptest.NewRequest("POST", path, nil)
			req.Header.Set("X-Fixture", "preserved")
			if tc.key != "" {
				req.Header.Set("Authorization", "Bearer "+tc.key)
			}
			out := httptest.NewRecorder()
			mux.ServeHTTP(out, req)
			if tc.key != "" && req.Header.Get("Authorization") != "Bearer "+tc.key {
				t.Fatal("authentication changed the original request")
			}
			if out.Code != tc.want {
				t.Fatalf("%s key %q: %d", path, tc.key, out.Code)
			}
		}
	}
	if calls != 2 {
		t.Fatalf("unauthorized request reached handler: %d", calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest("POST", "/example/one", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("X-Fixture", "preserved")
	out := httptest.NewRecorder()
	mux.ServeHTTP(out, req)
	if out.Code != 499 {
		t.Fatalf("cancellation lost: %d", out.Code)
	}
	out = httptest.NewRecorder()
	mux.ServeHTTP(out, httptest.NewRequest("POST", "/example/other", nil))
	if out.Code != 404 {
		t.Fatalf("route escaped declaration: %d", out.Code)
	}
}

func TestPluginAdminRouteRequestVariants(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	registry := pluginRegistry{{descriptor: factory.Plugin{Name: "example/variants", Routes: []string{"GET /example/item", "POST /example/item", "/example/tree/"}}, adminRoute: h}}
	service := adminHandler("secret", nil, nil, nil, nil, &server{}, registry)
	for _, auth := range []string{"", "Bearer wrong"} {
		request := func(method, path string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(method, path, nil)
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			out := httptest.NewRecorder()
			service.ServeHTTP(out, req)
			return out
		}
		core := request("POST", "/answers/1.1")
		if core.Code != http.StatusForbidden {
			t.Fatalf("core refusal: %d", core.Code)
		}
		for _, tc := range []struct {
			method, path string
			status       int
			location     string
		}{
			{"GET", "/example/item", 403, ""},
			{"HEAD", "/example/item", 403, ""},
			{"POST", "/example/item", 403, ""},
			{"PUT", "/example/item", 404, ""}, // no key-checked route matches this method; it falls through to the core
			{"DELETE", "/example/tree/leaf", 403, ""},
			{"GET", "/example/item/", 404, ""},
			{"GET", "/example/tree", 307, "/example/tree/"},
			{"GET", "/example/tree/", 403, ""},
			{"GET", "//example/item", 307, "/example/item"},
			{"POST", "/example/x/../item", 307, "/example/item"},
		} {
			t.Run(auth+" "+tc.method+" "+tc.path, func(t *testing.T) {
				got := request(tc.method, tc.path)
				if got.Code != tc.status || got.Header().Get("Location") != tc.location {
					t.Fatalf("got %d Location %q", got.Code, got.Header().Get("Location"))
				}
				if tc.status == 403 && (!reflect.DeepEqual(got.Header(), core.Header()) || got.Body.String() != core.Body.String()) {
					t.Fatalf("refusal differs from core: headers %v vs %v, body %q vs %q", got.Header(), core.Header(), got.Body.String(), core.Body.String())
				}
			})
		}
	}
}

// A key-checked route is answered before any legacy plugin route, whatever the overlap: without the key every
// request an AdminRoute matches gets 403, and the shared handler never runs.
func TestPluginAdminRouteBeatsOverlappingLegacy(t *testing.T) {
	for _, tc := range []struct{ legacy, admin, method, path string }{
		{"/example/", "POST /example/secure", "POST", "/example/secure"},
		{"POST /example/private", "POST /example/{id}", "POST", "/example/private"},
		{"POST /example/one", "/example/one", "POST", "/example/one"},
		{"HEAD /example/one", "GET /example/one", "HEAD", "/example/one"},
		{"/example/", "POST /example/{tail...}", "POST", "/example/a/b"},
	} {
		t.Run(tc.legacy+" vs "+tc.admin, func(t *testing.T) {
			ran := false
			h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { ran = true; w.WriteHeader(204) })
			legacy := pluginRegistry{{descriptor: factory.Plugin{Name: "legacy", Routes: []string{tc.legacy}}, route: h}}
			admin := pluginRegistry{{descriptor: factory.Plugin{Name: "protected", Routes: []string{tc.admin}}, adminRoute: h}}
			service := adminHandler("secret", nil, nil, nil, nil, &server{}, legacy, admin)
			out := httptest.NewRecorder()
			service.ServeHTTP(out, httptest.NewRequest(tc.method, tc.path, nil))
			if out.Code != 403 || ran {
				t.Fatalf("without the key: status %d, handler ran %v", out.Code, ran)
			}
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("Authorization", "Bearer secret")
			out = httptest.NewRecorder()
			service.ServeHTTP(out, req)
			if out.Code != 204 || !ran {
				t.Fatalf("with the key: status %d, handler ran %v", out.Code, ran)
			}
		})
	}
}

func TestPluginAdminRouteValidation(t *testing.T) {
	d := factory.Plugin{Name: "example/one", Version: "1", Routes: []string{"POST /example/{id}"}}
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for _, b := range []Binding{{Descriptor: d}, {Descriptor: d, Route: h, AdminRoute: h}, {Descriptor: d, AdminRoute: http.HandlerFunc(nil)}, {Descriptor: d, Route: http.HandlerFunc(nil)}} {
		r := NewRegistration(PluginSpec{Descriptor: d, Bind: func(PluginContext) Binding { return b }})
		if _, err := assemblePlugins([]Registration{r}, &registrationContext{}); err == nil {
			t.Fatal("invalid binding accepted")
		}
	}
	registry := pluginRegistry{{descriptor: d, adminRoute: h}}
	if err := registry.mountAdmin(http.NewServeMux()); err == nil {
		t.Fatal("missing key configuration accepted")
	}
	mux := http.NewServeMux()
	mux.Handle("POST /example/{other}", h)
	if err := registry.mountAdmin(mux, "secret"); err == nil {
		t.Fatal("conflicting route accepted")
	}
}

func TestPluginAdminRouteOnServiceMux(t *testing.T) {
	d := factory.Plugin{Name: "example/service", Version: "1", Routes: []string{"POST /example/service"}}
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	registry := pluginRegistry{{descriptor: d, adminRoute: h}}
	service := adminHandler("secret", nil, nil, nil, nil, &server{}, registry)
	for _, tc := range []struct {
		key  string
		want int
	}{{"", 403}, {"secret", 204}} {
		req := httptest.NewRequest("POST", "/example/service", nil)
		req.Header.Set("Authorization", "Bearer "+tc.key)
		out := httptest.NewRecorder()
		service.ServeHTTP(out, req)
		if out.Code != tc.want {
			t.Fatalf("key %q: %d", tc.key, out.Code)
		}
	}
	conflict := pluginRegistry{{descriptor: factory.Plugin{Name: "example/conflict", Routes: []string{"POST /notify"}}, adminRoute: h}}
	defer func() {
		if recover() == nil {
			t.Fatal("legacy route conflict accepted")
		}
	}()
	adminHandler("secret", nil, nil, nil, nil, &server{}, conflict)
}

func TestLegacyMainAdminMuxStillMounts(t *testing.T) {
	registrations := DefaultPlugins()
	registry, err := assemblePlugins(registrations, &registrationContext{registrations: registrations, home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	adminHandler("secret", nil, nil, nil, nil, &server{}, registry)
}

func TestLegacyPluginMethodMismatchFallsThrough(t *testing.T) {
	d := factory.Plugin{Name: "legacy", Routes: []string{"POST /security-watch/{env}"}}
	registry := pluginRegistry{{descriptor: d, route: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })}}
	service := adminHandler("secret", nil, nil, nil, nil, &server{}, registry)
	out := httptest.NewRecorder()
	service.ServeHTTP(out, httptest.NewRequest("GET", "/security-watch/staging", nil))
	if out.Code != 404 || out.Header().Get("Allow") != "" {
		t.Fatalf("got %d Allow %q", out.Code, out.Header().Get("Allow"))
	}
}

// A key-checked plugin route may not claim the whole admin API.
func TestPluginAdminRouteRejectsCatchAll(t *testing.T) {
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for _, pattern := range []string{"/", "GET /", "POST example.invalid/", "/{rest...}", "POST /{rest...}"} {
		t.Run(pattern, func(t *testing.T) {
			admin := pluginRegistry{{descriptor: factory.Plugin{Name: "greedy", Routes: []string{pattern}}, adminRoute: h}}
			defer func() {
				if problem := recover(); problem == nil || !strings.Contains(fmt.Sprint(problem), "would own every admin path") {
					t.Fatalf("expected a clear refusal, got %v", problem)
				}
			}()
			adminHandler("secret", nil, nil, nil, nil, &server{}, admin)
		})
	}
}
