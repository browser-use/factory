package crosstalk

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestCrosstalkOpenPluginConfig(t *testing.T) {
	const base = "https://fixture.invalid"
	path := filepath.Join(t.TempDir(), "credential")
	if err := os.WriteFile(path, []byte("active\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := Open(Config{BaseURL: base, TokenFile: path})
	if err != nil {
		t.Fatal(err)
	}
	if client.base != base || client.path != path {
		t.Fatal("bootstrap did not use the assigned URL and token file")
	}
	first, second := client.newID(), client.newID()
	format := regexp.MustCompile(`^msg_[0-9a-f]{32}$`)
	if !format.MatchString(first) || !format.MatchString(second) || first == second {
		t.Fatalf("invalid operation IDs: %q %q", first, second)
	}
	if err := os.WriteFile(path+".next", []byte("staged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, runtime := Plugin(client, nil, 0)
	wrapped := runtime.Redact(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"value":"active\u0020and staged"}`))
		_, _ = w.Write([]byte("\n\"active staged\""))
	}))
	reply := httptest.NewRecorder()
	wrapped.ServeHTTP(reply, httptest.NewRequest(http.MethodGet, "/", nil))
	if got, want := reply.Body.String(), "{\"value\":\"[token] and [token]\"}\n\"[token] [token]\""; got != want {
		t.Fatalf("streamed response %q, want %q", got, want)
	}
}
