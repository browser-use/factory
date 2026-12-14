package frontdesk

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// A queued line waits out the desk's turn and goes one per turn, in order; a line sent now passes it, and an edit or
// delete works only while the line still waits.
func TestQueuedLinesGoOnePerTurnInOrder(t *testing.T) {
	d, p, cfg := channelFixture(t)
	ctx := context.Background()
	busy := true
	d.busy = func() bool { return busy }
	writeMessages(t, cfg.store, primaryAdminLogin,
		`{"id":"q1","at":"2026-11-04T10:00:00+05:30","sender":"admin","text":"one","queued":true}`,
		`{"id":"q2","at":"2026-11-04T10:00:01+05:30","sender":"admin","text":"two","queued":true}`,
		`{"id":"q3","at":"2026-11-04T10:00:02+05:30","sender":"admin","text":"three","queued":true}`,
		`{"id":"now","at":"2026-11-04T10:00:03+05:30","sender":"admin","text":"now"}`)
	d.flush(ctx)
	if got := p.ids(); got != "now" {
		t.Fatalf("while busy delivered %q, want only the line sent now", got)
	}
	if ok, err := cfg.store.editQueued(ctx, primaryAdminLogin, "admin", "q1", "one, edited", false); !ok || err != nil {
		t.Fatalf("edit while queued: %v %v", ok, err)
	}
	if ok, _ := cfg.store.editQueued(ctx, primaryAdminLogin, "mate", "q2", "x", true); ok {
		t.Fatal("someone else deleted a queued line")
	}
	if ok, err := cfg.store.editQueued(ctx, primaryAdminLogin, "admin", "q2", "", true); !ok || err != nil {
		t.Fatalf("delete while queued: %v %v", ok, err)
	}
	busy = false
	d.flush(ctx)
	d.flush(ctx) // the session has not been seen in the turn q1 started, so q3 waits
	if got := p.ids(); got != "now,q1" || p.got[1]["text"] != "one, edited" {
		t.Fatalf("after the turn delivered %q (%q)", got, p.got[1]["text"])
	}
	if ok, _ := cfg.store.editQueued(ctx, primaryAdminLogin, "admin", "q1", "late", false); ok {
		t.Fatal("edited a line that went")
	}
	busy = true
	d.flush(ctx)
	busy = false
	d.flush(ctx)
	if got := p.ids(); got != "now,q1,q3" {
		t.Fatalf("after the next turn delivered %q", got)
	}
	items := buildChat(nil, cfg.store.inbox(ctx, primaryAdminLogin), nil, "admin", false, false)
	for _, it := range items {
		if it.Queued {
			t.Fatalf("item %s still queued", it.ID)
		}
	}
}

// Queued lines show last and marked, and do not end the running turn on the page.
func TestQueuedItemsShowLast(t *testing.T) {
	_, _, cfg := channelFixture(t)
	ctx := context.Background()
	writeMessages(t, cfg.store, primaryAdminLogin,
		`{"id":"q1","at":"2026-11-04T10:00:00+05:30","sender":"admin","text":"one","queued":true}`,
		`{"id":"m2","at":"2026-11-04T10:00:05+05:30","sender":"admin","text":"two"}`)
	items := buildChat(nil, cfg.store.inbox(ctx, primaryAdminLogin), nil, "admin", false, false)
	if len(items) != 2 || items[0].ID != "q1" || !items[0].Queued || items[1].Queued {
		t.Fatalf("items %+v", items) // newest first
	}
}

// The routes: ?queued=1 stores a queued line; PATCH and DELETE change it while it waits, as its sender only.
func TestQueuedMessageRoutes(t *testing.T) {
	h, cfg := fixture(t)
	w := do(h, "POST", "/messages?queued=1", bearer, `{"sender":"admin","text":"later"}`)
	if w.Code != 202 {
		t.Fatalf("post %d %s", w.Code, w.Body)
	}
	var sent struct{ ID string }
	_ = json.Unmarshal(w.Body.Bytes(), &sent)
	if in := cfg.store.inbox(context.Background(), primaryAdminLogin); len(in) != 1 || !in[0].Queued {
		t.Fatalf("inbox %+v", in)
	}
	if w := do(h, "PATCH", "/messages/"+sent.ID+"?as=admin", bearer, `{"text":"later, edited"}`); w.Code != 200 {
		t.Fatalf("patch %d %s", w.Code, w.Body)
	}
	if w := do(h, "PATCH", "/messages/"+sent.ID+"?as=admin", bearer, `{"text":" "}`); w.Code != 400 {
		t.Fatalf("blank patch %d", w.Code)
	}
	if in := cfg.store.inbox(context.Background(), primaryAdminLogin); in[0].Text != "later, edited" {
		t.Fatalf("text %q", in[0].Text)
	}
	if w := do(h, "DELETE", "/messages/"+sent.ID+"?as=admin", bearer, ""); w.Code != 200 {
		t.Fatalf("delete %d %s", w.Code, w.Body)
	}
	if w := do(h, "DELETE", "/messages/"+sent.ID+"?as=admin", bearer, ""); w.Code != 409 {
		t.Fatalf("second delete %d", w.Code)
	}
}

