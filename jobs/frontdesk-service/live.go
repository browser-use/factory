package frontdesk

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"
)

const writeTimeout = 15 * time.Second

// heartbeat is how often a stream with nothing to send says it is still there, below every idle timeout between the
// browser and this service. It is an event, not a comment, so the page sees it and opens again a stream that has gone
// quiet without closing (front-desk-stream.ts); every stream also sends one as it opens, which tells the page to watch.
var heartbeat = 10 * time.Second

const heartbeatEvent = "event: heartbeat\ndata: {}\n\n"

// streamMaxAge is how long a stream stays open before the server ends it. The browser reconnects by itself and gets a fresh
// page, so a stream whose reader went away without closing it (a proxy that kept the connection, a sleeping tab) cannot
// stay open and be rebuilt for for ever.
var streamMaxAge = 10 * time.Minute

// liveTasks serves the database's tasks. With ?done=1 it serves one page (offset, limit) of the finished ones instead,
// newest finished first, with how many there are, for the sidebar's Done folder. With ?open=1 it serves only the tasks
// not finished, with how many finished ones it left out by who asked: all the page shows until a tap (ios-safari-perf,
// web-desk-light: Admin's list is ~8 MB, its open part ~1%). With ?id= it serves that one task, when the viewer may see
// it: a task the page shows that the open list doesn't hold.
func (s *server) liveTasks(w http.ResponseWriter, r *http.Request) {
	if s.cfg.store == nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	q := r.URL.Query()
	done := q.Get("done") == "1"
	offset, err1 := strconv.Atoi(cmp.Or(q.Get("offset"), "0"))
	limit, err2 := strconv.Atoi(cmp.Or(q.Get("limit"), "30"))
	if done && (err1 != nil || err2 != nil || offset < 0 || limit < 1 || limit > 100) {
		fail(w, 400, "offset or limit (1 to 100) is invalid")
		return
	}
	snap, err := s.visibleSnapshot(r.Context(), who)
	if err != nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	if id := q.Get("id"); id != "" && !done {
		one := Tasks{AsOf: snap.AsOf, Tasks: []Task{}}
		for _, t := range snap.Tasks {
			if t.ID == id {
				one.Tasks = append(one.Tasks, t)
			}
		}
		respond(w, 200, one)
		return
	}
	if !done {
		if q.Get("open") == "1" {
			snap = openTasks(snap)
		}
		respond(w, 200, snap)
		return
	}
	finished := []Task{}
	for _, t := range snap.Tasks {
		if t.finished() {
			finished = append(finished, t)
		}
	}
	// a task finished by its deployed pull requests has no close time; its last update stands in
	at := func(t Task) time.Time {
		if t.closedAt.IsZero() {
			return t.Updated
		}
		return t.closedAt
	}
	slices.SortStableFunc(finished, func(a, b Task) int { return cmp.Or(at(b).Compare(at(a)), cmp.Compare(a.ID, b.ID)) })
	total := len(finished)
	start := min(offset, total)
	respond(w, 200, map[string]any{"as_of": snap.AsOf, "total": total, "tasks": finished[start : start+min(limit, total-start)]})
}

// finished says whether a task is done or cancelled, as the page's own Done filter does (TaskFilter.tsx).
func (t Task) finished() bool { return t.State == "done" || t.State == "cancelled" }

// openTasks is the list without its finished tasks, in a new slice (the snapshot's own is shared), with how many it left
// out by who asked.
func openTasks(snap Tasks) Tasks {
	type key struct{ asker, loop string }
	done := map[key]int{}
	for _, t := range snap.Tasks {
		if t.finished() {
			done[key{t.Asker, t.Loop}]++
		}
	}
	snap.Done = make([]DoneCount, 0, len(done))
	for k, n := range done {
		snap.Done = append(snap.Done, DoneCount{Asker: k.asker, Loop: k.loop, N: n})
	}
	slices.SortFunc(snap.Done, func(a, b DoneCount) int { return cmp.Or(cmp.Compare(a.Asker, b.Asker), cmp.Compare(a.Loop, b.Loop)) })
	snap.Tasks = slices.DeleteFunc(slices.Clone(snap.Tasks), Task.finished)
	return snap
}

// visibleSnapshot is the task list a viewer may see. visibleTo copies each task it keeps, not the whole list; their events
// and files stay shared with the cached snapshot, which the callers only read (a test login sees a handful of thousands).
func (s *server) visibleSnapshot(ctx context.Context, who string) (Tasks, error) {
	snap, err := s.cfg.store.sharedSnapshot(context.WithoutCancel(ctx))
	if err != nil {
		return Tasks{}, err
	}
	snap.Tasks = s.desks.visibleTo(who, snap.Tasks)
	for i := range snap.Tasks {
		snap.Tasks[i].Events = foldRepeats(snap.Tasks[i].Events)
	}
	return snap, nil
}

