package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory/wire"
)

func TestSlackStateWire(t *testing.T) {
	home := t.TempDir()
	h := slackHost(home)
	cfg := slackConfig
	cfg.Host = h
	var coreFrames, workerFrames bytes.Buffer
	a, b := wire.Loopback()
	core := wire.NewPeer(slackFrameRecorder{a, &coreFrames}, wire.Core, slackDaemonHandler(cfg))
	worker := wire.NewPeer(slackFrameRecorder{b, &workerFrames}, wire.Worker, nil)
	defer func() { core.Close(); worker.Close(); core.Wait(); worker.Wait() }()
	remote := slackStateWorkerHost{peer: func() *wire.Peer { return worker }}
	ctx := t.Context()
	if _, err := remote.ReadState(ctx, "cursor"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	if err := remote.WriteState(ctx, "cursor", []byte("123")); err != nil {
		t.Fatal(err)
	}
	if got, err := remote.ReadState(ctx, "cursor"); err != nil || string(got) != "123" {
		t.Fatalf("read: %q %v", got, err)
	}
	large := bytes.Repeat([]byte("z"), 256<<10)
	if err := os.WriteFile(filepath.Join(h.stateDir, "sent.jsonl"), large, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := remote.ReadState(ctx, "sent.jsonl"); err != nil || !bytes.Equal(got, large) {
		t.Fatalf("chunked read: %d bytes, %v", len(got), err)
	}
	if err := remote.AppendState(ctx, "inbox.jsonl", map[string]string{"x": "y"}); err != nil {
		t.Fatal(err)
	}
	if got, err := remote.ReadStateTail(ctx, "inbox.jsonl", 20); err != nil || string(got) != "{\"x\":\"y\"}\n" {
		t.Fatalf("tail: %q %v", got, err)
	}
	if err := os.MkdirAll(filepath.Join(h.jobsDir, "abcdef01"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.jobsDir, "abcdef01", "state.json"), []byte(`{"name":"worker"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := remote.SessionName(ctx, "abcdef01"); err != nil || got != "worker" {
		t.Fatalf("session: %q %v", got, err)
	}
	if err := remote.RemoveState(ctx, "cursor"); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.ReadState(ctx, "../secret"); err == nil {
		t.Fatal("invalid name accepted")
	}
	if strings.Contains(coreFrames.String(), home) || strings.Contains(workerFrames.String(), home) {
		t.Fatal("host path in protocol")
	}
}

type slackFrameRecorder struct {
	io.ReadWriteCloser
	frames *bytes.Buffer
}

func (r slackFrameRecorder) Write(p []byte) (int, error) {
	r.frames.Write(p)
	return r.ReadWriteCloser.Write(p)
}
func TestSlackStateGrant(t *testing.T) {
	cfg := slackConfig
	cfg.Host = slackHost(t.TempDir())
	handler := slackDaemonHandlerWithGrants(cfg, nil)
	raw, err := json.Marshal(wire.StateRequest{Name: "cursor"})
	if err != nil {
		t.Fatal(err)
	}
	if _, code := handler(context.Background(), wire.ReadStateOp, raw, nil); code != wire.BadFrame {
		t.Fatalf("ungranted state op: %s", code)
	}
}
