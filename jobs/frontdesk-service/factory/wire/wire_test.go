package wire

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

func checkJSON[Value any](t *testing.T, value Value) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Value
	if err := json.Unmarshal(data, &decoded); err != nil || !reflect.DeepEqual(value, decoded) {
		t.Fatalf("%T round trip: %+v != %+v (%v)", value, value, decoded, err)
	}
}

func TestWireJSON(t *testing.T) {
	checkJSON(t, Init{Version, "id", "daemon", []Operation{QuietOp, HealthOp}})
	checkJSON(t, Ready{Version, factory.Plugin{Name: "id", Ticks: []string{"loop"}}})
	checkJSON(t, Route{"production", json.RawMessage(`{"messages":[]}`)})
	checkJSON(t, Response{200, "application/json"})
	checkJSON(t, Event{Head: &Response{200, "application/json"}})
	checkJSON(t, Event{Body: []byte{0, 255}})
	checkJSON(t, Stream{Head: Response{200, "application/json"}, Body: []byte{0, 255}})
	checkJSON(t, Run{"loop"})
	checkJSON(t, Done{})
	checkJSON(t, QuietAlert{"key", factory.Alert{Title: "alert"}})
	checkJSON(t, HealthAlert{"prefix", factory.FixedZone{Name: "IST", OffsetSeconds: 19800}, factory.Alert{Title: "health"}})
	checkJSON(t, AlertResult{true})
	stamp := time.Date(2026, 12, 5, 1, 2, 3, 4, time.UTC)
	for _, frame := range []envelope{
		{Kind: "call", ID: 1, Op: RouteOp, Deadline: &stamp, Args: json.RawMessage(`{"environment":"production"}`)},
		{Kind: "reply", ID: 1, Result: json.RawMessage(`{}`)},
		{Kind: "reply", ID: 1, Error: PeerExit},
		{Kind: "reply", ID: 1, Error: Canceled},
		{Kind: "event", ID: 1, Seq: 1, Event: &Event{Head: &Response{Status: 200}}},
		{Kind: "event", ID: 1, Seq: 2, Event: &Event{Body: []byte{0, 255}}},
		{Kind: "cancel", ID: 1},
		{Kind: "log", Level: "info", Message: "ready"},
	} {
		var output bytes.Buffer
		if code := writeFrame(&output, frame); code != "" {
			t.Fatal(code)
		}
		if decoded, code := readFrame(&output); code != "" || !reflect.DeepEqual(decoded, frame) {
			t.Fatalf("frame round trip: %+v != %+v (%v)", frame, decoded, code)
		}
	}
}

func TestWireRoutePreservesRawBody(t *testing.T) {
	body := json.RawMessage("{\n  \"messages\": [\"<>&\xff\uFFFD\u2028\"]\n}")
	args, err := (Route{Environment: "staging", Body: body}).marshalArgs()
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	var output bytes.Buffer
	if code := writeFrame(&output, envelope{Kind: "call", ID: 1, Op: RouteOp, Deadline: &deadline, Args: args}); code != "" {
		t.Fatal(code)
	}
	frame, code := readFrame(&output)
	if code != "" {
		t.Fatal(code)
	}
	route, code := Decode[Route](frame.Args)
	if code != "" || route.Environment != "staging" || !bytes.Equal(route.Body, body) {
		t.Fatalf("route body changed: %q != %q (%s)", route.Body, body, code)
	}
}

type prefixOnly struct {
	prefix   *bytes.Reader
	readPast bool
}

func (reader *prefixOnly) Read(out []byte) (int, error) {
	if reader.prefix.Len() == 0 {
		reader.readPast = true
		return 0, io.EOF
	}
	return reader.prefix.Read(out)
}

func TestWireFrameLimit(t *testing.T) {
	var size [4]byte
	for _, length := range []uint32{0, MaxFrame + 1} {
		binary.BigEndian.PutUint32(size[:], length)
		reader := &prefixOnly{prefix: bytes.NewReader(size[:])}
		if _, code := readFrame(reader); code != BadFrame || reader.readPast {
			t.Fatalf("length %d: %s, read past prefix: %v", length, code, reader.readPast)
		}
	}
}

