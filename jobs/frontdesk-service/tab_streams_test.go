package frontdesk

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// openLive opens a live stream and reads up to its first heartbeat, by which time the stream is recorded.
func openLive(t *testing.T, ctx context.Context, url string) (*bufio.Scanner, io.Closer) {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(res.Body)
	for lines.Scan() {
		if lines.Text() == "event: heartbeat" {
			return lines, res.Body
		}
	}
	t.Fatalf("no heartbeat: %v", lines.Err())
	return nil, nil
}

// replacedThenEnded reports whether the stream says it was replaced and then ends.
func replacedThenEnded(lines *bufio.Scanner) bool {
	replaced := false
	for lines.Scan() {
		if lines.Text() == "event: replaced" {
			replaced = true
		}
	}
	return replaced
}

// 20 reloads of one tab leave that tab one live stream: each new one ends the one before, while another tab, another
// viewer and a page without a tab id keep theirs (factory-429).
func TestReloadsLeaveOneLiveStreamPerTab(t *testing.T) {
	s := &server{cfg: config{store: testStore(t)}, desks: &desks{}}
	srv := httptest.NewServer(http.HandlerFunc(s.liveStream))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	live := srv.URL + "/live/stream?as="
	other, otherBody := openLive(t, ctx, live+"admin&tab=tab-other-1")
	defer otherBody.Close()
	teammate, teammateBody := openLive(t, ctx, live+"carol&tab=tab-aaaaaaaa")
	defer teammateBody.Close()
	_, plainBody := openLive(t, ctx, live+"admin")
	defer plainBody.Close()
	var reloads []*bufio.Scanner
	var bodies []io.Closer
	for range 20 {
		l, b := openLive(t, ctx, live+"admin&tab=tab-aaaaaaaa")
		reloads, bodies = append(reloads, l), append(bodies, b)
	}
	defer func() {
		for _, b := range bodies {
			b.Close()
		}
	}()
	for i, l := range reloads[:19] {
		if !replacedThenEnded(l) {
			t.Fatalf("reload %d: the older stream was not replaced", i)
		}
	}
	s.tabs.mu.Lock()
	open := len(s.tabs.open)
	s.tabs.mu.Unlock()
	if open != 3 { // the reloaded tab, the other tab, the teammate; the page without a tab id is not recorded
		t.Fatalf("%d streams recorded, want 3", open)
	}
	// the newest, the other tab and the teammate still get their heartbeats
	for name, l := range map[string]*bufio.Scanner{"newest": reloads[19], "other tab": other, "teammate": teammate} {
		if !l.Scan() {
			t.Errorf("%s ended: %v", name, l.Err())
		}
	}
}

// Only the same viewer, path and query (tab id included) replaces a stream; a missing or malformed tab id never does.
func TestTabStreamsClaimKey(t *testing.T) {
	var ts tabStreams
	req := func(path string) *http.Request { return httptest.NewRequest(http.MethodGet, path, nil) }
	fired := func(c <-chan struct{}) bool {
		select {
		case <-c:
			return true
		default:
			return false
		}
	}
	a, releaseA := ts.claim("admin", req("/conversation/stream?as=admin&tab=tab-12345678&view=all"))
	b, _ := ts.claim("admin", req("/conversation/stream?as=admin&tab=tab-12345678")) // another query
	c, _ := ts.claim("carol", req("/conversation/stream?as=carol&tab=tab-12345678&view=all"))
	d, _ := ts.claim("admin", req("/live/stream?as=admin&tab=tab-12345678&view=all")) // another path
	if fired(a) || fired(b) || fired(c) || fired(d) {
		t.Fatal("a different viewer, path or query replaced a stream")
	}
	// queries that read alike but differ in bytes (Query drops a field with a semicolon) are different streams
	m, _ := ts.claim("admin", req("/live/stream?as=admin&tab=tab-12345678&x=1;y=2"))
	if _, _ = ts.claim("admin", req("/live/stream?as=admin&tab=tab-12345678&x=3;y=4")); fired(m) {
		t.Fatal("different malformed queries replaced each other")
	}
	if _, _ = ts.claim("admin", req("/conversation/stream?as=admin&tab=tab-12345678&view=all")); !fired(a) {
		t.Fatal("the same tab's stream was not replaced")
	}
	// a tab turned across the phone breakpoint: its phone stream (?open=1) replaces its desktop one, and back
	if !fired(d) {
		if _, _ = ts.claim("admin", req("/live/stream?as=admin&open=1&tab=tab-12345678&view=all")); !fired(d) {
			t.Fatal("the phone stream did not replace the desktop stream of the same tab")
		}
	}
	releaseA() // a replaced stream's release leaves its successor recorded
	if len(ts.open) != 6 {
		t.Fatalf("%d recorded, want 6", len(ts.open))
	}
	for _, q := range []string{"", "&tab=short", "&tab=has%20space1", "&tab=tab-12345678&tab=tab-87654321"} {
		e, release := ts.claim("admin", req("/live/stream?as=admin"+q))
		if e != nil {
			t.Errorf("tab %q: recorded", strings.TrimPrefix(q, "&"))
		}
		release()
	}
}
