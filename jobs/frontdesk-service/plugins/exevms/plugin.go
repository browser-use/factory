package exevms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

func Plugin() factory.Plugin {
	return factory.Plugin{Name: "plugins/exevms", Version: "1", Routes: []string{"GET /vm-facts/{name}"},
		Ticks: []string{"maintenance", "metrics"}, Commands: []string{"disk-clean", "job-tmp", "vm-archive", "vm-facts"}}
}

func (m *Maintainer) Tick(ctx context.Context, id string) {
	if id == "maintenance" {
		m.Run(ctx)
	}
}

const taskNotFound = "no task with that id"

func holdText(hold factory.TaskHold) string {
	switch hold.Kind {
	case factory.HoldOpenPRs:
		return fmt.Sprintf("%d open pull request(s)", hold.Count)
	case factory.HoldUnansweredCard:
		return "an unanswered card"
	case factory.HoldDeclaredWait:
		return "a declared wait until " + hold.Until
	case factory.HoldOpenIssue:
		return "an open issue, not resolved: " + hold.Text
	case factory.HoldNotFinished:
		return "not finished"
	case factory.HoldNoFinishTime:
		return "no finish time"
	case factory.HoldLaterEvent:
		return "event after the finish: " + hold.Text
	case factory.HoldNewWork:
		return "new work after the finish: " + hold.Text
	case factory.HoldLaterStage:
		return "back to " + hold.Stage + " after the finish"
	default:
		return "unknown hold: " + string(hold.Kind)
	}
}

func holdTexts(holds []factory.TaskHold) []string {
	text := make([]string, 0, len(holds))
	for _, hold := range holds {
		text = append(text, holdText(hold))
	}
	return text
}

func FactsHandler(host factory.Host, now func() time.Time) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		facts, err := host.TaskHistory(context.WithoutCancel(r.Context()), r.PathValue("name"), now())
		status := http.StatusOK
		var problem string
		if err != nil {
			status = http.StatusServiceUnavailable
			problem = err.Error()
		} else if !facts.Found {
			status = http.StatusNotFound
			problem = taskNotFound
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		if status != http.StatusOK {
			_ = enc.Encode(map[string]string{"error": problem})
			return
		}
		_ = enc.Encode(struct {
			Task          string     `json:"task"`
			Session       string     `json:"session"`
			Closed        bool       `json:"closed"`
			MergedPRs     int        `json:"merged_prs"`
			OpenIssues    int        `json:"open_issues"`
			IssuesVersion int64      `json:"issues_version"`
			FinishedAt    *time.Time `json:"finished_at"`
			Holds         []string   `json:"holds"`
		}{facts.Task, facts.Session, facts.Closed, facts.MergedPRs, facts.OpenIssues, facts.IssuesVersion, facts.FinishedAt, holdTexts(facts.Holds)})
	})
}

type commandWriter func([]byte) (int, error)

func (write commandWriter) Write(body []byte) (int, error) { return write(body) }

func stdout(emit func(factory.CommandOutput) (int, error)) commandWriter {
	return func(body []byte) (int, error) { return emit(factory.CommandOutput{Stdout: body}) }
}

func FactsCommand(args []string, emit func(factory.CommandOutput) (int, error), get func(string, io.Writer) error) error {
	if len(args) != 1 {
		return errors.New("usage: frontdesk-service vm-facts <task id or alias>")
	}
	return get("vm-facts/"+url.PathEscape(args[0]), stdout(emit))
}

func (m *Maintainer) Command(name string, args []string, emit func(factory.CommandOutput) (int, error)) error {
	out := stdout(emit)
	diagnostics := commandWriter(func(body []byte) (int, error) { return emit(factory.CommandOutput{Stderr: body}) })
	switch name {
	case "disk-clean":
		return m.runDiskCommand(args, out, diagnostics)
	case "job-tmp":
		return m.runJobsCommand(args, out, diagnostics)
	case "vm-archive":
		return m.runArchiveCommand(args, out, diagnostics)
	default:
		return errors.New("unknown maintenance command: " + name)
	}
}
