package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"
)

func (s *server) handler() http.Handler { return s.wrapRoutes(s.routes()) }

func newHandler(cfg config) http.Handler { return newServer(cfg).handler() }

// newDeskHandler is newHandler for registered desks, and the test stops their deliverers before its cleanup.
func newDeskHandler(t *testing.T, cfg config) http.Handler {
	ctx, cancel := context.WithCancel(context.Background())
	cfg.ctx = ctx
	s := newServer(cfg)
	t.Cleanup(func() {
		cancel()
		s.desks.wg.Wait()
	})
	return s.handler()
}

// jsonLines reads a JSONL file whole; a missing file or a bad line is skipped.
func jsonLines[T any](path string) []T {
	raw, err := os.ReadFile(path) //nolint:gosec // The JSONL path comes from operator state files.
	if err != nil {
		return nil
	}
	var out []T
	for line := range bytes.SplitSeq(raw, []byte("\n")) {
		var v T
		if json.Unmarshal(line, &v) == nil {
			out = append(out, v)
		}
	}
	return out
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
