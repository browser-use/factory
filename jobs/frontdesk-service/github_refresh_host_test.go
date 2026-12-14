package frontdesk

import (
	"context"
	"testing"
)

func TestGitHubRefreshCheckoutHost(t *testing.T) {
	calls := 0
	host := pluginHost{githubRefresh: func() { calls++ }}
	if err := host.GitHubRefreshCheckout(context.Background()); err != nil || calls != 1 {
		t.Fatalf("refresh: calls=%d, err=%v", calls, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := host.GitHubRefreshCheckout(ctx); err != context.Canceled || calls != 1 {
		t.Fatalf("cancelled refresh: calls=%d, err=%v", calls, err)
	}
	if err := (pluginHost{}).GitHubRefreshCheckout(context.Background()); err == nil {
		t.Fatal("unconfigured refresh succeeded")
	}
}
