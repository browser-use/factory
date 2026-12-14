package slack

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// fakeSlackPlaces answers the bot's channel lookups: conversations.info from places (missing: channel_not_found), auth.test as
// workspace T1, and users.info with each user's team from users. Every other call goes to next.
func fakeSlackPlaces(places map[string]string, users map[string]string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/conversations.info":
			if c, ok := places[r.URL.Query().Get("channel")]; ok {
				_, _ = w.Write([]byte(`{"ok":true,"channel":` + c + `}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":false,"error":"channel_not_found"}`))
		case "/auth.test":
			_, _ = w.Write([]byte(`{"ok":true,"team_id":"T1"}`))
		case "/users.info":
			if team, ok := users[r.URL.Query().Get("user")]; ok {
				_, _ = w.Write([]byte(`{"ok":true,"user":{"team_id":"` + team + `"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":false,"error":"user_not_found"}`))
		default:
			next(w, r)
		}
	}
}

const internalChannel = `{"name":"project-one","is_shared":false,"is_ext_shared":false,"is_pending_ext_shared":false}`

// testPlaces and testUsers are the internal channels and people the other Slack tests post to as the bot.
var (
	testPlaces = map[string]string{"C1234567": internalChannel, "C7654321": internalChannel}
	testUsers  = map[string]string{"U7654321": "T1"}
)

func TestBotNeverPostsInSharedChannels(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // the sent log
	places := map[string]string{
		"C1INTERNAL1": internalChannel,
		"C1SHARED001": `{"name":"c-example","is_shared":true,"is_ext_shared":true,"is_pending_ext_shared":false}`,
		"C1PENDING01": `{"name":"c-new","is_shared":false,"is_ext_shared":false,"is_pending_ext_shared":true}`,
		"C1NOFLAGS01": `{"name":"odd"}`,
		"C1PARTIAL01": `{"name":"partial","is_ext_shared":false}`,
		"D1INSIDE001": `{"is_im":true,"user":"U1INSIDE01"}`,
		"D1OUTSIDE01": `{"is_im":true,"user":"U1OUTSIDE1"}`,
	}
	users := map[string]string{"U1INSIDE01": "T1", "U1OUTSIDE1": "T2"}
	var posted, uploads atomic.Int32 // the handler runs on the server goroutine
	srv := httptest.NewServer(fakeSlackPlaces(places, users, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat.postMessage":
			posted.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"channel":"C1INTERNAL1","ts":"1.2"}`))
		case "/chat.getPermalink":
			_, _ = w.Write([]byte(`{"ok":true,"permalink":"https://x.slack.com/p12"}`))
		default:
			uploads.Add(1)
			_, _ = w.Write([]byte(`{"ok":false,"error":"stop"}`))
		}
	}))
	defer srv.Close()
	api := srv.URL + "/"
	ctx := context.Background()
	for channel, allowed := range map[string]bool{
		"C1INTERNAL1": true, "D1INSIDE001": true, "U1INSIDE01": true, // internal channels and DMs
		"C1SHARED001": false, "C1PENDING01": false, "D1OUTSIDE01": false, "U1OUTSIDE1": false, // shared, pending, outside people
		"C1NOFLAGS01": false, "C1PARTIAL01": false, "C1MISSING01": false, "U1MISSING01": false, // lookup errors and unknown sharing fail closed
	} {
		posted.Store(0)
		_, err := testConfig.botPostTo(ctx, api, channel, "hello", "", false, nil)
		if allowed && (err != nil || posted.Load() != 1) {
			t.Errorf("%s: refused: %v", channel, err)
		}
		if !allowed && (err == nil || posted.Load() != 0) {
			t.Errorf("%s: posted %d", channel, posted.Load())
		}
		if channel == "C1SHARED001" && (!errors.Is(err, testConfig.SharedRefusal) || !strings.Contains(err.Error(), "customer-notify")) {
			t.Errorf("shared refusal %v does not point to customer-notify", err)
		}
	}
	// a bot message sent through testConfig.SendMessage (the teammate thread) and an upload go through the same check
	if _, err := testConfig.SendMessage(ctx, api, "bot", "C1SHARED001", "hi", "", false, false); !errors.Is(err, testConfig.SharedRefusal) {
		t.Errorf("teammate post: %v", err)
	}
	path := filepath.Join(t.TempDir(), "x.pdf")
	_ = os.WriteFile(path, []byte("%PDF-1.7\n"), 0o600)
	if _, err := testConfig.Upload(ctx, api, "C1SHARED001", path, "", ""); !errors.Is(err, testConfig.SharedRefusal) || uploads.Load() != 0 {
		t.Errorf("upload: %v %d", err, uploads.Load())
	}
	if err := testConfig.React(ctx, api, "C1SHARED001", "1.2", "eyes"); !errors.Is(err, testConfig.SharedRefusal) || uploads.Load() != 0 {
		t.Errorf("reaction: %v %d", err, uploads.Load())
	}
	// Example Sender's own customer-notify path is not the bot's and is not checked
	posted.Store(0)
	if _, err := testConfig.Post(ctx, api, "example-sender", "C1SHARED001", "hello", "", false); err != nil || posted.Load() != 1 {
		t.Errorf("as example-sender: %v", err)
	}
}

func TestBotChannelLookupIsCached(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var lookups atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/conversations.info":
			lookups.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"channel":` + internalChannel + `}`))
		case "/chat.postMessage":
			_, _ = w.Write([]byte(`{"ok":true,"channel":"C1CACHED01","ts":"1.2"}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"permalink":"https://x.slack.com/p12"}`))
		}
	}))
	defer srv.Close()
	for range 3 {
		if _, err := testConfig.botPostTo(context.Background(), srv.URL+"/", "C1CACHED01", "x", "", false, nil); err != nil {
			t.Fatal(err)
		}
	}
	if lookups.Load() != 1 {
		t.Fatalf("%d lookups for 3 posts", lookups.Load())
	}
}

