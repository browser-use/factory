package frontdesk

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ghCountEvery is how often the server logs its GitHub requests.
const ghCountEvery = 10 * time.Minute

// maxCountKeys bounds the endpoints counted between reports; past it the rest count together as "other".
const maxCountKeys = 300

// RequestCount counts the server's requests to the GitHub API host by endpoint and answer and logs them every ghCountEvery, so
// which loop spends the hourly limit every session and task VM shares is read from the log, not guessed. Requests
// to any other host, such as a job log's download after its redirect, pass through uncounted.
type RequestCount struct {
	next http.RoundTripper // nil is http.DefaultTransport
	host string
	mu   sync.Mutex
	n    map[string]int
	// low hears once per hourly window that less than a fifth of the core limit is left, while there is time to act.
	low    func(text string)
	warned int64 // the latest X-RateLimit-Reset low heard about, so a late answer from an earlier window is not told again
}

func NewRequestCount(base string) *RequestCount {
	return &RequestCount{host: hostOf(base)}
}

func (c *RequestCount) RoundTrip(req *http.Request) (*http.Response, error) {
	next := c.next
	if next == nil {
		next = http.DefaultTransport
	}
	resp, err := next.RoundTrip(req)
	if req.URL.Host != c.host {
		return resp, err
	}
	answer := "no answer"
	if err == nil {
		answer = strconv.Itoa(resp.StatusCode)
	}
	key := req.Method + " " + endpointShape(req.URL.Path) + " " + answer
	c.mu.Lock()
	if c.n == nil {
		c.n = map[string]int{}
	}
	if _, ok := c.n[key]; !ok && len(c.n) >= maxCountKeys {
		key = "other " + answer
	}
	c.n[key]++
	text := ""
	if err == nil && c.low != nil {
		text = c.budgetLow(resp.Header)
	}
	c.mu.Unlock()
	if text != "" {
		c.low(text)
	}
	return resp, err
}

// budgetLow is the alert for an answer that leaves less than a fifth of the core limit, once per window; else "".
func (c *RequestCount) budgetLow(h http.Header) string {
	limit, _ := strconv.Atoi(h.Get("X-RateLimit-Limit"))
	left, err := strconv.Atoi(h.Get("X-RateLimit-Remaining"))
	reset, _ := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64)
	if h.Get("X-RateLimit-Resource") != "core" || err != nil || left*5 >= limit || reset <= c.warned {
		return ""
	}
	c.warned = reset
	return fmt.Sprintf("GitHub budget low: %d of %d requests left until %s; busiest since the last count: %s",
		left, limit, time.Unix(reset, 0).In(ist).Format("15:04 IST"), strings.Join(busiest(c.n, 5), ", "))
}

// hostOf is the host of an API base URL such as https://api.github.com.
func hostOf(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return u.Host
}

// endpointShape is a path with its numbers, commit SHAs and compare ranges replaced, so one endpoint's requests count together.
func endpointShape(path string) string {
	parts := strings.Split(strings.TrimPrefix(path, "/api/v3"), "/")
	for i, p := range parts {
		if _, err := strconv.Atoi(p); err == nil {
			parts[i] = "N"
		} else if len(p) == 40 && strings.Trim(p, "0123456789abcdef") == "" {
			parts[i] = "SHA"
		} else if i > 0 && parts[i-1] == "compare" {
			parts[i] = "RANGE"
		}
	}
	return strings.Join(parts, "/")
}

// report is the counts since the last report, which it clears: the total, the ones GitHub answered with anything but 304 (an
// authenticated 304 costs nothing; the rest may count against the limit) and the busiest endpoints.
func (c *RequestCount) Report() string {
	c.mu.Lock()
	n := c.n
	c.n = nil
	c.mu.Unlock()
	total, counted := 0, 0
	for k, v := range n {
		total += v
		if !strings.HasSuffix(k, " 304") && !strings.HasSuffix(k, " no answer") {
			counted += v
		}
	}
	return fmt.Sprintf("GitHub requests in the last %s: %d, %d answered other than 304; busiest: %s", ghCountEvery, total, counted, strings.Join(busiest(n, 12), ", "))
}

// busiest is the k most counted endpoints with their counts, most first.
func busiest(n map[string]int, k int) []string {
	keys := make([]string, 0, len(n))
	for key := range n {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b string) int { return cmpCount(n[b], n[a], a, b) })
	var top []string
	for _, key := range keys[:min(k, len(keys))] {
		top = append(top, fmt.Sprintf("%s: %d", key, n[key]))
	}
	return top
}

func cmpCount(x, y int, a, b string) int {
	if x != y {
		return x - y
	}
	return strings.Compare(a, b)
}
