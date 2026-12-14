package crosstalk

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Watch reads the event stream from cursor and hands each message to handle until the connection ends or handle
// fails, and returns the seq of the last message handled.
func (c *Client) Watch(ctx context.Context, cursor int64, idleTimeout time.Duration, handle func(Message) error) (int64, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v1/events?after="+strconv.FormatInt(cursor, 10), nil)
	if err != nil {
		return cursor, err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, tokens, err := c.do(req)
	if err != nil {
		return cursor, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return cursor, fmt.Errorf("crosstalk events: %d: %s", resp.StatusCode, crosstalkErrorBody(resp.Body, tokens...))
	}
	idle := time.AfterFunc(idleTimeout, cancel)
	defer idle.Stop()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 4<<20)
	var event, data string
	for sc.Scan() {
		idle.Reset(idleTimeout)
		line := sc.Text()
		switch {
		case line == "":
			if event == "message" && data != "" {
				var m Message
				if err := unmarshalCrosstalk([]byte(data), &m, tokens...); err != nil {
					return cursor, fmt.Errorf("crosstalk events: %w", err)
				}
				if m.Seq > cursor {
					if err := handle(m); err != nil {
						return cursor, err
					}
					cursor = m.Seq
				}
			}
			event, data = "", ""
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data += strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ")
		}
	}
	if err := sc.Err(); err != nil {
		return cursor, fmt.Errorf("crosstalk events: stream ended: %s", redactCrosstalk(err.Error(), tokens...))
	}
	return cursor, errors.New("crosstalk events: stream ended")
}

// AuditEntry describes an operation recorded by the broker.
type AuditEntry struct {
	Seq    int64  `json:"seq"`
	At     int64  `json:"at"`
	Agent  string `json:"agent"`
	Op     string `json:"op"`
	Status int    `json:"status"`
	Detail string `json:"detail"`
}

// AuditPage is a page of broker audit entries and the next sequence cursor.
type AuditPage struct {
	Entries []AuditEntry `json:"entries"`
	Next    int64        `json:"next"`
	Off     *OffState    `json:"off"`
}

// Audit reads one page of the broker's audit log.
func (c *Client) Audit(ctx context.Context, after int64, limit int) (AuditPage, error) {
	var page AuditPage
	err := c.get(ctx, fmt.Sprintf("/v1/audit?after=%d&limit=%d", after, limit), &page)
	return page, err
}
