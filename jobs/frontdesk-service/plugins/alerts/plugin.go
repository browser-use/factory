package alerts

import (
	"context"
	"fmt"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

const (
	ShellTick   = "shell"
	CheckTick   = "check"
	listRoute   = "GET /alerts"
	actionRoute = "POST /alerts/{id}/{action}"
)

func Plugin() factory.Plugin {
	return factory.Plugin{
		Name: "plugins/alerts", Version: "1",
		Commands: []string{"alert", "alert-check", "alert-brief"},
		Routes:   []string{listRoute, actionRoute},
		Ticks:    []string{ShellTick, CheckTick},
	}
}

type CommandConfig struct {
	Path   string
	Policy Policy
	Check  CheckConfig
	Brief  BriefWriter
}

type commandWriter func(factory.CommandOutput) (int, error)

func (emit commandWriter) Write(body []byte) (int, error) {
	return emit(factory.CommandOutput{Stdout: body})
}

func (cfg CommandConfig) Command(name string, args []string, emit func(factory.CommandOutput) (int, error)) int {
	ctx := context.Background()
	out := commandWriter(emit)
	var err error
	switch name {
	case "alert":
		err = cfg.Policy.RunCommand(ctx, cfg.Path, args, out)
	case "alert-check":
		over, err := cfg.Check.Run(ctx, args, time.Now())
		if err != nil {
			_, _ = emit(factory.CommandOutput{Stderr: fmt.Appendln(nil, err)})
			return 2
		}
		if !over {
			return 1
		}
	case "alert-brief":
		err = cfg.Brief.Run(args, out)
	}
	if err != nil {
		_, _ = emit(factory.CommandOutput{Stderr: fmt.Appendln(nil, err)})
		return 1
	}
	return 0
}

type Background struct {
	Shell   *ShellWatch
	Checker *Checker
}

func (background Background) Tick(ctx context.Context, id string) {
	switch id {
	case ShellTick:
		background.Shell.Run(ctx)
	case CheckTick:
		background.Checker.Run(ctx)
	}
}
