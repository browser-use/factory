package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/factory/wire"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/slack"
)

const slackStreamLimit = 64 << 20

func slackCommand(ctx context.Context, profile string) *exec.Cmd {
	if profile == slackDaemon {
		return newPluginWorkerCommand(ctx, slack.ID, slackDaemon)
	}
	return newPluginWorkerCommand(ctx, slack.ID, slackCLI)
}

func isSlackCommand(name string) bool {
	return slices.Contains(slackDescriptor(slackCLI).Commands, name)
}

func slackProcessEnabled(modes map[string]string) bool { return modes[slack.ID] == "process" }

func newSlackProcess(home string, cfg slack.Config, command func(context.Context) *exec.Cmd) *pluginSupervisor {
	cfg.Host = slackHost(home)
	return newPluginSupervisor(slackDescriptor(slackDaemon), slackInit(slackDaemon),
		slackDaemonHandler(cfg), command)
}

func slackDaemonHandler(cfg slack.Config) wire.Handler {
	return slackDaemonHandlerWithGrants(cfg, slackGrants(slackDaemon))
}

func slackDaemonHandlerWithGrants(cfg slack.Config, grants []wire.Operation) wire.Handler {
	reader, bot := cfg.NewReader().WithCancelableWait(), cfg.NewBotReader().WithCancelableWait()
	return func(ctx context.Context, op wire.Operation, raw json.RawMessage, _ wire.Emit) (any, wire.Code) {
		if !slices.Contains(grants, op) {
			return nil, wire.BadFrame
		}
		if isStateOp(op) {
			return serveSlackState(ctx, cfg.Host, op, raw)
		}
		read, code := wire.Decode[wire.SlackRead](raw)
		if code != "" {
			return nil, code
		}
		if op == wire.SlackBotReadOp {
			switch read.Method {
			case "users.conversations", "conversations.history", "conversations.replies":
				return streamSlackRead(ctx, bot, read)
			default:
				return nil, wire.BadFrame
			}
		}
		return streamSlackRead(ctx, reader, read)
	}
}

func streamSlackRead(ctx context.Context, reader *slack.Reader, read wire.SlackRead) (any, wire.Code) {
	data, err := reader.Call(ctx, read.Method, read.Params)
	if err != nil {
		return slackCoreResult(wire.Done{}, "read", err), ""
	}
	encoder := json.NewEncoder(slackStreamWriter(ctx))
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(data); err != nil {
		return nil, wire.Unavailable
	}
	return wire.SlackResult[wire.Done]{}, ""
}

func slackCoreResult[Value any](value Value, operation string, err error) wire.SlackResult[Value] {
	if err == nil {
		return wire.SlackResult[Value]{Value: value}
	}
	result := wire.SlackResult[Value]{ErrorKind: slack.ReadErrorKind(err)}
	var requestError *url.Error
	switch {
	case result.ErrorKind != "":
		result.Error = result.ErrorKind
	case errors.As(err, &requestError):
		result.Error = "slack " + operation + ": transport error"
	default:
		result.Error = "slack " + operation + ": failed"
	}
	return result
}

type slackLimitedWriter struct {
	io.Writer
	remaining int
}

func (out *slackLimitedWriter) Write(data []byte) (int, error) {
	if len(data) > out.remaining {
		return 0, wire.Overload
	}
	size, err := out.Writer.Write(data)
	out.remaining -= size
	return size, err
}

func collectSlackBatch(process *pluginSupervisor, ctx context.Context, at time.Time, floor float64, sent map[string]bool) (slack.Batch, func(context.Context) error, error) {
	peer, _ := process.current()
	if peer == nil || !process.enabled.Load() {
		return slack.Batch{}, nil, wire.Unavailable
	}
	var result wire.SlackResult[wire.Done]
	var out bytes.Buffer
	code := peer.SlackStream(ctx, wire.SlackCollectOp, wire.SlackCollect{At: at, Floor: floor, Sent: sent}, &result, &slackLimitedWriter{Writer: &out, remaining: slackStreamLimit})
	if code != "" {
		return slack.Batch{}, nil, code
	}
	if result.Error != "" {
		return slack.Batch{}, nil, errors.New(result.Error)
	}
	var batch slack.Batch
	if json.Unmarshal(out.Bytes(), &batch) != nil {
		return slack.Batch{}, nil, wire.BadFrame
	}
	confirm := func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, workerPingTimeout)
		defer cancel()
		if _, code := peer.Call(ctx, wire.PingOp, wire.Done{}, &wire.Done{}); code != "" {
			return code
		}
		return nil
	}
	return batch, confirm, nil
}

