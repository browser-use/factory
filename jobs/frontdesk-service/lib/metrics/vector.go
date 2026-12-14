// Package metrics reads instant-query values from a Prometheus-compatible metrics endpoint.
package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
)

// maxBody bounds one answer: today's largest query, one value per project, is far smaller, and a query a plugin asks
// for through the core must not make the core read without limit.
const maxBody = 16 << 20

// Vector is an instant query's value per value of label ("" is the one series of an aggregate). NaN and Inf are not
// measurements, so they are left out.
func Vector(ctx context.Context, client *http.Client, base, query, label string) (map[string]float64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/query?"+url.Values{"query": {query}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxBody {
		return nil, fmt.Errorf("response over %d MiB", maxBody>>20)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	var out struct {
		Status string `json:"status"`
		Data   struct {
			Result []struct {
				Metric map[string]string `json:"metric"`
				Value  [2]any            `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out.Status != "success" || out.Data.Result == nil {
		return nil, fmt.Errorf("query answered status %q", out.Status)
	}
	values := map[string]float64{}
	for _, r := range out.Data.Result {
		text, _ := r.Value[1].(string)
		v, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, fmt.Errorf("value %q: %w", text, err)
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		values[r.Metric[label]] = v
	}
	return values, nil
}
