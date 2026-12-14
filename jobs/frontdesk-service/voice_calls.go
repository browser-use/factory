package frontdesk

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Voice calls: one row per call, so who talked, on which device and engine, and for how long can be read back (task
// voice-call-guard). The service writes the start when it mints the call (POST /factory/voice/call) and the latest it
// can end, the engine's session limit; the page reports the end and why (POST /factory/voice/end). A call whose end
// never arrives (an app quit mid-call, or a build before the apps reported ends) shows its limit; a Gemini call the app
// resumes on new tokens may run past it. `frontdesk-service voice-calls` reads them.
const voiceCallSchema = `
CREATE TABLE IF NOT EXISTS voice_calls (
	call    TEXT NOT NULL,              -- the page's id for the call; a reused one still gets its own row
	person  TEXT NOT NULL,
	desk    TEXT NOT NULL,
	device  TEXT NOT NULL,              -- "browser", or a device key's kind and name ("iPhone: Admin's iPhone")
	engine  TEXT NOT NULL,
	started TEXT NOT NULL,
	expires TEXT NOT NULL,              -- the engine's session limit: the latest the call can end
	ended   TEXT NOT NULL DEFAULT '',
	reason  TEXT NOT NULL DEFAULT ''    -- why it ended: one of voiceEndReasons
);
CREATE INDEX IF NOT EXISTS voice_calls_started ON voice_calls (started);`

// A call log write finishes even when the browser goes away mid-request, within a bound: the start's is short, since the
// minted call waits for it and the page gives up on the whole request after 15 seconds; a real write takes milliseconds.
const (
	voiceStartWrite = 2 * time.Second
	voiceEndWrite   = 10 * time.Second
)

// voiceEndReasons are why a call ends: the person's End, five minutes with nothing said, the engine dropping it, or the
// page closing.
var voiceEndReasons = []string{"user", "silence", "engine", "page closed"}

// voiceEndDetail bounds an end's detail, in characters: a close code and the engine's short reason.
const voiceEndDetail = 200

// voiceCallLimit is the longest a call can last on each engine: GPT-Live's sessions end at 60 minutes, and a Gemini
// call's token lasts 30 (factory_voice.go).
var voiceCallLimit = map[string]time.Duration{"gpt-live": 60 * time.Minute, "gemini-live": 30 * time.Minute}

// voiceDevice names what a call came from: a device key's kind and name, or a browser session.
func voiceDevice(r *http.Request) string {
	if user, _ := gateUserFrom(r); user.Device != "" {
		return user.DeviceKind + ": " + user.Device
	}
	return "browser"
}

// logVoiceCall writes a call's start; id is the page's own call id, or one made here for a client that sends none. A
// failed write costs only the log line, never the call.
func (s *server) logVoiceCall(ctx context.Context, r *http.Request, id, engine string, started time.Time) {
	if s.cfg.store == nil {
		return
	}
	if id == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		id = hex.EncodeToString(b)
	}
	person := factoryViewer(r)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), voiceStartWrite)
	defer cancel()
	_, err := s.cfg.store.writer.ExecContext(ctx, `INSERT INTO voice_calls (call, person, desk, device, engine, started, expires)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, id, person, cmp.Or(r.URL.Query().Get("desk"), person), voiceDevice(r),
		engine, started.UTC().Format(timeFormat), started.Add(voiceCallLimit[engine]).UTC().Format(timeFormat))
	if err != nil {
		slog.Warn("factory.voice_call_log_failed", "err", err)
	}
}

// factoryVoiceEnd records why and when the person's call ended: {"call": "<id>", "reason": "<one of voiceEndReasons>",
// "detail": "<what broke, optional>"}, the detail kept with the reason ("engine (socket closed 1011: …)"). Only the first
// end counts, and only on the person's own call: the newest open one with that id.
func (s *server) factoryVoiceEnd(w http.ResponseWriter, r *http.Request) {
	ended := time.Now()
	if !factoryDesk(w, r) {
		return
	}
	// 200 characters of detail escape to at most 2,400 bytes of JSON (two \uXXXX per character outside the BMP)
	fields := factoryBody(w, r, 4096, true, "call", "reason", "detail")
	// one line of printable text: voice-calls prints it to a terminal
	detail := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, fields.text("detail"))), " ")
	if fields == nil || !voiceCallID.MatchString(fields.text("call")) || !slices.Contains(voiceEndReasons, fields.text("reason")) ||
		utf8.RuneCountInString(detail) > voiceEndDetail {
		factoryError(w, 422, `body must be {"call": "<call id>", "reason": "user", "silence", "engine" or "page closed", "detail": "<up to 200 characters>" (optional)}`)
		return
	}
	reason := fields.text("reason")
	if detail != "" {
		reason += " (" + detail + ")"
	}
	if s.cfg.store == nil {
		factoryError(w, 503, factoryUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), voiceEndWrite)
	defer cancel()
	if _, err := s.cfg.store.writer.ExecContext(ctx, `UPDATE voice_calls SET ended = ?, reason = ? WHERE rowid =
		(SELECT rowid FROM voice_calls WHERE call = ? AND person = ? AND ended = '' ORDER BY started DESC LIMIT 1)`, ended.UTC().Format(timeFormat), reason,
		fields.text("call"), factoryViewer(r)); err != nil {
		factoryError(w, 503, factoryUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// voiceCallRow is one logged call. Ended is the reported end, or the session limit when none came (Reason "no end
// reported"); a call whose limit is still ahead and that reported no end may be live, and has no end yet.
type voiceCallRow struct {
	Call    string    `json:"call"`
	Person  string    `json:"person"`
	Desk    string    `json:"desk"`
	Device  string    `json:"device"`
	Engine  string    `json:"engine"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
	Minutes float64   `json:"minutes"`
	Reason  string    `json:"reason"`
}

