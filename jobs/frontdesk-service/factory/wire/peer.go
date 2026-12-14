package wire

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"sync"
	"time"
)

const (
	callLimit   = 5
	maxDeadline = 30 * time.Second
	ChunkSize   = 4 << 10
)

type Side bool

const (
	Core   Side = false
	Worker Side = true
)

type Emit func(Event) Code
type Handler func(context.Context, Operation, json.RawMessage, Emit) (any, Code)

type Stream struct {
	Head Response
	Body []byte
}

type pending struct {
	op        Operation
	reply     chan envelope
	stream    bytes.Buffer
	head      Response
	seq       uint32
	output    chan envelope
	waiting   bool
	canceling bool
	replied   bool
	abandoned bool
}

type activeCall struct {
	cancel  context.CancelFunc
	ack     chan OutputAck
	seq     uint32
	waiting bool
	size    int
}

type Peer struct {
	conn      io.ReadWriteCloser
	side      Side
	handle    Handler
	done      chan struct{}
	readDone  chan struct{}
	writeDone chan struct{}
	writes    chan envelope
	stop      sync.Once
	code      Code
	work      sync.WaitGroup
	mu        sync.Mutex
	next      uint64
	remote    uint64
	pending   map[uint64]*pending
	active    map[uint64]*activeCall
}

func Loopback() (io.ReadWriteCloser, io.ReadWriteCloser) {
	return net.Pipe()
}

func NewPeer(conn io.ReadWriteCloser, side Side, handle Handler) *Peer {
	return NewPeerContext(context.Background(), conn, side, handle)
}

func NewPeerContext(ctx context.Context, conn io.ReadWriteCloser, side Side, handle Handler) *Peer {
	// The write queue holds two frames for each local and each remote call, the most one call queues at once.
	peer := &Peer{conn: conn, side: side, handle: handle, done: make(chan struct{}), readDone: make(chan struct{}),
		writeDone: make(chan struct{}), writes: make(chan envelope, 4*callLimit), pending: make(map[uint64]*pending), active: make(map[uint64]*activeCall)}
	go peer.read(ctx)
	go peer.write()
	return peer
}

func (peer *Peer) Done() <-chan struct{} { return peer.done }

func (peer *Peer) Close() { peer.fail(PeerExit) }

func (peer *Peer) Wait() {
	<-peer.readDone
	<-peer.writeDone
	peer.work.Wait()
}

func (peer *Peer) fail(code Code) {
	peer.stop.Do(func() {
		peer.code = code
		close(peer.done)
		_ = peer.conn.Close()
		peer.mu.Lock()
		defer peer.mu.Unlock()
		for _, call := range peer.active {
			call.cancel()
		}
	})
}

func (peer *Peer) send(frame envelope) Code {
	select {
	case <-peer.done:
		return peer.code
	default:
	}
	select {
	case peer.writes <- frame:
		return ""
	default:
		return Overload
	}
}

// sendWritten waits for the writer, so a stream of events never holds more than one slot of the write queue.
func (peer *Peer) sendWritten(ctx context.Context, frame envelope) Code {
	frame.written = make(chan struct{})
	if code := peer.send(frame); code != "" {
		return code
	}
	select {
	case <-frame.written:
		return ""
	case <-ctx.Done():
		return contextCode(ctx)
	case <-peer.done:
		return peer.code
	}
}

func (peer *Peer) control(frame envelope) {
	if code := peer.send(frame); code == Overload {
		peer.fail(code)
	}
}

func outward(side Side, op Operation) bool {
	if side == Core {
		return op == InitOp || op == RouteOp || op == RunOp || op == PingOp || op == CommandOp ||
			op == SlackRouteOp || op == SlackCollectOp
	}
	return op == MetricsOp || op == QuietOp || op == HealthOp || op == ListOpenAlertsOp || op == RaiseCheckedAlertOp || op == ReportOp ||
		op == SlackReaderCallOp || op == SlackBotReadOp || op == SlackCLIReadOp || op == SlackPostOp || op == SlackDeleteOp ||
		op == ReadStateOp || op == ReadStateTailOp || op == WriteStateOp || op == AppendStateOp || op == RemoveStateOp || op == SessionNameOp
}

