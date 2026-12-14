package slack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/jsonl"
)

// Replies people send in the bot's own DMs are heard as bot lines, each once, a thread reply to an old ask included, with the
// session that posted the ask; the bot's own posts, joins and messages before the floor are not. A DM that fails to read lets
// the others through and keeps the cursor, so it is read again.
func TestSlackFeedBotDMs(t *testing.T) {
	var d2Fails atomic.Bool
	d2Fails.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := map[string]any{"ok": true}
		q := r.URL.Query()
		switch r.URL.Path {
		case "/users.conversations":
			if q.Get("types") == "im,mpim" {
				reply["channels"] = []any{map[string]any{"id": "D1", "is_im": true, "user": "U9"}, map[string]any{"id": "D2", "is_im": true, "user": "U8"},
					map[string]any{"id": "G3", "is_mpim": true}}
			}
		case "/conversations.history":
			switch {
			case q.Get("channel") == "D2" && d2Fails.Load():
				reply = map[string]any{"ok": false, "error": "internal_error"}
			case q.Get("channel") == "G3":
				reply["messages"] = []any{map[string]any{"ts": "1068.000001", "user": "U9", "text": "in the group DM"}}
			case q.Get("channel") == "D1":
				reply["messages"] = []any{ // newest first
					map[string]any{"ts": "1066.000001", "subtype": "channel_join", "user": "U9", "text": "<@U9> has joined"},
					map[string]any{"ts": "1065.000001", "user": testBotUser, "bot_id": testBotID, "text": "another ask"},
					map[string]any{"ts": "1062.000001", "subtype": "file_share", "user": "U9", "text": "", "files": []any{map[string]any{"name": "notes.pdf"}}},
					map[string]any{"ts": "1060.000001", "user": "U9", "text": "a new DM to the bot"},
					map[string]any{"ts": "1055.000001", "subtype": "thread_broadcast", "user": "U9", "text": "also to the DM", "thread_ts": "800.000001"},
					map[string]any{"ts": "800.000001", "user": testBotUser, "bot_id": testBotID, "text": "feedback on part 1?",
						"thread_ts": "800.000001", "reply_count": 3.0, "latest_reply": "1055.000001"},
					map[string]any{"ts": "300.000001", "user": "U9", "text": "an old DM"},
				}
			}
		case "/conversations.replies":
			if q.Get("ts") == "800.000001" {
				reply["messages"] = []any{
					map[string]any{"ts": "800.000001", "user": testBotUser, "text": "feedback on part 1?", "thread_ts": "800.000001"},
					map[string]any{"ts": "350.000001", "user": "U9", "text": "an old reply", "thread_ts": "800.000001"},
					map[string]any{"ts": "1050.000001", "user": "U9", "text": "looks good, one nit", "thread_ts": "800.000001"},
					map[string]any{"ts": "1055.000001", "subtype": "thread_broadcast", "user": "U9", "text": "also to the DM", "thread_ts": "800.000001"},
				}
			}
		case "/users.info":
			reply["user"] = map[string]any{"real_name": "Example User"}
		case "/search.messages":
			reply["messages"] = map[string]any{"paging": map[string]any{"pages": 1}}
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer srv.Close()
	home := t.TempDir()
	f := newTestFeed(home)
	f.read.api, f.bot.api = srv.URL+"/", srv.URL+"/"
	if err := os.MkdirAll(filepath.Join(f.options.Jobs, "aaaaaaaa"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.options.Jobs, "aaaaaaaa", "state.json"), []byte(`{"name":"blog-publish-1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, l := range []Sent{ // log order is not time order: a backfill appends older posts
		{Action: "post", As: "bot", Channel: "D1", TS: "900.000001", Session: "bbbbbbbb-2222"},
		{Action: "post", As: "bot", Channel: "D1", TS: "900.500001", Thread: "800.000001", Session: "cccccccc-3333"},
		{Action: "post", As: "bot", Channel: "D1", TS: "800.000001", Session: "aaaaaaaa-1111"},
		{Action: "post", As: "bot", Channel: "D1", TS: "700.000001"},
		{Action: "post", As: "bot", Channel: "D1", TS: "1061.000001"}, // backfilled: no session
	} {
		if err := jsonl.Append(f.path("sent.jsonl"), l); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.writeFile(context.Background(), "cursor", "1000.000000"); err != nil {
		t.Fatal(err)
	}
	f.now = func() time.Time { return time.Unix(1070, 0) }
	ctx := context.Background()
	if err := f.look(ctx); err == nil {
		t.Fatal("a failed DM read did not fail the look")
	}
	if raw, _ := os.ReadFile(f.path("cursor")); string(raw) != "1000.000000" {
		t.Fatalf("cursor moved to %q after a failed DM read", raw)
	}
	d2Fails.Store(false)
	if err := f.look(ctx); err != nil { // reads the same messages again
		t.Fatal(err)
	}
	var got []Line
	inbox, _ := os.ReadFile(f.path("inbox.jsonl"))
	for _, raw := range slackFileLines(inbox) {
		var l Line
		if err := json.Unmarshal(raw, &l); err != nil {
			t.Fatal(err)
		}
		got = append(got, l)
	}
	want := []struct{ ts, thread, text, asked, channel, cid string }{
		{"1050.000001", "800.000001", "looks good, one nit", "blog-publish-1", "bot-dm", "D1"},
		{"1055.000001", "800.000001", "also to the DM", "blog-publish-1", "bot-dm", "D1"},
		{"1060.000001", "", "a new DM to the bot", "bbbbbbbb-2222", "bot-dm", "D1"},
		{"1062.000001", "", "(shared files: notes.pdf)", "", "bot-dm", "D1"},
		{"1068.000001", "", "in the group DM", "", "bot-group-dm", "G3"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.TS != w.ts || g.Thread != w.thread || g.Text != w.text || g.AskedBy != w.asked || !g.Bot || g.Aimed || g.Channel != w.channel || g.ChannelID != w.cid || g.GroupDM != (w.cid == "G3") ||
			g.User != "Example User" || g.Link != testConfig.slackPermalink(w.cid, w.ts, w.thread) {
			t.Fatalf("line %d = %+v, want %+v", i, g, w)
		}
	}
}
