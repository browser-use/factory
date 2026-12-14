package slack

import (
	"context"
	"testing"
)

type appendCtxHost struct {
	testStateHost
	err  *error
	done *bool
}

func (h appendCtxHost) AppendState(ctx context.Context, n string, v any) error {
	*h.err, *h.done = ctx.Err(), true
	_, has := ctx.Deadline()
	if !has {
		*h.err = context.DeadlineExceeded // a record without its own deadline could hold a worker forever
	}
	return h.testStateHost.AppendState(ctx, n, v)
}

// A message that is out is recorded even when its caller is canceled after the post.
func TestRecordSentOutlivesTheCaller(t *testing.T) {
	var err error
	var done bool
	cfg := Config{Host: appendCtxHost{testStateHost{dir: t.TempDir()}, &err, &done}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cfg.RecordSent(ctx, Sent{Text: "hi"})
	if !done || err != nil {
		t.Fatalf("the sent record must be appended with a live, bounded context: appended=%v err=%v", done, err)
	}
}
