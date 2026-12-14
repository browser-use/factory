package frontdesk

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// tabID is the page's id for one browser tab (front-desk-stream.ts): random, kept in that tab's sessionStorage, so a
// reload sends the same one. It is a name, not a secret.
var tabID = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

// replacedEvent tells a page that the same tab opened this stream again, so this one ends and is not reopened as it is.
const replacedEvent = "event: replaced\ndata: {}\n\n"

// tabStreams ends a tab's older event stream when that tab opens the same one again. The proxies in front of this
// service do not pass on a browser that went away, so without it every reload, and every reopen of a silent stream, left
// the old stream open upstream for minutes; rapid reloads piled them up until the path to this service answered 429
// for everyone (factory-429).
type tabStreams struct {
	mu   sync.Mutex
	open map[string]*tabStream
}

type tabStream struct{ ended chan struct{} }

// claim records a stream under its viewer, path and query (which holds the tab id; open aside), ending the stream already
// there under the same key. The returned channel closes when a newer stream replaces this one; release, deferred by
// the caller, forgets it. A request without a valid tab id is never replaced and replaces nothing.
func (t *tabStreams) claim(who string, r *http.Request) (<-chan struct{}, func()) {
	q := r.URL.Query()
	if tabs := q["tab"]; len(tabs) != 1 || !tabID.MatchString(tabs[0]) {
		return nil, func() {}
	}
	// the query as sent (dashboard-go encodes it afresh, keys sorted, so the same stream always sends the same bytes),
	// without open: a phone's stream (?open=1) and a desktop's are the same stream of one tab, so a tab turned across the
	// phone breakpoint replaces its stream rather than keeping both open upstream
	parts := strings.Split(r.URL.RawQuery, "&")
	parts = slices.DeleteFunc(parts, func(p string) bool { return strings.HasPrefix(p, "open=") })
	key := who + "\n" + r.URL.Path + "\n" + strings.Join(parts, "&")
	mine := &tabStream{ended: make(chan struct{})}
	t.mu.Lock()
	if t.open == nil {
		t.open = map[string]*tabStream{}
	}
	if old := t.open[key]; old != nil {
		close(old.ended)
	}
	t.open[key] = mine
	t.mu.Unlock()
	return mine.ended, func() {
		t.mu.Lock()
		if t.open[key] == mine {
			delete(t.open, key)
		}
		t.mu.Unlock()
	}
}
