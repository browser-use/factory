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
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/factory/wire"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/slack"
)

const (
	slackDaemon = "daemon"
	slackCLI    = "cli"
)

func slackDescriptor(profile string) factory.Plugin {
	descriptor, _ := slack.Plugin(slack.Config{}, nil)
	if profile == slackCLI {
		descriptor.Ticks, descriptor.Routes = nil, nil
	} else {
		descriptor.Commands = nil
	}
	return descriptor
}

func slackGrants(profile string) []wire.Operation {
	if profile == slackCLI {
		return []wire.Operation{wire.SlackCLIReadOp, wire.SlackPostOp, wire.SlackDeleteOp}
	}
	return []wire.Operation{wire.SlackReaderCallOp, wire.SlackBotReadOp, wire.ReadStateOp, wire.ReadStateTailOp, wire.WriteStateOp, wire.AppendStateOp, wire.RemoveStateOp, wire.SessionNameOp}
}

func slackInit(profile string) wire.SlackInit {
	return wire.SlackInit{Init: wire.Init{Version: wire.Version, Plugin: slack.ID, Profile: profile, Grants: slackGrants(profile)}}
}

func serveSlackWorker(pipes io.ReadWriteCloser, profile string) *wire.Peer {
	var peer *wire.Peer
	ready := make(chan struct{})
	peer = wire.NewPeer(pipes, wire.Worker, slackWorkerHandler(profile, func() *wire.Peer {
		<-ready
		return peer
	}))
	close(ready)
	return peer
}

func slackWorkerHandler(profile string, peer func() *wire.Peer) wire.Handler {
	var initialized atomic.Bool
	var initMu, feedMu sync.Mutex
	var collector *slack.Feed
	var logRoute func(map[string]string) http.HandlerFunc
	cfg := slack.Config{
		Host:      slackStateWorkerHost{peer: peer},
		Workspace: slackConfig.Workspace, BotUser: slackConfig.BotUser, BotID: slackConfig.BotID,
		ReaderUser: slackConfig.ReaderUser, AlwaysChannels: slackConfig.AlwaysChannels, Location: slackConfig.Location,
		LogAccount: slackConfig.LogAccount, LogName: slackConfig.LogName, ValidTimestamp: slackConfig.ValidTimestamp,
	}
	return func(ctx context.Context, op wire.Operation, raw json.RawMessage, emit wire.Emit) (any, wire.Code) {
		if op == wire.InitOp {
			initMu.Lock()
			defer initMu.Unlock()
			init, code := wire.Decode[wire.SlackInit](raw)
			if code != "" || initialized.Load() || init.Version != wire.Version || init.Plugin != slack.ID || init.Profile != profile ||
				!slices.Equal(init.Grants, slackGrants(profile)) || !validSlackInit(init) {
				return nil, wire.BadFrame
			}
			if profile == slackDaemon {
				collector = cfg.NewFeed(slack.FeedOptions{})
				logRoute = func(sessions map[string]string) http.HandlerFunc {
					return cfg.LogRoute("", func(context.Context) map[string]string { return sessions })
				}
			}
			initialized.Store(true)
			return wire.Ready{Version: wire.Version, Descriptor: slackDescriptor(profile)}, ""
		}
		if !initialized.Load() {
			return nil, wire.Unavailable
		}
		if op == wire.PingOp {
			return wire.Decode[wire.Done](raw)
		}
		if profile == slackCLI && op == wire.CommandOp {
			return slackWorkerCLI(ctx, peer(), cfg, raw)
		}
		if profile != slackDaemon {
			return nil, wire.BadFrame
		}
		host := slackWorkerReads{peer: peer()}
		switch op {
		case wire.SlackCollectOp:
			request, code := wire.Decode[wire.SlackCollect](raw)
			if code != "" || request.At.IsZero() || request.Sent == nil {
				return nil, wire.BadFrame
			}
			if !feedMu.TryLock() {
				return nil, wire.Overload
			}
			defer feedMu.Unlock()
			batch, err := collector.CollectWith(ctx, request.At, request.Floor, request.Sent, host.read(wire.SlackReaderCallOp), host.read(wire.SlackBotReadOp))
			if host.fault != "" {
				return nil, host.fault
			}
			if err == nil && json.NewEncoder(slackStreamWriter(ctx)).Encode(batch) != nil {
				return nil, wire.Unavailable
			}
			result := wire.SlackResult[wire.Done]{}
			if err != nil {
				result.Error = err.Error()
			}
			return result, ""
		case wire.SlackRouteOp:
			return slackWorkerRoute(ctx, raw, &host, logRoute, emit)
		default:
			return nil, wire.BadFrame
		}
	}
}

func validSlackInit(init wire.SlackInit) bool {
	switch init.Profile {
	case slackDaemon:
		return true
	case slackCLI:
		return true
	default:
		return false
	}
}

type slackWorkerReads struct {
	peer  *wire.Peer
	fault wire.Code
}

