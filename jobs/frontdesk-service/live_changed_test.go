package frontdesk

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The live stream names the cards and the card chats as soon as either changes, so the page reads them again at once
// instead of on a timer; a name carries nothing else.
func TestLiveStreamNamesChangedLists(t *testing.T) {
	st := testStore(t)
	s := &server{cfg: config{store: st}, desks: &desks{}} // no tasks, so no desk is read
	srv := httptest.NewServer(http.HandlerFunc(s.liveStream))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/live/stream?as=admin", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	next := func() string { // the next event's name and data
		var ev []string
		for lines.Scan() {
			l := lines.Text()
			if l == "" && len(ev) > 0 {
				return strings.Join(ev, " ")
			}
			if strings.HasPrefix(l, "event: ") || strings.HasPrefix(l, "data: ") {
				ev = append(ev, l)
			}
		}
		t.Fatalf("stream ended: %v", lines.Err())
		return ""
	}
	if got := next(); got != "event: heartbeat data: {}" {
		t.Fatalf("first event %q", got)
	}
	if got := next(); !strings.HasPrefix(got, "event: snapshot") {
		t.Fatalf("first event %q", got)
	}
	if err := st.writeCard(ctx, "1.2", cardWrite{Action: "posted", Task: "f", Kind: "approval", Post: "{}"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := next(); got != `event: changed data: {"topic":"approvals"}` {
		t.Errorf("card write: %q", got)
	}
	if err := st.addChat(ctx, "1.2", primaryAdminLogin, "looks good", false, nil); err != nil {
		t.Fatal(err)
	}
	if got := next(); got != `event: changed data: {"topic":"card-chat"}` {
		t.Errorf("card chat: %q", got)
	}
}

// Any number of card writes costs a reader one wake-up per list and never drops it; its tasks still arrive.
func TestLiveSubFlagsCoalesce(t *testing.T) {
	st := testStore(t)
	sub, stop := st.subscribe()
	defer stop()
	for range 500 {
		st.cardsChanged()
		st.cardChatChanged()
	}
	st.publish(Task{ID: "t"})
	if len(sub.approvals) != 1 || len(sub.cardChat) != 1 {
		t.Fatalf("flags %d %d", len(sub.approvals), len(sub.cardChat))
	}
	if got, ok := <-sub.tasks; !ok || got.ID != "t" {
		t.Fatalf("task %+v %v", got, ok)
	}
}

// A quiet stream sends its heartbeat as an event, not a comment: the browser hides comments from the page, which then
// could not tell a quiet stream from a dead one (front-desk-stream.ts opens again one that is silent too long).
func TestLiveStreamHeartbeatIsAnEvent(t *testing.T) {
	was := heartbeat
	heartbeat = 20 * time.Millisecond
	defer func() { heartbeat = was }()
	s := &server{cfg: config{store: testStore(t)}, desks: &desks{}}
	srv := httptest.NewServer(http.HandlerFunc(s.liveStream))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/live/stream?as=admin", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	beats := 0 // the one sent as the stream opens, then a timed one
	for lines.Scan() {
		if strings.HasPrefix(lines.Text(), ":") {
			t.Fatalf("comment line %q", lines.Text())
		}
		if lines.Text() == "event: heartbeat" {
			if beats++; beats == 2 {
				return
			}
		}
	}
	t.Fatalf("stream ended with no heartbeat event: %v", lines.Err())
}
