package wire

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"syscall"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

type commandSink func(factory.CommandOutput) (int, error)
type commandSinkKey struct{}

func EncodeArgv(args []string) [][]byte {
	if args == nil {
		return nil
	}
	argv := make([][]byte, len(args))
	for index, arg := range args {
		argv[index] = []byte(arg)
	}
	return argv
}

func DecodeArgv(argv [][]byte) []string {
	if argv == nil {
		return nil
	}
	args := make([]string, len(argv))
	for index, arg := range argv {
		args[index] = string(arg)
	}
	return args
}

var ErrCommandWrite = errors.New("command output write failed")

var commandWriteErrors = map[WriteFailure]error{
	WriteFailed: ErrCommandWrite, WriteShort: io.ErrShortWrite, WritePipe: syscall.EPIPE,
	WriteClosed: io.ErrClosedPipe, WriteFileEnd: fs.ErrClosed,
}

func (failure WriteFailure) valid() bool { return failure == "" || commandWriteErrors[failure] != nil }

func writeFailure(err error) WriteFailure {
	if err == nil {
		return ""
	}
	for _, failure := range []WriteFailure{WriteShort, WritePipe, WriteClosed, WriteFileEnd} {
		if errors.Is(err, commandWriteErrors[failure]) {
			return failure
		}
	}
	return WriteFailed
}

func (peer *Peer) Command(ctx context.Context, command Command, output func(factory.CommandOutput) (int, error)) (int, Code) {
	if output == nil {
		return 1, BadFrame
	}
	var exit CommandExit
	if _, code := peer.call(ctx, CommandOp, command, &exit, output, nil); code != "" {
		return 1, code
	}
	if exit.ExitCode == nil || *exit.ExitCode < 0 || *exit.ExitCode > 255 {
		return 1, BadFrame
	}
	return *exit.ExitCode, ""
}

func EmitCommand(ctx context.Context, output factory.CommandOutput) (int, error) {
	emit, ok := ctx.Value(commandSinkKey{}).(commandSink)
	if !ok {
		return 0, BadFrame
	}
	return emit(output)
}

func outputSize(output factory.CommandOutput) int { return len(output.Stdout) + len(output.Stderr) }

func (peer *Peer) consumeOutput(ctx context.Context, call *pending, frame envelope, sink commandSink) Code {
	if ctx.Err() != nil {
		return ""
	}
	written, err := sink(*frame.Output)
	if written < 0 || written > outputSize(*frame.Output) {
		peer.fail(BadFrame)
		return BadFrame
	}
	ack := envelope{Kind: "output_ack", ID: frame.ID, Seq: frame.Seq, Ack: &OutputAck{Written: written, Failure: writeFailure(err)}, written: make(chan struct{})}
	peer.mu.Lock()
	call.waiting = false
	code := peer.send(ack)
	peer.mu.Unlock()
	if code == "" {
		// The call keeps its pending slot until its acknowledgement is written.
		select {
		case <-ack.written:
		case <-peer.done:
		}
	}
	return code
}

func (peer *Peer) commandEmitter(ctx context.Context, id uint64, active *activeCall) commandSink {
	return func(output factory.CommandOutput) (int, error) {
		if code := contextCode(ctx); code != "" {
			return 0, code
		}
		total := 0
		for len(output.Stdout) > 0 || len(output.Stderr) > 0 {
			stdoutSize := min(len(output.Stdout), ChunkSize)
			stderrSize := min(len(output.Stderr), ChunkSize-stdoutSize)
			chunk := factory.CommandOutput{Stdout: output.Stdout[:stdoutSize], Stderr: output.Stderr[:stderrSize]}
			written, err := peer.emitCommandChunk(ctx, id, active, chunk)
			total += written
			if err != nil || written != stdoutSize+stderrSize {
				return total, err
			}
			output.Stdout, output.Stderr = output.Stdout[stdoutSize:], output.Stderr[stderrSize:]
		}
		return total, nil
	}
}

func (peer *Peer) emitCommandChunk(ctx context.Context, id uint64, active *activeCall, chunk factory.CommandOutput) (int, error) {
	if code := contextCode(ctx); code != "" {
		return 0, code
	}
	payload := factory.CommandOutput{Stdout: bytes.Clone(chunk.Stdout), Stderr: bytes.Clone(chunk.Stderr)}
	peer.mu.Lock()
	if active.waiting {
		peer.mu.Unlock()
		peer.fail(BadFrame)
		return 0, BadFrame
	}
	active.seq++
	active.waiting, active.size = true, outputSize(chunk)
	code := peer.send(envelope{Kind: "output", ID: id, Seq: active.seq, Output: &payload})
	peer.mu.Unlock()
	if code != "" {
		peer.fail(code)
		return 0, code
	}
	select {
	case ack := <-active.ack:
		return ack.Written, commandWriteErrors[ack.Failure]
	case <-peer.done:
		return 0, peer.code
	case <-ctx.Done():
		return 0, contextCode(ctx)
	}
}