// A released line the channel did not take is queued again, so it waits for the busy session; a new deliverer (a
// restart) does not release the next queued line before a turn has been seen.
func TestQueuedLineWaitsAgainAfterAFailedPostAndAfterARestart(t *testing.T) {
	d, p, cfg := channelFixture(t)
	ctx := context.Background()
	busy := false
	d.busy = func() bool { return busy }
	d.released = d.released.AddDate(0, 0, -1) // as if the last release was long ago
	writeMessages(t, cfg.store, primaryAdminLogin,
		`{"id":"q1","at":"2026-11-04T10:00:00+05:30","sender":"admin","text":"one","queued":true}`,
		`{"id":"q2","at":"2026-11-04T10:00:01+05:30","sender":"admin","text":"two","queued":true}`)
	p.status = http.StatusServiceUnavailable
	d.flush(ctx)
	if in := cfg.store.inbox(ctx, primaryAdminLogin); !in[0].Queued {
		t.Fatal("a failed release did not go back to queued")
	}
	p.mu.Lock()
	p.status = http.StatusOK
	p.mu.Unlock()
	busy = true
	d.flush(ctx)
	if got := p.ids(); got != "" {
		t.Fatalf("delivered %q while busy", got)
	}
	busy = false
	d.flush(ctx)
	if got := p.ids(); got != "q1" {
		t.Fatalf("delivered %q after the turn", got)
	}
	restarted := newDeliverer(cfg.store, primaryAdminLogin, d.okPath, d.url, d.key)
	restarted.busy = d.busy
	restarted.flush(ctx)
	if got := p.ids(); got != "q1" {
		t.Fatalf("a restart released %q without a turn", got)
	}
}

// Steer sends a queued line now; up and down reorder the waiting lines, which then go in the new order.
func TestSteerAndMoveQueued(t *testing.T) {
	h, cfg := fixture(t)
	ctx := context.Background()
	ids := []string{}
	for _, text := range []string{"a", "b", "c"} {
		w := do(h, "POST", "/messages?queued=1", bearer, `{"sender":"admin","text":"`+text+`"}`)
		var sent struct{ ID string }
		_ = json.Unmarshal(w.Body.Bytes(), &sent)
		ids = append(ids, sent.ID)
	}
	order := func() string {
		var s string
		for _, l := range cfg.store.inbox(ctx, primaryAdminLogin) {
			if l.Queued {
				s += l.Text
			}
		}
		return s
	}
	if w := do(h, "POST", "/messages/"+ids[2]+"/up?as=admin", bearer, ""); w.Code != 200 || order() != "acb" {
		t.Fatalf("up: %d %q", w.Code, order())
	}
	if w := do(h, "POST", "/messages/"+ids[0]+"/up?as=admin", bearer, ""); w.Code != 409 {
		t.Fatalf("first up: %d", w.Code)
	}
	if w := do(h, "POST", "/messages/"+ids[0]+"/down?as=admin", bearer, ""); w.Code != 200 || order() != "cab" {
		t.Fatalf("down: %d %q", w.Code, order())
	}
	if w := do(h, "POST", "/messages/"+ids[1]+"/steer?as=admin", bearer, ""); w.Code != 200 || order() != "ca" {
		t.Fatalf("steer: %d %q", w.Code, order())
	}
	if w := do(h, "POST", "/messages/"+ids[1]+"/steer?as=admin", bearer, ""); w.Code != 409 {
		t.Fatalf("second steer: %d", w.Code)
	}
	if w := do(h, "POST", "/messages/"+ids[0]+"/steer?as=mate", bearer, ""); w.Code == 200 {
		t.Fatal("someone else steered it")
	}
	if w := do(h, "POST", "/messages/"+ids[0]+"/nope?as=admin", bearer, ""); w.Code != 404 {
		t.Fatalf("unknown action: %d", w.Code)
	}
}

// A move made after a pass read the queue is kept: the pass releases only the desk's first waiting line.
func TestReleaseTakesOnlyTheFirstWaitingLine(t *testing.T) {
	_, _, cfg := channelFixture(t)
	ctx := context.Background()
	writeMessages(t, cfg.store, primaryAdminLogin,
		`{"id":"q1","at":"2026-11-04T10:00:00+05:30","sender":"admin","text":"one","queued":true}`,
		`{"id":"q2","at":"2026-11-04T10:00:01+05:30","sender":"admin","text":"two","queued":true}`)
	if ok, err := cfg.store.moveQueued(ctx, primaryAdminLogin, "admin", "q2", true); !ok || err != nil {
		t.Fatalf("move: %v %v", ok, err)
	}
	if _, ok, _ := cfg.store.release(ctx, "q1", time.Now(), true); ok {
		t.Fatal("released q1, which is no longer first")
	}
	if l, ok, _ := cfg.store.release(ctx, "q2", time.Now(), true); !ok || l.Text != "two" {
		t.Fatalf("release q2: %v %+v", ok, l)
	}
}
