package exevms

import (
	"errors"
	"io"
	"testing"
	"testing/synctest"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

func TestFactsCommandWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		broken := errors.New("fixture write error")
		const body = "{\"holds\":[]}\n"
		writes := 0
		err := FactsCommand([]string{"task/alias"}, func(output factory.CommandOutput) (int, error) {
			writes++
			if string(output.Stdout) != body || len(output.Stderr) != 0 {
				t.Fatalf("output = %+v", output)
			}
			return 2, broken
		}, func(route string, out io.Writer) error {
			if route != "vm-facts/task%2Falias" {
				t.Fatalf("route = %q", route)
			}
			written, err := io.WriteString(out, body)
			if written != 2 || err != broken {
				t.Fatalf("write = %d, %v", written, err)
			}
			return err
		})
		if err != broken || writes != 1 {
			t.Fatalf("command = %v, %d writes", err, writes)
		}
	})
}
