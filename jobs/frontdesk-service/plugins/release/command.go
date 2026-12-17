package release

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

const usage = `usage: release check | release deploy <sha> | release rollback
  check     reads factory.config and probes health once
  deploy    samples a baseline, runs the deploy hook, watches health; exit 0 healthy,
            2 regressed and rolled back, 3 regressed and left to a person, 4 deploy hook failed
  rollback  runs the rollback hook back to the last healthy release`

type writer func(factory.CommandOutput) (int, error)

func (emit writer) Write(body []byte) (int, error) { return emit(factory.CommandOutput{Stdout: body}) }

// Command runs `release` for the frontdesk-service CLI.
func Command(home string, args []string, emit func(factory.CommandOutput) (int, error)) int {
	fail := func(err error) int {
		_, _ = emit(factory.CommandOutput{Stderr: fmt.Appendln(nil, err)})
		return ExitError
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	r, err := NewRunner(home, writer(emit))
	if err != nil {
		return fail(err)
	}
	switch {
	case len(args) == 1 && args[0] == "check":
		err = r.Check(ctx)
	case len(args) == 2 && args[0] == "deploy":
		code, err := r.Deploy(ctx, args[1])
		if err != nil {
			fail(err)
		}
		return code
	case len(args) == 1 && args[0] == "rollback":
		err = r.Rollback(ctx)
	default:
		_, _ = emit(factory.CommandOutput{Stderr: []byte(usage + "\n")})
		return ExitError
	}
	if err != nil {
		return fail(err)
	}
	return 0
}
