package frontdesk

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Connectors that only Claude can call (the Datadog MCP through exe.dev, the Grafana MCP) have no check that
// needs no model, so the doctor reads when sessions last used them: the newest result of each connector's tools in the
// Claude transcripts. A call refused for its sign-in makes the connector expired until a later call works; a connector
// nobody used lately is unknown.

var connectorPrefixes = map[string]string{
	"Datadog": "mcp__datadog__",
	"grafana": "mcp__grafana__",
}

var (
	signInRe   = regexp.MustCompile(`(?i)unauthori[sz]ed|authenticat|\b401\b|reconnect|re-?auth|token (has )?expired|invalid_grant`)
	toolResult = []byte(`"tool_use_id"`)
)

type connectorUse struct {
	okAt, refusedAt float64 // the newest working call and the newest call refused for its sign-in
}

type connectors struct {
	dir   string
	since time.Duration
	once  sync.Once
	uses  map[string]connectorUse
	found bool // the transcripts folder exists
}

func connectorUses(home string) *connectors {
	return &connectors{dir: filepath.Join(home, ".claude", "projects"), since: connectorLookback}
}

func (c *connectors) result(label string, now float64) loginResult {
	c.once.Do(func() { c.uses, c.found = scanTranscripts(c.dir, time.Unix(int64(now), 0).Add(-c.since)) })
	if !c.found {
		return loginResult{detail: "not used on this VM"}
	}
	u := c.uses[label]
	switch {
	case u.refusedAt > u.okAt:
		return loginResult{status: loginExpired, detail: "connector refused a call " + ago(u.refusedAt, now) + " for its sign-in"}
	case u.okAt > 0:
		return loginResult{status: loginOK, detail: "connector last worked " + ago(u.okAt, now)}
	}
	return loginResult{status: loginUnknown, detail: "connector not used in 3 days"}
}

// scanTranscripts reads the transcripts changed since then, newest first, and stops once older files can't change the answer.
func scanTranscripts(dir string, since time.Time) (map[string]connectorUse, bool) {
	type file struct {
		path string
		mod  time.Time
	}
	if _, err := os.Stat(dir); err != nil {
		return nil, false
	}
	var files []file
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil //nolint:nilerr // an unreadable folder is skipped
		}
		if info, err := d.Info(); err == nil && info.ModTime().After(since) {
			files = append(files, file{path, info.ModTime()})
		}
		return nil
	})
	if err != nil {
		return nil, false
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	uses := map[string]connectorUse{}
	for _, f := range files {
		mod := float64(f.mod.UnixNano()) / 1e9
		done := true
		for label := range connectorPrefixes {
			if mod >= uses[label].okAt {
				done = false
			}
		}
		if done {
			break
		}
		scanTranscript(f.path, since, uses)
	}
	return uses, true
}

// scanTranscript notes the results of connector calls made since then; only lines naming a connector tool or answering one
// of its calls are decoded.
func scanTranscript(path string, since time.Time, uses map[string]connectorUse) {
	fh, err := os.Open(path) //nolint:gosec // The path comes from walking the operator's transcripts folder.
	if err != nil {
		return
	}
	defer func() { _ = fh.Close() }()
	calls := map[string]string{} // tool_use id to connector
	r := bufio.NewReaderSize(fh, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if names(line) || len(calls) > 0 && bytes.Contains(line, toolResult) {
			noteLine(line, since, calls, uses)
		}
		if err != nil {
			return
		}
	}
}

func names(line []byte) bool {
	for _, prefix := range connectorPrefixes {
		if bytes.Contains(line, []byte(prefix)) {
			return true
		}
	}
	return false
}

func noteLine(line []byte, since time.Time, calls map[string]string, uses map[string]connectorUse) {
	var entry struct {
		Timestamp time.Time `json:"timestamp"`
		Message   struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	var content []struct {
		Type    string          `json:"type"`
		ID      string          `json:"id"`
		Name    string          `json:"name"`
		UseID   string          `json:"tool_use_id"`
		IsError bool            `json:"is_error"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(line, &entry) != nil || json.Unmarshal(entry.Message.Content, &content) != nil {
		return // not a message, or one whose content is plain text
	}
	for _, c := range content {
		switch label, ok := calls[c.UseID]; {
		case c.Type == "tool_use":
			for label, prefix := range connectorPrefixes {
				if strings.HasPrefix(c.Name, prefix) {
					calls[c.ID] = label
				}
			}
		case c.Type == "tool_result" && ok && entry.Timestamp.After(since):
			at := float64(entry.Timestamp.UnixNano()) / 1e9
			u := uses[label]
			switch {
			case !c.IsError:
				u.okAt = max(u.okAt, at)
			case signInRe.Match(c.Content):
				u.refusedAt = max(u.refusedAt, at)
			}
			uses[label] = u
		}
	}
}
