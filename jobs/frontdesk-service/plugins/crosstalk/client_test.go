package crosstalk

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type crosstalkTestBroker http.HandlerFunc

func (broker crosstalkTestBroker) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	broker(rec, r)
	return rec.Result(), nil
}

func TestCrosstalkPreRequestErrorsAreNotDelivered(t *testing.T) {
	client := New(Config{BaseURL: ":invalid"})
	if _, err := client.Send(t.Context(), "agent", "hello", ""); !errors.Is(err, ErrNotDelivered) {
		t.Fatalf("request construction error = %v, want ErrNotDelivered", err)
	}
	if err := client.call(t.Context(), "agent_send", make(chan string), nil); !errors.Is(err, ErrNotDelivered) {
		t.Fatalf("marshal error = %v, want ErrNotDelivered", err)
	}
}

func TestCrosstalkErrorsHideTheToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad header "+r.Header.Get("Authorization"), http.StatusBadRequest)
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, Token: "secret-token"})
	_, err := c.Send(context.Background(), "a", "x", "")
	if err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("err %v", err)
	}
}

func TestCrosstalkRedactsEscapedTokenInBrokerErrors(t *testing.T) {
	const secret = "secret-token"
	const escaped = `sec\u0072et-token`
	var code int
	var body string
	c := New(Config{BaseURL: "https://crosstalk.example", Token: secret, Transport: crosstalkTestBroker(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	})})
	code, body = http.StatusBadRequest, `{"error":"Bearer `+escaped+`"}`
	if _, err := c.Agents(context.Background()); err == nil || !strings.Contains(err.Error(), "Bearer [token]") || strings.Contains(err.Error(), secret) {
		t.Fatalf("broker error did not redact the decoded token: %v", err)
	}
	code, body = http.StatusOK, `{"error":{"message":"Bearer `+escaped+`"}}`
	if _, err := c.Send(context.Background(), "agent", "hello", ""); err == nil || !strings.Contains(err.Error(), "Bearer [token]") || strings.Contains(err.Error(), secret) {
		t.Fatalf("tool error did not redact the decoded token: %v", err)
	}
}
