package alerts

import (
	"errors"
	"testing"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

func TestAlertCommandWriterReturnsTheEmitResult(t *testing.T) {
	writeErr := errors.New("output failed")
	writer := commandWriter(func(output factory.CommandOutput) (int, error) {
		if string(output.Stdout) != "bytes\n" || output.Stderr != nil {
			t.Fatalf("wrong output: %+v", output)
		}
		return 3, writeErr
	})
	if count, err := writer.Write([]byte("bytes\n")); count != 3 || err != writeErr {
		t.Fatalf("write = (%d, %v), want (3, %v)", count, err, writeErr)
	}
}
