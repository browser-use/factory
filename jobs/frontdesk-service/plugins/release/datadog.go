package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/factoryconfig"
)

// DatadogSignal reads health from three metric queries in the install's Datadog account.
// It observes the window that starts when Sample is called, then waits out Datadog's
// ingestion delay before it reads, so the window it judges is complete. Each Sample continues
// from where the last one ended, so a watch has no gaps; Restart starts afresh (after a deploy).
type DatadogSignal struct {
	Config   factoryconfig.Datadog
	API      string        // https://api.<site>/ when empty
	Lag      time.Duration // ingestion delay to wait out
	Client   *http.Client
	apiKey   string
	appKey   string
	timeNow  func() time.Time
	sleepFor func(context.Context, time.Duration) error
	next     time.Time // where the last window ended
}

// NewDatadogSignal reads the keys from their files.
func NewDatadogSignal(cfg factoryconfig.Datadog) (*DatadogSignal, error) {
	api, err := factoryconfig.Secret(cfg.APIKeyFile)
	if err != nil {
		return nil, fmt.Errorf("datadog api key: %w", err)
	}
	app, err := factoryconfig.Secret(cfg.AppKeyFile)
	if err != nil {
		return nil, fmt.Errorf("datadog app key: %w", err)
	}
	return &DatadogSignal{Config: cfg, Lag: 2 * time.Minute, apiKey: api, appKey: app}, nil
}

// Restart makes the next window start when it is sampled, not where the last one ended.
func (d *DatadogSignal) Restart() { d.next = time.Time{} }

func (d *DatadogSignal) Sample(ctx context.Context, window time.Duration) (Sample, error) {
	now, sleep := d.timeNow, d.sleepFor
	if now == nil {
		now = time.Now
	}
	if sleep == nil {
		sleep = wait
	}
	from := now()
	if window == 0 { // a check: the last five minutes, now
		from, window = from.Add(-5*time.Minute-d.Lag), 5*time.Minute
	} else {
		if !d.next.IsZero() {
			from = d.next // straight after the last window: no gap
		}
		if err := sleep(ctx, from.Add(window+d.Lag).Sub(now())); err != nil {
			return Sample{}, err
		}
		d.next = from.Add(window)
	}
	to := from.Add(window)
	requests, points, err := d.query(ctx, d.Config.Requests, from, to, sum)
	if err != nil {
		return Sample{}, err
	}
	if points == 0 { // no evidence either way: never call that healthy
		return Sample{}, errors.New("datadog: the requests query returned no data, so health cannot be judged; check the query, or use health.url for a service without steady traffic")
	}
	// A count with no events comes back with no points: no errors reported is zero errors.
	errs, _, err := d.query(ctx, d.Config.Errors, from, to, sum)
	if err != nil {
		return Sample{}, err
	}
	s := Sample{Volume: int(requests)}
	if requests > 0 {
		s.ErrorRate = min(1, errs/requests)
	}
	if d.Config.LatencyP95 != "" {
		ms, points, err := d.query(ctx, d.Config.LatencyP95, from, to, maximum)
		if err != nil {
			return Sample{}, err
		}
		if points == 0 { // requests came in, so a latency query without data is broken, not fast
			return Sample{}, errors.New("datadog: the latency_p95_ms query returned no data while requests did; check the query")
		}
		s.LatencyP95 = time.Duration(ms * float64(time.Millisecond))
	}
	return s, nil
}

// sum adds every point; maximum keeps the largest, the conservative read of a percentile series.
func sum(acc, v float64) float64     { return acc + v }
func maximum(acc, v float64) float64 { return max(acc, v) }

// Verify checks the queries over the last week, for setup: requests must have data, and errors
// that never reported anything in a week may be a wrong query, which it says.
func (d *DatadogSignal) Verify(ctx context.Context) (string, error) {
	to := time.Now().Add(-d.Lag)
	from := to.Add(-7 * 24 * time.Hour)
	if _, points, err := d.query(ctx, d.Config.Requests, from, to, sum); err != nil {
		return "", err
	} else if points == 0 {
		return "", errors.New("datadog: the requests query found no data in the last week")
	}
	if _, points, err := d.query(ctx, d.Config.Errors, from, to, sum); err != nil {
		return "", err
	} else if points == 0 {
		return "the errors query found no errors in the last week: make sure it counts the failures you care about", nil
	}
	return "", nil
}

// query runs one metric query over [from, to] and folds every point of every series; it also says how many points there were.
func (d *DatadogSignal) query(ctx context.Context, q string, from, to time.Time, fold func(float64, float64) float64) (float64, int, error) {
	api := d.API
	if api == "" {
		api = "https://api." + d.Config.Site + "/"
	}
	params := url.Values{"query": {q}, "from": {strconv.FormatInt(from.Unix(), 10)}, "to": {strconv.FormatInt(to.Unix(), 10)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api+"api/v1/query?"+params.Encode(), nil)
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("DD-API-KEY", d.apiKey)
	req.Header.Set("DD-APPLICATION-KEY", d.appKey)
	client := d.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, 0, fmt.Errorf("datadog query: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return 0, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		reason := strings.NewReplacer(d.apiKey, "[key]", d.appKey, "[key]").Replace(string(raw)) // redact, then cut
		reason = reason[:min(len(reason), 300)]
		return 0, 0, fmt.Errorf("datadog query: HTTP %d: %s", resp.StatusCode, reason)
	}
	var answer struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Series []struct {
			Points [][2]*float64 `json:"pointlist"`
		} `json:"series"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return 0, 0, fmt.Errorf("datadog query: %w", err)
	}
	if answer.Status != "ok" {
		// Datadog's own words, with the keys cut out in case it echoes them
		reason := strings.NewReplacer(d.apiKey, "[key]", d.appKey, "[key]").Replace(answer.Status + " " + answer.Error)
		return 0, 0, fmt.Errorf("datadog query: %s", reason)
	}
	total, points := 0.0, 0
	for _, series := range answer.Series {
		for _, p := range series.Points {
			if p[1] != nil {
				total, points = fold(total, *p[1]), points+1
			}
		}
	}
	return total, points, nil
}
