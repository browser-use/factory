package wire

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

const (
	SlackCollectOp    Operation = "slack_collect"
	SlackRouteOp      Operation = "slack_route"
	SlackReaderCallOp Operation = "slack_reader_call"
	SlackBotReadOp    Operation = "slack_bot_read"
	SlackCLIReadOp    Operation = "slack_cli_read"
	SlackPostOp       Operation = "slack_post"
	SlackDeleteOp     Operation = "slack_delete"
	ReadStateOp       Operation = "read_state"
	ReadStateTailOp   Operation = "read_state_tail"
	WriteStateOp      Operation = "write_state"
	AppendStateOp     Operation = "append_state"
	RemoveStateOp     Operation = "remove_state"
	SessionNameOp     Operation = "session_name"
)

type SlackInit struct{ Init }

type StateRequest struct {
	Name    string          `json:"name"`
	Max     int64           `json:"max,omitempty"`
	Content []byte          `json:"content,omitempty"`
	Value   json.RawMessage `json:"value,omitempty"`
}
type StateName struct {
	Name string `json:"name"`
}

type SlackCollect struct {
	At    time.Time       `json:"at"`
	Floor float64         `json:"floor"`
	Sent  map[string]bool `json:"sent"`
}

type SlackRoute struct {
	Method      string            `json:"method"`
	Pattern     string            `json:"pattern"`
	Path        string            `json:"path"`
	RawQuery    string            `json:"raw_query"`
	SlackMethod string            `json:"slack_method,omitempty"`
	Sessions    map[string]string `json:"sessions,omitempty"`
}

type SlackRead struct {
	Method string     `json:"method"`
	Params url.Values `json:"params"`
}

type SlackResult[Value any] struct {
	Value     Value  `json:"value"`
	Error     string `json:"error,omitempty"`
	ErrorKind string `json:"error_kind,omitempty"`
}

func slackStreamOp(op Operation) bool {
	return op == ReadStateOp || op == ReadStateTailOp || op == SlackRouteOp || op == SlackCollectOp || op == SlackCLIReadOp || op == SlackReaderCallOp || op == SlackBotReadOp
}

func (peer *Peer) SlackStream(ctx context.Context, op Operation, args, result any, out io.Writer) Code {
	if !slackStreamOp(op) || op == SlackRouteOp || out == nil {
		return BadFrame
	}
	return peer.slackStream(ctx, op, args, result, out, nil)
}

func (peer *Peer) SlackHTTP(ctx context.Context, route SlackRoute, head func(Response) Code, out io.Writer) Code {
	if head == nil || out == nil {
		return BadFrame
	}
	return peer.slackStream(ctx, SlackRouteOp, route, &Done{}, out, head)
}

func (peer *Peer) slackStream(ctx context.Context, op Operation, args, result any, out io.Writer, head func(Response) Code) Code {
	_, code := peer.call(ctx, op, args, result, func(chunk factory.CommandOutput) (int, error) {
		return out.Write(chunk.Stdout)
	}, head)
	return code
}

func SlackOutput(ctx context.Context, data []byte) (int, error) {
	return EmitCommand(ctx, factory.CommandOutput{Stdout: data})
}
