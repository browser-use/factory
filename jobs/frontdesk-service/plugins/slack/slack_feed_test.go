package slack

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The feed hears DMs, tags of Example Sender or the factory bot and the conversations issues are filed from, never Example Sender's or the bot's
// own messages, oldest first and each once, even when a later look reaches back over them or a torn line was left by a failed append.
func TestSlackFeedLooks(t *testing.T) {
	ch := func(id, name string, flags ...string) map[string]any {
		c := map[string]any{"id": id, "name": name}
		for _, f := range flags {
			c[f] = true
		}
		return c
	}
	match := func(ts, user, text string, c map[string]any) map[string]any {
		return map[string]any{"ts": ts, "user": user, "text": text, "channel": c,
			"permalink": "https://x.slack.com/archives/" + c["id"].(string) + "/p1?thread_ts=900.000001&cid=" + c["id"].(string)}
	}
	matches := []any{ // newest first, as search sorts them
		match("1060.000001", "U2", "status of the EU fix?", ch("D1", "U2", "is_im")),
		match("1050.000001", testBotUser, "the bot's own reply", ch("C7654321", "project-one")),
		match("1040.000001", testReaderUser, "Example Sender's own message", ch("D1", "U2", "is_im")),
		match("1030.000001", "U3", "random chat", ch("C9", "shitposting")),
		match("1025.000001", "U3", "<@"+testBotUser+"> which PR broke it?", ch("C9", "shitposting")),
		match("1020.000001", "U3", "<@"+testReaderUser+"> can you review?", ch("C9", "shitposting")),
		match("1010.000001", "U4", "runs fail with 502", ch("C7", "c-acme", "is_shared", "is_ext_shared")),
		match("100.000001", "U4", "below the floor", ch("C7", "c-acme")),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := map[string]any{"ok": true}
		switch r.URL.Path {
		case "/search.messages":
			reply["messages"] = map[string]any{"paging": map[string]any{"pages": 1}, "matches": matches}
		case "/users.info":
			reply["user"] = map[string]any{"real_name": "Name " + r.URL.Query().Get("user")}
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer srv.Close()
	home := t.TempDir()
	f := newTestFeed(home)
	f.read.api, f.bot.api = srv.URL+"/", srv.URL+"/" // the bot is in no channel here
	now := time.Unix(1000, 0)
	f.now = func() time.Time { return now }
	ctx := context.Background()

	if err := f.look(ctx); err != nil { // the first look only starts the cursor
		t.Fatal(err)
	}
	if _, err := os.Stat(f.path("inbox.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("the first look wrote lines: %v", err)
	}
	// a torn line from a failed append is not counted as sent
	if err := os.WriteFile(f.path("inbox.jsonl"), []byte(`{"kind":"slack","channel_id":"C7","ts":"1010.0`), 0o600); err != nil {
		t.Fatal(err)
	}
	now = time.Unix(1070, 0)
	if err := f.look(ctx); err != nil {
		t.Fatal(err)
	}
	now = time.Unix(1130, 0) // reaches back over the same messages
	if err := f.look(ctx); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(filepath.Join(home, ".local", "state", "slack", "inbox.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	var got []Line
	sc := bufio.NewScanner(file)
	sc.Scan() // the torn line, ended by the next look
	for sc.Scan() {
		var l Line
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		got = append(got, l)
	}
	want := []struct {
		ts, channel string
		aimed, bot  bool
	}{{"1010.000001", "c-acme", false, false}, {"1020.000001", "shitposting", true, false}, {"1025.000001", "shitposting", false, true},
		{"1060.000001", "dm", true, false}}
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].TS != w.ts || got[i].Channel != w.channel || got[i].Aimed != w.aimed || got[i].Bot != w.bot || got[i].Kind != "slack" || got[i].Thread != "900.000001" {
			t.Fatalf("line %d = %+v, want %+v", i, got[i], w)
		}
	}
	if got[0].Shared == nil || !*got[0].Shared || got[1].Shared != nil {
		t.Fatalf("shared = %v %v, want true and unknown", got[0].Shared, got[1].Shared)
	}
	if got[3].User != "Name U2" || got[3].UserID != "U2" {
		t.Fatalf("user = %q %q", got[3].User, got[3].UserID)
	}
}

// While the switch callback reports off, the feed reads nothing and keeps its cursor.
func TestSlackFeedOffKeepsCursor(t *testing.T) {
	f := newTestFeed(t.TempDir())
	f.options.Off = func() bool { return true }
	f.read.api = "http://127.0.0.1:1/"
	if err := f.writeFile(context.Background(), "cursor", "500.000000"); err != nil {
		t.Fatal(err)
	}
	f.Tick(context.Background())
	if raw, _ := os.ReadFile(f.path("cursor")); string(raw) != "500.000000" {
		t.Fatalf("cursor = %q", raw)
	}
}

// shared is reported only when Slack gave both flags.
func TestSlackFeedShared(t *testing.T) {
	for _, c := range []struct {
		ch   map[string]any
		want string
	}{
		{map[string]any{"is_shared": false, "is_ext_shared": false}, "false"},
		{map[string]any{"is_shared": false, "is_ext_shared": true}, "true"},
		{map[string]any{"is_shared": false}, "unknown"},
		{map[string]any{}, "unknown"},
	} {
		got := "unknown"
		if v := shared(c.ch); v != nil {
			got = strconv.FormatBool(*v)
		}
		if got != c.want {
			t.Fatalf("shared(%v) = %s, want %s", c.ch, got, c.want)
		}
	}
}

// A whole line whose newline was lost is ended and counted as sent, so it is handed over once.
func TestSlackFeedEndsUnterminatedLine(t *testing.T) {
	f := newTestFeed(t.TempDir())
	line := `{"kind":"slack","channel_id":"C7","ts":"1010.000001"}`
	if err := f.writeFile(context.Background(), "inbox.jsonl", line); err != nil {
		t.Fatal(err)
	}
	sent, err := f.sent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !sent["C7/1010.000001"] {
		t.Fatalf("sent = %v", sent)
	}
	if raw, _ := os.ReadFile(f.path("inbox.jsonl")); string(raw) != line+"\n" {
		t.Fatalf("inbox = %q", raw)
	}
}

// A factory-bot tag that another bot posts, which search never returns, is read from the channel's history as the bot and heard
// like a person's tag: once, oldest first with search's lines, across history's pages, a reply sent to the channel in its thread,
// and never the factory bot's own posts or untagged bot posts.
func TestSlackFeedHearsBotTags(t *testing.T) {
	pcloud := map[string]any{"id": "C7654321", "name": "project-one", "is_private": false, "is_shared": false, "is_ext_shared": false}
	watcher := "<@" + testBotUser + "> add a comet sticker to the sample sheet, " +
		"print a sample and ask for review. (filed by the sticker catalogue bot)"
	history := []any{ // newest first, as history lists them
		map[string]any{"ts": "1045.000001", "user": "U7654324", "bot_id": "B7654324", "text": "<@" + testBotUser + "> also this",
			"thread_ts": "1001.000001", "subtype": "thread_broadcast"},
		map[string]any{"ts": "1041.000001", "bot_id": testBotID, "text": "<@" + testBotUser + "> self, no user"},
		map[string]any{"ts": "1040.000001", "user": testBotUser, "bot_id": testBotID, "text": "<@" + testBotUser + "> self"},
		map[string]any{"ts": "1035.000001", "user": "U7654324", "bot_id": "B7654324", "text": "sticker catalogue refreshed"},
		map[string]any{"ts": "1030.000001", "user": "U7654324", "bot_id": "B7654324", "app_id": "A7654324", "text": watcher,
			"thread_ts": "1030.000001", "reply_count": 2, "bot_profile": map[string]any{"id": "B7654324", "name": "Watcher bot"}},
		map[string]any{"ts": "1020.000001", "user": "U3", "text": "<@" + testBotUser + "> which PR broke it?"},
	}
	search := []any{map[string]any{"ts": "1020.000001", "user": "U3", "text": "<@" + testBotUser + "> which PR broke it?", "channel": pcloud,
		"permalink": "https://example.slack.com/archives/C7654321/p1020000001"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := map[string]any{"ok": true}
		switch r.URL.Path {
		case "/search.messages":
			reply["messages"] = map[string]any{"paging": map[string]any{"pages": 1}, "matches": search}
		case "/users.conversations": // the bot is in no DM here
			if r.URL.Query().Get("types") != "im,mpim" {
				reply["channels"] = []any{pcloud}
			}
		case "/conversations.history": // two pages
			if r.URL.Query().Get("channel") != "C7654321" {
				t.Errorf("history of %s", r.URL.Query().Get("channel"))
			}
			if r.URL.Query().Get("cursor") == "" {
				reply["messages"], reply["response_metadata"] = history[:3], map[string]any{"next_cursor": "page2"}
			} else {
				reply["messages"] = history[3:]
			}
		case "/users.info":
			reply["user"] = map[string]any{"real_name": "Name " + r.URL.Query().Get("user")}
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer srv.Close()
	f := newTestFeed(t.TempDir())
	f.read.api, f.bot.api = srv.URL+"/", srv.URL+"/"
	now := time.Unix(1000, 0)
	f.now = func() time.Time { return now }
	for _, at := range []int64{1000, 1070, 1130} { // the first look starts the cursor; the last reaches back over the same messages
		now = time.Unix(at, 0)
		if err := f.look(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(f.path("inbox.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var got []Line
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var l Line
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatal(err)
		}
		got = append(got, l)
	}
	if len(got) != 3 || got[0].TS != "1020.000001" || got[1].TS != "1030.000001" || got[2].TS != "1045.000001" || got[2].Thread != "1001.000001" {
		t.Fatalf("lines = %+v", got)
	}
	if l := got[1]; !l.Bot || l.Aimed || l.Channel != "project-one" || l.UserID != "U7654324" || l.Text != watcher || l.Thread != "" ||
		l.Link != "https://example.slack.com/archives/C7654321/p1030000001" || l.Shared == nil || *l.Shared {
		t.Fatalf("bot tag line = %+v", l)
	}
}
