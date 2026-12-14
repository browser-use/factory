// Package outbox shares the record handling for sending drafts once.
package outbox

import (
	"encoding/json"
	"time"
)

// Unsettled is the ids an outbox marked sending more than two minutes ago with no outcome after: the service stopped
// mid-post, so the post may or may not have gone. Each is reported once and then marked failed, never retried.
func Unsettled(lines [][]byte, now time.Time) []string {
	started := map[string]time.Time{}
	var order []string
	for _, line := range lines {
		var l struct{ Sending, Sent, Failed, At string }
		if json.Unmarshal(line, &l) != nil {
			continue
		}
		switch {
		case l.Sending != "":
			at, _ := time.Parse(time.RFC3339, l.At)
			started[l.Sending] = at
			order = append(order, l.Sending)
		case l.Sent != "":
			delete(started, l.Sent)
		case l.Failed != "":
			delete(started, l.Failed)
		}
	}
	var out []string
	for _, id := range order {
		if at, ok := started[id]; ok && now.Sub(at) > 2*time.Minute {
			out = append(out, id)
			delete(started, id)
		}
	}
	return out
}
