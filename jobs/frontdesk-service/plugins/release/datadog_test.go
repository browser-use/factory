package release

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/factoryconfig"
)

func TestDatadogSignal(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query" || r.Header.Get("DD-API-KEY") != "api" || r.Header.Get("DD-APPLICATION-KEY") != "app" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		q := r.URL.Query()
		from, _ := strconv.ParseInt(q.Get("from"), 10, 64)
		to, _ := strconv.ParseInt(q.Get("to"), 10, 64)
		if to-from != 300 || (from != 1_000_000 && from != 1_000_300 && from != 1_000_000-360) {
			t.Errorf("window %d..%d", from, to)
		}
		queries = append(queries, q.Get("query"))
		switch {
		case strings.Contains(q.Get("query"), "hits"):
			_, _ = w.Write([]byte(`{"status":"ok","series":[{"pointlist":[[1,600],[2,400]]},{"pointlist":[[1,null]]}]}`))
		case strings.Contains(q.Get("query"), "errors"):
			_, _ = w.Write([]byte(`{"status":"ok","series":[{"pointlist":[[1,30],[2,20]]}]}`))
		default:
			_, _ = w.Write([]byte(`{"status":"ok","series":[{"pointlist":[[1,120],[2,340.5]]}]}`))
		}
	}))
	defer srv.Close()
	var slept time.Duration
	d := &DatadogSignal{
		Config: factoryconfig.Datadog{Requests: "sum:trace.http.request.hits{service:shop}.as_count()",
			Errors: "sum:trace.http.request.errors{service:shop}.as_count()", LatencyP95: "p95:trace.http.request{service:shop}"},
		API: srv.URL + "/", Lag: time.Minute, apiKey: "api", appKey: "app",
		timeNow:  func() time.Time { return time.Unix(1_000_000, 0) },
		sleepFor: func(_ context.Context, d time.Duration) error { slept += d; return nil },
	}
	s, err := d.Sample(context.Background(), 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if s.Volume != 1000 || s.ErrorRate != 0.05 || s.LatencyP95 != 340500*time.Microsecond {
		t.Errorf("sample %+v", s)
	}
	if slept != 6*time.Minute {
		t.Errorf("waited %s, want the window plus the ingestion lag", slept)
	}
	if len(queries) != 3 {
		t.Errorf("queries %v", queries)
	}
	if _, err := d.Sample(context.Background(), 0); err != nil || slept != 6*time.Minute {
		t.Errorf("a check waited or failed: %v %s", err, slept)
	}
	d.apiKey = "wrong"
	if _, err := d.Sample(context.Background(), time.Second); err == nil || strings.Contains(err.Error(), "wrong") {
		t.Errorf("a refused key: %v", err)
	}
}

// No request data is no evidence: an error, never a healthy zero. No error data with requests is zero errors.
func TestDatadogMissingData(t *testing.T) {
	var requests string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("query") == "r" {
			_, _ = w.Write([]byte(requests))
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok","series":[{"pointlist":[[1,null]]}]}`))
	}))
	defer srv.Close()
	d := &DatadogSignal{Config: factoryconfig.Datadog{Requests: "r", Errors: "e"}, API: srv.URL + "/",
		sleepFor: func(context.Context, time.Duration) error { return nil }}
	requests = `{"status":"ok","series":[]}`
	if _, err := d.Sample(context.Background(), time.Minute); err == nil || !strings.Contains(err.Error(), "no data") {
		t.Errorf("no request data: %v", err)
	}
	if _, err := d.Verify(context.Background()); err == nil {
		t.Error("verify passed with no request data")
	}
	requests = `{"status":"ok","series":[{"pointlist":[[1,500]]}]}`
	s, err := d.Sample(context.Background(), time.Minute)
	if err != nil || s.Volume != 500 || s.ErrorRate != 0 {
		t.Errorf("requests without error data: %+v %v", s, err)
	}
	if note, err := d.Verify(context.Background()); err != nil || !strings.Contains(note, "no errors in the last week") {
		t.Errorf("verify: %q %v", note, err)
	}
	d.Config.LatencyP95 = "l" // answered with a null point only, like the errors query
	if _, err := d.Sample(context.Background(), time.Minute); err == nil || !strings.Contains(err.Error(), "latency_p95_ms") {
		t.Errorf("latency without data: %v", err)
	}
}

// Back-to-back windows are contiguous; a window after a pause (a deploy) starts fresh.
func TestDatadogWindowsHaveNoGaps(t *testing.T) {
	var froms []int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Query().Get("query"), "r") {
			f, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
			froms = append(froms, f)
		}
		_, _ = w.Write([]byte(`{"status":"ok","series":[{"pointlist":[[1,1]]}]}`))
	}))
	defer srv.Close()
	clock := time.Unix(1_000_000, 0)
	d := &DatadogSignal{Config: factoryconfig.Datadog{Requests: "r", Errors: "e"}, API: srv.URL + "/", Lag: 2 * time.Minute,
		timeNow:  func() time.Time { return clock },
		sleepFor: func(_ context.Context, by time.Duration) error { clock = clock.Add(by); return nil }}
	for range 2 {
		if _, err := d.Sample(context.Background(), 5*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	clock = clock.Add(10 * time.Minute) // a deploy
	d.Restart()
	if _, err := d.Sample(context.Background(), 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	want := []int64{1_000_000, 1_000_300, 1_000_000 + 300 + 300 + 120 + 600}
	if len(froms) != 3 || froms[0] != want[0] || froms[1] != want[1] || froms[2] != want[2] {
		t.Errorf("windows start at %v, want %v", froms, want)
	}
}

func TestDatadogErrorNeverShowsTheKeys(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"error","error":"bad key ` + r.Header.Get("DD-API-KEY") + ` / ` + r.Header.Get("DD-APPLICATION-KEY") + `"}`))
	}))
	defer srv.Close()
	d := &DatadogSignal{Config: factoryconfig.Datadog{Requests: "r", Errors: "e"}, API: srv.URL + "/", apiKey: "secret-api", appKey: "secret-app",
		sleepFor: func(context.Context, time.Duration) error { return nil }}
	_, err := d.Sample(context.Background(), time.Minute)
	if err == nil || strings.Contains(err.Error(), "secret-") || !strings.Contains(err.Error(), "bad key") {
		t.Errorf("error %v", err)
	}
}

// A key echoed across the cut-off point is redacted whole, never left as a prefix.
func TestDatadogHTTPErrorRedactsBeforeCutting(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(strings.Repeat("x", 290) + r.Header.Get("DD-API-KEY")))
	}))
	defer srv.Close()
	d := &DatadogSignal{Config: factoryconfig.Datadog{Requests: "r", Errors: "e"}, API: srv.URL + "/", apiKey: "secret-api-key-0123456789", appKey: "secret-app",
		sleepFor: func(context.Context, time.Duration) error { return nil }}
	_, err := d.Sample(context.Background(), time.Minute)
	if err == nil || strings.Contains(err.Error(), "secret-") || !strings.Contains(err.Error(), "HTTP 403") {
		t.Errorf("error %v", err)
	}
}
