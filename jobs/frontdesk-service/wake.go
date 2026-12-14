package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// waker is `frontdesk-service wake <session>`: a peer whose SendMessage found no live session brings a retired task worker
// back, so the message can reach it. It takes no text: a resume prompt arrives as a user turn, so a peer's words would carry
// the user's authority. The worker resumes its saved conversation with chat-check's fixed wake prompt, and the caller then
// sends its text by SendMessage. Only a worker of an open task or an on-demand session is woken; desks and the other permanent
// sessions are the watchdog's.
type waker struct {
	watchdog  string // the watchdog script, whose SESSIONS are the permanent sessions
	chatCheck string // jobs/watchdog/chat-check: under the watchdog's lock it checks for a live process, the switch and memory, then resumes with its copy check
}

func newWaker(home string) waker {
	return waker{
		watchdog:  filepath.Join(home, "factory-live", "jobs", "watchdog", "watchdog"),
		chatCheck: filepath.Join(home, "factory-live", "jobs", "watchdog", "chat-check"),
	}
}

func runWakeCommand(socket string, w waker, args []string, out io.Writer) error {
	if len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: frontdesk-service wake <session>  (then send your message with SendMessage)")
	}
	var buf bytes.Buffer
	if err := getAdmin(socket, "tasks", &buf); err != nil {
		return err
	}
	var tasks []taskView
	if err := json.Unmarshal(buf.Bytes(), &tasks); err != nil {
		return fmt.Errorf("read tasks: %w", err)
	}
	return w.wake(args[0], tasks, out)
}

func (w waker) wake(name string, tasks []taskView, out io.Writer) error {
	if isDesk(name) {
		return fmt.Errorf("%s is a desk: desks are never woken this way", name)
	}
	permanent, onDemand, err := watchdogSessions(w.watchdog)
	if err != nil {
		return fmt.Errorf("read the permanent sessions: %w", err)
	}
	if permanent[name] && !onDemand[name] {
		return fmt.Errorf("%s is a permanent session: the watchdog keeps it running", name)
	}
	if !onDemand[name] && !openTaskOf(name, tasks) {
		return fmt.Errorf("%s has no open task: only a worker of an open task is woken", name)
	}
	already, err := wakeSaved(context.Background(), w.chatCheck, name)
	if errors.Is(err, errNoSavedConversation) {
		return fmt.Errorf("%s %w", name, err)
	}
	if err != nil {
		return err
	}
	if already {
		_, _ = fmt.Fprintf(out, "%s is running: send your message with SendMessage\n", name)
	} else {
		_, _ = fmt.Fprintf(out, "woke %s: send your message with SendMessage now\n", name)
	}
	return nil
}

var errNoSavedConversation = errors.New("has no saved conversation to resume")

// wakeSaved resumes a saved conversation, or reports that the worker is already running.
func wakeSaved(ctx context.Context, chatCheck, name string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute) // chat-check needs at most about 3: a 2-minute resume, then a minute of checks
	defer cancel()
	cmd := exec.CommandContext(ctx, chatCheck, "wake", name) //nolint:gosec // The script path is fixed and the name comes from a task or is checked against the task list.
	msg, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return false, nil
	case errors.As(err, &exit) && exit.ExitCode() == 4:
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 3:
		return false, errors.New("the watchdog or chat-check is starting sessions: try again in a minute")
	case errors.As(err, &exit) && exit.ExitCode() == 5:
		return false, errors.New("the factory switch is off: no worker is woken")
	case errors.As(err, &exit) && exit.ExitCode() == 6:
		return false, errors.New("new sessions are held for memory (frontdesk-service mem-check): no worker is woken; try again later")
	case errors.As(err, &exit) && exit.ExitCode() == 2:
		return false, errNoSavedConversation
	}
	return false, fmt.Errorf("wake %s: %w: %s", name, err, trimTo(string(msg), 300))
}

func reviveWorker(ctx context.Context, socket, home string, task Task) (string, error) {
	_, err := wakeSaved(ctx, newWaker(home).chatCheck, task.Session)
	if err == nil {
		return "worker resumed", nil
	}
	if !errors.Is(err, errNoSavedConversation) {
		return "", err
	}
	//nolint:contextcheck // The start command owns its launch timeout.
	return restartWorkerFromNotes(socket, home, task, nil)
}

func restartWorkerFromNotes(socket, home string, task Task, stopOld func() error) (string, error) {
	brief := "brief-" + task.ID + ".md"
	for _, event := range task.Events {
		if name, ok := strings.CutPrefix(event.Text, workerStarted); ok {
			brief = filepath.Base(name)
			break
		}
	}
	recordedSession := ""
	if stopOld != nil {
		recordedSession = task.Session
	}
	if err := startWorker(socket, home, []string{task.ID, "-title", task.Title, "-brief", filepath.Join(home, "factory-notes", brief), "-restarted"}, io.Discard, recordedSession, stopOld); err != nil {
		return "", err
	}
	return "worker restarted from " + brief, nil
}

// openTaskOf: the session works for a task that is neither closed nor done.
func openTaskOf(name string, tasks []taskView) bool {
	for _, t := range tasks {
		if t.Session == name && t.Closed == "" && t.State != "done" && t.State != "cancelled" {
			return true
		}
	}
	return false
}
