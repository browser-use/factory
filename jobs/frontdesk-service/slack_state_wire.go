package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/factory/wire"
)

type slackStateWorkerHost struct {
	factory.Host
	peer func() *wire.Peer
}

func stateError(code wire.Code) error {
	if code == "" {
		return nil
	}
	if code == wire.NotExist {
		return errors.Join(code, fs.ErrNotExist)
	}
	return code
}
func (h slackStateWorkerHost) read(ctx context.Context, op wire.Operation, req wire.StateRequest) ([]byte, error) {
	var out bytes.Buffer
	code := h.peer().SlackStream(ctx, op, req, &wire.Done{}, &slackLimitedWriter{Writer: &out, remaining: stateReadMax})
	return out.Bytes(), stateError(code)
}
func (h slackStateWorkerHost) ReadState(ctx context.Context, name string) ([]byte, error) {
	return h.read(ctx, wire.ReadStateOp, wire.StateRequest{Name: name})
}
func (h slackStateWorkerHost) ReadStateTail(ctx context.Context, name string, max int64) ([]byte, error) {
	return h.read(ctx, wire.ReadStateTailOp, wire.StateRequest{Name: name, Max: max})
}
func (h slackStateWorkerHost) call(ctx context.Context, op wire.Operation, req wire.StateRequest, result any) error {
	_, code := h.peer().Call(ctx, op, req, result)
	return stateError(code)
}
func (h slackStateWorkerHost) WriteState(ctx context.Context, name string, content []byte) error {
	return h.call(ctx, wire.WriteStateOp, wire.StateRequest{Name: name, Content: content}, &wire.Done{})
}
func (h slackStateWorkerHost) AppendState(ctx context.Context, name string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return wire.Unavailable
	}
	return h.call(ctx, wire.AppendStateOp, wire.StateRequest{Name: name, Value: raw}, &wire.Done{})
}
func (h slackStateWorkerHost) RemoveState(ctx context.Context, name string) error {
	return h.call(ctx, wire.RemoveStateOp, wire.StateRequest{Name: name}, &wire.Done{})
}
func (h slackStateWorkerHost) SessionName(ctx context.Context, id string) (string, error) {
	var result wire.StateName
	err := h.call(ctx, wire.SessionNameOp, wire.StateRequest{Name: id}, &result)
	return result.Name, err
}
func isStateOp(op wire.Operation) bool {
	switch op {
	case wire.ReadStateOp, wire.ReadStateTailOp, wire.WriteStateOp, wire.AppendStateOp, wire.RemoveStateOp, wire.SessionNameOp:
		return true
	default:
		return false
	}
}
func stateCode(err error) wire.Code {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, fs.ErrNotExist):
		return wire.NotExist
	case errors.Is(err, context.Canceled), errors.Is(err, wire.Canceled):
		return wire.Canceled
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, wire.Timeout):
		return wire.Timeout
	case errors.Is(err, wire.Overload):
		return wire.Overload
	default:
		return wire.Unavailable
	}
}
func serveSlackState(ctx context.Context, host factory.Host, op wire.Operation, raw json.RawMessage) (any, wire.Code) {
	req, code := wire.Decode[wire.StateRequest](raw)
	if code != "" {
		return nil, code
	}
	if host == nil {
		return nil, wire.Unavailable
	}
	var err error
	switch op {
	case wire.ReadStateOp, wire.ReadStateTailOp:
		var data []byte
		if op == wire.ReadStateOp {
			data, err = host.ReadState(ctx, req.Name)
		} else {
			data, err = host.ReadStateTail(ctx, req.Name, req.Max)
		}
		if err == nil {
			_, err = wire.SlackOutput(ctx, data)
		}
	case wire.WriteStateOp:
		err = host.WriteState(ctx, req.Name, req.Content)
	case wire.AppendStateOp:
		err = host.AppendState(ctx, req.Name, req.Value)
	case wire.RemoveStateOp:
		err = host.RemoveState(ctx, req.Name)
	case wire.SessionNameOp:
		var name string
		name, err = host.SessionName(ctx, req.Name)
		if err == nil {
			return wire.StateName{Name: name}, ""
		}
	default:
		return nil, wire.BadFrame
	}
	if code = stateCode(err); code != "" {
		return nil, code
	}
	return wire.Done{}, ""
}

func (slackStateWorkerHost) GitHubRequestReport(context.Context) (string, error) {
	return "", errors.New("GitHub request report unavailable")
}

func (slackStateWorkerHost) GitHubPullRequestFiles(context.Context, string, int) ([]string, bool, error) {
	return nil, false, errors.New("GitHub pull request files unavailable")
}

func (slackStateWorkerHost) GitHubMergedPullRequests(context.Context, string, time.Time, time.Time, int) ([]factory.GitHubMergedPullRequest, bool, error) {
	return nil, false, errors.New("GitHub merged pull requests unavailable")
}

func (slackStateWorkerHost) GitHubTranscriptSessions(context.Context, string, string) ([]string, string, error) {
	return nil, "", errors.New("GitHub transcripts unavailable")
}
func (slackStateWorkerHost) GitHubTranscriptChunk(context.Context, string, string, int64) ([]byte, int64, error) {
	return nil, 0, errors.New("GitHub transcripts unavailable")
}
