package wire

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

func TestCommandWireJSON(t *testing.T) {
	exit := 0
	command := Command{Name: "bot-signin", Argv: [][]byte{{0xff}, {}}}
	out := factory.CommandOutput{Stdout: []byte{0, 255}, Stderr: []byte("err")}
	ack := OutputAck{Written: 2, Failure: WriteFailed}
	checkJSON(t, command)
	checkJSON(t, CommandExit{ExitCode: &exit})
	checkJSON(t, ack)
	args, err := json.Marshal(command)
	if err != nil {
		t.Fatal(err)
	}
	for _, frame := range []envelope{
		{Kind: "call", ID: 1, Op: CommandOp, Args: args},
		{Kind: "output", ID: 1, Seq: 1, Output: &out},
		{Kind: "output_ack", ID: 1, Seq: 1, Ack: &ack},
	} {
		var buffer bytes.Buffer
		if code := writeFrame(&buffer, frame); code != "" {
			t.Fatal(code)
		}
		if decoded, code := readFrame(&buffer); code != "" || !reflect.DeepEqual(frame, decoded) {
			t.Fatalf("%s failed round trip: %s", frame.Kind, code)
		}
	}
}

func TestCommandWireWriteAck(t *testing.T) {
	coreConn, workerConn := Loopback()
	writes := make(chan OutputAck, 2)
	worker := NewPeer(workerConn, Worker, func(ctx context.Context, _ Operation, _ json.RawMessage, _ Emit) (any, Code) {
		for _, value := range []string{"first", "second"} {
			count, err := EmitCommand(ctx, factory.CommandOutput{Stdout: []byte(value), Stderr: []byte("!")})
			writes <- OutputAck{Written: count, Failure: writeFailure(err)}
		}
		exit := 7
		return CommandExit{ExitCode: &exit}, ""
	})
	core := NewPeer(coreConn, Core, nil)
	defer func() { core.Close(); worker.Close(); core.Wait(); worker.Wait() }()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var output []string
	exit, code := core.Command(ctx, Command{Name: "bot-signin"}, func(frame factory.CommandOutput) (int, error) {
		output = append(output, string(frame.Stdout)+string(frame.Stderr))
		if len(output) == 1 {
			return 2, errors.New("local writer error")
		}
		return outputSize(frame), nil
	})
	if code != "" || exit != 7 || !reflect.DeepEqual(output, []string{"first!", "second!"}) {
		t.Fatalf("incorrect stream completion: %d %s", exit, code)
	}
	if first, second := <-writes, <-writes; first != (OutputAck{Written: 2, Failure: WriteFailed}) || second != (OutputAck{Written: 7}) {
		t.Fatal("command did not observe the actual write results")
	}
}

func TestCommandWireSplitWrite(t *testing.T) {
	data := bytes.Repeat([]byte{0, 0xff, 42, 1}, 1<<18)
	split := len(data) - ChunkSize - 3
	output := factory.CommandOutput{Stdout: data[:split], Stderr: data[split:]}
	for _, name := range []string{"complete", "partial"} {
		t.Run(name, func(t *testing.T) {
			coreConn, workerConn := Loopback()
			writes := make(chan OutputAck, 1)
			worker := NewPeer(workerConn, Worker, func(ctx context.Context, _ Operation, _ json.RawMessage, _ Emit) (any, Code) {
				count, err := EmitCommand(ctx, output)
				writes <- OutputAck{Written: count, Failure: writeFailure(err)}
				exit := 0
				return CommandExit{ExitCode: &exit}, ""
			})
			core := NewPeer(coreConn, Core, nil)
			defer func() { core.Close(); worker.Close(); core.Wait(); worker.Wait() }()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var stdout, stderr bytes.Buffer
			chunks := 0
			exit, code := core.Command(ctx, Command{Name: "bot-signin"}, func(frame factory.CommandOutput) (int, error) {
				chunks++
				if size := outputSize(frame); size == 0 || size > ChunkSize {
					t.Fatalf("invalid chunk size: %d", size)
				}
				if name == "partial" && chunks == 2 {
					stdout.Write(frame.Stdout[:17])
					return 17, io.ErrClosedPipe
				}
				stdout.Write(frame.Stdout)
				stderr.Write(frame.Stderr)
				return outputSize(frame), nil
			})
			if code != "" || exit != 0 {
				t.Fatalf("stream stopped at %d bytes: exit %d, code %s", stdout.Len()+stderr.Len(), exit, code)
			}
			wantStdout, wantStderr := output.Stdout, output.Stderr
			want := OutputAck{Written: len(data)}
			if name == "partial" {
				want = OutputAck{Written: ChunkSize + 17, Failure: WriteClosed}
				wantStdout, wantStderr = output.Stdout[:want.Written], nil
				if chunks != 2 {
					t.Errorf("got %d chunks, want 2 after the write error", chunks)
				}
			}
			if got := <-writes; got != want {
				t.Errorf("write result %+v, want %+v", got, want)
			}
			if !bytes.Equal(stdout.Bytes(), wantStdout) || !bytes.Equal(stderr.Bytes(), wantStderr) {
				t.Errorf("output differs: got %d stdout and %d stderr bytes, want %d and %d", stdout.Len(), stderr.Len(), len(wantStdout), len(wantStderr))
			}
		})
	}
}

func TestCommandWireCancelDuringWrite(t *testing.T) {
	coreConn, workerConn := Loopback()
	canceled := make(chan error, 1)
	worker := NewPeer(workerConn, Worker, func(ctx context.Context, _ Operation, _ json.RawMessage, _ Emit) (any, Code) {
		_, err := EmitCommand(ctx, factory.CommandOutput{Stdout: []byte("output")})
		canceled <- err
		exit := 0
		return CommandExit{ExitCode: &exit}, ""
	})
	core := NewPeer(coreConn, Core, nil)
	defer func() { core.Close(); worker.Close(); core.Wait(); worker.Wait() }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	exit, code := core.Command(ctx, Command{Name: "bot-signin"}, func(frame factory.CommandOutput) (int, error) {
		cancel()
		select {
		case err := <-canceled:
			if !errors.Is(err, Canceled) {
				t.Errorf("worker output did not observe wire cancel: %v", err)
			}
		case <-time.After(time.Second):
			t.Error("worker did not receive cancel while the CLI writer was busy")
			core.Close()
		}
		return len(frame.Stdout), nil
	})
	if code != Canceled || exit == 0 {
		t.Fatalf("canceled command returned exit %d, code %s", exit, code)
	}
}
