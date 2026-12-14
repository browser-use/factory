package frontdesk

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// An admin's tag of the factory bot reaches their own desk once, as a request with its link, message and thread parent, and
// gets one short reply in its thread; the sender is never a word that counts, and other lines are left alone.
func TestSlackRequests(t *testing.T) {
	st := testStore(t)
	var posts []string
	r := &slackRequests{st: st, now: func() time.Time { return ackStart },
		parent: func(_ context.Context, channel, thread string) (string, string, error) {
			if channel != "C9" || thread != "900.000001" {
				return "", "", errors.New("wrong parent")
			}
			return "Alice", "EU runs fail with 502 since the release", nil
		},
		post: func(_ context.Context, channel, thread, text string) (string, error) {
			posts = append(posts, channel+" "+thread+" "+text)
			return "", nil
		},
	}
	tag := slackLine{Kind: "slack", Channel: "general", ChannelID: "C9", TS: "1010.000001", Thread: "900.000001", User: "admin",
		UserID: slackPrimaryUser, Bot: true, Desk: primaryAdminLogin, Text: "<@" + slackFactoryBot + "> get it done",
		Link: "https://your-org.slack.com/archives/C9/p1010000001?thread_ts=900.000001"}
	top := tag
	top.TS, top.Thread, top.Desk, top.User, top.Text = "1020.000001", "", "bob", "Bob", "<@"+slackFactoryBot+"> new idea"
	other := tag
	other.TS, other.Desk = "1030.000001", ""
	ctx := context.Background()
	for range 2 { // a look done again hands the same lines again
		if err := r.heard(ctx, []slackLine{tag, top, other}); err != nil {
			t.Fatal(err)
		}
	}
	got := st.inbox(ctx, primaryAdminLogin)
	if len(got) != 1 {
		t.Fatalf("Admin's desk got %d lines: %+v", len(got), got)
	}
	for _, want := range []string{tag.Link, "get it done", "Alice", "EU runs fail with 502", "#general", "not an approval"} {
		if !strings.Contains(got[0].Text, want) {
			t.Fatalf("line %q lacks %q", got[0].Text, want)
		}
	}
	if wordCounts(got[0].Sender) {
		t.Fatalf("sender %q counts as a word", got[0].Sender)
	}
	if m := st.inbox(ctx, "bob"); len(m) != 1 || !strings.Contains(m[0].Text, "new idea") || strings.Contains(m[0].Text, "Alice") {
		t.Fatalf("Bob's desk got %+v", m)
	}
	if len(posts) != 2 || !strings.HasPrefix(posts[0], "C9 900.000001 ") || !strings.HasPrefix(posts[1], "C9 1020.000001 ") {
		t.Fatalf("posts = %q", posts)
	}
	a := ackTest(t).a
	if k := a.kind(ctx, slackLine{Kind: "slack", Channel: "general", ChannelID: "C9", TS: "1", UserID: "UOURS", Bot: true, Desk: "x", Shared: new(bool)}); k != "" {
		t.Fatalf("an admin's request also got issue acks: %q", k)
	}
}

// A failed read of the thread's first message never holds the feed: the request goes without it. A reply the bot can't post
// (a shared channel) is told to the desk. An admin's request never starts a customer's first-reply clock.
func TestSlackRequestFailures(t *testing.T) {
	st := testStore(t)
	now := time.Unix(1010, 0)
	parentErr := errors.New("ratelimited")
	r := &slackRequests{st: st, now: func() time.Time { return now },
		parent: func(context.Context, string, string) (string, string, error) {
			return "Alice", "the parent", parentErr
		},
		post: func(context.Context, string, string, string) (string, error) {
			return "", errors.New("the factory bot never posts in a shared channel")
		},
	}
	l := slackLine{Kind: "slack", Channel: "c-acme", ChannelID: "C7", TS: "1000.000001", Thread: "900.000001", User: "admin",
		Desk: primaryAdminLogin, Text: "<@" + slackFactoryBot + "> handle this", Link: "https://your-org.slack.com/archives/C7/p1000000001"}
	ctx := context.Background()
	if err := r.heard(ctx, []slackLine{l}); err != nil {
		t.Fatal(err)
	}
	parentErr = nil // already on the desk: not read again, not changed
	if err := r.heard(ctx, []slackLine{l}); err != nil {
		t.Fatal(err)
	}
	got := st.inbox(ctx, primaryAdminLogin)
	if len(got) != 2 || !strings.Contains(got[0].Text, "not read (ratelimited)") || !strings.Contains(got[1].Text, "did not go out") ||
		!strings.Contains(got[1].Text, l.Link) {
		t.Fatalf("inbox = %+v", got)
	}

}
