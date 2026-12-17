package frontdesk

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	sharedtext "github.com/browser-use/factory/jobs/frontdesk-service/lib/text"
)

// wallFixture is a fictional three-paragraph reply about a museum diorama.
const wallFixture = "No. The moon model does not need a replacement motor. The display was unplugged while a new shelf was fitted. Its lights and controls worked when the staff checked them.\n" +
	"The comet display beside it has a loose paper tail. The staff removed that piece for repair and put a small sign next to the case. The other parts can stay where they are.\n" +
	"If you notice a missing planet, tell the front desk which display it belongs to. The next inspection is after the school tour."

// bulletsFixture presents the same fictional reply as a lead and list.
const bulletsFixture = "No, the moon model does not need a replacement motor.\n" +
	"• The display was unplugged for a shelf repair.\n" +
	"• Its lights and controls passed the check.\n" +
	"• The staff removed the loose paper comet tail for repair.\n" +
	"• Report missing planets to the front desk.\n" +
	"• The next inspection is after the school tour."

func TestTextShape(t *testing.T) {
	for _, text := range []string{
		bulletsFixture,
		"hey Brad, the client now waits longer. thanks!",
		"hey Brad, the fix is live:\n- runs wait longer\n- the timeout is 5 minutes\n- the error names the limit. Thanks again for the report.",
		"hey Brad, the fix is live:\n1. runs wait longer\n2. the timeout is longer",
		"Status:\n- All good! The service works. The endpoint responds.\n- **Why:** it is fixed now. Thanks again!",
		`hey Brad, the error now reads "Run failed. Try again. Or not." and names the cause.`,
		"hey team, “one two three. four five six. seven eight nine.” is the error.",
		"The log says:\n```\nRun failed. Try again. Retrying now. Gave up.\n```\nIt is fixed now.",
		"> One two three. Four five six. Seven eight nine.\nThat was the report. It is fixed.",
		"“One two three. Four five six. Seven eight nine. ```”```",
		"",
	} {
		if err := sharedtext.Shape(text); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
	for _, text := range []string{
		wallFixture,
		"hey Brad, one thing is fixed! Another thing is fixed? A third thing is fixed.",
		"hey Brad, the fix is live.\n\nRuns wait longer now.\n\nThe timeout is five minutes.",
		// a list doesn't excuse a wall above it or inside one item
		"The sample printer ran out of blue ink. The comet printed gray. We loaded a spare cartridge.\n- the fix is live",
		"Here is what happened:\n- The sample printer ran out of blue ink. The comet printed gray. We loaded a spare cartridge.",
		"Update:\n*Cause:* Suspected: a bad deploy. It started at noon. We are rolling back.",
		"**The service is down. Sessions are failing. We are investigating:** Fixed now.",
		"*The service is down. Sessions are failing. We are investigating:* Fixed now.",
		"**The service is down:** Fixed now. Sessions are failing. We are investigating.",
		"- one item\n\nThe sample printer ran out of blue ink. The comet printed gray. We loaded a spare cartridge.",
		// a quote opened inside code doesn't hide the prose after it
		"``` “ ``` One two three. Four five six. Seven eight nine. “quoted”",
		"``` “ ``` One two three. Four five six. Seven eight nine. ”",
		"“ ``` ” One two three. Four five six. Seven eight nine. ```",
		// paragraphs split by blank lines still add up
		"- The sample printer ran out of ink. The comet printed gray.\n\nWe loaded a spare cartridge. It is fixed. Thanks for waiting.",
		"The sample printer ran out of blue ink.\n\nThe comet printed gray.\n\nWe loaded a spare cartridge.\n- the fix is live",
	} {
		if err := sharedtext.Shape(text); err == nil || !strings.Contains(err.Error(), "wall of text") || !strings.Contains(err.Error(), "cut words") || strings.Contains(err.Error(), "lines starting with") {
			t.Errorf("%q: want a refusal, got %v", text, err)
		}
	}
}

// Style is enforced on customer drafts and on Slack sends outside a person's own sending path.
func TestDraftsAndOtherSendPathsRefuseWalls(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/conversations.info" {
			_, _ = io.WriteString(w, `{"ok":true,"channel":{"is_shared":false,"is_ext_shared":false,"is_pending_ext_shared":false}}`)
			return
		}
		calls.Add(1)
		switch {
		case strings.HasSuffix(r.URL.Path, "chat.getPermalink"):
			_, _ = w.Write([]byte(`{"ok":true,"permalink":"https://x.slack.com/p1"}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"channel":"CFIXTUREART","ts":"1700000000.000100"}`))
		}
	}))
	defer srv.Close()
	t.Setenv("HOME", t.TempDir())
	ctx := context.Background()
	img := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(img, []byte("\x89PNG\r\n\x1a\n0000"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := slackConfig
	config.BotAPI = srv.URL + "/"
	refused := map[string]func(text string) error{
		"bot post": func(text string) error {
			_, err := config.BotPost(ctx, "CFIXTUREART", text, "", false)
			return err
		},
		"post as Admin": func(text string) error {
			_, err := slackConfig.Post(ctx, srv.URL+"/", "admin", "CFIXTUREART", text, "", false)
			return err
		},
		"teammate thread": func(text string) error {
			_, err := slackConfig.SendMessage(ctx, srv.URL+"/", "bot", "CFIXTUREART", mrkdwn(text), "", false, false)
			return err
		},
		"upload comment": func(text string) error {
			_, err := slackConfig.Upload(ctx, srv.URL+"/", "CFIXTUREART", img, text, "")
			return err
		},
		"slack-post": func(text string) error {
			return runSlackPost([]string{"--channel", "CFIXTUREART", "--text", text}, io.Discard, io.Discard)
		},
	}
	for name, send := range refused {
		calls.Store(0)
		if err := send(wallFixture); err == nil || !strings.Contains(err.Error(), "wall of text") {
			t.Errorf("%s sent the wall: %v", name, err)
		}
		if n := calls.Load(); n != 0 {
			t.Errorf("%s called Slack %d times before refusing", name, n)
		}
	}
	for _, name := range []string{"bot post", "post as Admin", "teammate thread"} {
		if err := refused[name](bulletsFixture); err != nil {
			t.Errorf("%s refused the bullet version: %v", name, err)
		}
	}
}

// The service's own posts quote the titles they name, so a title written as sentences never stops them.
func TestServicePostsQuoteTitles(t *testing.T) {
	title := "Runs fail in EU. Sessions are timing out. The API returns “503”.\nIt started at noon."
	cards := []Approval{{ID: "1.1", Title: title}, {ID: "1.2", Text: title}}
	for _, text := range []string{
		teammateReply(cards[0]),
		teammateReply(cards[1]),
		"Factory here: got your message to Admin about " + shapeQuote(topic(title)) + "; on it (m:1).",
		"Factory here: " + shapeQuote(topic(title)) + " is fixed and live: m:1",
		"Update: the production release with the fix failed at " + shapeQuote(`Build " deploy. Run tests now. Publish artifacts now.`) + " (<https://github.com/run/2|release run>). Next update when it is retried.",
		"Update ``` " + shapeQuote("``` One two three. Four five six. Seven eight nine.") + " done",
	} {
		if err := sharedtext.AdminShape(text); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
}
