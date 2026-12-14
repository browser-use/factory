package wire

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/slack"
)

func checkSlackRoundTrip[Payload any](t *testing.T, want Payload) {
	t.Helper()
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if got, code := Decode[Payload](raw); code != "" || !reflect.DeepEqual(want, got) {
		t.Fatalf("%T did not round-trip: got %#v, code %s", want, got, code)
	}
}

func TestSlackWireTypes(t *testing.T) {
	checkSlackRoundTrip(t, SlackInit{
		Init: Init{Version: Version, Plugin: "plugins/slack", Profile: "daemon", Grants: []Operation{SlackReaderCallOp, SlackBotReadOp}},
	})
	checkSlackRoundTrip(t, SlackCollect{At: time.Unix(1000, 250).UTC(), Floor: 500.5, Sent: map[string]bool{"D1234567/501.3": true}})
	checkSlackRoundTrip(t, SlackRoute{
		Method: http.MethodGet, Pattern: "GET /slack/{method}", Path: "/slack/auth%2Etest", RawQuery: "k=one%26two&k=three", SlackMethod: "auth.test",
	})
	checkSlackRoundTrip(t, SlackRoute{Method: http.MethodHead, Pattern: "GET /slack-log", Path: "/slack-log", Sessions: map[string]string{"s1": "Worker"}})
	checkSlackRoundTrip(t, SlackRead{Method: "users.info", Params: url.Values{"user": {"U1234567", "U7654321"}}})
	checkSlackRoundTrip(t, SlackResult[Done]{Error: "channel_not_found", ErrorKind: "channel_not_found"})
	checkSlackRoundTrip(t, SlackResult[Done]{Error: "partial failure"})
	checkSlackRoundTrip(t, SlackResult[string]{Value: "slack:C7654321/500.01"})
	shared := false
	checkSlackRoundTrip(t, slack.Batch{Lines: []slack.Line{{TS: "501.3", Text: "x<y", Shared: &shared}, {TS: "502.9", Shared: nil}}, Partial: "fixture failure"})
}