func slackProcessRoute(process *pluginSupervisor) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		peer, _ := process.current()
		if peer == nil || !process.enabled.Load() {
			slackRouteFailure(w, wire.Unavailable)
			return
		}
		request := wire.SlackRoute{Method: r.Method, Pattern: r.Pattern, Path: r.URL.EscapedPath(), RawQuery: r.URL.RawQuery, SlackMethod: r.PathValue("method")}
		if request.Pattern == "GET /slack-log" {
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			request.Sessions = (pluginHost{}).WorkerSessionNames(ctx)
			cancel()
		}
		started := false
		head := func(head wire.Response) wire.Code {
			if head.ContentType != "application/json" || (head.Status != http.StatusOK && head.Status != http.StatusForbidden && head.Status != http.StatusBadGateway) {
				return wire.BadFrame
			}
			w.Header().Set("Content-Type", head.ContentType)
			w.WriteHeader(head.Status)
			started = true
			return ""
		}
		var out io.Writer = w
		if request.Pattern == "GET /slack-log" {
			out = &slackLimitedWriter{Writer: w, remaining: slackStreamLimit}
		}
		if code := peer.SlackHTTP(r.Context(), request, head, out); code != "" {
			if started {
				panic(http.ErrAbortHandler)
			}
			slackRouteFailure(w, code)
		}
	}
}

func slackRouteFailure(w http.ResponseWriter, code wire.Code) {
	status := http.StatusServiceUnavailable
	if code == wire.Timeout {
		status = http.StatusGatewayTimeout
	}
	fail(w, status, "slack worker: "+string(code))
}

func slackCLIHandler(cfg slack.Config, home, name string, args []string) wire.Handler {
	var used atomic.Bool
	var op wire.Operation
	var invalid error
	var effect func(context.Context) any
	switch name {
	case "slack":
		op = wire.SlackCLIReadOp
		var path string
		path, invalid = slack.ReadPath(args)
		effect = func(ctx context.Context) any {
			socket := filepath.Join(home, ".local", "state", "front-desk", "admin.sock")
			return slackCoreResult(wire.Done{}, "CLI read", getAdminWithinContext(ctx, socket, path, 10*time.Minute, slackStreamWriter(ctx)))
		}
	case "slack-post":
		op = wire.SlackPostOp
		var post slack.PostRequest
		post, invalid = cfg.ParsePost(args, io.Discard)
		effect = func(ctx context.Context) any {
			value, err := cfg.PostBotRequest(ctx, post, (pluginHost{home: home}).ArtifactsHavePreviews)
			if cfg.SharedRefusal != nil && errors.Is(err, cfg.SharedRefusal) {
				return wire.SlackResult[string]{Error: cfg.SharedRefusal.Error()}
			}
			return slackCoreResult(value, "post", err)
		}
	case "slack-delete":
		op = wire.SlackDeleteOp
		var remove slack.DeleteRequest
		remove, invalid = slack.ParseDelete(args, io.Discard)
		effect = func(ctx context.Context) any {
			return slackCoreResult(wire.Done{}, "delete", cfg.Delete(ctx, cfg.BotAPI, remove.Channel, remove.TS))
		}
	}
	return func(ctx context.Context, requested wire.Operation, raw json.RawMessage, _ wire.Emit) (any, wire.Code) {
		if invalid != nil || effect == nil || requested != op {
			return nil, wire.BadFrame
		}
		if _, code := wire.Decode[wire.Done](raw); code != "" || !used.CompareAndSwap(false, true) {
			return nil, wire.BadFrame
		}
		return effect(ctx), ""
	}
}

func runSlackCLI(ctx context.Context, cfg slack.Config, home, name string, args []string, emit func(factory.CommandOutput) (int, error), command func(context.Context, string) *exec.Cmd) int {
	exit, code := slackCLIProcess(ctx, home, name, args, cfg, emit, command)
	if code != "" {
		_, _ = emit(factory.CommandOutput{Stderr: fmt.Appendf(nil, "slack worker: %s\n", code)})
		return 1
	}
	return exit
}

func slackCLIProcess(ctx context.Context, home, name string, args []string, cfg slack.Config, emit func(factory.CommandOutput) (int, error), command func(context.Context, string) *exec.Cmd) (int, wire.Code) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var ready atomic.Bool
	handler := slackCLIHandler(cfg, home, name, args)
	child, err := startPluginChild(ctx, command(ctx, slackCLI), func(ctx context.Context, op wire.Operation, raw json.RawMessage, emit wire.Emit) (any, wire.Code) {
		if !ready.Load() {
			return nil, wire.Unavailable
		}
		return handler(ctx, op, raw, emit)
	})
	if err != nil {
		return 1, wire.Unavailable
	}
	stop := sync.OnceFunc(child.stop)
	disarm := context.AfterFunc(ctx, stop)
	defer func() { disarm(); stop() }()
	initCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var descriptor wire.Ready
	if _, code := child.peer.Call(initCtx, wire.InitOp, slackInit(slackCLI), &descriptor); code != "" {
		return 1, code
	}
	if !compatibleWorker(slackDescriptor(slackCLI), descriptor) {
		return 1, wire.BadFrame
	}
	ready.Store(true)
	return child.peer.Command(ctx, wire.Command{Name: name, Argv: wire.EncodeArgv(args)}, emit)
}

func exitSlackCLI(home, name string, args []string) {
	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	disarm := context.AfterFunc(ctx, func() {
		time.Sleep(5 * time.Second)
		os.Exit(1)
	})
	exit := runSlackCLI(ctx, slackConfig, home, name, args, commandOutput(os.Stdout, os.Stderr), slackCommand)
	disarm()
	stop()
	os.Exit(exit)
}
