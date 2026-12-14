package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	chatWatchGap  = 250 * time.Millisecond // how often the files a chat is built from are checked for growth
	chatMediaWait = 3 * time.Second        // a file Front desk sent is copied after a read, so a page still waiting for a copy is rebuilt on this beat
)

// marksMemo shares the watch of a desk's marks between its streams: each stream looks every chatWatchGap, and every look
// lists and stats every transcript, so ten streams made forty of them a second.
type marksMemo struct {
	mu    sync.Mutex // guards the map only
	desks map[string]*deskMarks
}

type deskMarks struct {
	mu sync.Mutex // held while this desk's marks are read, so its streams wait for one look and other desks are not held up
	at time.Time
	v  string
}

// watchMarks is chatMarks, reused for up to chatWatchGap when another stream of the desk has just looked.
func (s *server) watchMarks(ctx context.Context, x *desk) string {
	m := &s.marks
	m.mu.Lock()
	if m.desks == nil {
		m.desks = map[string]*deskMarks{}
	}
	d := m.desks[x.id]
	if d == nil {
		d = &deskMarks{}
		m.desks[x.id] = d
	}
	m.mu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	if now := time.Now(); now.Sub(d.at) >= chatWatchGap {
		d.v, d.at = s.chatMarks(ctx, x), now
	}
	return d.v
}

// chatMarks is what a chat is built from, as cheap to read as a stat: it differs whenever the chat can have changed.
func (s *server) chatMarks(ctx context.Context, x *desk) string {
	var sb strings.Builder
	stat := func(p string) {
		if fi, err := os.Stat(p); err == nil {
			fmt.Fprintf(&sb, "%s:%d:%d;", p, fi.Size(), fi.ModTime().UnixNano())
		}
	}
	for _, p := range s.desks.finderFor(x).transcripts() {
		stat(p)
	}
	sb.WriteString(s.cfg.store.inboxMark(ctx, x.id) + ";" + s.cfg.store.fileMark(ctx, x.id) + ";" + s.cfg.store.tidyMark(ctx, x.id) + ";" + s.cfg.store.sayMark(ctx, x.id) + ";")
	_, busy := frontDeskState(s.cfg.sessionsDir, x.session)
	fmt.Fprintf(&sb, "busy=%t;cards=%d", busy, s.cfg.store.cardChanges.Load())
	return sb.String()
}

// pageCache keeps the newest page built for each desk and page size, so the streams of one desk share a build while the
// files it is made from are unchanged. One build of each page runs at a time; the others wait for it and take its result.
// Pages of other desks build alongside, so one desk's slow build never holds up another's.
type pageCache struct {
	mu    sync.Mutex // guards pages; never held through a build
	pages map[string]*cachedPage
}

type cachedPage struct {
	mu    sync.Mutex // held through a build of this page
	kept  bool       // a build is kept; until then marks, at and raw are empty
	marks string
	at    time.Time
	raw   []byte
}

// pageMaxAge bounds how long a page is shared, whatever the marks say, so a read that failed or a change the marks do not
// show is corrected within it.
const pageMaxAge = 30 * time.Second

// get returns the page for key as of marks, building it if the cached one is for other marks or older than pageMaxAge.
// A page is kept only if it is complete (build reports no pending media) and marks() still equals marks after the build,
// so a page that was built while the chat changed is never kept under marks it does not match.
func (c *pageCache) get(key, marks string, now time.Time, marksNow func() string, build func() ([]byte, bool, error)) ([]byte, bool, error) {
	c.mu.Lock()
	if c.pages == nil {
		c.pages = map[string]*cachedPage{}
	}
	p := c.pages[key]
	if p == nil {
		p = &cachedPage{}
		c.pages[key] = p
	}
	c.mu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.kept && p.marks == marks && now.Sub(p.at) < pageMaxAge {
		return p.raw, false, nil
	}
	raw, pending, err := build()
	if err == nil && !pending && marksNow() == marks {
		p.kept, p.marks, p.at, p.raw = true, marks, now, raw
	}
	return raw, pending, err
}

// chatPage is the encoded newest page of a desk's chat, as the stream sends it: the main chat, or with all the one
// chronological list (allChat).
func (s *server) chatPage(ctx context.Context, x *desk, size int, marks string, all bool) ([]byte, bool, error) {
	// read before the page cache's lock, which every desk's streams share
	tasks, labelled := s.threadInputs(ctx)
	if all {
		return s.pages.get(x.id+"/all/"+strconv.Itoa(size), marks, time.Now(), func() string { return s.chatMarks(ctx, x) }, func() ([]byte, bool, error) {
			items, busy, pending := s.itemsPending(ctx, x, true, true)
			raw, err := json.Marshal(allPage(items, busy, 0, size, tasks, labelled))
			return raw, pending, err
		})
	}
	return s.pages.get(x.id+"/"+strconv.Itoa(size), marks, time.Now(), func() string { return s.chatMarks(ctx, x) }, func() ([]byte, bool, error) {
		items, busy, pending := s.itemsPending(ctx, x, true, false)
		raw, err := json.Marshal(mainPage(items, busy, 0, size, tasks, labelled, nil))
		return raw, pending, err
	})
}

