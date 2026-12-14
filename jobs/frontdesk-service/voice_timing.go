package frontdesk

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Voice timing: when each moment of every voice call's turns happened, so the slow steps can be found and made faster
// (task voice-timing). A turn runs from the person's words to the end of Post's answer. Only times are kept: no audio
// and no words. The page sends each turn once it ends (POST /factory/voice/turn); `frontdesk-service voice-timing` reads
// them back with the gaps between the moments.
const voiceTurnSchema = `
CREATE TABLE IF NOT EXISTS voice_turns (
	call    TEXT NOT NULL,
	turn    INTEGER NOT NULL,
	at      TEXT NOT NULL,              -- when the turn was stored
	person  TEXT NOT NULL,
	desk    TEXT NOT NULL,
	engine  TEXT NOT NULL,
	message TEXT NOT NULL DEFAULT '',   -- the spoken message the turn handed to the desk, '' when the engine answered itself
	marks   TEXT NOT NULL,              -- {"<moment>": unix ms}, the moments known
	said    TEXT NOT NULL DEFAULT '',   -- the hex SHA-256 of the desk's reply the call said back, '' when none (voice_seed.go)
	PRIMARY KEY (call, turn)
);`

// voicePageMarks are the moments the page sees, on its own monotonic clock (performance.now): the last of the person's words,
// Post's first words, the engine handing the request off, the words going to the desk, the page finding the desk's reply,
// Post's first words after it, and Post's last words.
var voicePageMarks = []string{"speech_end", "first_voice", "handoff", "sent", "reply_seen", "answer_voice", "voice_end"}

// voiceDeskMarks are on the service's clock, read by the page from the chat it already polls: when the spoken message was
// stored, when the desk's turn started (its reply's time less the turn's work) and when its reply was written.
var voiceDeskMarks = []string{"delivered", "reply_start", "reply_end"}

// voiceGaps are the steps of a turn, in order, each from one moment to the next.
var voiceGaps = []struct{ name, from, to string }{
	{"first_voice", "speech_end", "first_voice"},   // until Post says anything, its acknowledgement included
	{"handoff", "speech_end", "handoff"},           // the engine deciding to ask the desk
	{"settle", "handoff", "sent"},                  // the page waiting for the request's last words
	{"post", "sent", "delivered"},                  // the message reaching the service
	{"desk_pickup", "delivered", "reply_start"},    // the desk's session starting its turn
	{"desk_work", "reply_start", "reply_end"},      // the desk writing its reply
	{"reply_poll", "reply_end", "reply_seen"},      // the page finding the reply
	{"answer_voice", "reply_seen", "answer_voice"}, // the engine starting to say it
	{"answer", "speech_end", "answer_voice"},       // the whole wait for the desk's answer
}

var (
	voiceCallID   = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)
	voiceSaidHash = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// migrateVoiceTurnSaid adds the said column to a voice_turns table made before it. Two processes opening the store at
// once may both add it: the one that finds it there already is fine.
func migrateVoiceTurnSaid(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, "ALTER TABLE voice_turns ADD COLUMN said TEXT NOT NULL DEFAULT ''")
	if err != nil && strings.Contains(err.Error(), "duplicate column name") {
		return nil
	}
	return err
}

const (
	maxVoiceTurn = 10_000
	// a moment older than this is not from a turn that just ended
	voiceMarkWindow = 6 * time.Hour
)

type voiceTurnBody struct {
	Call    string               `json:"call"`
	Turn    int                  `json:"turn"`
	Engine  string               `json:"engine"`
	Message string               `json:"message"`
	Now     float64              `json:"now"`
	Page    map[string]float64   `json:"page"`
	Desk    map[string]time.Time `json:"desk"`
	// Said is the hex SHA-256 of the reply text the page handed its engine to say (task voice-seed-context): no words.
	Said string `json:"said"`
}

// voiceMarks puts every moment on the service's clock in unix ms: a page moment is that long before received, the page's
// now; a desk moment is already on it.
func (b voiceTurnBody) marks(received time.Time) (map[string]int64, error) {
	out := map[string]int64{}
	for name, t := range b.Page {
		ago := b.Now - t
		if !slices.Contains(voicePageMarks, name) || t < 0 || ago < 0 || ago > float64(voiceMarkWindow.Milliseconds()) {
			return nil, fmt.Errorf("bad page moment %q", name)
		}
		out[name] = received.UnixMilli() - int64(ago)
	}
	for name, t := range b.Desk {
		// the service wrote these before the page sent them: none is later than now, none older than the window
		if !slices.Contains(voiceDeskMarks, name) || t.After(received) || received.Sub(t) > voiceMarkWindow {
			return nil, fmt.Errorf("bad desk moment %q", name)
		}
		out[name] = t.UnixMilli()
	}
	return out, nil
}

