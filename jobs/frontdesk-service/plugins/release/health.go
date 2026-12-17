package release

import (
	"context"
	"io"
	"net/http"
	"slices"
	"time"
)

// Sample is production health over one window, in the shape every signal returns.
type Sample struct {
	ErrorRate  float64       `json:"error_rate"`     // failed share of requests, 0 to 1
	LatencyP95 time.Duration `json:"latency_p95_ns"` // 95th percentile response time
	Volume     int           `json:"volume"`         // requests seen
}

// Signal reads production health. A new source (Datadog, Grafana, CloudWatch) is one more Signal.
type Signal interface {
	Sample(ctx context.Context, window time.Duration) (Sample, error)
}

// URLSignal probes a health URL through the window: a probe fails on a network error,
// a timeout or a status outside 2xx. It is the signal an install gets with no adapter.
type URLSignal struct {
	URL    string
	Every  time.Duration // between probes; 30s when zero
	Client *http.Client  // 10s timeout, no redirects, when nil
}

func (u URLSignal) Sample(ctx context.Context, window time.Duration) (Sample, error) {
	every := u.Every
	if every <= 0 {
		every = 30 * time.Second
	}
	client := u.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	end := time.Now().Add(window)
	var latencies []time.Duration
	failed := 0
	for {
		start := time.Now()
		healthy := u.probe(ctx, client)
		if ctx.Err() != nil { // a cancelled probe is not a failed one
			return Sample{}, ctx.Err()
		}
		if !healthy {
			failed++
		}
		latencies = append(latencies, time.Since(start))
		next := start.Add(every)
		if !next.Before(end) {
			break
		}
		if err := wait(ctx, time.Until(next)); err != nil {
			return Sample{}, err
		}
	}
	// the window lasts its full length, so a watch takes as long as configured
	if err := wait(ctx, time.Until(end)); err != nil {
		return Sample{}, err
	}
	slices.Sort(latencies)
	return Sample{
		ErrorRate:  float64(failed) / float64(len(latencies)),
		LatencyP95: latencies[(len(latencies)*95+99)/100-1],
		Volume:     len(latencies),
	}, nil
}

func (u URLSignal) probe(ctx context.Context, client *http.Client) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.URL, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	return err == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 // a body cut off is a failure too
}
