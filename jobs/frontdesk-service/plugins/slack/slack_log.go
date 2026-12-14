package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	slackLogPageSize = 50  // the page's default
	slackLogMaxPage  = 200 // the most one read returns
)

// Sent is one line of sent.jsonl.
type Sent struct {
	At      string `json:"at"`
	Action  string `json:"action"`        // post, edit or delete
	As      string `json:"as"`            // bot, or the configured sender key
	Via     string `json:"via,omitempty"` // the agent, for a post from the configured account that says "Sent using" it
	Channel string `json:"channel"`
	// the channel's or person's name, when the writer knew it
	ChannelName string `json:"channel_name,omitempty"`
	TS          string `json:"ts,omitempty"`
	Thread      string `json:"thread_ts,omitempty"`
	Text        string `json:"text,omitempty"`
	Link        string `json:"link,omitempty"`
	Session     string `json:"session,omitempty"` // the Claude session that ran the command, by its id
}

const recordSentWait = 10 * time.Second

// RecordSent adds one sent line. A failure is only logged: the message is out either way. The message is out, so a
// canceled caller does not cancel the record of it; the record has its own deadline.
func (c Config) RecordSent(ctx context.Context, l Sent) {
	l.At = time.Now().Format(time.RFC3339Nano)
	l.Session = os.Getenv("CLAUDE_CODE_SESSION_ID")
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordSentWait)
	defer cancel()
	if err := c.Host.AppendState(ctx, "sent.jsonl", l); err != nil {
		log.Printf("slack sent log: %v", err)
	}
}

// SlackItem is one message on the Slack page.
type SlackItem struct {
	Dir       string `json:"dir"` // sent or received
	At        string `json:"at"`
	Action    string `json:"action,omitempty"` // delete, for a deleted message
	ChannelID string `json:"channel_id"`
	TS        string `json:"ts"`
	Channel   string `json:"channel"` // its name, or the id when none is known
	Thread    bool   `json:"thread,omitempty"`
	Sender    string `json:"sender,omitempty"` // bot, the configured sender, or agent, for a sent one
	Who       string `json:"who"`
	Session   string `json:"session,omitempty"`
	Text      string `json:"text"`
	Link      string `json:"link,omitempty"`
}

// SlackChannel is one conversation the filter offers.
type SlackChannel struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// SlackLog is one page of the Slack page.
type SlackLog struct {
	Items    []SlackItem    `json:"items"`
	Total    int            `json:"total"`
	Channels []SlackChannel `json:"channels"`
}

// slackFileLines is a file's non-blank lines; a missing file has none. The page reads whole files: a few hundred KB a week,
// read only when an operator opens it.
func slackFileLines(raw []byte) [][]byte {
	var out [][]byte
	for line := range bytes.SplitSeq(raw, []byte("\n")) {
		if len(bytes.TrimSpace(line)) > 0 {
			out = append(out, line)
		}
	}
	return out
}

// Log reads both files and returns the messages that pass the filters, newest first: limit of them from offset. sender
// keeps only what one sender sent: bot, the configured sender, or agent.
func (c Config) Log(ctx context.Context, dir, which, sender, channel, q string, offset, limit int, sessions map[string]string) SlackLog {
	names := map[string]string{} // channel and user ids -> names, learned from what was received
	var all []SlackItem
	inbox, _ := c.Host.ReadState(ctx, "inbox.jsonl")
	for _, raw := range slackFileLines(inbox) {
		var l Line
		if json.Unmarshal(raw, &l) != nil || l.ChannelID == "" {
			continue
		}
		names[l.ChannelID], names[l.UserID] = l.Channel, l.User
		all = append(all, SlackItem{Dir: "received", At: l.At, ChannelID: l.ChannelID, TS: l.TS, Channel: l.Channel, Thread: l.Thread != "",
			Who: l.User, Text: l.Text, Link: l.Link})
	}
	// a line written twice for one message shows once
	seen := map[string]bool{}
	sent, _ := c.Host.ReadState(ctx, "sent.jsonl")
	for _, raw := range slackFileLines(sent) {
		var l Sent
		if json.Unmarshal(raw, &l) != nil || l.Channel == "" {
			continue
		}
		key := l.Action + "/" + l.Channel + "/" + l.TS
		if l.TS != "" && seen[key] {
			continue
		}
		seen[key] = true
		who, sender := "Factory bot", "bot"
		switch {
		case l.As == c.LogAccount && l.Via != "":
			who, sender = c.LogName+" via "+l.Via, "agent"
		case l.As == c.LogAccount:
			who, sender = c.LogName, c.LogAccount
		}
		if names[l.Channel] == "" {
			names[l.Channel] = l.ChannelName
		}
		it := SlackItem{Dir: "sent", At: l.At, ChannelID: l.Channel, TS: l.TS, Thread: l.Thread != "", Sender: sender, Who: who, Text: l.Text, Link: l.Link,
			Session: sessions[l.Session]}
		if l.Action == "delete" {
			it.Action, it.Text = "delete", "Deleted a message"
		}
		all = append(all, it)
	}
	counts := map[string]int{}
	for i := range all {
		if all[i].Channel == "" {
			all[i].Channel = orName(names[all[i].ChannelID], all[i].ChannelID)
		}
		counts[all[i].ChannelID]++
	}
	// newest first; the feed's times are whole seconds, so Slack's own ts breaks a tie
	sort.SliceStable(all, func(i, j int) bool {
		a, b := instant(all[i].At), instant(all[j].At)
		if a.Truncate(time.Second).Equal(b.Truncate(time.Second)) {
			return tsFloat(all[i].TS) > tsFloat(all[j].TS)
		}
		return a.After(b)
	})
	q = strings.ToLower(strings.TrimSpace(q))
	var kept []SlackItem
	for _, it := range all {
		if (which == "sent" || which == "received") && it.Dir != which || channel != "" && it.ChannelID != channel ||
			sender != "" && it.Sender != sender {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(it.Text+"\n"+it.Who+"\n"+it.Channel+"\n"+it.Session), q) {
			continue
		}
		kept = append(kept, it)
	}
	out := SlackLog{Total: len(kept), Items: []SlackItem{}, Channels: []SlackChannel{}}
	if offset < len(kept) {
		out.Items = kept[offset:min(offset+limit, len(kept))]
	}
	for id, n := range counts {
		out.Channels = append(out.Channels, SlackChannel{ID: id, Name: orName(names[id], id), Count: n})
	}
	sort.Slice(out.Channels, func(i, j int) bool {
		a, b := out.Channels[i], out.Channels[j]
		return a.Count > b.Count || a.Count == b.Count && a.Name < b.Name
	})
	return out
}

func orName(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func instant(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// LogPage reads a requested log page; the caller must authorize the request first.
func (c Config) LogPage(r *http.Request, dir string, sessionNames func(context.Context) map[string]string) SlackLog {
	q := r.URL.Query()
	limit, err := strconv.Atoi(q.Get("limit"))
	if err != nil || limit < 1 {
		limit = slackLogPageSize
	}
	offset, err := strconv.Atoi(q.Get("offset"))
	if err != nil || offset < 0 {
		offset = 0
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	// the sender filter is "by": dashboard-go strips any "sender" from a read, since it names who is asking
	return c.Log(ctx, dir, q.Get("dir"), q.Get("by"), q.Get("channel"), q.Get("q"), offset, min(limit, slackLogMaxPage), sessionNames(ctx))
}