func TestWireBadFrame(t *testing.T) {
	for _, data := range []string{"x", `{"kind":"other"}`, `{"kind":"reply","id":1,"error":"stale","result":{}}`, "\xff"} {
		var size [4]byte
		binary.BigEndian.PutUint32(size[:], uint32(len(data)))
		if _, code := readFrame(io.MultiReader(bytes.NewReader(size[:]), strings.NewReader(data))); code != BadFrame {
			t.Fatalf("%q: %s", data, code)
		}
	}
}

func closePeers(peers ...*Peer) {
	for _, peer := range peers {
		peer.Close()
	}
	for _, peer := range peers {
		peer.Wait()
	}
}

func TestWireDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local, remote := Loopback()
		defer local.Close()
		called := make(chan struct{}, 1)
		worker := NewPeer(remote, Worker, func(context.Context, Operation, json.RawMessage, Emit) (any, Code) {
			called <- struct{}{}
			return Done{}, ""
		})
		defer closePeers(worker)
		expired := time.Now().Add(-time.Second)
		if code := writeFrame(local, envelope{Kind: "call", ID: 1, Op: InitOp, Deadline: &expired, Args: json.RawMessage(`{}`)}); code != "" {
			t.Fatal(code)
		}
		if response, code := readFrame(local); code != "" || response.Error != Timeout || len(called) != 0 {
			t.Fatalf("expired call dispatched: %+v, %s, %d calls", response, code, len(called))
		}
	})
	synctest.Test(t, func(t *testing.T) {
		local, remote := Loopback()
		defer remote.Close()
		core := NewPeer(local, Core, nil)
		defer closePeers(core)
		go func() {
			_, _ = readFrame(remote)
			_, _ = readFrame(remote)
		}()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, code := core.Call(ctx, InitOp, Init{}, &Done{}); code != Timeout {
			t.Fatalf("unresponsive peer: %s", code)
		}
	})
}

func TestWireCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local, remote := Loopback()
		started, stopped := make(chan struct{}), make(chan struct{})
		worker := NewPeer(remote, Worker, func(ctx context.Context, _ Operation, _ json.RawMessage, _ Emit) (any, Code) {
			close(started)
			<-ctx.Done()
			close(stopped)
			return Done{}, ""
		})
		core := NewPeer(local, Core, nil)
		defer closePeers(core, worker)
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan Code, 1)
		go func() {
			_, code := core.Call(ctx, RunOp, Run{"loop"}, &Done{})
			result <- code
		}()
		<-started
		cancel()
		if code := <-result; code != Canceled {
			t.Fatal(code)
		}
		select {
		case <-stopped:
		case <-time.After(time.Second):
			t.Fatal("remote loop not canceled")
		}
	})
}

func TestWireCanceledBeforeSend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local, remote := Loopback()
		defer remote.Close()
		core := NewPeer(local, Core, nil)
		defer closePeers(core)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, code := core.Call(ctx, PingOp, Done{}, &Done{}); code != Canceled {
			t.Fatal(code)
		}
		synctest.Wait()
		select {
		case <-core.Done():
			t.Fatal("cancellation closed the peer")
		default:
		}
		reader := remote.(interface{ SetReadDeadline(time.Time) error })
		if err := reader.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		var sent [1]byte
		if count, err := remote.Read(sent[:]); count != 0 || err == nil {
			t.Fatalf("pre-canceled call wrote to the wire: %d bytes (%v)", count, err)
		}
	})
}

func TestWireCanceledCallsLeaveRoomForReplies(t *testing.T) {
	call := func(ctx context.Context, core *Peer) { _, _ = core.Call(ctx, PingOp, Done{}, &Done{}) }
	stream := func(ctx context.Context, core *Peer) {
		_ = core.SlackStream(ctx, SlackCollectOp, Done{}, &Done{}, io.Discard)
	}
	for _, row := range []struct {
		name    string
		replied bool
		call    func(context.Context, *Peer)
	}{{"call", false, call}, {"replied call", true, call}, {"slack stream", false, stream}} {
		t.Run(row.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				core, remote := stalledPeer(t)
				if row.replied {
					cancels := make([]context.CancelFunc, callLimit)
					for i := range cancels {
						var ctx context.Context
						ctx, cancels[i] = context.WithCancel(t.Context())
						go row.call(ctx, core)
						if frame, code := readFrame(remote); code != "" || frame.Kind != "call" {
							t.Fatalf("read call: %+v, %s", frame, code)
						}
					}
					for _, cancel := range cancels {
						cancel()
					}
					synctest.Wait()
					for id := range uint64(callLimit) {
						if code := writeFrame(remote, envelope{Kind: "reply", ID: id + 1, Error: Canceled}); code != "" {
							t.Fatal(code)
						}
					}
				}
				checkRoomForReply(t, core, remote, row.call)
			})
		})
	}
}