// conversationStream sends the newest page of the chat when a reader connects and again each time the chat changes: a
// message in the inbox or a block in the transcript. Every event is the whole page the poll would read, and a reply's
// words come only from the transcript, so each reply shows once. A heartbeat
// event keeps proxies from closing it as idle; server-sent events reconnect by themselves and get a fresh page.
func (s *server) conversationStream(w http.ResponseWriter, r *http.Request) {
	size := defaultPageSize
	if v := r.URL.Query().Get("page_size"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxPageSize {
			fail(w, 400, "page_size must be between 1 and "+strconv.Itoa(maxPageSize))
			return
		}
		size = n
	}
	all, ok := viewAll(r)
	if !ok {
		fail(w, 400, "view must be all, for the main chat with no filter, or left out")
		return
	}
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	x, ok := s.resolveDesk(w, who, r.URL.Query().Get("desk"))
	if !ok {
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{}) // the server's read and write timeouts are for ordinary requests
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("X-Accel-Buffering", "no")
	send := func(format string, args ...any) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(writeTimeout))
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	var last []byte
	var marks string
	var mediaPending bool
	// each stream's life is logged, so drops and reconnects can be counted: closed (the reader or a stopping service
	// ended it), max-age (the server's planned reconnect), replaced (the same tab opened it again) or write-failed
	var shown map[string]bool // the finished replies this stream has sent; nil until its first page
	opened, why := time.Now(), "closed"
	replaced, release := s.tabs.claim(who, r)
	defer release()
	log.Printf("chat stream open desk=%s as=%s", x.id, who)
	defer func() {
		log.Printf("chat stream end desk=%s as=%s after=%s reason=%s", x.id, who, time.Since(opened).Round(time.Second), why)
	}()
	// page reads the chat and sends it unless it is the page the reader already has.
	page := func(ctx context.Context) bool {
		if !x.exists { // a teammate's desk before their first message
			if last != nil {
				return true
			}
			last, _ = json.Marshal(pageOf(nil, false, 0, size)) //nolint:errchkjson // Empty items: only bools and ints are encoded, with no time values.
			shown = map[string]bool{}
			return send("event: conversation\ndata: %s\n\n", last)
		}
		if who == primaryAdminLogin {
			s.mu.Lock() // a message gets its time under this lock when it is stored, so none lands earlier than this mark
			markRead(x, time.Now())
			s.mu.Unlock()
		}
		marks = s.chatMarks(ctx, x)
		raw, pending, err := s.chatPage(ctx, x, size, marks, all)
		mediaPending = pending
		if err != nil || bytes.Equal(raw, last) {
			return true
		}
		last = raw
		if !send("event: conversation\ndata: %s\n\n", raw) {
			return false
		}
		replies := pageAnswers(raw)
		for _, r := range replies {
			if shown != nil && !shown[r.id] { // the first page of a stream only shows what was already there
				log.Printf("chat reply shown desk=%s as=%s reply=%s after=%s", x.id, who, r.id, r.waited.Round(time.Millisecond))
			}
		}
		if shown == nil {
			shown = map[string]bool{}
		}
		for _, r := range replies {
			shown[r.id] = true
		}
		return true
	}
	// a dropped stream comes back after a second instead of the browser's default of about three
	if !send("retry: 1000\n\n"+heartbeatEvent) || !page(context.WithoutCancel(r.Context())) {
		why = "write-failed"
		return
	}
	watch := time.NewTicker(chatWatchGap)
	defer watch.Stop()
	beat := time.NewTicker(heartbeat)
	defer beat.Stop()
	life := time.NewTimer(streamMaxAge)
	defer life.Stop()
	lastMedia := time.Now()
	for {
		changed := false
		select {
		case <-r.Context().Done():
			return
		case <-stopping:
			why = "service-stopping"
			return
		case <-life.C:
			why = "max-age"
			return
		case <-replaced:
			why = "replaced"
			send(replacedEvent)
			return
		case <-watch.C:
			if !x.exists { // the teammate's first message creates the desk
				if nx, ok := s.desks.lookup(x.id); ok {
					x = nx
					changed = true
				}
			} else {
				changed = s.watchMarks(r.Context(), x) != marks
			}
			if !changed && mediaPending && time.Since(lastMedia) >= chatMediaWait {
				changed, lastMedia = true, time.Now()
			}
		case <-beat.C:
			if !send(heartbeatEvent) {
				why = "write-failed"
				return
			}
			// a thread's state can change with no new message (a card answered, a worker ending): the page is read again,
			// rebuilt at most once per pageMaxAge for each desk, and sent only if it changed
			changed = true
		}
		if changed && !page(context.WithoutCancel(r.Context())) {
			why = "write-failed"
			return
		}
	}
}

// answer is a finished reply to a person's message, and how long ago that message was received.
type answer struct {
	id     string
	waited time.Duration
}

// pageAnswers reads a chat page, newest first: each finished reply with text directly above the message it answers. Later
// replies in a turn and replies to other sessions, whose messages are folded into them, have no message right below; nor
// does a reply above a service's line (cards, Codex, GitHub), which is no person's message.
func pageAnswers(raw []byte) []answer {
	var page struct {
		Items []struct {
			ID      string    `json:"id"`
			At      time.Time `json:"at"`
			Role    string    `json:"role"`
			Sender  string    `json:"sender"`
			Text    string    `json:"text"`
			Running bool      `json:"running"`
			Said    bool      `json:"said"`
		} `json:"items"`
	}
	if json.Unmarshal(raw, &page) != nil {
		return nil
	}
	var out []answer
	for i, it := range page.Items {
		if i+1 < len(page.Items) && it.Role == "front-desk" && !it.Running && !it.Said && it.ID != "" && it.Text != "" && isPerson(Item{Role: page.Items[i+1].Role, Sender: page.Items[i+1].Sender}) {
			out = append(out, answer{it.ID, time.Since(page.Items[i+1].At)})
		}
	}
	return out
}
