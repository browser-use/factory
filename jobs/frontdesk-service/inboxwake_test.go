package frontdesk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// A box waits when the file has a complete line past the plugin's cursor; no cursor means the plugin never ran for it.
func TestInboxBoxWaiting(t *testing.T) {
	for _, tc := range []struct {
		name, body, cursor string
		want               bool
	}{
		{"line past the cursor", "a\nb\n", "1", true},
		{"all handed over", "a\nb\n", "2", false},
		{"line still being written", "a\nb", "1", false},
		{"no cursor: the plugin starts after the lines there", "a\n", "", false},
		{"blank line past the cursor", "a\n \n", "1", false},
		{"cursor past the end", "a\n", "5", false},
		{"unreadable cursor counts as 0", "a\n", "x", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			b := inboxBox{file: filepath.Join(dir, "inbox.jsonl"), cursor: filepath.Join(dir, "cursor")}
			os.WriteFile(b.file, []byte(tc.body), 0o600)
			if tc.cursor != "" {
				os.WriteFile(b.cursor, []byte(tc.cursor), 0o600)
			}
			if got := b.waiting(); got != tc.want {
				t.Fatalf("waiting %v, want %v", got, tc.want)
			}
		})
	}
	// a fromStart box with no cursor waits on any line, as the Slack feed's first start hands over every line
	dir := t.TempDir()
	b := inboxBox{file: filepath.Join(dir, "feed.jsonl"), cursor: filepath.Join(dir, "none"), fromStart: true}
	os.WriteFile(b.file, []byte("a\n"), 0o600)
	if !b.waiting() {
		t.Fatal("a fromStart box with no cursor does not wait on its line")
	}
}

// Only a stopped on-demand session with a waiting line is woken; a failed wake waits inboxWakeRetry before the next.
func TestInboxWakerWakesOnlyStoppedOnDemandSessions(t *testing.T) {
	dir := t.TempDir()
	wd := filepath.Join(dir, "watchdog")
	os.WriteFile(wd, []byte("SESSIONS=\"Slack|slack||on-demand\nSkills|skills-session\nAlerts|alerts||on-demand\"\n"), 0o600)
	box := func(name string, waiting bool) []inboxBox {
		b := inboxBox{file: filepath.Join(dir, name+".jsonl"), cursor: filepath.Join(dir, name+".cursor")}
		os.WriteFile(b.file, []byte("x\n"), 0o600)
		cursor := "1"
		if waiting {
			cursor = "0"
		}
		os.WriteFile(b.cursor, []byte(cursor), 0o600)
		return []inboxBox{b}
	}
	var mu sync.Mutex
	var woken []string
	fail := true
	w := &inboxWaker{watchdog: wd, retry: map[string]time.Time{},
		boxes: map[string][]inboxBox{"Slack": box("slack", true), "Skills": box("skills", true), "Alerts": box("alerts", false)},
		wake: func(_ context.Context, name string) error {
			mu.Lock()
			defer mu.Unlock()
			woken = append(woken, name)
			if fail {
				return errors.New("boom")
			}
			return nil
		}}
	pass := func(agents []agent, now time.Time) []string {
		t.Helper()
		mu.Lock()
		woken = nil
		mu.Unlock()
		w.check(context.Background(), agents, now)
		w.mu.Lock() // waits for the background wakes
		defer w.mu.Unlock()
		mu.Lock()
		defer mu.Unlock()
		return woken
	}
	now := time.Now()
	if got := pass([]agent{{Name: "Slack", PID: os.Getpid()}}, now); len(got) != 0 {
		t.Fatalf("woke %v while Slack runs", got)
	}
	if got := pass([]agent{{Name: "Slack", PID: 1 << 30}}, now); len(got) != 1 || got[0] != "Slack" { // a pid left by a crash
		t.Fatalf("woke %v, want [Slack]: Skills is not on demand and Alerts has nothing waiting", got)
	}
	fail = false
	if got := pass(nil, now.Add(inboxWakeRetry-time.Second)); len(got) != 0 {
		t.Fatalf("woke %v again before the retry time", got)
	}
	if got := pass(nil, now.Add(inboxWakeRetry+time.Minute)); len(got) != 1 {
		t.Fatalf("woke %v after the retry time, want [Slack]", got)
	}
}
