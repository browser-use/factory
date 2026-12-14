package frontdesk

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	briefMax = 1500
)

const aliasSchema = `
CREATE TABLE IF NOT EXISTS aliases (
	alias   TEXT PRIMARY KEY, -- an id Front desk used for a worker the service had already added
	task_id TEXT NOT NULL REFERENCES tasks(id)
);
-- task_closed (store.go) reads a task's aliases by this
CREATE INDEX IF NOT EXISTS aliases_by_task ON aliases(task_id);`

// permanentSessions reads the names in SESSIONS of the watchdog script: sessions that always run, which are not tasks.
func permanentSessions(watchdog string) (map[string]bool, error) {
	names, _, err := watchdogSessions(watchdog)
	return names, err
}

// watchdogSessions is permanentSessions plus the names whose fourth field is on-demand: the watchdog does not restart them.
func watchdogSessions(watchdog string) (names, onDemand map[string]bool, err error) {
	raw, err := os.ReadFile(watchdog) //nolint:gosec // The watchdog path comes from operator configuration.
	if err != nil {
		return nil, nil, err
	}
	names, onDemand = map[string]bool{}, map[string]bool{}
	in := false
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, `SESSIONS="`) {
			in, line = true, strings.TrimPrefix(line, `SESSIONS="`)
		}
		if !in {
			continue
		}
		in = !strings.HasSuffix(line, `"`) // the block ends on the line that closes the quote
		if fields := strings.Split(strings.TrimSuffix(line, `"`), "|"); len(fields) > 1 {
			names[strings.TrimSpace(fields[0])] = true
			onDemand[strings.TrimSpace(fields[0])] = len(fields) > 3 && fields[3] == "on-demand"
		}
	}
	if len(names) == 0 {
		return nil, nil, fmt.Errorf("no SESSIONS block in %s", watchdog)
	}
	return names, onDemand, nil
}

// firstMessage is firstBrief as written, before redaction and cutting.
func firstMessage(projects, sessionID string) string {
	paths, _ := filepath.Glob(filepath.Join(projects, "*", sessionID+".jsonl"))
	for _, p := range paths {
		raw, err := os.ReadFile(p) //nolint:gosec // Session record paths come from the configured sessions directory.
		if err != nil {
			continue
		}
		for _, line := range bytes.Split(raw, []byte("\n")) {
			var l struct {
				Type    string `json:"type"`
				Message struct {
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &l) != nil || l.Type != "user" {
				continue
			}
			var text string
			if json.Unmarshal(l.Message.Content, &text) != nil {
				var blocks []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				}
				if json.Unmarshal(l.Message.Content, &blocks) != nil {
					continue
				}
				for _, b := range blocks {
					if b.Type == "text" {
						text += b.Text + "\n"
					}
				}
			}
			if text = strings.TrimSpace(text); text != "" {
				return text
			}
		}
	}
	return ""
}
