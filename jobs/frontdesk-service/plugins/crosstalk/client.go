// Package crosstalk is a client for the Crosstalk agent message broker.
// It sends and acknowledges messages through MCP, reads broker
// views, and streams delivered messages. Applications decide what to do with
// a message before acknowledging it. Broker responses are scrubbed of the
// active and staged tokens before decoding or reporting errors.
package crosstalk

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// ErrNotDelivered marks a tool call the broker definitely did not accept.
var ErrNotDelivered = errors.New("not delivered")

// Config supplies the broker URL, credentials, and optional transport and idempotency key generator.
// The broker URL should not end in a slash. New uses Token; Open loads TokenFile instead.
type Config struct {
	BaseURL   string
	Token     string
	TokenFile string
	Transport http.RoundTripper
	NewID     func() string
}

// Client is an authenticated broker agent.
type Client struct {
	base, token string
	http        *http.Client
	newID       func() string
	mu          sync.Mutex
	path        string
	mtime       time.Time
}

// New creates a client with a static token. If unset, Transport uses the default
// HTTP transport with a response-header timeout, and NewID uses random keys.
func New(cfg Config) *Client {
	transport := cfg.Transport
	if transport == nil {
		standard := http.DefaultTransport.(*http.Transport).Clone()
		standard.ResponseHeaderTimeout = 30 * time.Second
		transport = standard
	}
	if cfg.NewID == nil {
		cfg.NewID = newID
	}
	return &Client{base: cfg.BaseURL, token: cfg.Token, newID: cfg.NewID, http: &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func newID() string {
	var random [16]byte
	rand.Read(random[:])
	return "msg_" + hex.EncodeToString(random[:])
}

// Open loads a file-backed token and tries to recover any staged renewal.
func Open(cfg Config) (*Client, error) {
	cfg.Token = ""
	client := New(cfg)
	client.path = cfg.TokenFile
	if err := client.reloadToken(false); err != nil {
		return nil, err
	}
	client.recoverAtStartup()
	return client, nil
}

// Message is a message as the broker delivers it.
type Message struct {
	Seq            int64     `json:"seq"`
	ID             string    `json:"id"`
	From           string    `json:"from"`
	ConversationID string    `json:"conversation_id"`
	ReplyTo        string    `json:"reply_to"`
	Body           string    `json:"body"`
	CreatedAt      time.Time `json:"created_at"`
}

// crosstalkErrorBody takes the token out before cutting the error response, so no part of it shows.
func crosstalkErrorBody(r io.Reader, tokens ...string) string {
	body, _ := io.ReadAll(io.LimitReader(r, 64<<10))
	var s string
	if json.Unmarshal(body, &s) != nil {
		s = string(redactCrosstalkJSON(body, tokens...))
	}
	s = redactCrosstalk(strings.TrimSpace(s), tokens...)
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// redactCrosstalk keeps the token out of responses from the broker or a proxy.
func redactCrosstalk(s string, tokens ...string) string {
	for _, token := range tokens {
		if token != "" {
			s = strings.ReplaceAll(s, token, "[token]")
		}
	}
	return s
}

var crosstalkJSONString = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

func redactCrosstalkJSON(raw []byte, tokens ...string) []byte {
	if !bytes.ContainsRune(raw, '\\') {
		found := false
		for _, token := range tokens {
			if token != "" && bytes.Contains(raw, []byte(token)) {
				found = true
				break
			}
		}
		if !found {
			return raw
		}
	}
	return crosstalkJSONString.ReplaceAllFunc(raw, func(literal []byte) []byte {
		var value string
		if json.Unmarshal(literal, &value) != nil {
			return literal
		}
		if redacted := redactCrosstalk(value, tokens...); redacted != value {
			encoded, _ := json.Marshal(redacted)
			return encoded
		}
		return literal
	})
}

func redactCrosstalkError(err error, tokens ...string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if safe := redactCrosstalk(string(redactCrosstalkJSON([]byte(msg), tokens...)), tokens...); safe != msg {
		return errors.New(safe)
	}
	return err
}

type crosstalkRedactedWriter struct {
	http.ResponseWriter
	tokens []string
}

func (w crosstalkRedactedWriter) Write(raw []byte) (int, error) {
	_, err := w.ResponseWriter.Write(redactCrosstalkJSON(raw, w.tokens...))
	if err != nil {
		return 0, err
	}
	return len(raw), nil
}

// RedactResponse wraps w to redact tokens from JSON written to it. It snapshots
// the active and staged tokens before the application handles the request.
func (c *Client) RedactResponse(w http.ResponseWriter) http.ResponseWriter {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.reloadToken(false)
	pending, _ := c.pendingToken()
	return crosstalkRedactedWriter{w, []string{c.token, pending}}
}

// call runs one broker tool and decodes its structured result into out.
func (c *Client) call(ctx context.Context, tool string, args, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args}})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotDelivered, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/mcp", bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotDelivered, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2025-06-18")
	resp, tokens, err := c.do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("crosstalk %s: %d: %s", tool, resp.StatusCode, crosstalkErrorBody(resp.Body, tokens...))
		if resp.StatusCode/100 == 4 {
			return fmt.Errorf("%w: %w", ErrNotDelivered, err)
		}
		return err
	}
	var rpc struct {
		Result struct {
			IsError           bool                    `json:"isError"`
			Content           []struct{ Text string } `json:"content"`
			StructuredContent json.RawMessage         `json:"structuredContent"`
		} `json:"result"`
		Error *struct{ Message string } `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rpc); err != nil {
		return fmt.Errorf("crosstalk %s: %s", tool, redactCrosstalk(err.Error(), tokens...))
	}
	switch {
	case rpc.Error != nil:
		return fmt.Errorf("%w: crosstalk %s: %s", ErrNotDelivered, tool, redactCrosstalk(rpc.Error.Message, tokens...))
	case rpc.Result.IsError:
		msg := "error"
		if len(rpc.Result.Content) > 0 {
			msg = rpc.Result.Content[0].Text
		}
		return fmt.Errorf("%w: crosstalk %s: %s", ErrNotDelivered, tool, redactCrosstalk(msg, tokens...))
	}
	return unmarshalCrosstalk(rpc.Result.StructuredContent, out, tokens...)
}

func unmarshalCrosstalk(raw []byte, out any, tokens ...string) error {
	if err := json.Unmarshal(redactCrosstalkJSON(raw, tokens...), out); err != nil {
		return redactCrosstalkError(err, tokens...)
	}
	return nil
}

// Send delivers text to one agent, as a reply to message replyTo unless that is empty, and returns the message's ID.
func (c *Client) Send(ctx context.Context, to, text, replyTo string) (string, error) {
	var res struct {
		MessageID string `json:"message_id"`
	}
	args := map[string]any{"recipients": []string{to}, "message": text, "idempotency_key": c.newID()}
	if replyTo != "" {
		args["reply_to"] = replyTo
	}
	err := c.call(ctx, "agent_send", args, &res)
	if err == nil && res.MessageID == "" {
		err = errors.New("crosstalk agent_send: no message id")
	}
	return res.MessageID, err
}

// Ack marks a received message as handled.
func (c *Client) Ack(ctx context.Context, id string) error {
	var res struct {
		Acked []string `json:"acked"`
	}
	if err := c.call(ctx, "agent_ack", map[string]any{"message_ids": []string{id}}, &res); err != nil {
		return err
	}
	if !slices.Contains(res.Acked, id) {
		return fmt.Errorf("crosstalk agent_ack: %s not acked", id)
	}
	return nil
}

// Withdraw takes back messages front-desk sent, so a recipient that has not acked them never gets them again.
func (c *Client) Withdraw(ctx context.Context, ids []string) error {
	var res struct {
		Withdrawn []string `json:"withdrawn"`
	}
	return c.call(ctx, "agent_withdraw", map[string]any{"message_ids": ids}, &res)
}

// Agent is how one agent of the broker is doing, as GET /v1/agents reports it.
type Agent struct {
	ID          string     `json:"id"`
	Description string     `json:"description"`
	Online      bool       `json:"online"`    // holds an event stream open now
	LastSeen    *time.Time `json:"last_seen"` // null if it has never connected
	Sent        int64      `json:"sent"`
	Received    int64      `json:"received"`
	Unacked     int64      `json:"unacked"`
}

// get reads one of the broker's JSON answers into out. The answer is redacted before it is decoded: a decode error quotes it.
func (c *Client) get(ctx context.Context, path string, out any) error {
	return c.request(ctx, http.MethodGet, path, out)
}

func (c *Client) request(ctx context.Context, method, path string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, nil)
	if err != nil {
		return err
	}
	resp, tokens, err := c.do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if method == http.MethodPost && resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if resp.StatusCode != http.StatusOK {
		return StatusError{resp.StatusCode, crosstalkErrorBody(resp.Body, tokens...)}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return redactCrosstalkError(err, tokens...)
	}
	return unmarshalCrosstalk(raw, out, tokens...)
}

// StatusError is the broker's refusal.
type StatusError struct {
	Code int
	Body string
}

func (e StatusError) Error() string {
	return fmt.Sprintf("%d %s: %s", e.Code, http.StatusText(e.Code), e.Body)
}

// OffState records when the broker was stopped and by which agent.
type OffState struct {
	At time.Time `json:"at"`
	By string    `json:"by"`
}

// AgentsState is the agent list and the broker's stopped state, if any.
type AgentsState struct {
	Agents []Agent   `json:"agents"`
	Off    *OffState `json:"off"`
}

// Agents reads the broker's agent list and stopped state.
func (c *Client) Agents(ctx context.Context) (AgentsState, error) {
	var out AgentsState
	if err := c.get(ctx, "/v1/agents", &out); err != nil {
		return out, fmt.Errorf("crosstalk agents: %w", err)
	}
	if out.Agents == nil {
		return out, errors.New("crosstalk agents: no list in the answer")
	}
	return out, nil
}

// TranscriptEntry is one entry of an agent's transcript, as GET /v1/agents/{id}/transcript of the broker gives it.
type TranscriptEntry struct {
	Seq        int64     `json:"seq"`
	ID         string    `json:"id"`
	ThreadID   string    `json:"thread_id,omitempty"`
	TurnID     string    `json:"turn_id,omitempty"`
	Kind       string    `json:"kind"`
	Status     string    `json:"status"`
	MessageID  string    `json:"message_id,omitempty"`
	From       string    `json:"from,omitempty"`
	Name       string    `json:"name,omitempty"`
	Input      string    `json:"input,omitempty"`
	Text       string    `json:"text,omitempty"`
	DurationMS int64     `json:"duration_ms,omitempty"`
	At         time.Time `json:"at"`
}

// TranscriptPage is a page of an agent's transcript.
type TranscriptPage struct {
	Agent   string            `json:"agent"`
	Entries []TranscriptEntry `json:"entries"`
	HasMore bool              `json:"has_more"`
}

// Transcript reads an agent's transcript with the broker's pagination parameters.
func (c *Client) Transcript(ctx context.Context, agent string, q url.Values) (TranscriptPage, error) {
	var out TranscriptPage
	if err := c.get(ctx, "/v1/agents/"+url.PathEscape(agent)+"/transcript?"+q.Encode(), &out); err != nil {
		return out, fmt.Errorf("crosstalk transcript: %w", err)
	}
	if out.Entries == nil {
		return out, errors.New("crosstalk transcript: no entries in the answer")
	}
	return out, nil
}

// ValidAgentID reports whether id has the broker's agent ID format.
func ValidAgentID(id string) bool { return agentID.MatchString(id) }

var agentID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Off stops broker traffic. An empty result indicates the broker returned no body.
func (c *Client) Off(ctx context.Context) (json.RawMessage, error) {
	var state json.RawMessage
	err := c.request(ctx, http.MethodPost, "/v1/off", &state)
	return state, err
}