func Decode[Payload any](raw json.RawMessage) (Payload, Code) {
	var payload Payload
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) == 0 || raw[0] != '{' || decoder.Decode(&payload) != nil {
		return payload, BadFrame
	}
	return payload, ""
}

func contextCode(ctx context.Context) Code {
	switch ctx.Err() {
	case context.Canceled:
		return Canceled
	case context.DeadlineExceeded:
		return Timeout
	default:
		return ""
	}
}

func (peer *Peer) Call(ctx context.Context, op Operation, args any, result any) (Stream, Code) {
	if op == CommandOp || slackStreamOp(op) {
		return Stream{}, BadFrame
	}
	return peer.call(ctx, op, args, result, nil, nil)
}

func (peer *Peer) call(ctx context.Context, op Operation, args any, result any, output commandSink, head func(Response) Code) (Stream, Code) {
	frame := envelope{Kind: "call", Op: op}
	if !outward(peer.side, op) {
		return Stream{}, BadFrame
	}
	if !longLived(op) {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, deadlineLimit(op))
		defer cancel()
		deadline, _ := ctx.Deadline()
		frame.Deadline = &deadline
	}
	if code := contextCode(ctx); code != "" {
		return Stream{}, code
	}
	var err error
	if op == RouteOp {
		route, ok := args.(Route)
		if !ok {
			return Stream{}, BadFrame
		}
		frame.Args, err = route.marshalArgs()
	} else {
		frame.Args, err = json.Marshal(args)
	}
	if err != nil || len(frame.Args) > MaxFrame-1024 {
		return Stream{}, BadFrame
	}
	call := &pending{op: op, reply: make(chan envelope, 1)}
	if output != nil {
		call.output = make(chan envelope, 1)
	}
	peer.mu.Lock()
	if code := contextCode(ctx); code != "" {
		peer.mu.Unlock()
		return Stream{}, code
	}
	if len(peer.pending) >= callLimit {
		peer.mu.Unlock()
		return Stream{}, Overload
	}
	peer.next++
	frame.ID = peer.next
	peer.pending[frame.ID] = call
	code := peer.send(frame)
	peer.mu.Unlock()
	defer func() {
		peer.mu.Lock()
		// A sent call keeps its slot until its reply arrives, so neither peer queues frames for more than callLimit calls.
		if call.replied || code != "" {
			delete(peer.pending, frame.ID)
		} else {
			call.abandoned = true
		}
		peer.mu.Unlock()
	}()
	if code != "" {
		return Stream{}, code
	}
	cancellation := envelope{Kind: "cancel", ID: frame.ID, written: make(chan struct{})}
	if op == CommandOp || slackStreamOp(op) {
		disarm := context.AfterFunc(ctx, func() {
			peer.mu.Lock()
			call.canceling = true
			peer.mu.Unlock()
			peer.control(cancellation)
		})
		defer func() {
			// A stream keeps its pending slot until a cancel sent by the callback is written.
			if !disarm() {
				select {
				case <-cancellation.written:
				case <-peer.done:
				}
			}
		}()
	}
	var reply envelope
