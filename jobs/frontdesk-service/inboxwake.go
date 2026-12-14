package frontdesk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// inboxBox is one inbox file of a session and the inboxes plugin's cursor for it: the number of lines already handed over.
// fromStart: with no cursor the plugin starts at the top, as for the Slack feed.
type inboxBox struct {
	file, cursor string
	fromStart    bool
}

// inboxBoxes is the plugin's inbox list (jobs/frontdesk-channel/inboxes/server.ts) for the sessions that may run on demand;
// Factory main is not one, since it stays up.
func inboxBoxes(home string) map[string][]inboxBox {
	state := filepath.Join(home, ".local", "state")
	box := func(dir, file, cursor string) inboxBox {
		return inboxBox{file: filepath.Join(state, dir, file), cursor: filepath.Join(state, dir, cursor)}
	}
	answers := func(session string) inboxBox { // answers.go ownAnswers: a new file, so it is read from the top
		return inboxBox{file: filepath.Join(state, "approvals", ownAnswers[session]), cursor: filepath.Join(state, strings.ToLower(session), "answers-cursor"), fromStart: true}
	}
	slack := box("slack", "inbox.jsonl", "channel-cursor")
	slack.fromStart = true
	return map[string][]inboxBox{
		"Alerts":             {box("alerts", "inbox.jsonl", "channel-cursor")},
		"Internal dashboard": {box("approvals", "inbox.jsonl", "channel-cursor")},
		"Skills":             {answers("Skills")},
		"Slack":              {slack, answers("Slack")},
	}
}

// waiting: a complete line that is not blank lies past the cursor, so the plugin would hand it over (it skips blank lines).
// With no cursor the plugin starts after the lines already there, or at the top for a fromStart box.
// A cursor the plugin cannot read as a number counts as 0, as it does. The file is scanned in place: the feeds only grow.
func (b inboxBox) waiting() bool {
	body, err := os.ReadFile(b.file)
	if err != nil {
		return false
	}
	complete := bytes.Count(body, []byte("\n"))
	n := complete
	if raw, err := os.ReadFile(b.cursor); err == nil {
		n, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		n = max(n, 0)
	} else if b.fromStart {
		n = 0
	}
	if n >= complete {
		return false
	}
	for i := 0; i < n; i++ { // skip the lines already handed over
		body = body[bytes.IndexByte(body, '\n')+1:]
	}
	for len(body) > 0 {
		end := bytes.IndexByte(body, '\n')
		if end < 0 {
			return false // the last line is still being written
		}
		if len(bytes.TrimSpace(body[:end])) > 0 {
			return true
		}
		body = body[end+1:]
	}
	return false
}

// inboxWaker resumes a stopped on-demand session as soon as a line waits in one of its inboxes, so the session holds no
// memory between lines. The plugin hands the line over once the session is back, and its cursor keeps every line.
type inboxWaker struct {
	watchdog string
	boxes    map[string][]inboxBox
	wake     func(ctx context.Context, name string) error
	mu       sync.Mutex // one wake at a time; a pass that finds one running skips
	retry    map[string]time.Time
}

const inboxWakeRetry = time.Minute // after a failed wake

func newInboxWaker(home string) *inboxWaker {
	chatCheck := filepath.Join(home, "factory-live", "jobs", "watchdog", "chat-check")
	return &inboxWaker{
		watchdog: filepath.Join(home, "factory-live", "jobs", "watchdog", "watchdog"),
		boxes:    inboxBoxes(home),
		retry:    map[string]time.Time{},
		wake: func(ctx context.Context, name string) error {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Minute) // chat-check needs at most about 3
			defer cancel()
			out, err := exec.CommandContext(ctx, chatCheck, "wake", name, "inbox").CombinedOutput() //nolint:gosec // The script path is fixed and the name comes from the watchdog's list.
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() == 4 {
				return nil // it is running already
			}
			if err != nil {
				return fmt.Errorf("%w: %s", err, trimTo(string(out), 300))
			}
			return nil
		},
	}
}

// check wakes, in the background, each stopped on-demand session with a waiting line. It returns at once: the reads and the
// wakes run in a goroutine, so a slow file never holds up the session list.
func (w *inboxWaker) check(ctx context.Context, agents []agent, now time.Time) {
	if !w.mu.TryLock() {
		return
	}
	go func() {
		defer w.mu.Unlock()
		w.pass(ctx, agents, now)
	}()
}

// hasProcess: the session has a process; a crash can leave a pid in the record, so the process itself is looked for.
func hasProcess(agents []agent, name string) bool {
	return slices.ContainsFunc(agents, func(a agent) bool {
		_, err := os.Stat(fmt.Sprintf("/proc/%d", a.PID))
		return a.Name == name && a.PID > 0 && err == nil
	})
}

func (w *inboxWaker) pass(ctx context.Context, agents []agent, now time.Time) {
	_, onDemand, err := watchdogSessions(w.watchdog)
	if err != nil {
		return
	}
	var names []string
	for name, boxes := range w.boxes {
		if !onDemand[name] || now.Before(w.retry[name]) || hasProcess(agents, name) {
			continue
		}
		for _, b := range boxes {
			if b.waiting() {
				names = append(names, name)
				break
			}
		}
	}
	for _, name := range names {
		if err := w.wake(context.WithoutCancel(ctx), name); err != nil {
			w.retry[name] = now.Add(inboxWakeRetry)
			slog.Error(fmt.Sprintf("inbox wake %s: %v", name, err))
			continue
		}
		log.Printf("woke %q for a line in its inbox", name)
	}
}
