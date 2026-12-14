package frontdesk

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestSentCountsTheViewersOwnMessagesPerQuarterHour(t *testing.T) {
	st := spendStore(t)
	ctx := context.Background()
	pt := time.FixedZone("PT", -8*3600)
	msg := func(id, sender string, at time.Time, side bool) {
		l := InboxLine{ID: id, Sender: sender, At: at, Text: "x"}
		if side {
			l.Side = &SideHandoff{}
		}
		if err := st.addMessage(ctx, "bob", l); err != nil {
			t.Fatal(err)
		}
	}
	h := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	msg("a", "bob@staff.example.com", h.Add(5*time.Minute), false)
	msg("b", "bob@staff.example.com", h.Add(14*time.Minute).In(pt), false) // saved in another zone: still 10:00 UTC
	msg("g", "bob@staff.example.com", h.Add(20*time.Minute), false)        // the next quarter hour
	msg("c", "bob@staff.example.com", h.Add(3*time.Hour), false)
	msg("d", "bob@staff.example.com", h.Add(3*time.Hour), true) // a side chat's handoff: counted in side_sent
	msg("e", "factory-cards", h.Add(time.Minute), false)        // a card answer
	msg("f", "admin", h.Add(time.Minute), false)                // someone else
	if err := st.addSideSent(ctx, "s1", "bob@staff.example.com", h.Add(3*time.Hour+time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.addSideSent(ctx, "s2", "admin", h); err != nil {
		t.Fatal(err)
	}
	got, err := st.sent(ctx, "bob@staff.example.com")
	if err != nil {
		t.Fatal(err)
	}
	want := []sentQuarter{{h, 2}, {h.Add(15 * time.Minute), 1}, {h.Add(3 * time.Hour), 2}}
	if !slices.EqualFunc(got, want, func(a, b sentQuarter) bool { return a.At.Equal(b.At) && a.N == b.N }) {
		t.Errorf("sent = %+v, want %+v", got, want)
	}
	if got, _ := st.sent(ctx, "admin"); len(got) != 1 || got[0].N != 2 {
		t.Errorf("admin sent = %+v", got)
	}

	// each viewer gets only their own, in /live/activity
	allowed := filepath.Join(t.TempDir(), "allowed")
	if err := os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hd := newHandler(config{key: "k", login: "admin", allowedIPs: allowed, store: st})
	for who, n := range map[string]int{"bob@staff.example.com": 5, "admin": 2, "lena@staff.example.com": 0} {
		w := do(hd, "GET", "/live/activity?as="+who, "Bearer k", "")
		var a activity
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &a) != nil {
			t.Fatalf("%s = %d: %s", who, w.Code, w.Body)
		}
		sum := 0
		for _, s := range a.Sent {
			sum += s.N
		}
		if sum != n || a.Sent == nil {
			t.Errorf("%s: sent %d (%v), want %d", who, sum, a.Sent, n)
		}
	}
}
