package alerts

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/internal/hexid"
	"github.com/browser-use/factory/jobs/frontdesk-service/lib/jsonl"

	"github.com/browser-use/factory/jobs/frontdesk-service/internal/alertchoice"
)

func Views(all []Alert) []alertchoice.View {
	view := make([]alertchoice.View, len(all))
	for index, alert := range all {
		view[index] = alertchoice.View{Key: alert.Key, ClearedAt: alert.ClearedAt}
	}
	return view
}

func (policy Policy) RaiseOnceClosed(ctx context.Context, path, key, source, title, cause, link string) bool {
	choose := alertchoice.QuietOnceClosed(key)
	return policy.RaiseChosen(ctx, path, source, func(all []Alert) string { return choose(Views(all)) }, title, cause, link)
}

func (policy Policy) RaiseChosen(ctx context.Context, path, source string, choose func([]Alert) string, title, cause, link string) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	key := ""
	err := With(ctx, path, func(all []Alert, _ func(Alert) error) error {
		key = choose(all)
		return nil
	})
	if err == nil && key != "" {
		err = policy.RunCommand(ctx, path, []string{"raise", "--key", key, "--source", source, "--title", title, "--cause", cause, "--link", link, "--review"}, io.Discard)
	}
	if err != nil {
		slog.Error(fmt.Sprintf("%s: alert: %v", strings.ToLower(source), err))
	}
	return err == nil
}

// runAlertCommand is `frontdesk-service alert raise --key k --title t --source s --cause c (--link Label=URL ... | --log f)
// (--check c | --review) [--brief f] [--task id]`, a review's `alert close|note`, an investigation's `alert result|fold`, or
// `alert list` to read them: it writes a critical alert for Factory > Front desk in the alerts table of tasks.db (path), and
// never pushes or messages. An alert says what failed (title), why and what the factory is doing about it (cause), and where to look:
// at least one https link, or the end of a local log file for a job with no page. Raising a key that is open, or dismissed and
// not cleared, updates that alert's cause, links and log when they changed (a dismissed one stays dismissed).
//
// ErrEpisodeClosed refuses a release watcher alert that would join an episode with no open alert left or with its finding.
var ErrEpisodeClosed = errors.New("that episode is closed: raise with a new task and brief")

const alertCommandUsage = `usage: frontdesk-service alert raise --key <key> --title "<what failed, where>" --source "<who>"
         --cause "<why, and what the factory is doing about it>" (--link "<Label>=https://..." ... | --log <file>)
         (--check "<command: exit 0 over, 1 still true>" | --review) [--brief <file>] [--task <id>] [--issue m:<n>]
       frontdesk-service alert close|note --id <id> --reason "<what you checked>" (a review session's answer)
       frontdesk-service alert result --task <id> --text "<one line>" [--over] [--false] (an investigation's finding; --over closes its alerts with no check,
         --false says they were a false alarm or our own activity)
       frontdesk-service alert fold --id <alert> --task <id> (it has the same cause as that investigation)
       frontdesk-service alert list [--investigation <task>] (the open alerts, or those of one investigation)`

