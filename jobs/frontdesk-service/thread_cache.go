package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// threadCache shares one build of a desk's chat between the reads of its threads. Each read rebuilt the whole chat under
// the parse lock, so a thread opened in 0.4 to 2 seconds and the page could not read threads ahead. A build is kept while the files it is made from are
// unchanged (chatMarks), at most pageMaxAge, as the streams' pageCache is; each thread's page is encoded once from it.
type threadCache struct {
	mu    sync.Mutex // guards the map and each desk's read time
	desks map[string]*deskThreads
}

type deskThreads struct {
	read    time.Time  // its last read, under threadCache.mu: a desk nobody read for pageMaxAge is let go
	readers int        // the reads under way, under threadCache.mu: a desk being read is never let go, so they share its build
	mu      sync.Mutex // held through a build, so a desk's readers wait for one build and other desks are not held up
	marks   string
	at      time.Time
	busy    bool
	threads map[string][]Item // each task's items, newest first
	pages   map[string][]byte // each task's whole thread as encoded, once asked for
}

// threadPage is the encoded read of a task's whole thread on a desk, as GET /conversation?task= answers it.
func (s *server) threadPage(ctx context.Context, x *desk, task string) ([]byte, error) {
	c := &s.threads
	now := time.Now()
	c.mu.Lock()
	if c.desks == nil {
		c.desks = map[string]*deskThreads{}
	}
	for id, d := range c.desks {
		if d.readers == 0 && now.Sub(d.read) >= pageMaxAge {
			delete(c.desks, id)
		}
	}
	d := c.desks[x.id]
	if d == nil {
		d = &deskThreads{}
		c.desks[x.id] = d
	}
	d.read = now
	d.readers++
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		d.readers--
		c.mu.Unlock()
	}()
	d.mu.Lock()
	defer d.mu.Unlock()
	marks := s.chatMarks(ctx, x)
	if d.marks != marks || now.Sub(d.at) >= pageMaxAge {
		items, busy, pending := s.itemsPending(ctx, x, false, false)
		threads := map[string][]Item{}
		for _, it := range items {
			if it.Task != "" {
				threads[it.Task] = append(threads[it.Task], it)
			}
		}
		// a build is kept only when it is complete and the chat did not change while it ran, as in pageCache.get
		d.marks, d.at = "", time.Time{}
		if !pending && s.chatMarks(ctx, x) == marks {
			d.marks, d.at = marks, now
		}
		d.busy, d.threads, d.pages = busy, threads, map[string][]byte{}
	}
	if raw, ok := d.pages[task]; ok {
		return raw, nil
	}
	// limitPage changes the items it trims, so each thread is encoded once and kept encoded, as respond writes it
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(pageOf(d.threads[task], d.busy, 0, maxThreadSize)); err != nil {
		return nil, err
	}
	d.pages[task] = b.Bytes()
	return b.Bytes(), nil
}

func respondRaw(w http.ResponseWriter, raw []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}
