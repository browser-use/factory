// Package wire implements the private, bidirectional factory plugin protocol.
package wire

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"time"
	"unicode/utf8"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

const (
	Version     = 3
	MaxBody     = 16 << 20
	MaxFrame    = 24 << 20
	MaxResponse = 64 << 10
)

type Code string

func (code Code) Error() string { return string(code) }

const (
	NotExist    Code = "not_exist"
	Unavailable Code = "unavailable"
	Timeout     Code = "timeout"
	Canceled    Code = "canceled"
	Overload    Code = "overload"
	PeerExit    Code = "peer_exit"
	BadFrame    Code = "bad_frame"
)

type Operation string

const (
	MetricsOp           Operation = "metrics"
	InitOp              Operation = "init"
	RouteOp             Operation = "route"
	RunOp               Operation = "run"
	PingOp              Operation = "ping"
	QuietOp             Operation = "raise_quiet_alert"
	HealthOp            Operation = "raise_health_alert"
	ListOpenAlertsOp    Operation = "list_open_alerts"
	RaiseCheckedAlertOp Operation = "raise_checked_alert"
	ReportOp            Operation = "report"
	CommandOp           Operation = "command"
)

func longLived(op Operation) bool { return op == RunOp || op == CommandOp }

type Init struct {
	Version int         `json:"version"`
	Plugin  string      `json:"plugin"`
	Profile string      `json:"profile"`
	Grants  []Operation `json:"grants"`
}

type CustomerInit struct {
	Init
}

// OpenAlerts is a list of open alerts. Missing reports that the store does not exist, which callers may treat
// differently from any other failed read.
type OpenAlerts struct {
	Read    bool                `json:"read"`
	Missing bool                `json:"missing,omitempty"`
	Alerts  []factory.OpenAlert `json:"alerts"`
}

type Report struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Tag   string `json:"tag"`
}

type Effect struct {
	Applied bool `json:"applied"`
}

type Ready struct {
	Version    int            `json:"version"`
	Descriptor factory.Plugin `json:"descriptor"`
}

type Route struct {
	Environment string          `json:"environment"`
	Body        json.RawMessage `json:"body,omitempty"`
}

func (route Route) marshalArgs() ([]byte, error) {
	args, err := json.Marshal(Route{Environment: route.Environment})
	if err != nil || len(route.Body) == 0 {
		return args, err
	}
	args = append(args[:len(args)-1], `,"body":`...)
	args = append(args, route.Body...)
	return append(args, '}'), nil
}

type Response struct {
	Status      int    `json:"status"`
	ContentType string `json:"content_type"`
}

type Event struct {
	Head *Response `json:"head,omitempty"`
	Body []byte    `json:"body,omitempty"`
}

type Run struct {
	Loop string `json:"loop"`
}

type Done struct{}

type Command struct {
	Name string   `json:"name"`
	Argv [][]byte `json:"argv"`
}

type CommandExit struct {
	ExitCode *int `json:"exitCode"`
}

type WriteFailure string

const (
	WriteFailed  WriteFailure = "write_failed"
	WriteShort   WriteFailure = "short_write"
	WritePipe    WriteFailure = "broken_pipe"
	WriteClosed  WriteFailure = "closed_pipe"
	WriteFileEnd WriteFailure = "closed_file"
)

type OutputAck struct {
	Written int          `json:"written"`
	Failure WriteFailure `json:"failure,omitempty"`
}

type QuietAlert struct {
	Key   string        `json:"key"`
	Alert factory.Alert `json:"alert"`
}

type HealthAlert struct {
	Prefix string            `json:"prefix"`
	Zone   factory.FixedZone `json:"zone"`
	Alert  factory.Alert     `json:"alert"`
}

type AlertResult struct {
	Accepted bool `json:"accepted"`
}

type envelope struct {
	Kind     string                 `json:"kind"`
	ID       uint64                 `json:"id,omitempty"`
	Op       Operation              `json:"op,omitempty"`
	Deadline *time.Time             `json:"deadline,omitempty"`
	Args     json.RawMessage        `json:"args,omitempty"`
	Result   json.RawMessage        `json:"result,omitempty"`
	Error    Code                   `json:"error,omitempty"`
	Seq      uint32                 `json:"seq,omitempty"`
	Event    *Event                 `json:"event,omitempty"`
	Level    string                 `json:"level,omitempty"`
	Message  string                 `json:"code,omitempty"`
	Output   *factory.CommandOutput `json:"output,omitempty"`
	Ack      *OutputAck             `json:"ack,omitempty"`
	written  chan struct{}
}

