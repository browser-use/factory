package alerts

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
	"regexp"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/internal/proc"
	"github.com/browser-use/factory/jobs/frontdesk-service/lib/text"
)

// BriefWriter is `frontdesk-service alert-brief --job <job> --sites <sites> --event failing|stale [--since <IST time>]
// [--result <text>]`, or `--job <job> --recovered`. For a failing or stale scheduled check it writes the investigation's brief
// from a configured template and prints the flags to add to `alert raise`: `--task <name> --brief <file>`, or only
// `--task <name>` while an agent of that name runs or its marker is younger than a day,
// so the alert joins that investigation. Raising starts it (Checker.Investigate). With --recovered it writes
// <marker>.recovered for the running worker to read, removes the marker so a later failure gets a new investigation, and
// prints "noted", or "none" when no worker runs.
type BriefWriter struct {
	Workers, Briefs, Template, AgentProgram string
}

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

func (s *BriefWriter) running(ctx context.Context, name string) bool {
	out, err := exec.CommandContext(ctx, s.AgentProgram, "agents", "--json").Output() //nolint:gosec // The agent executable comes from operator configuration.
	var agents []proc.Agent
	if err != nil || json.Unmarshal(out, &agents) != nil {
		return false
	}
	for _, a := range agents {
		if a.Name == name && a.PID > 0 && proc.Alive(a.PID) {
			return true
		}
	}
	return false
}

func (s *BriefWriter) Run(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("alert-brief", flag.ContinueOnError)
	fs.SetOutput(out)
	job, sites, event, since, result := fs.String("job", "", ""), fs.String("sites", "", ""), fs.String("event", "failing", ""), fs.String("since", "", ""), fs.String("result", "", "")
	recovered := fs.Bool("recovered", false, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *job == "" {
		return errors.New("usage: frontdesk-service alert-brief --job <job> --sites <sites> --event failing|stale [--since <IST time>] [--result <text>] | --job <job> --recovered")
	}
	name := "alert-" + strings.Trim(nonAlnum.ReplaceAllString(strings.ToLower(*job), "-"), "-")
	marker := filepath.Join(s.Workers, name)
	if err := os.MkdirAll(s.Workers, 0o700); err != nil {
		return err
	}
	if *recovered {
		if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if !s.running(context.Background(), name) {
			_, _ = fmt.Fprintln(out, "none")
			return nil
		}
		if err := os.WriteFile(marker+".recovered", []byte(time.Now().Format("2006-01-02 15:04")+" the check recovered\n"), 0o644); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(out, "noted")
		return nil
	}
	if fi, err := os.Stat(marker); s.running(context.Background(), name) || err == nil && time.Since(fi.ModTime()) < 24*time.Hour {
		_, _ = fmt.Fprintln(out, "--task", name)
		return nil
	}
	tmpl, err := os.ReadFile(s.Template)
	if err != nil {
		return err
	}
	or := func(v, def string) string {
		if v == "" {
			return def
		}
		return v
	}
	text := strings.NewReplacer("{job}", *job, "{sites}", or(*sites, "all sites"), "{event}", *event, "{since}", or(*since, "now"),
		"{result}", text.FirstRunes(*result, 1500), "{task}", name).Replace(string(tmpl))
	brief := filepath.Join(s.Briefs, "brief-"+name+".md")
	if err := os.MkdirAll(s.Briefs, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(brief, []byte(text), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(marker, []byte(brief+"\n"), 0o644); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, "--task", name, "--brief", brief)
	return nil
}
