package slack

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	sharedtext "github.com/browser-use/factory/jobs/frontdesk-service/lib/text"
)

const (
	ID       = "plugins/slack"
	feedTick = "feed"
)

type Runtime struct {
	cfg  Config
	host factory.Host
}

func Plugin(cfg Config, host factory.Host) (factory.Plugin, Runtime) {
	cfg.Host = host
	return factory.Plugin{
		Name: ID, Version: "1",
		Routes: []string{"GET /slack/{method}", "GET /slack-log"},
		Ticks:  []string{feedTick}, Commands: []string{"slack", "slack-post", "slack-delete"},
	}, Runtime{cfg: cfg, host: host}
}

func (rt Runtime) ReadRoute() http.HandlerFunc {
	return ReadHandler(rt.cfg.NewReader())
}

func (rt Runtime) LogRoute(dir string) http.HandlerFunc {
	return rt.cfg.LogRoute(dir, rt.host.WorkerSessionNames)
}

func (c Config) LogRoute(dir string, sessions func(context.Context) map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		respond(w, http.StatusOK, c.LogPage(r, dir, sessions))
	}
}

type outputWriter func([]byte) (int, error)

func (emit outputWriter) Write(data []byte) (int, error) {
	return emit(slices.Clone(data))
}

func (rt Runtime) Command(name string, args []string, emit func(factory.CommandOutput) (int, error), read func(string, time.Duration, io.Writer) error) int {
	return RunCommand(emit, func(out, errs io.Writer) error {
		switch name {
		case "slack":
			return RunRead(args, out, read)
		case "slack-post":
			return rt.cfg.RunPost(args, out, errs, rt.host.ArtifactsHavePreviews)
		case "slack-delete":
			return rt.cfg.RunDelete(args, out, errs)
		default:
			return fmt.Errorf("unknown command %q", name)
		}
	})
}

func RunCommand(emit func(factory.CommandOutput) (int, error), run func(io.Writer, io.Writer) error) int {
	out := outputWriter(func(data []byte) (int, error) { return emit(factory.CommandOutput{Stdout: data}) })
	errs := outputWriter(func(data []byte) (int, error) { return emit(factory.CommandOutput{Stderr: data}) })
	if err := run(out, errs); err != nil {
		_, _ = fmt.Fprintln(errs, err)
		return 1
	}
	return 0
}

func (rt Runtime) Feed(options FeedOptions, alert factory.CheckedAlert) *Feed {
	options.Failed = func(ctx context.Context, lastOK string, err error) error {
		failure := alert
		failure.CheckArgs = []string{"fresh", lastOK, "300"}
		failure.Cause = sharedtext.FirstRunes(err.Error(), 240) + ". The next look, a minute later, starts from the same cursor, so no message is lost."
		return rt.host.RaiseCheckedAlert(ctx, failure)
	}
	return rt.cfg.NewFeed(options)
}

func (f *Feed) Run(ctx context.Context, id string) {
	if id == feedTick {
		f.Follow(ctx)
	}
}
