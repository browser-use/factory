package crosstalk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

const (
	agentsRoute     = "GET /crosstalk/agents"
	offRoute        = "POST /crosstalk/off"
	transcriptRoute = "GET /crosstalk/agents/{id}/transcript"
	inboxTick       = "inbox"
	idleTimeout     = 60 * time.Second
	retryLater      = 30 * time.Second
)

// Runtime serves the settings routes and follows the inbox using the same client.
type Runtime struct {
	client *Client
	host   factory.Host
	retry  time.Duration
}

// Plugin declares the settings routes and inbox loop. A nil client disables broker access.
func Plugin(client *Client, host factory.Host, retry time.Duration) (factory.Plugin, *Runtime) {
	return factory.Plugin{
		Name: "plugins/crosstalk", Version: "1",
		Routes: []string{agentsRoute, offRoute, transcriptRoute}, Ticks: []string{inboxTick},
	}, &Runtime{client: client, host: host, retry: cmp.Or(retry, retryLater)}
}

// Redact wraps the full settings response, including any rejection by local authorization.
func (rt *Runtime) Redact(handler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rt.client != nil {
			w = rt.client.RedactResponse(w)
		}
		handler.ServeHTTP(w, r)
	})
}

func (rt *Runtime) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if rt.client == nil {
		fail(w, 503, "crosstalk unavailable")
		return
	}
	switch r.Pattern {
	case agentsRoute:
		rt.client.settingsAgents(w, r)
	case offRoute:
		rt.client.settingsOff(w, r)
	case transcriptRoute:
		rt.client.settingsTranscript(w, r)
	default:
		http.NotFound(w, r)
	}
}

func respond(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(body) //nolint:errchkjson // The response is already committed.
}

func fail(w http.ResponseWriter, code int, msg string) {
	respond(w, code, map[string]string{"error": msg})
}

func (c *Client) settingsAgents(w http.ResponseWriter, r *http.Request) {
	agents, err := c.Agents(r.Context())
	if err != nil {
		if r.Context().Err() == nil {
			slog.Warn(err.Error())
		}
		fail(w, 503, "crosstalk unavailable")
		return
	}
	respond(w, 200, agents)
}

func (c *Client) settingsOff(w http.ResponseWriter, r *http.Request) {
	state, err := c.Off(r.Context())
	if err == nil && len(state) == 0 {
		var agents AgentsState
		agents, err = c.Agents(r.Context())
		if err == nil {
			respond(w, 200, map[string]any{"off": agents.Off})
			return
		}
	}
	if err != nil {
		fail(w, 503, "could not stop crosstalk")
		return
	}
	respond(w, 200, state)
}

// settingsTranscript returns a page of what the agent received, said and did.
func (c *Client) settingsTranscript(w http.ResponseWriter, r *http.Request) {
	agent, q := r.PathValue("id"), url.Values{}
	for _, key := range []string{"after", "before", "message", "limit"} {
		if v := r.URL.Query().Get(key); v != "" {
			q.Set(key, v)
		}
	}
	if !ValidAgentID(agent) {
		fail(w, 404, "unknown agent")
		return
	}
	page, err := c.Transcript(r.Context(), agent, q)
	if err != nil {
		var refused StatusError
		switch {
		case errors.As(err, &refused) && refused.Code == http.StatusNotFound && refused.Body == "unknown agent": // not a broker without the route
			fail(w, 404, "unknown agent")
		case errors.As(err, &refused) && refused.Code == http.StatusBadRequest:
			fail(w, 400, "bad page")
		default:
			if r.Context().Err() == nil {
				slog.Warn(err.Error())
			}
			fail(w, 503, "crosstalk unavailable")
		}
		return
	}
	respond(w, 200, page)
}

// Run follows the stream from the first unacknowledged message on startup.
func (rt *Runtime) Run(ctx context.Context, id string) {
	if id != inboxTick || rt.client == nil {
		return
	}
	var cursor int64
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		conn, cancel := context.WithCancel(ctx)
		later, deliveryFailed := false, false
		next, err := rt.client.Watch(conn, cursor, idleTimeout, func(m Message) error {
			deferred, err := rt.host.DeliverMessage(ctx, factory.InboundMessage{
				ID: m.ID, From: m.From, ReplyTo: m.ReplyTo, Body: m.Body, CreatedAt: m.CreatedAt,
			})
			if deferred {
				if !later {
					later = true
					time.AfterFunc(rt.retry, cancel)
				}
				return nil
			}
			deliveryFailed = err != nil
			return err
		})
		cancel()
		if next > cursor || time.Since(start) > idleTimeout {
			backoff = time.Second
		}
		if later || deliveryFailed {
			next = 0
		}
		cursor = next
		if ctx.Err() == nil {
			slog.Warn(fmt.Sprintf("crosstalk: reconnecting in %s: %v", backoff, err))
		}
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
		}
		backoff = min(2*backoff, time.Minute)
	}
}
