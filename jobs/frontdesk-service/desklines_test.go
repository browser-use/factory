package frontdesk

import (
	"context"
	"strings"
	"testing"
	"time"
)

func deskTexts(st *store, desk string) []string {
	var out []string
	for _, l := range st.inbox(context.Background(), desk) {
		if l.Sender != deskLinesSender {
			continue
		}
		out = append(out, l.Text)
	}
	return out
}

func TestCardPostAndAnswerReachTheAskersDesk(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	st.update(ctx, "rows", newTask("Rows"), nil, "")
	if err := st.setAsker(ctx, "rows", "lena"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	post := cardWrite{Action: "posted", Task: "rows", Title: "Pick a layout", Kind: "approval"}
	for range 2 { // a repeat is the same card and tells nothing new
		if err := st.recordCard(ctx, "1.1", post, now); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []cardWrite{{Action: "answered", Answer: "approved", By: "front-desk", Sender: "lena@staff.example.com"}, {Action: "answered", Answer: "cancelled"}} {
		if err := st.recordCard(ctx, "1.1", c, now); err != nil {
			t.Fatal(err)
		}
	}
	got := deskTexts(st, "lena")
	if len(got) != 2 || !strings.HasPrefix(got[0], "card posted · rows · Pick a layout · ") || !strings.HasPrefix(got[1], "card answered · rows · Pick a layout · approved by lena@staff.example.com · ") {
		t.Fatalf("lena's desk: %q", got)
	}
	if got := deskTexts(st, primaryAdminLogin); len(got) != 0 {
		t.Fatalf("Admin's desk got another desk's card: %q", got)
	}
	// nobody asked for it: Admin's desk; a replacement is not an answer, and an answer before its post is told by the post
	st.update(ctx, "solo", newTask("Solo"), nil, "")
	st.recordCard(ctx, "2.1", cardWrite{Action: "answered", Answer: "replaced", By: "ask"}, now)
	st.recordCard(ctx, "2.1", cardWrite{Action: "posted", Task: "solo"}, now)
	if got := deskTexts(st, primaryAdminLogin); len(got) != 1 || !strings.HasPrefix(got[0], "card posted · solo · approval · ") {
		t.Fatalf("Admin's desk: %q", got)
	}
}

func TestBlockedWorkerWithNoCardIsToldOnce(t *testing.T) {
	ctx := context.Background()
	s, now := deriveStore(t) // task "a" on session "w"
	s.update(ctx, "old", func(x *Task) { newTask("Old")(x); x.Session = "v" }, nil, "")
	blocked := func(names ...string) []agent {
		out := []agent{{Name: "other", State: "working", PID: 1}}
		for _, n := range names {
			out = append(out, agent{Name: n, State: "blocked", PID: 9, ID: "id-" + n})
		}
		return out
	}
	s.blocked = nil // as after a service restart: "v" is blocked already and is not told
	s.syncThreads(ctx, blocked("v"))
	s.syncThreads(ctx, append(blocked("v"), liveW...))
	*now = now.Add(time.Minute)
	s.syncThreads(ctx, blocked("v", "w"))
	if got := deskTexts(s, primaryAdminLogin); len(got) != 0 {
		t.Fatalf("told before the grace: %q", got)
	}
	*now = now.Add(blockedGrace)
	s.syncThreads(ctx, blocked("v", "w"))
	*now = now.Add(time.Minute)
	s.syncThreads(ctx, blocked("v", "w"))
	got := deskTexts(s, primaryAdminLogin)
	if len(got) != 1 || got[0] != "worker waiting · a · A · session w is blocked with no card open" {
		t.Fatalf("Admin's desk: %q", got)
	}
}

// peopleLines is a desk inbox without the service's card lines, for the tests about the other lines.
func peopleLines(ctx context.Context, st *store, desk string) []InboxLine {
	var out []InboxLine
	for _, l := range st.inbox(ctx, desk) {
		if l.Sender != deskLinesSender {
			out = append(out, l)
		}
	}
	return out
}

func TestAnswerBeforePostIsToldAndNewRunsAtMostHourly(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	st.update(ctx, "solo", newTask("Solo"), nil, "")
	now := time.Now()
	st.recordCard(ctx, "3.1", cardWrite{Action: "answered", Answer: "approved", Sender: primaryAdminLogin}, now)
	st.recordCard(ctx, "3.1", cardWrite{Action: "posted", Task: "solo", Title: "Go", Kind: "approval"}, now)
	if got := deskTexts(st, primaryAdminLogin); len(got) != 2 || !strings.HasPrefix(got[1], "card answered · solo · Go · approved by admin · ") {
		t.Fatalf("answer saved before its post: %q", got)
	}

	s, clock := deriveStore(t)
	for _, run := range []struct {
		id    string
		after time.Duration // since the run before
		hold  string        // what keeps the desk from hearing: a declared wait or an unanswered ask in the thread
		want  int
	}{
		{"one", 0, "", 1},
		{"two", 0, "", 1}, // blocked, working and blocked again within the hour
		{"three", blockedEvery, "wait", 1},
		{"four", blockedEvery, "card", 1},
		{"five", blockedEvery, "", 2},
	} {
		*clock = clock.Add(run.after)
		if run.hold == "card" {
			if err := s.writeCard(ctx, "4.1", cardWrite{Action: "posted", Task: "a", Kind: "ask", Post: `{"ts":"4.1","task":"a","needs":true}`}, *clock); err != nil {
				t.Fatal(err)
			}
		} else if run.id == "five" {
			if err := s.writeCard(ctx, "4.1", cardWrite{Action: "answered", Answer: "cancelled"}, *clock); err != nil {
				t.Fatal(err)
			}
		}
		if run.hold == "wait" {
			if err := s.setWait(ctx, "a", clock.Add(2*blockedGrace), "Bob's answer"); err != nil {
				t.Fatal(err)
			}
		}
		s.syncThreads(ctx, liveW)
		s.syncThreads(ctx, []agent{{Name: "w", State: "blocked", PID: 9, ID: run.id}})
		*clock = clock.Add(blockedGrace)
		s.syncThreads(ctx, []agent{{Name: "w", State: "blocked", PID: 9, ID: run.id}})
		if got := deskTexts(s, primaryAdminLogin); len(got) != run.want {
			t.Fatalf("run %s: got %d lines, want %d: %q", run.id, len(got), run.want, got)
		}
	}
}