func (policy Policy) RunCommand(ctx context.Context, path string, args []string, out io.Writer) error {
	if len(args) > 0 && args[0] == "clear" {
		return errors.New("alerts close only when verified: there is no clear. Raise with --check and it closes when the check passes, or with --review and a review session decides")
	}
	if len(args) > 0 && (args[0] == "close" || args[0] == "note") {
		fs := flag.NewFlagSet("alert "+args[0], flag.ContinueOnError)
		fs.SetOutput(out)
		id, reason := fs.String("id", "", ""), fs.String("reason", "", "")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return runAlertWrittenVerdict(ctx, path, args[0], *id, *reason, time.Now().In(ist).Truncate(time.Second))
	}
	if len(args) > 0 && args[0] == "list" {
		fs := flag.NewFlagSet("alert list", flag.ContinueOnError)
		fs.SetOutput(out)
		task := fs.String("investigation", "", "")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return listAlerts(ctx, path, *task, out)
	}
	if len(args) > 0 && (args[0] == "result" || args[0] == "fold") {
		fs := flag.NewFlagSet("alert "+args[0], flag.ContinueOnError)
		fs.SetOutput(out)
		task, text, id := fs.String("task", "", ""), fs.String("text", "", ""), fs.String("id", "", "")
		over, falseAlarm := fs.Bool("over", false, ""), fs.Bool("false", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if args[0] == "result" && policy.BeforeResult != nil {
			if err := policy.BeforeResult(ctx, *task); err != nil {
				return err
			}
		}
		if args[0] == "result" {
			return Result(ctx, path, *task, *text, *over, *falseAlarm, time.Now().In(ist).Truncate(time.Second))
		}
		return Fold(ctx, path, *id, *task)
	}
	if len(args) == 0 || args[0] != "raise" {
		return errors.New(alertCommandUsage)
	}
	fs := flag.NewFlagSet("alert "+args[0], flag.ContinueOnError)
	fs.SetOutput(out)
	key, title, source, cause, logFile := fs.String("key", "", ""), fs.String("title", "", ""), fs.String("source", "", ""),
		fs.String("cause", "", ""), fs.String("log", "", "")
	severity := fs.String("severity", "critical", "")
	check, review := fs.String("check", "", ""), fs.Bool("review", false, "")
	brief, task, issue := fs.String("brief", "", ""), fs.String("task", "", ""), fs.String("issue", "", "")
	var links []Link
	fs.Func("link", "", func(v string) error {
		label, u, _ := strings.Cut(v, "=")
		if err := validateLink(label, u); err != nil {
			return err
		}
		links = append(links, Link{Label: label, URL: u})
		return nil
	})
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 || *key == "" || *title == "" || *source == "" || *cause == "" || *severity != "critical" {
		return errors.New(alertCommandUsage)
	}
	if *issue != "" && !issueID.MatchString(*issue) {
		return errors.New("--issue must be m:<n> or f:<n>")
	}
	if (*check == "") == !*review {
		return errors.New("an alert needs one way to close: --check \"<command: exit 0 over, 1 still true>\", or --review when only judgment can tell")
	}
	var logTail string
	if *logFile != "" {
		raw, err := os.ReadFile(*logFile)
		if err != nil {
			return err
		}
		logTail = lastLines(string(raw), 30)
	}
	if len(links) == 0 && logTail == "" {
		return errors.New("an alert needs a --link or a non-empty --log: say where to look")
	}
	_, said, err := policy.raise(ctx, path, Alert{Key: *key, Severity: *severity, Title: *title, Source: *source,
		Cause: *cause, Links: links, Log: logTail, Check: *check, Review: *review, Brief: *brief, Task: *task, Issue: *issue})
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, said)
	return nil
}

var issueID = regexp.MustCompile(`^[mf]:[0-9]+$`)

func validateLink(label, address string) error {
	if parsed, err := url.Parse(address); label == "" || err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return errors.New(`--link must be "<Label>=https://..."`)
	}
	return nil
}

func (policy Policy) RaiseInvestigation(ctx context.Context, path, source, check string, alert factory.InvestigationAlert) (factory.AlertDisposition, error) {
	links := make([]Link, 0, len(alert.Links))
	for _, link := range alert.Links {
		if err := validateLink(link.Label, link.URL); err != nil {
			return "", fmt.Errorf("invalid value %q for flag -link: %w", link.Label+"="+link.URL, err)
		}
		links = append(links, Link{Label: link.Label, URL: link.URL})
	}
	if alert.Key == "" || alert.Title == "" || source == "" || alert.Cause == "" {
		return "", errors.New(alertCommandUsage)
	}
	if len(links) == 0 {
		return "", errors.New("an alert needs a --link or a non-empty --log: say where to look")
	}
	disposition, _, err := policy.raise(ctx, path, Alert{Key: alert.Key, Severity: "critical", Title: alert.Title, Source: source,
		Cause: alert.Cause, Links: links, Check: check, Review: check == "", Brief: alert.BriefPath, Task: alert.Task})
	if errors.Is(err, ErrEpisodeClosed) {
		return factory.InvestigationEnded, nil
	}
	return disposition, err
}