// A lookup that found a channel unshared but answered after a later lookup refused it never lets the channel through.
func TestBotChannelLaterRefusalWins(t *testing.T) {
	shared := make(chan struct{})
	slowStarted, slowGo := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 { // the old lookup: unshared, but slow
			close(slowStarted)
			<-slowGo
			_, _ = w.Write([]byte(`{"ok":true,"channel":` + internalChannel + `}`))
			return
		}
		<-shared
		_, _ = w.Write([]byte(`{"ok":true,"channel":{"name":"c","is_shared":true,"is_ext_shared":true,"is_pending_ext_shared":false}}`))
	}))
	defer srv.Close()
	var once sync.Once
	release := func() { once.Do(func() { close(slowGo) }) }
	defer release() // before the server closes, so a failed check never hangs on the blocked handler
	srv.Config.SetKeepAlivesEnabled(false)
	api, ctx := srv.URL+"/", context.Background()
	old := make(chan error)
	go func() { old <- testConfig.botMayPost(ctx, api, "C1RACE0001") }()
	<-slowStarted
	close(shared)
	if err := testConfig.botMayPost(ctx, api, "C1RACE0001"); !errors.Is(err, testConfig.SharedRefusal) {
		t.Fatalf("shared lookup: %v", err)
	}
	release()
	if err := <-old; !errors.Is(err, testConfig.SharedRefusal) {
		t.Fatalf("the old unshared answer let it through: %v", err)
	}
	if err := testConfig.botMayPost(ctx, api, "C1RACE0001"); !errors.Is(err, testConfig.SharedRefusal) {
		t.Fatalf("cached after a refusal: %v", err)
	}
}

// An upload looks the channel up again right before sharing the file: one shared during the transfer gets nothing.
func TestBotUploadRechecksBeforeSharing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var shared atomic.Bool
	var completed atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/conversations.info":
			if shared.Load() {
				_, _ = w.Write([]byte(`{"ok":true,"channel":{"name":"c","is_shared":true,"is_ext_shared":true,"is_pending_ext_shared":false}}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"channel":` + internalChannel + `}`))
		case "/files.getUploadURLExternal":
			_, _ = w.Write([]byte(`{"ok":true,"upload_url":"` + srv.URL + `/upload","file_id":"F1"}`))
		case "/upload":
			shared.Store(true) // shared while the file is on its way
			_, _ = w.Write([]byte("OK"))
		case "/files.completeUploadExternal":
			completed.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"files":[{"id":"F1","permalink":"https://x.slack.com/f"}]}`))
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "x.pdf")
	_ = os.WriteFile(path, []byte("%PDF-1.7\n"), 0o600)
	if _, err := testConfig.Upload(context.Background(), srv.URL+"/", "C1UPLOAD01", path, "", ""); !errors.Is(err, testConfig.SharedRefusal) || completed.Load() != 0 {
		t.Fatalf("shared during the upload: %v, %d completed", err, completed.Load())
	}
}