// blocker holds a call in its result decoding or output write until release closes.
type blocker struct{ entered, release chan struct{} }

func (block *blocker) UnmarshalJSON([]byte) error {
	close(block.entered)
	<-block.release
	return nil
}

func (block *blocker) Write(data []byte) (int, error) {
	close(block.entered)
	<-block.release
	return len(data), nil
}

func TestWireStreamCanceledAfterReplyKeepsItsSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		core, remote := stalledPeer(t)
		release := make(chan struct{})
		cancels := make([]context.CancelFunc, callLimit)
		results := make([]*blocker, callLimit)
		for i := range cancels {
			var ctx context.Context
			ctx, cancels[i] = context.WithCancel(t.Context())
			results[i] = &blocker{make(chan struct{}), release}
			go func() { _ = core.SlackStream(ctx, SlackCollectOp, Done{}, results[i], io.Discard) }()
			if frame, code := readFrame(remote); code != "" || frame.Kind != "call" {
				t.Fatalf("read call: %+v, %s", frame, code)
			}
		}
		for i, cancel := range cancels {
			if code := writeFrame(remote, envelope{Kind: "reply", ID: uint64(i + 1), Result: json.RawMessage(`{}`)}); code != "" {
				t.Fatal(code)
			}
			<-results[i].entered
			cancel()
		}
		close(release)
		synctest.Wait()
		checkRoomForReply(t, core, remote, func(ctx context.Context, core *Peer) { _, _ = core.Call(ctx, PingOp, Done{}, &Done{}) })
	})
}

func TestWireStreamCanceledDuringOutputKeepsItsSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		core, remote := stalledPeer(t)
		release := make(chan struct{})
		cancels := make([]context.CancelFunc, callLimit)
		for i := range cancels {
			var ctx context.Context
			ctx, cancels[i] = context.WithCancel(t.Context())
			out := &blocker{make(chan struct{}), release}
			go func() { _ = core.SlackStream(ctx, SlackCollectOp, Done{}, &Done{}, out) }()
			if frame, code := readFrame(remote); code != "" || frame.Kind != "call" {
				t.Fatalf("read call: %+v, %s", frame, code)
			}
			if code := writeFrame(remote, envelope{Kind: "output", ID: uint64(i + 1), Seq: 1, Output: &factory.CommandOutput{Stdout: []byte("x")}}); code != "" {
				t.Fatal(code)
			}
			<-out.entered
		}
		for _, cancel := range cancels {
			cancel()
			if frame, code := readFrame(remote); code != "" || frame.Kind != "cancel" {
				t.Fatalf("read cancel: %+v, %s", frame, code)
			}
		}
		close(release)
		synctest.Wait()
		checkRoomForReply(t, core, remote, func(ctx context.Context, core *Peer) { _, _ = core.Call(ctx, PingOp, Done{}, &Done{}) })
	})
}

func TestWireCanceledCallKeepsItsSlotUntilReplied(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		core, remote := stalledPeer(t)
		for range callLimit {
			ctx, cancel := context.WithCancel(t.Context())
			go func() { _, _ = core.Call(ctx, PingOp, Done{}, &Done{}) }()
			if frame, code := readFrame(remote); code != "" || frame.Kind != "call" {
				t.Fatalf("read call: %+v, %s", frame, code)
			}
			cancel()
			if frame, code := readFrame(remote); code != "" || frame.Kind != "cancel" {
				t.Fatalf("read cancel: %+v, %s", frame, code)
			}
		}
		synctest.Wait()
		if _, code := core.Call(t.Context(), PingOp, Done{}, &Done{}); code != Overload {
			t.Fatalf("call while canceled calls wait for replies: got %q, want %q", code, Overload)
		}
		if code := writeFrame(remote, envelope{Kind: "reply", ID: 1, Error: Canceled}); code != "" {
			t.Fatal(code)
		}
		synctest.Wait()
		go func() { _, _ = core.Call(t.Context(), PingOp, Done{}, &Done{}) }()
		if frame, code := readFrame(remote); code != "" || frame.Kind != "call" {
			t.Fatalf("call after a reply freed a slot: %+v, %s", frame, code)
		}
	})
}

