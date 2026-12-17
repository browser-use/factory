package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	sharedtext "github.com/browser-use/factory/jobs/frontdesk-service/lib/text"
)

var channelPattern = regexp.MustCompile(`^[CDGU][A-Z0-9]{6,}$`)

// Mrkdwn turns standard markdown bold and links into Slack's: **b** to *b*, [t](u) to <u|t>.
func Mrkdwn(text string) string {
	return sharedtext.ReplaceMarkdown(text, "*$1*", "<$2|$1>")
}

// BotPost posts text, in standard markdown or Slack's mrkdwn, as the factory bot and returns the message's link. It never
// unfurls links.
func (c Config) BotPost(ctx context.Context, channel, text, thread string, broadcast bool) (string, error) {
	return c.botPostTo(ctx, c.BotAPI, channel, text, thread, broadcast, nil)
}

// botPostTo is botPost through api; with marked (slack-post), a post whose only links are artifact links marked for preview
// unfurls them.
func (c Config) botPostTo(ctx context.Context, api, channel, text, thread string, broadcast bool, marked func(context.Context, []string) bool) (string, error) {
	text = Mrkdwn(text)
	return c.postMessage(ctx, api, "bot", channel, text, thread, broadcast, c.previewOnly(ctx, text, marked))
}

var (
	// slackAngle is Slack's <...>: a link (<url> or <url|label>), or a mention (<@U..>, <#C..>, <!here>)
	slackAngle = regexp.MustCompile(`<([^<>]*)>`)
	// slackMention is a well-formed mention, with an optional label: <@U..>, <#C..>, <!here>, <!subteam^S..>
	slackMention = regexp.MustCompile(`^(@[UW][A-Z0-9]{2,}|#C[A-Z0-9]{2,}|!(here|channel|everyone)|!subteam\^S[A-Z0-9]{2,})(\|([^|]*))?$`)
	bareURL      = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s<>]+`)
	// linkish is anything else Slack may turn into a link, read broadly: a domain in any script (github.com, пример.рф),
	// a scheme such as mailto: or tel:, an address with @, or an IP address
	linkish = regexp.MustCompile(`(?i)[\p{L}\p{N}_-]\.\p{L}{2}|\b[a-z][a-z0-9+.-]*:[^\s]|@|\b\d{1,3}(\.\d{1,3}){3}\b`)
)

// previewOnly says whether a post may unfurl: Slack's flags cover every link in it, so only when it holds at least one
// link and every link is an artifact link marked for preview. Anything else, an unreadable mark included, is no.
func (c Config) previewOnly(ctx context.Context, text string, marked func(context.Context, []string) bool) bool {
	if marked == nil || c.PreviewID == nil {
		return false
	}
	var ids []string
	other := false
	rest := slackAngle.ReplaceAllStringFunc(text, func(m string) string {
		inner := m[1 : len(m)-1]
		if m := slackMention.FindStringSubmatch(inner); m != nil {
			return " " + m[4] + " " // its label is text, checked below
		}
		u, label, _ := strings.Cut(inner, "|")
		// Slack never unfurls a link whose label is part of its URL, so such a post gains nothing from the flags
		if id := c.PreviewID(u); id != "" && (label == "" || !strings.Contains(strings.TrimPrefix(u, "https://"), label)) {
			ids = append(ids, id)
			return " " + label + " " // a label is text, checked below like any other
		}
		other = true
		return " "
	})
	rest = bareURL.ReplaceAllStringFunc(rest, func(u string) string {
		link := strings.TrimRight(u, ".,;:!?)]}'\"")
		if id := c.PreviewID(link); id != "" {
			ids = append(ids, id)
			return " "
		}
		other = true
		return " "
	})
	if other || len(ids) == 0 || linkish.MatchString(rest) {
		return false
	}
	return marked(ctx, ids)
}

// Post posts text exactly as given to a channel, a DM (a user id) or a thread through api, records it in the sent log
// as sent by as (the bot or a configured sender), and returns the message's link. A broadcast thread reply also shows in the channel (Slack's "Also send to #channel"). An error may still mean it
// was posted (a timeout after Slack took it), so a caller never retries one on its own.
func (c Config) Post(ctx context.Context, api, as, channel, text, thread string, broadcast bool) (string, error) {
	return c.postMessage(ctx, api, as, channel, text, thread, broadcast, false)
}

// postMessage is slackPost that unfurls the message's links when unfurl is set.
func (c Config) postMessage(ctx context.Context, api, as, channel, text, thread string, broadcast, unfurl bool) (string, error) {
	m, err := c.SendMessage(ctx, api, as, channel, text, thread, broadcast, unfurl)
	return m.Link, err
}

// Message is a posted message: its conversation (a DM's D id for a user), its ts and its link.
type Message struct{ Channel, TS, Link string }

// SendMessage is postMessage that also returns where the message is.
func (c Config) SendMessage(ctx context.Context, api, as, channel, text, thread string, broadcast, unfurl bool) (Message, error) {
	if !ValidChannel(channel) || text == "" {
		return Message{}, fmt.Errorf("a Slack post needs a channel or user id and text, got channel %q", channel)
	}
	if broadcast && thread == "" {
		return Message{}, errors.New("only a thread reply can also be sent to the channel")
	}
	if err := c.ValidateText(text); err != nil {
		return Message{}, err
	}
	if as == "bot" {
		if err := c.botMayPost(ctx, api, channel); err != nil {
			return Message{}, err
		}
	}
	body := map[string]any{"channel": channel, "text": text, "unfurl_links": unfurl, "unfurl_media": unfurl}
	if thread != "" {
		body["thread_ts"] = thread
	}
	if broadcast {
		body["reply_broadcast"] = true
	}
	raw, _ := json.Marshal(body) //nolint:errchkjson // Strings and booleans only.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"chat.postMessage", bytes.NewReader(raw))
	if err != nil {
		return Message{}, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	var posted struct {
		Channel string `json:"channel"`
		TS      string `json:"ts"`
	}
	if err := Do(req, &posted); err != nil {
		return Message{}, fmt.Errorf("chat.postMessage: %w", err)
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, api+"chat.getPermalink?"+url.Values{"channel": {posted.Channel}, "message_ts": {posted.TS}}.Encode(), nil)
	var link struct {
		Permalink string `json:"permalink"`
	}
	if err == nil {
		err = Do(req, &link)
	}
	if err != nil || link.Permalink == "" {
		// it is posted; only its link is missing
		link.Permalink = "slack:" + posted.Channel + "/" + posted.TS
	}
	c.RecordSent(ctx, Sent{Action: "post", As: as, Channel: posted.Channel, TS: posted.TS, Thread: thread, Text: text, Link: link.Permalink})
	return Message{posted.Channel, posted.TS, link.Permalink}, nil
}

// maxSlackFile caps one uploaded file.
const maxSlackFile = 20 << 20

// Upload posts one WebP, PNG or JPEG image or one PDF with an optional comment through api, records it in the sent log as the bot's,
// and returns the file's link. Like slackPost, an error may still mean it was posted.
func (c Config) Upload(ctx context.Context, api, channel, path, comment, thread string) (string, error) {
	if !ValidChannel(channel) {
		return "", fmt.Errorf("a Slack upload needs a channel or user id, got %q", channel)
	}
	if err := c.ValidateText(comment); err != nil {
		return "", err
	}
	f, err := os.Open(path) //nolint:gosec // The operator names the image to post.
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSlackFile+1))
	_ = f.Close()
	if err != nil {
		return "", err
	}
	if kind := http.DetectContentType(data); len(data) > maxSlackFile || kind != "image/webp" && kind != "image/png" && kind != "image/jpeg" && kind != "application/pdf" {
		return "", fmt.Errorf("a Slack upload needs a WebP, PNG or JPEG image or a PDF of at most 20 MB, got %s", kind)
	}
	if err := c.botMayPost(ctx, api, channel); err != nil {
		return "", err
	}
	call := func(method string, form url.Values, out any) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+method, strings.NewReader(form.Encode()))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := Do(req, out); err != nil {
			return fmt.Errorf("%s: %w", method, err)
		}
		return nil
	}
	name := filepath.Base(path)
	var upload struct {
		URL string `json:"upload_url"`
		ID  string `json:"file_id"`
	}
	if err := call("files.getUploadURLExternal", url.Values{"filename": {name}, "length": {strconv.Itoa(len(data))}}, &upload); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, upload.URL, bytes.NewReader(data))
	if err != nil {
		return "", errors.New("file upload: bad upload url")
	}
	resp, err := (&http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		// the upload url is signed and any client error may quote it, so the error says only whether it timed out
		var urlErr *url.Error
		return "", fmt.Errorf("file upload failed, timeout %t", errors.As(err, &urlErr) && urlErr.Timeout())
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("file upload: status %d", resp.StatusCode)
	}
	files, _ := json.Marshal([]map[string]string{{"id": upload.ID}}) //nolint:errchkjson // Strings only.
	form := url.Values{"files": {string(files)}, "channel_id": {channel}}
	if thread != "" {
		form.Set("thread_ts", thread)
	}
	if comment != "" {
		form.Set("initial_comment", comment)
	}
	var done struct {
		Files []struct {
			Permalink string `json:"permalink"`
		} `json:"files"`
	}
	// the transfer can outlast the check above, so the channel is looked up again, fresh, right before the file is shared
	if err := c.botPlaceUnshared(ctx, api, channel); err != nil {
		return "", err
	}
	if err := call("files.completeUploadExternal", form, &done); err != nil {
		return "", err
	}
	link := "slack-file:" + upload.ID
	if len(done.Files) > 0 && done.Files[0].Permalink != "" {
		link = done.Files[0].Permalink
	}
	c.RecordSent(ctx, Sent{Action: "post", As: "bot", Channel: channel, Thread: thread, Text: strings.TrimSpace("[" + name + "] " + comment), Link: link})
	return link, nil
}

// Do sends one Slack Web API request and decodes an ok answer into out.
func Do(req *http.Request, out any) error {
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	authorize(req)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	var answer struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return err
	}
	if !answer.OK {
		return errors.New(answer.Error)
	}
	return json.Unmarshal(raw, out)
}

const slackPostUsage = `usage: frontdesk-service slack-post --channel <channel or user id> (--text "<text>" | --file <image or PDF> [--text "<comment>"]) [--thread <ts> [--broadcast, not with --file]]`

// RunPost is `frontdesk-service slack-post`: one message, one image or one PDF as the factory bot; it prints the link.
func (c Config) RunPost(args []string, out, errs io.Writer, marked func(context.Context, []string) bool) error {
	return c.RunPostWith(context.Background(), args, out, errs, func(ctx context.Context, post PostRequest) (string, error) {
		return c.PostBotRequest(ctx, post, marked)
	})
}

type PostRequest struct {
	Channel, Text, Thread, File string
	Broadcast                   bool
}

func (c Config) ParsePost(args []string, errs io.Writer) (PostRequest, error) {
	fs := flag.NewFlagSet("slack-post", flag.ContinueOnError)
	fs.SetOutput(errs)
	channel, text, thread, file := fs.String("channel", "", ""), fs.String("text", "", ""), fs.String("thread", "", ""), fs.String("file", "", "")
	broadcast := fs.Bool("broadcast", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *channel == "" || (*text == "" && *file == "") || (*thread != "" && !c.ValidTimestamp(*thread)) || (*broadcast && (*thread == "" || *file != "")) {
		return PostRequest{}, errors.New(slackPostUsage)
	}
	return PostRequest{Channel: *channel, Text: *text, Thread: *thread, File: *file, Broadcast: *broadcast}, nil
}

func (c Config) PostBotRequest(ctx context.Context, post PostRequest, marked func(context.Context, []string) bool) (string, error) {
	if post.File != "" {
		return c.Upload(ctx, c.BotAPI, post.Channel, post.File, Mrkdwn(post.Text), post.Thread)
	}
	return c.botPostTo(ctx, c.BotAPI, post.Channel, post.Text, post.Thread, post.Broadcast, marked)
}

func (c Config) RunPostWith(ctx context.Context, args []string, out, errs io.Writer, send func(context.Context, PostRequest) (string, error)) error {
	post, err := c.ParsePost(args, errs)
	if err != nil {
		return err
	}
	link, err := send(ctx, post)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, link)
	return nil
}

// Delete deletes one message through api. With the factory bot's token Slack deletes only the bot's own messages and
// answers cant_delete_message for anyone else's, so no check of the author is needed here.
func (c Config) Delete(ctx context.Context, api, channel, ts string) error {
	if !ValidChannel(channel) || !c.ValidTimestamp(ts) {
		return fmt.Errorf("a Slack delete needs a channel id and a message ts, got %q %q", channel, ts)
	}
	raw, _ := json.Marshal(map[string]string{"channel": channel, "ts": ts}) //nolint:errchkjson // Strings only.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"chat.delete", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	if err := Do(req, &struct{}{}); err != nil {
		return fmt.Errorf("chat.delete: %w", err)
	}
	c.RecordSent(ctx, Sent{Action: "delete", As: "bot", Channel: channel, TS: ts})
	return nil
}

const slackDeleteUsage = `usage: frontdesk-service slack-delete --channel <channel id> --ts <message ts>`

// RunDelete is `frontdesk-service slack-delete`: deletes one of the factory bot's own messages.
func (c Config) RunDelete(args []string, out, errs io.Writer) error {
	return RunDeleteWith(context.Background(), args, out, errs, func(ctx context.Context, remove DeleteRequest) error {
		return c.Delete(ctx, c.BotAPI, remove.Channel, remove.TS)
	})
}

type DeleteRequest struct{ Channel, TS string }

func ParseDelete(args []string, errs io.Writer) (DeleteRequest, error) {
	fs := flag.NewFlagSet("slack-delete", flag.ContinueOnError)
	fs.SetOutput(errs)
	channel, ts := fs.String("channel", "", ""), fs.String("ts", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *channel == "" || *ts == "" {
		return DeleteRequest{}, errors.New(slackDeleteUsage)
	}
	return DeleteRequest{Channel: *channel, TS: *ts}, nil
}

func RunDeleteWith(ctx context.Context, args []string, out, errs io.Writer, deleteMessage func(context.Context, DeleteRequest) error) error {
	remove, err := ParseDelete(args, errs)
	if err != nil {
		return err
	}
	if err := deleteMessage(ctx, remove); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, "deleted")
	return nil
}

// React adds one reaction through api; one already there is not an error.
func (c Config) React(ctx context.Context, api, channel, ts, emoji string) error {
	if err := c.botMayPost(ctx, api, channel); err != nil { // the bot never reacts in a shared channel either
		return err
	}
	raw := fmt.Sprintf(`{"channel":%q,"timestamp":%q,"name":%q}`, channel, ts, emoji)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"reactions.add", strings.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	if err := Do(req, &struct{}{}); err != nil && !strings.Contains(err.Error(), "already_reacted") {
		return fmt.Errorf("reactions.add: %w", err)
	}
	return nil
}
