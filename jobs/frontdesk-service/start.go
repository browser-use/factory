package frontdesk

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func workerSettings(home string) string {
	return filepath.Join(home, "factory-live", "jobs", "worker-settings-no-work-access.json")
}

func workerConfigured(home string) bool {
	if _, err := exec.LookPath("claude"); err != nil {
		return false
	}
	if info, err := os.Stat(filepath.Join(home, "software-factory")); err != nil || !info.IsDir() {
		return false
	}
	info, err := os.Stat(workerSettings(home))
	return err == nil && info.Mode().IsRegular()
}

// The events start records on a task: the worker started, or its start failed.
const (
	workerStarted = "Worker started from "
	workerFailed  = "Worker failed to start: "
)

// runStartCommand is `frontdesk-service start <id> -title <t> -brief <file> [...]`: the one way a task's worker starts. It
// records the task with the worker's session first, then starts the worker from its brief, so no worker runs without its task
// and no task is made twice.
func runStartCommand(socket, home string, args []string, out io.Writer) error {
	return startWorker(socket, home, args, out, "", nil)
}

func startWorker(socket, home string, args []string, out io.Writer, recordedSession string, stopOld func() error) error {
	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	fs.SetOutput(out)
	var title, brief, asked, asker, area, about, issueLink, fork, model, skill string
	restarted := fs.Bool("restarted", false, "recover a worker whose saved conversation was lost")
	fs.StringVar(&title, "title", "", "short task title (required)")
	fs.StringVar(&brief, "brief", "", "the brief file the worker follows (required)")
	fs.StringVar(&asked, "asked", "", "when the asker asked, RFC 3339")
	fs.StringVar(&asker, "asker", "", "only to file on another person's desk: that desk's id; a desk's own call takes its id")
	fs.StringVar(&area, "area", "", "the area it works on")
	fs.StringVar(&about, "about", "", "one or two plain sentences saying what it is for")
	fs.StringVar(&issueLink, "issue-link", "", "the Factory issue it works on, m:<n> or f:<n>, linked as the task is recorded so the issue cycle starts no second worker")
	fs.StringVar(&fork, "fork", "", "start the worker as a fork of this named session, with its conversation so far")
	fs.StringVar(&model, "model", "", "the worker's model; empty for the default")
	fs.StringVar(&skill, "skill", "", "the skill the worker runs: its header sets the model and connectors (launch.go)")
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: frontdesk-service start <id> -title <t> -brief <file> [-asked t] [-asker id] [-area name] [-about text] [-issue-link m:<n>] [-fork session] [-model m | -skill name] [-restarted]")
	}
	id := args[0]
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if strings.TrimSpace(title) == "" || brief == "" {
		return errors.New("start needs -title and -brief")
	}
	abs, err := filepath.Abs(brief) // the worker runs in ~/software-factory, so a relative path would not reach it
	if err != nil {
		return err
	}
	brief = abs
	if fi, err := os.Stat(brief); err != nil || fi.IsDir() {
		return fmt.Errorf("brief %s: not a readable file", brief)
	}
	var resume []string
	if fork != "" {
		sid, err := sessionID(fork)
		if err != nil {
			return err
		}
		resume = []string{"--resume", sid, "--fork-session"}
	}
	if model != "" && skill != "" {
		return errors.New("start takes -model or -skill, not both")
	}
	if skill != "" { // a bad skill fails before the task is recorded; its settings wait for the asker the write records
		if _, err := readSkillHeader(filepath.Join(home, "factory-live", "skills", skill, "SKILL.md")); err != nil {
			return fmt.Errorf("skill %s: %w", skill, err)
		}
	}
	desk := "" // the calling desk
	if asker == "" {
		if desk, err = callerDesk(); err != nil {
			return err
		}
	}
	if err := sessionHold(); err != nil {
		return err
	}
	if stopOld != nil {
		if err := stopOld(); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	agents, err := readAgentsNow(ctx)
	if err != nil {
		return fmt.Errorf("list sessions: %w", err)
	}
	for _, a := range agents {
		if matchesWorker(a.Name, id, recordedSession) && workerAlive(a) {
			return fmt.Errorf("task %s already has a live worker, session %s", id, a.ID)
		}
	}
	// state running reopens a task of that id closed before, as an alert's investigation reuses its id
	body := map[string]any{"title": title, "session": id, "owner": id, "state": "running", "event": map[string]string{"text": workerStarted + filepath.Base(brief), "url": ""}}
	for k, v := range map[string]string{"asked": asked, "asker": asker, "area": area, "about": about, "issue_link": issueLink} {
		if v != "" {
			body[k] = v
		}
	}
	if asker == "" {
		// a task with no asker yet takes its parent's (issue-m-803-build: issue-m-803's), else this desk's; one that has one keeps it
		body["desk"] = desk
	}
	raw, _ := json.Marshal(body) //nolint:errchkjson // Only strings and a nested string map are assigned.
	if err := postAdmin(socket, "tasks/"+id, raw); err != nil {
		return fmt.Errorf("record the task: %w", err)
	}
	launch, err := workerLaunch(home, model, skill)
	if err != nil {
		return startFailed(socket, id, *restarted, err, "")
	}
	cmd := exec.CommandContext(ctx, "claude", workerArgs(id, brief, launch, resume, *restarted)...) //nolint:gosec // Session and brief arguments come from operator start command arguments.
	cmd.Dir = filepath.Join(home, "software-factory")
	if msg, err := cmd.CombinedOutput(); err != nil {
		return startFailed(socket, id, *restarted, err, string(msg))
	}
	_, _ = fmt.Fprintf(out, "started %s\n", id)
	return nil
}