func (host *slackWorkerReads) read(op wire.Operation) slack.ReadCall {
	return func(ctx context.Context, method string, params url.Values) (map[string]any, error) {
		if host.fault != "" {
			return nil, host.fault
		}
		var result wire.SlackResult[wire.Done]
		var out bytes.Buffer
		host.fault = host.peer.SlackStream(ctx, op, wire.SlackRead{Method: method, Params: params}, &result, &out)
		if host.fault != "" {
			return nil, host.fault
		}
		if result.Error != "" {
			return nil, slack.RestoreReadError(method, result.Error, result.ErrorKind)
		}
		var data map[string]any
		if json.Unmarshal(out.Bytes(), &data) != nil {
			host.fault = wire.BadFrame
			return nil, host.fault
		}
		return data, nil
	}
}

type slackOutputWriter func([]byte) (int, error)

func (write slackOutputWriter) Write(data []byte) (int, error) { return write(data) }

func slackStreamWriter(ctx context.Context) io.Writer {
	return slackOutputWriter(func(data []byte) (int, error) { return wire.SlackOutput(ctx, data) })
}

type slackRouteWriter struct {
	io.Writer
	header http.Header
	emit   wire.Emit
	err    error
}

func (out *slackRouteWriter) Header() http.Header { return out.header }
func (out *slackRouteWriter) WriteHeader(status int) {
	if code := out.emit(wire.Event{Head: &wire.Response{Status: status, ContentType: out.header.Get("Content-Type")}}); code != "" {
		out.err = code
	}
}
func (out *slackRouteWriter) Write(data []byte) (int, error) {
	if out.err != nil {
		return 0, out.err
	}
	var size int
	size, out.err = out.Writer.Write(data)
	if out.err == nil && size != len(data) {
		out.err = io.ErrShortWrite
	}
	return size, out.err
}

func slackWorkerRoute(ctx context.Context, raw json.RawMessage, host *slackWorkerReads, logRoute func(map[string]string) http.HandlerFunc, emit wire.Emit) (any, wire.Code) {
	route, code := wire.Decode[wire.SlackRoute](raw)
	if code != "" || (route.Method != http.MethodGet && route.Method != http.MethodHead) {
		return nil, wire.BadFrame
	}
	var handler http.HandlerFunc
	switch route.Pattern {
	case "GET /slack/{method}":
		if route.SlackMethod == "" {
			return nil, wire.BadFrame
		}
		handler = slack.ReadRoute(host.read(wire.SlackReaderCallOp))
	case "GET /slack-log":
		handler = logRoute(route.Sessions)
	default:
		return nil, wire.BadFrame
	}
	path, err := url.PathUnescape(route.Path)
	if err != nil {
		return nil, wire.BadFrame
	}
	request := (&http.Request{Method: route.Method, URL: &url.URL{Path: path, RawPath: route.Path, RawQuery: route.RawQuery}, Pattern: route.Pattern}).WithContext(ctx)
	request.SetPathValue("method", route.SlackMethod)
	out := &slackRouteWriter{Writer: slackStreamWriter(ctx), header: make(http.Header), emit: emit}
	handler(out, request)
	if host.fault != "" {
		return nil, host.fault
	}
	if out.err != nil {
		return nil, wire.Unavailable
	}
	return wire.Done{}, ""
}

func slackWorkerCLI(ctx context.Context, peer *wire.Peer, cfg slack.Config, raw json.RawMessage) (any, wire.Code) {
	command, code := wire.Decode[wire.Command](raw)
	if code != "" || !isSlackCommand(command.Name) {
		return nil, wire.BadFrame
	}
	args := wire.DecodeArgv(command.Argv)
	var fault wire.Code
	exit := slack.RunCommand(func(output factory.CommandOutput) (int, error) {
		if fault != "" {
			return 0, fault
		}
		return wire.EmitCommand(ctx, output)
	}, func(out, errs io.Writer) error {
		switch command.Name {
		case "slack":
			return slack.RunRead(args, out, func(_ string, _ time.Duration, out io.Writer) error {
				var result wire.SlackResult[wire.Done]
				fault = peer.SlackStream(ctx, wire.SlackCLIReadOp, wire.Done{}, &result, out)
				return slackCLIError(result.Error)
			})
		case "slack-post":
			return cfg.RunPostWith(ctx, args, out, errs, func(ctx context.Context, _ slack.PostRequest) (string, error) {
				var result wire.SlackResult[string]
				_, fault = peer.Call(ctx, wire.SlackPostOp, wire.Done{}, &result)
				return result.Value, slackCLIError(result.Error)
			})
		case "slack-delete":
			return slack.RunDeleteWith(ctx, args, out, errs, func(ctx context.Context, _ slack.DeleteRequest) error {
				var result wire.SlackResult[wire.Done]
				_, fault = peer.Call(ctx, wire.SlackDeleteOp, wire.Done{}, &result)
				return slackCLIError(result.Error)
			})
		default:
			return fmt.Errorf("unknown command %q", command.Name)
		}
	})
	if fault != "" {
		return nil, fault
	}
	return wire.CommandExit{ExitCode: &exit}, ""
}

func slackCLIError(message string) error {
	if message == "" {
		return nil
	}
	return errors.New(message)
}