// factoryVoiceTurn stores one finished turn of a voice call.
func (s *server) factoryVoiceTurn(w http.ResponseWriter, r *http.Request) {
	received := time.Now()
	if !factoryDesk(w, r) {
		return
	}
	var body voiceTurnBody
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	err := dec.Decode(&body)
	if err == nil && dec.Decode(new(any)) != io.EOF {
		err = errors.New("more than one JSON value")
	}
	_, engine := voiceEngines[body.Engine]
	var marks map[string]int64
	if err == nil {
		marks, err = body.marks(received)
	}
	if err != nil || !engine || !voiceCallID.MatchString(body.Call) || body.Turn < 1 || body.Turn > maxVoiceTurn ||
		body.Message != "" && !messageID.MatchString(body.Message) || len(marks) == 0 || body.Said != "" && (body.Message == "" || !voiceSaidHash.MatchString(body.Said)) {
		factoryError(w, 422, `body must be {"call", "turn", "engine", "message", "now", "page": {moment: ms}, "desk": {moment: time}}`)
		return
	}
	if s.cfg.store == nil {
		factoryError(w, 503, factoryUnavailable)
		return
	}
	person := factoryViewer(r)
	desk := cmp.Or(r.URL.Query().Get("desk"), person)
	raw, _ := json.Marshal(marks) //nolint:errchkjson // a map of strings to ints
	if _, err := s.cfg.store.writer.ExecContext(r.Context(), `INSERT INTO voice_turns (call, turn, at, person, desk, engine, message, marks, said)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, body.Call, body.Turn, received.UTC().Format(timeFormat), person, desk,
		body.Engine, body.Message, string(raw), body.Said); err != nil {
		factoryError(w, 503, factoryUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// voiceTurn is one stored turn with its steps in ms; a step whose moments are not both known is left out.
type voiceTurn struct {
	Call    string           `json:"call"`
	Turn    int              `json:"turn"`
	At      time.Time        `json:"at"`
	Person  string           `json:"person"`
	Desk    string           `json:"desk"`
	Engine  string           `json:"engine"`
	Message string           `json:"message,omitempty"`
	Marks   map[string]int64 `json:"marks"`
	Gaps    map[string]int64 `json:"gaps"`
}

// voiceTurns reads the turns of the last calls calls, newest call first and its turns in order.
func (s *store) voiceTurns(ctx context.Context, calls int) ([]voiceTurn, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT v.call, v.turn, v.at, v.person, v.desk, v.engine, v.message, v.marks
		FROM voice_turns v JOIN (SELECT call, MIN(at) AS first FROM voice_turns GROUP BY call ORDER BY first DESC LIMIT ?) c
		ON c.call = v.call ORDER BY c.first DESC, v.turn`, calls)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []voiceTurn
	for rows.Next() {
		var t voiceTurn
		var at, marks string
		if err := rows.Scan(&t.Call, &t.Turn, &at, &t.Person, &t.Desk, &t.Engine, &t.Message, &marks); err != nil {
			return nil, err
		}
		if t.At, err = time.Parse(timeFormat, at); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(marks), &t.Marks); err != nil {
			return nil, err
		}
		t.Gaps = map[string]int64{}
		for _, g := range voiceGaps {
			from, ok1 := t.Marks[g.from]
			to, ok2 := t.Marks[g.to]
			if ok1 && ok2 {
				t.Gaps[g.name] = to - from
			}
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// runVoiceTiming prints the last calls' turns with their steps, then each step's p50 and p90 by engine over those turns.
func runVoiceTiming(ctx context.Context, st *store, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("voice-timing", flag.ContinueOnError)
	calls := flags.Int("n", 10, "how many of the last calls")
	asJSON := flags.Bool("json", false, "print the turns as JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *calls < 1 {
		return errors.New("-n must be at least 1")
	}
	turns, err := st.voiceTurns(ctx, *calls)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if turns == nil {
			turns = []voiceTurn{}
		}
		return enc.Encode(turns)
	}
	if len(turns) == 0 {
		_, _ = fmt.Fprintln(out, "no voice turns yet")
		return nil
	}
	call := ""
	samples := map[string]map[string][]time.Duration{}
	for _, t := range turns {
		if t.Call != call {
			call = t.Call
			_, _ = fmt.Fprintf(out, "call %s  %s  %s  desk %s  %s\n", t.Call, t.At.In(ist).Format("2 Jan 15:04 IST"), t.Engine, t.Desk, t.Person)
		}
		var parts []string
		for _, g := range voiceGaps {
			if ms, ok := t.Gaps[g.name]; ok {
				parts = append(parts, fmt.Sprintf("%s %s", g.name, voiceSeconds(ms)))
				if samples[t.Engine] == nil {
					samples[t.Engine] = map[string][]time.Duration{}
				}
				samples[t.Engine][g.name] = append(samples[t.Engine][g.name], time.Duration(ms)*time.Millisecond)
			}
		}
		kind := "engine"
		if t.Message != "" {
			kind = "desk"
		}
		_, _ = fmt.Fprintf(out, "  turn %d (%s): %s\n", t.Turn, kind, strings.Join(parts, ", "))
	}
	for _, engine := range slices.Sorted(maps.Keys(samples)) {
		_, _ = fmt.Fprintf(out, "%s p50/p90 (n):", engine)
		for _, g := range voiceGaps {
			d := samples[engine][g.name]
			if len(d) == 0 {
				continue
			}
			slices.Sort(d)
			_, _ = fmt.Fprintf(out, " %s %s/%s (%d)", g.name, voiceSeconds(percentile(d, 50).Milliseconds()), voiceSeconds(percentile(d, 90).Milliseconds()), len(d))
		}
		_, _ = fmt.Fprintln(out)
	}
	return nil
}

func voiceSeconds(ms int64) string { return fmt.Sprintf("%.1fs", float64(ms)/1000) }
