package alerts

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"sync"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/text"
)

type ReviewWorker struct {
	Program string
	Dir     string
	Hold    func() error
	Args    func([]Alert) []string
}

// Parallel reviews must each see the sessions that started before them.
var reviewStart sync.Mutex

func (worker ReviewWorker) Start(as []Alert, done func(error)) error {
	reviewStart.Lock()
	defer reviewStart.Unlock()
	if err := worker.Hold(); err != nil {
		return err
	}
	limit := fmt.Sprintf("%ds", int(ReviewTimeout.Seconds()))
	args := append([]string{"--kill-after=10s", limit, worker.Program}, worker.Args(as)...)
	cmd := exec.CommandContext(context.Background(), "timeout", args...) //nolint:gosec // Program and arguments come from the configured review adapter.
	cmd.Dir = worker.Dir
	cmd.WaitDelay = 10 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		err := cmd.Wait()
		if err != nil {
			err = fmt.Errorf("%w: %s", err, text.TrimTo(stderr.String(), 200))
		}
		done(err)
	}()
	return nil
}