func TestWireLocalCallsAndIncomingStreamsFitTheWriteQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		core, remote := stalledPeer(t)
		for range callLimit {
			ctx, cancel := context.WithCancel(t.Context())
			go func() { _, _ = core.Call(ctx, PingOp, Done{}, &Done{}) }()
			synctest.Wait()
			cancel()
			synctest.Wait()
		}
		deadline := time.Now().Add(time.Minute)
		for _, frame := range []envelope{{Kind: "call", Op: ReadStateOp, Deadline: &deadline, Args: json.RawMessage(`{}`)}, {Kind: "cancel"}} {
			for id := range uint64(callLimit) {
				frame.ID = id + 1
				if code := writeFrame(remote, frame); code != "" {
					<-core.Done()
					t.Fatalf("local calls and incoming streams filled the write queue of a stalled writer: %s", core.code)
				}
			}
			synctest.Wait()
		}
		select {
		case <-core.Done():
			t.Fatalf("local calls and incoming streams filled the write queue of a stalled writer: %s", core.code)
		default:
		}
	})
}

// stalledPeer returns a core peer whose remote end reads nothing unless the test reads it.
func stalledPeer(t *testing.T) (*Peer, io.ReadWriteCloser) {
	local, remote := Loopback()
	core := NewPeer(local, Core, func(ctx context.Context, op Operation, _ json.RawMessage, _ Emit) (any, Code) {
		if slackStreamOp(op) {
			_, _ = EmitCommand(ctx, factory.CommandOutput{Stdout: []byte("x")})
		}
		return AlertResult{}, ""
	})
	t.Cleanup(func() {
		closePeers(core)
		_ = remote.Close()
	})
	return core, remote
}

func checkRoomForReply(t *testing.T, core *Peer, remote io.ReadWriteCloser, call func(context.Context, *Peer)) {
	for range 4 * callLimit {
		ctx, cancel := context.WithCancel(t.Context())
		go call(ctx, core)
		synctest.Wait()
		cancel()
		synctest.Wait()
	}
	deadline := time.Now().Add(time.Second)
	if code := writeFrame(remote, envelope{Kind: "call", ID: 1, Op: QuietOp, Deadline: &deadline, Args: json.RawMessage(`{}`)}); code != "" {
		t.Fatal(code)
	}
	synctest.Wait()
	select {
	case <-core.Done():
		t.Fatalf("canceled calls filled the write queue of a stalled writer: %s", core.code)
	default:
	}
}

func TestWireReverseAndOverload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local, remote := Loopback()
		gate := make(chan struct{})
		entered := make(chan struct{}, callLimit)
		chunk := bytes.Repeat([]byte("b"), ChunkSize)
		core := NewPeer(local, Core, func(_ context.Context, op Operation, _ json.RawMessage, _ Emit) (any, Code) {
			return AlertResult{Accepted: op == QuietOp}, ""
		})
		var worker *Peer
		worker = NewPeer(remote, Worker, func(ctx context.Context, _ Operation, _ json.RawMessage, emit Emit) (any, Code) {
			entered <- struct{}{}
			<-gate
			var result AlertResult
			if _, code := worker.Call(ctx, QuietOp, QuietAlert{}, &result); code != "" || !result.Accepted {
				return nil, Unavailable
			}
			if code := emit(Event{Head: &Response{Status: 200}}); code != "" {
				return nil, code
			}
			for range MaxResponse / ChunkSize {
				if code := emit(Event{Body: chunk}); code != "" {
					return nil, code
				}
			}
			return Done{}, ""
		})
		defer closePeers(core, worker)
		results := make(chan Code, callLimit)
		for range callLimit {
			go func() {
				var result Done
				stream, code := core.Call(t.Context(), RouteOp, Route{}, &result)
				if code == "" && (stream.Head.Status != 200 || !bytes.Equal(stream.Body, bytes.Repeat(chunk, MaxResponse/ChunkSize))) {
					code = BadFrame
				}
				results <- code
			}()
		}
		for range callLimit {
			<-entered
		}
		if _, code := core.Call(t.Context(), RouteOp, Route{}, &Done{}); code != Overload {
			close(gate)
			t.Fatalf("extra call: %s", code)
		}
		close(gate)
		for range callLimit {
			if code := <-results; code != "" {
				t.Fatalf("reverse call: %s", code)
			}
		}
	})
}