// workerLaunch is the worker's model and settings flags.
func workerLaunch(home, model, skill string) ([]string, error) {
	settings := workerSettings(home)
	switch {
	case model != "":
		return []string{"--model", model, "--settings", settings}, nil
	case skill != "":
		return launchArgs(home, skill, settings, "")
	}
	return []string{"--settings", settings}, nil
}

// startFailed records on the task that its worker failed to start (a restart records nothing) and returns the error; output
// is the worker command's, when it printed any.
func startFailed(socket, id string, restarted bool, err error, output string) error {
	err = fmt.Errorf("start the worker: %w", err)
	if output != "" {
		err = fmt.Errorf("%w: %s", err, trimTo(output, 300))
	}
	if restarted {
		return err
	}
	note, _ := json.Marshal(map[string]any{"event": map[string]string{"text": workerFailed + trimTo(strings.TrimPrefix(err.Error(), "start the worker: "), 200), "url": ""}}) //nolint:errchkjson // Nested string map only.
	if nerr := postAdmin(socket, "tasks/"+id, note); nerr != nil {
		return fmt.Errorf("%w; and the task could not record it: %w", err, nerr)
	}
	return err
}

// callerDesk is the desk id of the desk session running this command, found by Claude Code's session id; "" for any other
// caller (a worker, a job, a shell). A failed session list is an error, so a desk's task is never recorded as nobody's.
func callerDesk() (string, error) {
	sid := os.Getenv("CLAUDE_CODE_SESSION_ID")
	if sid == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	agents, err := readAgentsNow(ctx)
	if err != nil {
		return "", fmt.Errorf("find the calling desk (or pass -asker): %w", err)
	}
	for _, a := range agents {
		if a.SessionID == sid {
			if id, ok := deskOfSession(a.Name); ok {
				return id, nil
			}
			return "", nil
		}
	}
	return "", nil
}

// workerOf: the session is the task's worker, under the name start gives it or a later name resume.go nextName gives it.
func workerOf(name, id string) bool {
	n, ok := strings.CutPrefix(name, id+"-")
	_, err := strconv.Atoi(n)
	return name == id || ok && err == nil
}

func matchesWorker(name, id, recordedSession string) bool {
	return recordedSession != "" && name == recordedSession || workerOf(name, id)
}

// forkFirst opens a fork's prompt. A fork inherits its source's session-only scheduled jobs (Claude Code has no flag to start
// one without them), and a copy of a coordinator's tick could merge PRs or spend approvals twice, so it deletes them first. Durable
// jobs are shared by every session in the folder, not copied, so it keeps those.
const forkFirst = "Before anything else, run CronList and CronDelete every job it marks [session-only]: they are copies inherited from the session you were forked from, not yours. Leave any other job alone: it is shared by every session in this folder. "

// workerArgs is the worker's claude command line; launch is its model and settings flags; resume, when set, makes it a fork
// of another session. A fork has its own session id and saves none of the resume flags, so a later resume (chat-check) brings back the fork itself.
func workerArgs(id, brief string, launch, resume []string, restarted bool) []string {
	prompt := "Read " + brief + " and do exactly what it says."
	if len(resume) > 0 {
		prompt = forkFirst + prompt
	}
	if restarted {
		prompt = fmt.Sprintf("Restarted from your brief because your earlier session was lost (no saved conversation to resume). Before redoing anything, read ~/factory-notes/%[1]s/notes.md if it exists and check the task's events, open PRs and cards (`~/.local/bin/frontdesk-service task %[1]s`), then carry on from where it stopped. ", id) + prompt
	}
	args := append([]string{"--bg", "-n", id}, resume...)
	args = append(args, launch...)
	return append(args, "--permission-mode", "bypassPermissions", prompt)
}

// sessionID is the id of the named session as `claude agents` lists it: the live one, else the newest.
func sessionID(name string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	agents, err := readAgentsNow(ctx)
	if err != nil {
		return "", fmt.Errorf("list sessions: %w", err)
	}
	return pickSession(agents, name, processAlive)
}

func pickSession(agents []agent, name string, alive func(int) bool) (string, error) {
	best, live, at := "", false, int64(0)
	for _, a := range agents {
		if a.Name != name || a.SessionID == "" {
			continue
		}
		if l := a.PID > 0 && alive(a.PID); best == "" || l && !live || l == live && a.StartedAt > at {
			best, live, at = a.SessionID, l, a.StartedAt
		}
	}
	if best == "" {
		return "", fmt.Errorf("no session named %q to fork", name)
	}
	return best, nil
}