func (frame envelope) valid() bool {
	if (frame.Kind == "output") != (frame.Output != nil) || (frame.Kind == "output_ack") != (frame.Ack != nil) {
		return false
	}
	switch frame.Kind {
	case "call":
		return frame.ID != 0 && frame.Op != "" && len(frame.Args) != 0 && longLived(frame.Op) == (frame.Deadline == nil) &&
			frame.Result == nil && frame.Error == "" && frame.Seq == 0 && frame.Event == nil && frame.Level == "" && frame.Message == ""
	case "reply", "event", "cancel", "log", "output", "output_ack":
		if frame.Op != "" || frame.Deadline != nil || frame.Args != nil {
			return false
		}
	default:
		return false
	}
	if frame.Kind == "log" {
		return frame.ID == 0 && frame.Result == nil && frame.Error == "" && frame.Seq == 0 && frame.Event == nil &&
			(frame.Level == "info" || frame.Level == "warn" || frame.Level == "error") && len(frame.Message) <= 64
	}
	if frame.ID == 0 || frame.Level != "" || frame.Message != "" {
		return false
	}
	switch frame.Kind {
	case "output":
		return frame.Error == "" && frame.Result == nil && frame.Event == nil && frame.Seq != 0
	case "output_ack":
		return frame.Error == "" && frame.Result == nil && frame.Event == nil && frame.Seq != 0 && frame.Ack.Failure.valid()
	}
	if frame.Kind == "event" {
		return frame.Error == "" && frame.Result == nil && frame.Seq != 0 && frame.Event != nil &&
			(frame.Event.Head != nil && frame.Event.Body == nil || frame.Event.Head == nil && len(frame.Event.Body) > 0)
	}
	if frame.Seq != 0 || frame.Event != nil {
		return false
	}
	if frame.Kind == "cancel" {
		return frame.Error == "" && frame.Result == nil
	}
	switch frame.Error {
	case "":
		return len(frame.Result) != 0
	case NotExist, Unavailable, Timeout, Canceled, Overload, PeerExit, BadFrame:
		return frame.Result == nil
	default:
		return false
	}
}

func readFrame(reader io.Reader) (envelope, Code) {
	var frame envelope
	var size [4]byte
	if _, err := io.ReadFull(reader, size[:]); err != nil {
		if err == io.ErrUnexpectedEOF {
			return frame, BadFrame
		}
		return frame, PeerExit
	}
	length := binary.BigEndian.Uint32(size[:])
	if length == 0 || length > MaxFrame {
		return frame, BadFrame
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(reader, data); err != nil {
		return envelope{}, BadFrame
	}
	metadata, args, split := bytes.Cut(data, []byte{'\n'})
	if !utf8.Valid(metadata) || json.Unmarshal(metadata, &frame) != nil || split != (frame.Kind == "call" && frame.Op == RouteOp) {
		return envelope{}, BadFrame
	}
	if split {
		if frame.Args != nil || !json.Valid(args) {
			return envelope{}, BadFrame
		}
		frame.Args = args
	}
	if !frame.valid() {
		return envelope{}, BadFrame
	}
	return frame, ""
}

func writeFrame(writer io.Writer, frame envelope) Code {
	if !frame.valid() {
		return BadFrame
	}
	var args json.RawMessage
	if frame.Kind == "call" && frame.Op == RouteOp {
		args, frame.Args = frame.Args, nil
	}
	data, err := json.Marshal(frame)
	if args != nil {
		data = append(data, '\n')
	}
	length := len(data) + len(args)
	if err != nil || length > MaxFrame {
		return BadFrame
	}
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(length))
	if _, err := writer.Write(size[:]); err != nil {
		return PeerExit
	}
	if _, err := writer.Write(data); err != nil {
		return PeerExit
	}
	if args != nil {
		if _, err := writer.Write(args); err != nil {
			return PeerExit
		}
	}
	return ""
}
