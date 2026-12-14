package github

import (
	"context"
	"log/slog"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

const webhookRoute = "POST /webhook/github"

const (
	CountTick = "request-count"
	SidesTick = "pr-sides"
)

func Plugin() factory.Plugin {
	return factory.Plugin{Name: "plugins/github", Version: "1", Routes: []string{webhookRoute}, Ticks: []string{CountTick, SidesTick}}
}

func (cfg SidesConfig) Tick(ctx context.Context, id string, gh any, host factory.Host) {
	switch id {
	case CountTick:
		followRequestCount(ctx, host)
	case SidesTick:
		cfg.Follow(ctx, gh, host)
	}
}

// followRequestCount keeps the existing reporting schedule; core owns the counters.
func followRequestCount(ctx context.Context, host factory.Host) {
	tick := time.NewTicker(10 * time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			reportRequests(ctx, host)
		}
	}
}

func reportRequests(ctx context.Context, host factory.Host) {
	report, err := host.GitHubRequestReport(ctx)
	if err == nil {
		slog.Info(report)
	}
}