func (policy Policy) raise(ctx context.Context, path string, request Alert) (factory.AlertDisposition, string, error) {
	disposition := factory.AlertAccepted
	said := ""
	err := With(ctx, path, func(all []Alert, save func(Alert) error) error {
		now := time.Now().In(ist).Truncate(time.Second) // once it holds the write lock
		// a release watcher alert joins an episode (a task it already has alerts of) only while the episode has an open alert and its
		// investigation no finding; raising the same open alert again is always taken. Decided in the transaction, so a finding written
		// meanwhile can't be inherited.
		if request.Source == policy.ReleaseSource && request.Task != "" &&
			!slices.ContainsFunc(all, func(o Alert) bool { return o.Key == request.Key && o.Task == request.Task && o.ClearedAt == nil }) &&
			slices.ContainsFunc(all, func(o Alert) bool { return o.Task == request.Task }) &&
			(!slices.ContainsFunc(all, func(o Alert) bool { return o.Task == request.Task && o.ClearedAt == nil }) ||
				slices.ContainsFunc(all, func(o Alert) bool {
					return (o.Investigation == request.Task || o.Task == request.Task) && o.Result != ""
				})) { // folded into another investigation counts too
			return ErrEpisodeClosed
		}
		a := Alert{ID: hexid.Random(), Key: request.Key, Severity: request.Severity, RaisedAt: now}
		isNew := true
		for _, old := range all {
			if old.Key != request.Key {
				continue
			}
			switch {
			case old.ClearedAt == nil:
				a, isNew = old, false // still open, or dismissed and not cleared: the same alert, with the latest cause, links and log
			case old.ClosedBy != "" && old.Check != "" && !old.CheckPassed: // sources raise on every pass while their line is crossed
				disposition = factory.AlertSuppressed
				said = "closed by " + old.ClosedBy + ": stays closed until its check passes"
				return nil
			case old.ClosedBy != "" && old.Check == "" && now.Sub(*cmp.Or(old.RaisedAgain, old.ClearedAt)) < GroupWindow:
				disposition = factory.AlertSuppressed
				// with no check to say it is over, it stays closed while its source keeps raising it; a gap of an hour makes it new
				old.RaisedAgain = &now
				said = "closed by " + old.ClosedBy + ": stays closed while it is raised again within the hour"
				return save(old)
			}
		}
		before := jsonl.Marshal(a)
		a.Title, a.Source, a.Cause, a.Links, a.Log, a.URL = request.Title, request.Source, request.Cause, request.Links, request.Log, ""
		a.Check, a.Review = request.Check, request.Review
		if request.Brief != "" {
			a.Brief = request.Brief
		}
		if request.Task != "" && request.Task != a.Task && !isNew { // still open from an earlier episode: this raise is a new investigation's
			a.Task, a.Brief, a.Issue, a.RaisedAt = request.Task, request.Brief, request.Issue, now
			a.Group, a.Investigation, a.Result, a.StartError, a.Covered = "", "", "", "", false
			policy.joinAlertGroup(slices.DeleteFunc(slices.Clone(all), func(o Alert) bool { return o.ID == a.ID }), &a, now)
			if a.Group == a.ID {
				a.Group = a.ID + "-" + now.Format("150405") // its old group may still hold other alerts
			}
		}
		if request.Task != "" {
			a.Task = request.Task
		}
		if request.Issue != "" {
			a.Issue = request.Issue
		}
		if isNew {
			policy.joinAlertGroup(all, &a, now)
		}
		if !bytes.Equal(before, jsonl.Marshal(a)) {
			a.Passes = 0 // raised again with news: it is still true
		}
		if len(request.Links) > 0 {
			a.URL = request.Links[0].URL
		}
		if bytes.Equal(before, jsonl.Marshal(a)) {
			said = "already open"
			return nil
		}
		said = a.ID
		return save(a)
	})
	return disposition, said, err
}

// listAlerts prints the open alerts, or only those of one investigation, for a worker.
func listAlerts(ctx context.Context, path, task string, out io.Writer) error {
	all, err := Latest(ctx, path)
	if err != nil {
		return err
	}
	for _, a := range Open(all) {
		if task != "" && a.Investigation != task {
			continue
		}
		line := "Alert " + a.ID + ": " + a.Title
		if a.Investigation != "" {
			line += " (investigation " + a.Investigation + ")"
		}
		_, _ = fmt.Fprintln(out, line+"\n  "+strings.ReplaceAll(alertDetails(a), "\n", "\n  "))
	}
	return nil
}

// lastLines is the last n lines of s, without the trailing newline.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}