// foldRepeats shows each run of the same line as its first copy with the run's length (a loop once wrote one note 18,000
// times on a task); the first keeps a task's oldest event time, which the page sorts tasks without an ask time by. The
// stored rows stay. A list without a run comes back as it is, never copied.
func foldRepeats(events []TaskEvent) []TaskEvent {
	var out []TaskEvent
	for i := 0; i < len(events); {
		j := i + 1
		for j < len(events) && events[j].Text == events[i].Text && events[j].URL == events[i].URL && events[j].Kind == events[i].Kind {
			j++
		}
		e := events[j-1] // newest first, so the run's oldest
		if j-i > 1 {
			if out == nil {
				out = slices.Clone(events[:i:i])
			}
			e.Text += " ×" + thousands(j-i)
		}
		if out != nil {
			out = append(out, e)
		}
		i = j
	}
	if out == nil {
		return events
	}
	return out
}

// thousands writes n with a comma between each group of three digits.
func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// liveLeadTimes serves the time from the ask to live for the viewer's tasks in one segment (?segment=product, the default, or
// factory), for the Stats page.
func (s *server) liveLeadTimes(w http.ResponseWriter, r *http.Request) {
	if s.cfg.store == nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	segment := r.URL.Query().Get("segment")
	if segment == "" {
		segment = segmentProduct
	}
	if segment != segmentProduct && segment != segmentFactory {
		fail(w, 400, "segment must be product or factory")
		return
	}
	times, err := s.leadTimes.get(context.WithoutCancel(r.Context()), leadKey{who, segment})
	if err != nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	respond(w, 200, times)
}

type leadKey struct{ who, segment string }

func (s *server) buildLeadTimes(ctx context.Context, k leadKey) (LeadTimes, error) {
	prs, err := s.cfg.store.prAreasByTask(ctx)
	if err != nil {
		return LeadTimes{}, err
	}
	return s.cfg.store.leadTimes(ctx, func(t Task) bool {
		return segmentOf(t.Area, prs[t.ID]) == k.segment && len(s.desks.visibleTo(k.who, []Task{t})) == 1
	})
}

// liveStream sends the whole task list (?open=1: its open tasks) when a reader connects, then each task as soon as a write changes it, and a changed
// event naming a list (the cards, a card's chat) whenever it changes, for the page to read it again. A heartbeat event
// keeps proxies from closing it as idle. Server-sent events reconnect by themselves and get a fresh list.
func (s *server) liveStream(w http.ResponseWriter, r *http.Request) {
	if s.cfg.store == nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	rc := http.NewResponseController(w)
	// the server's read and write timeouts are for ordinary requests
	_ = rc.SetReadDeadline(time.Time{})
	changes, stop := s.cfg.store.subscribe()
	defer stop()
	replaced, release := s.tabs.claim(who, r)
	defer release()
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
	event := func(name string, v any) bool {
		raw, err := json.Marshal(v)
		return err == nil && send("event: %s\ndata: %s\n\n", name, raw)
	}
	// the heartbeat goes first, so the page watches this stream even while the list is read; a failed read ends the
	// stream, which the browser opens again by itself
	if !send(heartbeatEvent) {
		return
	}
	snap, err := s.visibleSnapshot(r.Context(), who)
	if err != nil {
		return
	}
	// the page's stream (?open=1) starts with the open tasks only; each changed task still follows, a finished one too,
	// so a task that finishes leaves the page's list
	if r.URL.Query().Get("open") == "1" {
		snap = openTasks(snap)
	}
	if !event("snapshot", snap) {
		return
	}
	// named tells the page a list changed, so it reads it again, through the reads that limit what each viewer gets; the
	// name alone says only that some card or card chat changed, so every reader, a test login too, is told
	named := func(topic string) bool { return event("changed", map[string]string{"topic": topic}) }
	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	life := time.NewTimer(streamMaxAge)
	defer life.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-stopping:
			return
		case <-life.C:
			return
		case <-replaced:
			send(replacedEvent)
			return
		case t, ok := <-changes.tasks:
			if !ok {
				return
			}
			t.Events = foldRepeats(t.Events)
			if len(s.desks.visibleTo(who, []Task{t})) == 1 && !event("task", t) {
				return
			}
		case <-changes.approvals:
			if !named("approvals") {
				return
			}
		case <-changes.cardChat:
			if !named("card-chat") {
				return
			}
		case <-tick.C:
			if !send(heartbeatEvent) {
				return
			}
		}
	}
}
