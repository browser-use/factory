package slack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// An admin tagging the factory bot, the reader included, is heard with the admin's desk; the reader's other messages and
// a teammate's tag of the bot stay as they were.
func TestSlackFeedAdminTags(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": map[string]any{"real_name": "Name " + r.URL.Query().Get("user")}})
	}))
	defer srv.Close()
	f := newTestFeed(t.TempDir())
	f.cfg.Admins = map[string]string{testReaderUser: "example-sender", "UADMIN2": "second"}
	f.read.api = srv.URL + "/"
	f.now = func() time.Time { return time.Unix(1000, 0) }
	ch := map[string]any{"id": "C9", "name": "general"}
	m := func(user, text string) map[string]any {
		return map[string]any{"ts": "1010.000001", "user": user, "text": text,
			"permalink": "https://x.slack.com/archives/C9/p1010000001?thread_ts=900.000001&cid=C9"}
	}
	ctx := context.Background()
	for _, c := range []struct {
		user, text, desk string
		heard, bot       bool
	}{
		{testReaderUser, "<@" + testBotUser + "> get it done", "example-sender", true, true},
		{"UADMIN2", "<@" + testBotUser + "> look at this", "second", true, true},
		{testReaderUser, "my own chatter", "", false, false},
		{"U3", "<@" + testBotUser + "> which PR broke it?", "", true, true},
		{testBotUser, "<@" + testBotUser + "> the bot itself", "", false, false},
	} {
		l, ok := f.line(ctx, m(c.user, c.text), ch)
		if ok != c.heard || l.Desk != c.desk || l.Bot != c.bot {
			t.Fatalf("%s %q: heard %v desk %q bot %v, want %v %q %v", c.user, c.text, ok, l.Desk, l.Bot, c.heard, c.desk, c.bot)
		}
		if ok && l.Thread != "900.000001" {
			t.Fatalf("thread = %q", l.Thread)
		}
	}
}

// An admin's tag the reader's search can't find still comes: in a channel only the bot is in, read from its history, and in the
// bot's own DMs; a DM to the bot without the tag stays the Slack session's (a reply to a session's question).
func TestSlackFeedAdminTagsBeyondSearch(t *testing.T) {
	tag := "<@" + testBotUser + "> ship it"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q, reply := r.URL.Query(), map[string]any{"ok": true}
		switch r.URL.Path {
		case "/search.messages":
			reply["messages"] = map[string]any{"paging": map[string]any{"pages": 1}, "matches": []any{}}
		case "/users.conversations":
			if q.Get("types") == "im,mpim" {
				reply["channels"] = []any{map[string]any{"id": "D5", "is_im": true}}
			} else {
				reply["channels"] = []any{map[string]any{"id": "C8", "name": "private-ops", "is_private": true}}
			}
		case "/conversations.history":
			if q.Get("channel") == "C8" {
				reply["messages"] = []any{map[string]any{"ts": "1020.000001", "user": "UADMIN2", "text": tag},
					map[string]any{"ts": "1021.000001", "user": "U3", "text": tag}}
			} else {
				reply["messages"] = []any{map[string]any{"ts": "1030.000001", "user": testReaderUser, "text": tag},
					map[string]any{"ts": "1031.000001", "user": testReaderUser, "text": "yes, that one"}}
			}
		case "/users.info":
			reply["user"] = map[string]any{"real_name": "Name " + q.Get("user")}
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer srv.Close()
	f := newTestFeed(t.TempDir())
	f.cfg.Admins = map[string]string{testReaderUser: "example-sender", "UADMIN2": "second"}
	f.read.api, f.bot.api = srv.URL+"/", srv.URL+"/"
	f.now = func() time.Time { return time.Unix(1100, 0) }
	batch, err := f.collect(context.Background(), 1000, map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, l := range batch.Lines {
		got[l.ChannelID+"/"+l.TS] = l.Desk
	}
	want := map[string]string{"C8/1020.000001": "second", "D5/1030.000001": "example-sender", "D5/1031.000001": ""}
	if len(got) != len(want) {
		t.Fatalf("lines = %+v", batch.Lines)
	}
	for k, v := range want {
		if d, ok := got[k]; !ok || d != v {
			t.Fatalf("%s: desk %q heard %v, want %q", k, d, ok, v)
		}
	}
}
