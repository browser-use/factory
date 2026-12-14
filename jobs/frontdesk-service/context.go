package frontdesk

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/issues"
)

const contextUsage = `frontdesk-service context "<feature, switch or customer>" [--task <id>]

One Responses call through the factory's chatgpt-llm integration, as Codex runs (no tools, no agent loop), over the last 14 days of open Factory Issues, Slack inbox lines (aimed at
Admin or naming the topic), open cards and delegations. It prints only the items that matter for the topic, one line each
with its link, or "nothing related"; on any failure "context unavailable". Every ask card and every production
release-switch flip shows the same result as Related; nothing waits on it beyond its 30-second limit.`

const (
	contextUnavailable = "context unavailable"
	contextNothing     = "nothing related"
	contextDays        = 14
	contextMaxBytes    = 200_000 // the gathered text sent; newest first, so the oldest is what is cut
	contextItemBytes   = 600
	contextModel       = "gpt-6.1-terra"
	contextEffort      = "medium"
)

// contextSource is where the gatherer reads; a variable so tests point it at fakes and never reach a real service.
type contextSource struct {
	registrations []Registration
	home, socket  string
	llm           string // the chatgpt-llm Responses endpoint; the integration adds auth at the edge
	timeout       time.Duration
	now           func() time.Time
	client        *http.Client
}

func newContextSource(registrations []Registration, home string) contextSource {
	return contextSource{registrations: registrations, home: home, socket: filepath.Join(home, ".local", "state", "front-desk", "admin.sock"),
		llm: llmOrigin + "/v1/responses", timeout: 30 * time.Second, now: time.Now, client: &http.Client{}}
}

func (c contextSource) openIssues(ctx context.Context) ([]issues.Issue, error) {
	if !issuesEnabled(c.home) {
		return nil, errLocalIssuesDisabled
	}
	db, err := sql.Open("sqlite", "file:"+tasksDB(c.home)+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	return (dashboardIssues{local: issues.New(db, nil)}).page(ctx, "open", 0)
}

// relatedContext is what ask and the production flips call: the related items, contextNothing or contextUnavailable.
// A variable so tests never call the model.
var relatedContext func(registrations []Registration, home, topic, task string) string

func init() {
	relatedContext = func(registrations []Registration, home, topic, task string) string {
		return newContextSource(registrations, home).related(topic, task)
	}
}

// relatedLine is the Related line a card or a flip's FYI shows; nothing when nothing is related.
func relatedLine(registrations []Registration, home, topic, task string) string {
	r := relatedContext(registrations, home, topic, task)
	if r == contextNothing {
		return ""
	}
	return "\nRelated:\n" + r
}

func runContextCommand(registrations []Registration, home string, args []string, out io.Writer) error {
	var topic, task string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case (a == "--task" || a == "-task") && i+1 < len(args):
			i++
			task = args[i]
		case topic == "" && strings.TrimSpace(a) != "" && !strings.HasPrefix(a, "-"):
			topic = a
		default:
			return errors.New(contextUsage)
		}
	}
	if topic == "" {
		return errors.New(contextUsage)
	}
	_, err := fmt.Fprintln(out, relatedContext(registrations, home, topic, task))
	return err
}

// related gathers, asks once and returns the answer; any failure is contextUnavailable, never an error. The deadline bounds
// the whole lookup, file and socket reads included: past it the answer is unavailable and the lookup is left to finish alone.
// "nothing related" with a source unread says which, so it never reads as all clear.
func (c contextSource) related(topic, task string) string {
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()
	done := make(chan string, 1)
	go func() {
		gathered, unread := c.gather(ctx, topic)
		answer, err := c.ask(ctx, topic, task, gathered)
		switch answer = strings.TrimSpace(answer); {
		case err != nil || answer == "":
			done <- contextUnavailable
		case answer == contextNothing && len(unread) > 0:
			done <- contextNothing + " (not read: " + strings.Join(unread, ", ") + ")"
		default:
			done <- answer
		}
	}()
	select {
	case answer := <-done:
		return answer
	case <-ctx.Done():
		return contextUnavailable
	}
}

