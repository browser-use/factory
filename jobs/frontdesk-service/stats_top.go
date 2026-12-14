package frontdesk

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The top of the Stats page: what the factory decided without
// him, and the incidents and rollbacks of the last day. Both read what other parts already keep (the decided-without-you log,
// the incidents table and the GitHub lines' release runs), so nothing new is stored.

// statsTopWindow is how far back both reads look.
const statsTopWindow = 24 * time.Hour

// decidedLog is the decided-without-you log in ~/factory-notes (AGENTS.md, Who decides).
const decidedLog = "decided-without-you.jsonl"

// decidedItem is one decision, as the page shows it.
type decidedItem struct {
	At     time.Time `json:"at"`
	What   string    `json:"what"`
	Why    string    `json:"why,omitempty"`
	Likely string    `json:"likely,omitempty"` // the choice Admin would most likely have made
	Undo   string    `json:"undo,omitempty"`
	By     string    `json:"by,omitempty"` // the service part that wrote it; empty for a session's line
}

// decidedReport is GET /live/decided: the last day's decisions, newest first. Skipped counts the log's lines that could not
// be read (not JSON, or no time or what), so a bad line shows instead of vanishing.
type decidedReport struct {
	Items   []decidedItem `json:"items"`
	Skipped int           `json:"skipped"`
}

// decidedTime reads the times the log holds: the service writes RFC 3339, and sessions also write minutes without seconds.
func decidedTime(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// decidedSince reads the log's decisions from since on.
func decidedSince(raw []byte, since time.Time) decidedReport {
	r := decidedReport{Items: []decidedItem{}}
	for line := range bytes.Lines(raw) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var l struct {
			At, What, Why, Undo, By string
			Likely                  string `json:"likely_choice"`
		}
		err := json.Unmarshal(line, &l)
		at, ok := decidedTime(l.At)
		if err != nil || !ok || strings.TrimSpace(l.What) == "" {
			r.Skipped++
			continue
		}
		if at.Before(since) {
			continue
		}
		r.Items = append(r.Items, decidedItem{At: at, What: l.What, Why: l.Why, Likely: l.Likely, Undo: l.Undo, By: l.By})
	}
	slices.SortStableFunc(r.Items, func(a, b decidedItem) int { return b.At.Compare(a.At) })
	return r
}

// liveDecided serves the Stats page's "Decided without you", for Admin alone.
func (s *server) liveDecided(w http.ResponseWriter, r *http.Request) {
	if who, ok := viewer(r); !ok || who != primaryAdminLogin {
		fail(w, 403, "decisions are visible only to Admin")
		return
	}
	if s.cfg.notesDir == "" {
		fail(w, 503, "notes unavailable")
		return
	}
	raw, err := os.ReadFile(filepath.Join(s.cfg.notesDir, decidedLog))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		fail(w, 503, "the decided-without-you log cannot be read")
		return
	}
	respond(w, 200, decidedSince(raw, time.Now().Add(-statsTopWindow)))
}