// voiceCalls reads the calls started at or after since, newest first, at most limit of them.
func (s *store) voiceCalls(ctx context.Context, since time.Time, limit int, now time.Time) ([]voiceCallRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT call, person, desk, device, engine, started, expires, ended, reason FROM voice_calls
		WHERE started >= ? ORDER BY started DESC LIMIT ?`, since.UTC().Format(timeFormat), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []voiceCallRow
	for rows.Next() {
		var c voiceCallRow
		var started, expires, ended string
		if err := rows.Scan(&c.Call, &c.Person, &c.Desk, &c.Device, &c.Engine, &started, &expires, &ended, &c.Reason); err != nil {
			return nil, err
		}
		if c.Started, err = time.Parse(timeFormat, started); err != nil {
			return nil, err
		}
		end := ended
		if end == "" {
			end = expires
		}
		if c.Ended, err = time.Parse(timeFormat, end); err != nil {
			return nil, err
		}
		switch {
		case ended == "" && c.Ended.After(now):
			c.Ended, c.Reason = time.Time{}, "live or no end reported"
			c.Minutes = now.Sub(c.Started).Minutes()
		case ended == "":
			c.Reason = "no end reported"
			c.Minutes = c.Ended.Sub(c.Started).Minutes()
		default:
			c.Minutes = c.Ended.Sub(c.Started).Minutes()
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// runVoiceCalls prints the logged calls, newest first, then the minutes by engine and device.
func runVoiceCalls(ctx context.Context, st *store, args []string, out io.Writer, now time.Time) error {
	flags := flag.NewFlagSet("voice-calls", flag.ContinueOnError)
	today := flags.Bool("today", false, "only calls started since midnight IST")
	limit := flags.Int("n", 50, "at most this many calls")
	asJSON := flags.Bool("json", false, "print the calls as JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *limit < 1 {
		return errors.New("-n must be at least 1")
	}
	var since time.Time
	if *today {
		local := now.In(ist)
		since = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, ist)
	}
	calls, err := st.voiceCalls(ctx, since, *limit, now)
	if err != nil {
		return err
	}
	if *asJSON {
		if calls == nil {
			calls = []voiceCallRow{}
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(calls)
	}
	if len(calls) == 0 {
		_, _ = fmt.Fprintln(out, "no voice calls")
		return nil
	}
	total := map[string]float64{}
	for _, c := range calls {
		end := "open"
		if !c.Ended.IsZero() {
			end = c.Ended.In(ist).Format("15:04")
		}
		_, _ = fmt.Fprintf(out, "%s-%s IST  %5.1f min  %-11s  %-22s  %-26s  desk %s  %s\n", c.Started.In(ist).Format("2 Jan 15:04"), end,
			c.Minutes, c.Engine, c.Reason, c.Device, c.Desk, c.Person)
		total[c.Engine+" on "+c.Device] += c.Minutes
	}
	for _, k := range slices.Sorted(maps.Keys(total)) {
		_, _ = fmt.Fprintf(out, "total %s: %.1f min\n", k, total[k])
	}
	return nil
}
