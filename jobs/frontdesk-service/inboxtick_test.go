package frontdesk

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Each inbox gets one tick line per pass, and none while the factory switch is off.
func TestInboxTickerWritesOneLinePerInbox(t *testing.T) {
	dir := t.TempDir()
	off := false
	tk := inboxTicker{inboxes: map[string]string{"A": filepath.Join(dir, "a.jsonl"), "B": filepath.Join(dir, "b", "b.jsonl")}, off: func() bool { return off }}
	tk.once(time.Date(2026, 11, 26, 5, 0, 0, 0, time.UTC))
	off = true
	tk.once(time.Date(2026, 11, 26, 6, 0, 0, 0, time.UTC))
	for _, p := range tk.inboxes {
		raw, err := os.ReadFile(p)
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if err != nil || len(lines) != 1 || !strings.Contains(lines[0], `"kind":"tick"`) || !strings.Contains(lines[0], "2026-11-26T05:00:00Z") {
			t.Fatalf("%s: %q, %v; want one tick line from the first pass", p, raw, err)
		}
	}
}

// A tick written while another writer appends fast to the same inbox (as the Slack feed does) never cuts or joins a line.
func TestInboxTickWithAConcurrentWriter(t *testing.T) {
	p := filepath.Join(t.TempDir(), "inbox.jsonl")
	tk := inboxTicker{inboxes: map[string]string{"Slack": p}, off: func() bool { return false }}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 2000 {
			if err := appendJSONLine(p, map[string]any{"kind": "slack", "ts": fmt.Sprint(i), "text": strings.Repeat("x", 3000)}); err != nil {
				t.Error(err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 200 {
			tk.once(time.Now())
		}
	}()
	wg.Wait()
	raw, _ := os.ReadFile(p)
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	ticks := 0
	blank := 0
	for i, l := range lines {
		if l == "" {
			blank++ // a torn-line guard that saw another write in flight; the inboxes plugin skips blank lines
			continue
		}
		var v map[string]any
		if err := json.Unmarshal([]byte(l), &v); err != nil {
			t.Fatalf("line %d is not whole: %v: %.80q", i, err, l)
		}
		if v["kind"] == "tick" {
			ticks++
		}
	}
	if len(lines)-blank != 2200 || ticks != 200 {
		t.Fatalf("%d lines with %d ticks, want 2200 with 200", len(lines)-blank, ticks)
	}
	t.Logf("%d blank lines", blank)
}
