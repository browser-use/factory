package frontdesk

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	ghplugin "github.com/browser-use/factory/jobs/frontdesk-service/plugins/github"
)

func TestGitHubIngressAuthenticatesBeforeDispatch(t *testing.T) {
	secret := []byte("fixture secret")
	body := `{"repository":{"full_name":"example/repo"}}`
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(body))
	valid := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	calls := 0
	h := verifiedGitHubWebhook(secret, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusAccepted)
	}))
	for _, tc := range []struct {
		signature     string
		status, calls int
	}{
		{"", 401, 0}, {"sha256=" + strings.Repeat("0", 64), 401, 0}, {valid, 202, 1},
	} {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set("X-Hub-Signature-256", tc.signature)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || calls != tc.calls {
			t.Fatalf("signature %q: status %d calls %d", tc.signature, w.Code, calls)
		}
	}
}

// The webhook secret stays in the core: neither the plugin's configuration nor the Host it gets has a field that can hold
// or hand back bytes or text named or shaped like a secret.
func TestGitHubWebhookConfigHoldsNoSecret(t *testing.T) {
	bytesOrText := func(t reflect.Type) bool { return t == reflect.TypeFor[[]byte]() || t.Kind() == reflect.String }
	cfg := reflect.TypeFor[ghplugin.WebhookConfig]()
	for i := range cfg.NumField() {
		f := cfg.Field(i)
		yields := f.Type.Kind() == reflect.Func && f.Type.NumOut() > 0 && bytesOrText(f.Type.Out(0))
		if strings.Contains(strings.ToLower(f.Name), "secret") || f.Type == reflect.TypeFor[[]byte]() || yields {
			t.Fatalf("WebhookConfig.%s (%s) could carry the webhook secret into the plugin", f.Name, f.Type)
		}
	}
	host := reflect.TypeFor[pluginHost]()
	for i := range host.NumField() {
		if f := host.Field(i); strings.Contains(strings.ToLower(f.Name), "secret") {
			t.Fatalf("pluginHost.%s could carry the webhook secret into the plugin", f.Name)
		}
	}
}