waiting:
	for {
		select {
		case <-ctx.Done():
			break waiting
		case <-peer.done:
			select {
			case reply = <-call.reply:
			default:
			}
			break waiting
		case reply = <-call.reply:
			break waiting
		case next := <-call.output:
			if head != nil && ctx.Err() == nil {
				if code := head(call.head); code != "" {
					peer.fail(code)
					return Stream{}, code
				}
				head = nil
			}
			if code := peer.consumeOutput(ctx, call, next, output); code != "" {
				if ctx.Err() == nil {
					return Stream{}, code
				}
				break waiting
			}
		}
	}
	if code := contextCode(ctx); code != "" {
		if op == CommandOp {
			if reply.Kind == "" {
				select {
				case <-call.reply:
				case <-peer.done:
				}
			}
			return Stream{}, code
		}
		// The call keeps its pending slot until the cancel is written, so canceled calls cannot fill the write queue.
		switch {
		case slackStreamOp(op):
			// The context callback above sends the cancel of a stream.
		case code == Timeout:
			peer.control(cancellation)
		default:
			select {
			case peer.writes <- cancellation:
			case <-peer.done:
			}
		}
		select {
		case <-cancellation.written:
		case <-peer.done:
		}
		return Stream{}, code
	}
	if reply.Kind == "" {
		return Stream{}, peer.code
	}
	if reply.Error != "" {
		return Stream{}, reply.Error
	}
	decoder := json.NewDecoder(bytes.NewReader(reply.Result))
	decoder.DisallowUnknownFields()
	if len(reply.Result) == 0 || reply.Result[0] != '{' || decoder.Decode(result) != nil {
		return Stream{}, BadFrame
	}
	if code := contextCode(ctx); code != "" {
		return Stream{}, code
	}
	if head != nil {
		if code := head(call.head); code != "" {
			return Stream{}, code
		}
	}
	return Stream{Head: call.head, Body: call.stream.Bytes()}, ""
}

func deadlineLimit(op Operation) time.Duration {
	switch op {
	case SlackRouteOp, SlackCLIReadOp, SlackReaderCallOp, SlackBotReadOp:
		return 10 * time.Minute
	case SlackCollectOp:
		return 20 * time.Minute
	case SlackPostOp, SlackDeleteOp:
		return 5 * time.Minute
	default:
		return maxDeadline
	}
}

func (peer *Peer) write() {
	defer close(peer.writeDone)
	for {
		select {
		case <-peer.done:
			return
		case frame := <-peer.writes:
			timer := time.AfterFunc(5*time.Second, func() { peer.fail(Timeout) })
			code := writeFrame(peer.conn, frame)
			timer.Stop()
			if code != "" {
				peer.fail(code)
				return
			}
			if frame.written != nil {
				close(frame.written)
			}
		}
	}
}

func (peer *Peer) read(ctx context.Context) {
	defer close(peer.readDone)
	for {
		frame, code := readFrame(peer.conn)
		if code != "" {
			peer.fail(code)
			return
		}
		if !peer.dispatch(ctx, frame) {
			peer.fail(BadFrame)
			return
		}
	}
}

