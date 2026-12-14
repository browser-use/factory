package frontdesk

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"
)

const tickEvery = time.Hour

// inboxTicks are the sessions whose hourly fallback check comes as a line in their own inbox (the inboxes plugin's file),
// so they keep no schedule of their own and a stopped one is woken for it like for any other line.
func inboxTicks(home string) map[string]string {
	state := filepath.Join(home, ".local", "state")
	return map[string]string{
		"Internal dashboard": filepath.Join(state, "approvals", "inbox.jsonl"),
		"Slack":              filepath.Join(state, "slack", "inbox.jsonl"),
	}
}

// inboxTicker appends one tick line an hour to each inbox of inboxTicks; while the factory switch is off it writes none.
type inboxTicker struct {
	inboxes map[string]string
	off     func() bool
}

// follow ticks at the top of each hour by the clock, so a service restart never moves or skips a tick.
func (t inboxTicker) follow(ctx context.Context) {
	for {
		now := time.Now()
		select {
		case <-ctx.Done():
			return
		case at := <-time.After(now.Truncate(tickEvery).Add(tickEvery).Sub(now)):
			t.once(at)
		}
	}
}

func (t inboxTicker) once(now time.Time) {
	if t.off() {
		return
	}
	for session, inbox := range t.inboxes {
		// the inboxes' other writers append the same way: one write per whole line, a torn earlier line ended first
		line := map[string]string{"kind": "tick", "text": "Hourly check: run your skill's hourly fallback check now.", "at": now.Format(time.RFC3339)}
		if err := appendJSONLine(inbox, line); err != nil {
			slog.Error(fmt.Sprintf("inbox tick for %s: %v", session, err)) // the next hour writes one again
		}
	}
}
