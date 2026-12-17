package slack

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	markedA   = "0123456789abcdef01234567"
	markedB   = "89abcdef0123456789abcdef"
	unmarkedC = "fedcba9876543210fedcba98"
)

func marks(_ context.Context, ids []string) bool {
	for _, id := range ids {
		if id != markedA && id != markedB {
			return false
		}
	}
	return true
}

func TestPreviewOnly(t *testing.T) {
	ctx := context.Background()
	a := "https://one.example.test/demo/artifacts?a=" + markedA
	b := "https://two.example.test/demo/artifacts?a=" + markedB
	c := "https://one.example.test/demo/artifacts?a=" + unmarkedC
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"See " + a, true},
		{"See " + a + ".", true},
		{"See (" + a + ")", true},
		{"See [" + a + "]", true},
		{"See <" + a + ">", true},
		{"See <" + a + "|the security report>.", true},
		{Mrkdwn("See [the report](" + a + ") and **this**"), true},
		{"Two: " + a + " and <" + b + "|the staging copy>", true},
		{"<@U7654321> <#C7654321> <!here> " + a, true},
		// anything else in the post keeps every link from unfurling
		{"No link at all", false},
		{"See " + c, false},
		{"See " + a + " and " + c, false},
		{"See " + a + " and https://github.com/example/project/pull/1", false},
		{"See " + a + " and <https://github.com/x|the PR>", false},
		{"See " + a + " on github.com", false},
		{"See <" + a + "|acme.com report>", false},
		{"See " + a + " <mailto:x@y.z|mail>", false},
		{"See " + a + "&tab=all", false},
		{"See " + strings.Replace(a, "https", "http", 1), false},
		{"See " + strings.ToUpper(a[:8]) + a[8:], false},
		{"See " + strings.Replace(a, "one.example.test", "evil.com", 1), false},
		{"See https://one.example.test/demo/artifacts?a=" + strings.ToUpper(markedA), false},
		{"See https://one.example.test/demo/artifacts/?a=" + markedA, false},
		{"See " + a + " mailto:user@localhost", false},
		{"See " + a + " <@x https://evil.example/>", false},
		{"See " + a + " <#C7654321|evil.example>", false},
		{"See " + a + " <!foo|https://evil.example>", false},
		{"See " + a + " <@U7654321|Example Sender>", true},
		{"See " + a + " tel:+15551234", false},
		{"See " + a + " 192.168.1.1", false},
		{"See " + a + " пример.рф", false},
		{"See " + a + " ask jo@acme", false},
		{"See <" + a + "|one>", false},
		{Mrkdwn("See [artifacts](" + a + ")"), false},
		{"Note: see " + a + " (v1.2, 24 Nov, e.g. this)", true},
	} {
		if got := testConfig.previewOnly(ctx, tc.text, marks); got != tc.want {
			t.Errorf("%q: %v, want %v", tc.text, got, tc.want)
		}
	}
	// no reader, or a reader that can't say: no unfurl
	if testConfig.previewOnly(ctx, "See "+a, nil) || testConfig.previewOnly(ctx, "See "+a, func(context.Context, []string) bool { return false }) {
		t.Fatal("unfurls without a mark")
	}
}

// postBodies serves chat.postMessage and records each raw body.
func postBodies(t *testing.T) (string, *[]string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir()) // the sent log
	var bodies []string
	srv := httptest.NewServer(fakeSlackPlaces(testPlaces, testUsers, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/chat.postMessage" {
			raw, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(raw))
		}
		w.Write([]byte(`{"ok":true,"channel":"C7654321","ts":"1.2","permalink":"https://x.slack.com/p"}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/", &bodies
}

func TestBotPostUnfurlsOnlyMarkedArtifactPosts(t *testing.T) {
	api, bodies := postBodies(t)
	a := "https://one.example.test/demo/artifacts?a=" + markedA
	ctx := context.Background()
	for _, text := range []string{"Plain words", "See https://github.com/x", "See " + a} {
		if _, err := testConfig.botPostTo(ctx, api, "C7654321", text, "", false, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := testConfig.botPostTo(ctx, api, "C7654321", "Plain words", "", false, marks); err != nil {
		t.Fatal(err)
	}
	if _, err := testConfig.botPostTo(ctx, api, "C7654321", "See [the report]("+a+")", "946684800.000003", true, marks); err != nil {
		t.Fatal(err)
	}
	// a person's own sending path never unfurls, whatever the text
	if _, err := testConfig.Post(ctx, api, "example-sender", "C7654321", "See <"+a+"|the report>", "", false); err != nil {
		t.Fatal(err)
	}
	want := []string{
		// byte-identical to the bodies before this change
		`{"channel":"C7654321","text":"Plain words","unfurl_links":false,"unfurl_media":false}`,
		`{"channel":"C7654321","text":"See https://github.com/x","unfurl_links":false,"unfurl_media":false}`,
		`{"channel":"C7654321","text":"See ` + a + `","unfurl_links":false,"unfurl_media":false}`,
		`{"channel":"C7654321","text":"Plain words","unfurl_links":false,"unfurl_media":false}`,
		// a broadcast thread reply whose only link is marked
		`{"channel":"C7654321","reply_broadcast":true,"text":"See \u003c` + a + `|the report\u003e","thread_ts":"946684800.000003","unfurl_links":true,"unfurl_media":true}`,
		`{"channel":"C7654321","text":"See \u003c` + a + `|the report\u003e","unfurl_links":false,"unfurl_media":false}`,
	}
	if len(*bodies) != len(want) {
		t.Fatalf("%d posts", len(*bodies))
	}
	for i, w := range want {
		if (*bodies)[i] != w {
			t.Errorf("post %d:\n got %s\nwant %s", i, (*bodies)[i], w)
		}
	}
}