// gather is the plain text the model reads, newest first and capped, and the sources that could not be read.
func (c contextSource) gather(ctx context.Context, topic string) (string, []string) {
	var unread []string
	since := c.now().Add(-contextDays * 24 * time.Hour)
	type item struct {
		at   time.Time
		line string
	}
	var items []item
	add := func(at time.Time, kind, text, link string) {
		if at.Before(since) {
			return
		}
		line := kind + " " + at.In(ist).Format("02 Jan 15:04 IST") + ": " + cleanText(text, contextItemBytes)
		if link != "" {
			line += " " + link
		}
		items = append(items, item{at, line})
	}
	if page, err := c.openIssues(ctx); err == nil {
		for _, i := range page {
			opened, err := issueOpenedAt(i.OpenedAt)
			if err != nil {
				unread = append(unread, "issues")
				break
			}
			add(opened, "issue "+i.ID+" ("+i.Severity+")", i.Title+" — "+issueValue(i.Summary), "")
		}
	} else {
		unread = append(unread, "issues")
	}
	words := topicWords(topic)
	if f, err := os.Open(filepath.Join(c.home, ".local", "state", "slack", "inbox.jsonl")); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 1<<16), 1<<22)
		for sc.Scan() {
			var l struct {
				TS, Kind, Channel, User, Text, Link string
				Aimed                               any
			}
			if json.Unmarshal(sc.Bytes(), &l) != nil || l.Kind != "slack" {
				continue
			}
			// when it was posted (its Slack ts), not when the feed read it, which may be days later after a pause
			sec, err := strconv.ParseFloat(l.TS, 64)
			if err == nil && (fmt.Sprint(l.Aimed) == "true" || mentions(l.Text, words)) {
				add(time.Unix(int64(sec), 0), "slack #"+l.Channel+" from "+l.User, l.Text, l.Link)
			}
		}
		if sc.Err() != nil {
			unread = append(unread, "Slack")
		}
		_ = f.Close()
	} else {
		unread = append(unread, "Slack")
	}
	var cards bytes.Buffer
	if getAdminWithin(c.socket, "cards", 10*time.Second, &cards) == nil { //nolint:contextcheck // The admin socket read has its own 10-second limit; related bounds the whole lookup.
		var open []struct {
			TS, Task, Kind, Title string
			At                    time.Time
		}
		if json.Unmarshal(cards.Bytes(), &open) == nil {
			for _, k := range open {
				add(k.At, "open card ("+k.Kind+", task "+k.Task+")", k.Title, cardPage+k.TS)
			}
		}
	} else {
		unread = append(unread, "cards")
	}
	slices.SortStableFunc(items, func(a, b item) int { return b.at.Compare(a.at) })
	var out strings.Builder
	for _, i := range items {
		if out.Len()+len(i.line)+1 > contextMaxBytes {
			break
		}
		out.WriteString(i.line + "\n")
	}
	return out.String(), unread
}

var topicSplit = regexp.MustCompile(`[^\p{L}\p{N}]+`)

// topicStop are common words a card title carries that would match half the Slack inbox.
var topicStop = []string{"about", "after", "all", "also", "and", "any", "are", "before", "been", "can", "for", "fix", "fixes", "from",
	"has", "have", "into", "its", "make", "merge", "more", "new", "not", "only", "our", "out", "send", "should", "that", "the",
	"them", "then", "these", "they", "this", "those", "was", "what", "when", "which", "will", "with", "you", "your"}

// topicWords are the topic's words of two letters or more, lower case and not common, that a Slack line may name.
func topicWords(topic string) []string {
	var words []string
	for _, w := range topicSplit.Split(strings.ToLower(topic), -1) {
		if len([]rune(w)) >= 2 && !slices.Contains(topicStop, w) {
			words = append(words, w)
		}
	}
	return words
}

// mentions is whether text names one of the words as a whole word, so "pi" matches "Pi" but not "pipeline".
func mentions(text string, words []string) bool {
	return slices.ContainsFunc(topicSplit.Split(strings.ToLower(text), -1), func(w string) bool { return slices.Contains(words, w) })
}

const contextPrompt = `You check a software factory's recent context before a person approves a card or a production feature switch is flipped.
Below the topic are the last 14 days of open issues, Slack messages, open cards and delegations, one per line.
Return only the items that matter for the topic: a warning, request, condition, open problem or related decision someone should
see first (for example a teammate asking to be careful or to be called before a switch, or a key customer depending on it).
Each item is one line: a short plain sentence on why it matters, then its link (or the issue id when it has no link).
At most 8 lines, most important first, no preamble. If nothing matters for the topic, reply exactly: nothing related`

// ask is the one Responses call, through chatgpt-llm, the route the factory's Codex runs use: no tools, and no key here
// (the integration adds it at the edge). The route answers only as a stream; the answer is the text of its response.completed event.
func (c contextSource) ask(ctx context.Context, topic, task, gathered string) (string, error) {
	subject := "Topic: " + topic
	if task != "" {
		subject += " (task " + task + ")"
	}
	input := []map[string]any{{"role": "user", "content": []map[string]string{{"type": "input_text", "text": subject + "\n\n" + gathered}}}}
	body, err := json.Marshal(map[string]any{"model": contextModel, "reasoning": map[string]string{"effort": contextEffort},
		"instructions": contextPrompt, "input": input, "store": false, "stream": true})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.llm, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("chatgpt-llm: %s", resp.Status)
	}
	// the answer is the finished response alone: a stream that fails, is cut or never completes has none
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<22)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		var e struct {
			Type     string
			Response struct {
				Output []struct {
					Type    string
					Content []struct{ Type, Text string }
				}
			}
		}
		if json.Unmarshal([]byte(strings.TrimSpace(data)), &e) != nil || e.Type != "response.completed" {
			continue
		}
		var text strings.Builder
		for _, o := range e.Response.Output {
			for _, part := range o.Content {
				if o.Type == "message" && part.Type == "output_text" {
					text.WriteString(part.Text)
				}
			}
		}
		return text.String(), nil
	}
	return "", errors.Join(errors.New("chatgpt-llm: the stream ended before the response completed"), sc.Err())
}
