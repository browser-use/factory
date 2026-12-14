package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/lib/jsonl"
)

const (
	stateReadMax  = 64 << 20
	stateLineMax  = 1 << 20
	stateWriteMax = 4 << 10
)

var stateJobID = regexp.MustCompile(`^[0-9a-f]{8}$`)

func (host pluginHost) statePath(name string) (string, error) {
	switch name {
	case "cursor", "inbox.jsonl", "sent.jsonl", "failed-looks", "last-ok", "internal-scans.jsonl":
	default:
		return "", fmt.Errorf("state file %q is not allowed", name)
	}
	if host.stateDir == "" {
		return "", errors.New("no state directory configured")
	}
	return filepath.Join(host.stateDir, name), nil
}
func readStateFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // The caller resolves a fixed state name or validated job ID.
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("state file exceeds %d bytes", limit)
	}
	return b, nil
}

// readStateLines reads a whole state file, or, beyond limit, only its newest lines: the last limit bytes from the first
// line that starts inside them. A log that outgrows the limit loses its oldest lines from view, never all of them.
func readStateLines(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // The caller resolves a fixed state name.
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	// One size snapshot: lines appended after it are left for the next read.
	size := info.Size()
	if size <= limit {
		b := make([]byte, size)
		n, err := f.ReadAt(b, 0)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		return b[:n], nil
	}
	// The byte before the window says whether the window starts on a line.
	b := make([]byte, limit+1)
	n, err := f.ReadAt(b, size-limit-1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	b = b[:n]
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		return b[i+1:], nil
	}
	return nil, nil
}

func (host pluginHost) ReadState(ctx context.Context, name string) ([]byte, error) {
	p, err := host.statePath(name)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return readStateLines(p, stateReadMax)
}
func (host pluginHost) ReadStateTail(ctx context.Context, name string, limit int64) ([]byte, error) {
	p, err := host.statePath(name)
	if err != nil {
		return nil, err
	}
	if limit < 0 || limit > stateLineMax {
		return nil, errors.New("invalid state tail limit")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(p, os.O_RDWR|os.O_APPEND, 0) //nolint:gosec // p is resolved from the state allow-list.
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	off := max(info.Size()-limit, 0)
	raw := make([]byte, info.Size()-off)
	if _, err = f.ReadAt(raw, off); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if info.Size() > 0 {
		var last [1]byte
		if _, err = f.ReadAt(last[:], info.Size()-1); err != nil {
			return nil, err
		}
		if last[0] != '\n' {
			if _, err = f.WriteString("\n"); err != nil {
				return nil, err
			}
		}
	}
	return raw, nil
}
func (host pluginHost) WriteState(ctx context.Context, name string, b []byte) error {
	p, err := host.statePath(name)
	if err != nil {
		return err
	}
	if len(b) > stateWriteMax {
		return errors.New("state content too large")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = os.MkdirAll(host.stateDir, 0700); err != nil {
		return err
	}
	if err = os.WriteFile(p+".tmp", b, 0600); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}
func (host pluginHost) AppendState(ctx context.Context, name string, v any) error {
	p, err := host.statePath(name)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(raw)+1 > stateLineMax {
		return errors.New("state line too large")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return jsonl.Append(p, json.RawMessage(raw))
}
func (host pluginHost) RemoveState(ctx context.Context, name string) error {
	p, err := host.statePath(name)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return os.Remove(p)
}
func (host pluginHost) SessionName(ctx context.Context, id string) (string, error) {
	if !stateJobID.MatchString(id) {
		return "", errors.New("invalid job id")
	}
	if host.jobsDir == "" {
		return "", errors.New("no jobs directory configured")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	raw, err := readStateFile(filepath.Join(host.jobsDir, id, "state.json"), stateLineMax)
	if err != nil {
		return "", err
	}
	var st struct {
		Name string `json:"name"`
	}
	if err = json.Unmarshal(raw, &st); err != nil {
		return "", err
	}
	if st.Name == "" {
		return "", errors.New("session name missing")
	}
	return st.Name, nil
}

// defaultSlackStateHost resolves the operator's Slack directories at the call site.
type defaultSlackStateHost struct{ factory.Host }

func (defaultSlackStateHost) host() pluginHost {
	home, _ := os.UserHomeDir()
	h := slackHost(home)
	h.stateDir = slackConfig.StateDir()
	return h
}
func (h defaultSlackStateHost) ReadState(ctx context.Context, name string) ([]byte, error) {
	return h.host().ReadState(ctx, name)
}
func (h defaultSlackStateHost) ReadStateTail(ctx context.Context, name string, max int64) ([]byte, error) {
	return h.host().ReadStateTail(ctx, name, max)
}
func (h defaultSlackStateHost) WriteState(ctx context.Context, name string, b []byte) error {
	return h.host().WriteState(ctx, name, b)
}
func (h defaultSlackStateHost) AppendState(ctx context.Context, name string, v any) error {
	return h.host().AppendState(ctx, name, v)
}
func (h defaultSlackStateHost) RemoveState(ctx context.Context, name string) error {
	return h.host().RemoveState(ctx, name)
}
func (h defaultSlackStateHost) SessionName(ctx context.Context, id string) (string, error) {
	return h.host().SessionName(ctx, id)
}

func (defaultSlackStateHost) GitHubRequestReport(context.Context) (string, error) {
	return "", errors.New("GitHub request report unavailable")
}

func (defaultSlackStateHost) GitHubPullRequestFiles(context.Context, string, int) ([]string, bool, error) {
	return nil, false, errors.New("GitHub pull request files unavailable")
}

func (defaultSlackStateHost) GitHubMergedPullRequests(context.Context, string, time.Time, time.Time, int) ([]factory.GitHubMergedPullRequest, bool, error) {
	return nil, false, errors.New("GitHub merged pull requests unavailable")
}

func (defaultSlackStateHost) GitHubTranscriptSessions(context.Context, string, string) ([]string, string, error) {
	return nil, "", errors.New("GitHub transcripts unavailable")
}
func (defaultSlackStateHost) GitHubTranscriptChunk(context.Context, string, string, int64) ([]byte, int64, error) {
	return nil, 0, errors.New("GitHub transcripts unavailable")
}