func (peer *Peer) dispatch(ctx context.Context, frame envelope) bool {
	peer.mu.Lock()
	defer peer.mu.Unlock()
	select {
	case <-peer.done:
		return false
	default:
	}
	switch frame.Kind {
	case "call":
		if frame.ID <= peer.remote || !outward(!peer.side, frame.Op) {
			return false
		}
		peer.remote = frame.ID
		if len(peer.active) >= callLimit {
			return peer.send(envelope{Kind: "reply", ID: frame.ID, Error: Overload}) == ""
		}
		var requestCtx context.Context
		var cancel context.CancelFunc
		if frame.Deadline == nil {
			requestCtx, cancel = context.WithCancel(ctx)
		} else {
			deadline := time.Now().Add(deadlineLimit(frame.Op))
			if frame.Deadline.Before(deadline) {
				deadline = *frame.Deadline
			}
			requestCtx, cancel = context.WithDeadline(ctx, deadline)
		}
		active := &activeCall{cancel: cancel}
		if frame.Op == CommandOp || slackStreamOp(frame.Op) {
			active.ack = make(chan OutputAck, 1)
			requestCtx = context.WithValue(requestCtx, commandSinkKey{}, peer.commandEmitter(requestCtx, frame.ID, active))
		}
		peer.active[frame.ID] = active
		peer.work.Go(func() { peer.serve(requestCtx, frame, active) })
	case "cancel":
		if frame.ID > peer.remote {
			return false
		}
		if active := peer.active[frame.ID]; active != nil {
			active.cancel()
		}
	case "output_ack":
		active := peer.active[frame.ID]
		if frame.ID > peer.remote {
			return false
		}
		if active == nil {
			return true
		}
		if active.ack == nil || !active.waiting || frame.Seq != active.seq || frame.Ack.Written < 0 || frame.Ack.Written > active.size {
			return false
		}
		active.waiting = false
		active.ack <- *frame.Ack
	case "reply", "event", "output":
		if frame.ID > peer.next {
			return false
		}
		call := peer.pending[frame.ID]
		if call == nil || call.replied {
			return true
		}
		if call.abandoned {
			if frame.Kind == "reply" {
				delete(peer.pending, frame.ID)
			}
			return true
		}
		if frame.Kind == "reply" {
			canceledCommand := call.canceling && (frame.Error == Canceled || frame.Error == Timeout)
			if call.waiting && !canceledCommand {
				return false
			}
			if call.op == RouteOp && frame.Error == "" && call.seq == 0 {
				return false
			}
			if call.op == SlackRouteOp && frame.Error == "" && call.head.Status == 0 {
				return false
			}
			call.replied = true
			call.reply <- frame
			return true
		}
		if frame.Kind == "output" {
			size := outputSize(*frame.Output)
			if call.output == nil || call.waiting || frame.Seq != call.seq+1 || size == 0 || size > ChunkSize ||
				(slackStreamOp(call.op) && len(frame.Output.Stderr) != 0) || (call.op == SlackRouteOp && call.head.Status == 0) {
				return false
			}
			call.seq, call.waiting = frame.Seq, true
			call.output <- frame
			return true
		}
		if call.op == SlackRouteOp {
			if call.head.Status != 0 || frame.Seq != 1 || frame.Event.Head == nil || frame.Event.Head.Status == 0 {
				return false
			}
			call.head = *frame.Event.Head
			return true
		}
		if call.op != RouteOp || frame.Seq != call.seq+1 || (frame.Event.Head != nil) != (frame.Seq == 1) ||
			len(frame.Event.Body) > ChunkSize || call.stream.Len()+len(frame.Event.Body) > MaxResponse {
			return false
		}
		call.seq++
		if frame.Event.Head != nil {
			call.head = *frame.Event.Head
		} else {
			call.stream.Write(frame.Event.Body)
		}
	}
	return true
}

func (peer *Peer) serve(ctx context.Context, call envelope, active *activeCall) {
	var seq uint32
	var total int
	emit := func(event Event) Code {
		if code := contextCode(ctx); code != "" {
			return code
		}
		if call.Op == SlackRouteOp && seq == 0 && event.Head != nil && len(event.Body) == 0 {
			seq++
			return peer.sendWritten(ctx, envelope{Kind: "event", ID: call.ID, Seq: seq, Event: &event})
		}
		if call.Op != RouteOp || (event.Head != nil) != (seq == 0) || len(event.Body) > ChunkSize || total+len(event.Body) > MaxResponse {
			return BadFrame
		}
		seq++
		total += len(event.Body)
		event.Body = bytes.Clone(event.Body)
		return peer.sendWritten(ctx, envelope{Kind: "event", ID: call.ID, Seq: seq, Event: &event})
	}
	reply := envelope{Kind: "reply", ID: call.ID, Error: contextCode(ctx)}
	switch {
	case reply.Error != "":
	case peer.handle == nil:
		reply.Error = Unavailable
	default:
		result, code := peer.handle(ctx, call.Op, call.Args, emit)
		if stopped := contextCode(ctx); stopped != "" {
			code = stopped
		}
		reply.Error = code
		if code == "" {
			var err error
			if reply.Result, err = json.Marshal(result); err != nil {
				reply.Result, reply.Error = nil, BadFrame
			}
		}
	}
	peer.mu.Lock()
	active.cancel()
	delete(peer.active, call.ID)
	peer.mu.Unlock()
	peer.control(reply)
}
