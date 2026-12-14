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
	"log/slog"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The approvals ledger is the ledger record table in tasks.db (records.go): one line per approval, and a {"used": id} line
// when one is spent (skill front-desk). A desk writes it through `frontdesk-service ledger`; the service writes it when
// someone taps Approve on a card or turns a switch. Every approval says who approved, as the dashboard backend verified them.

// ledgerEntry is one approval, in the order its fields are written.
type ledgerEntry struct {
	ID      string         `json:"id"`
	At      string         `json:"at"`
	Via     string         `json:"via"`
	Quote   string         `json:"quote"`
	Sender  string         `json:"sender"`
	Scope   map[string]any `json:"scope"`
	To      string         `json:"to"`
	SlackTS string         `json:"slack_ts,omitempty"` // the card it answers
	Expires string         `json:"expires,omitempty"`
	// SharedBy is set when a teammate answered a card an admin shared with them: Sender is that teammate, acting with that admin's
	// authority for that one card.
	SharedBy string `json:"shared_by,omitempty"`
	Grant    string `json:"grant,omitempty"`
	// Press is set on a stage line of a staged card (stages.go): the card answer's approval it came from.
	Press             string             `json:"press,omitempty"`
	ApprovalStatement *approvalStatement `json:"approval_statement,omitempty"`
	// Voice is set when the person confirmed it by voice after a read-back (voice_cards.go).
	Voice *voiceProof `json:"voice,omitempty"`
	// Device is set when the answer came from a button on a phone, after Face ID (approvals.go).
	Device *deviceProof `json:"device,omitempty"`
}

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// ledgerAddShared is ledgerAdd for a card answer: sharedBy names who shared the card when a teammate answered it. A press
// that approves a card's staged plan (stages.go) writes its stage lines with it, all or none.
func (s *store) ledgerAddShared(ctx context.Context, via, quote, sender string, scope map[string]any, to, card, sharedBy, grant string, statement *approvalStatement) (ledgerEntry, error) {
	if !wordCounts(sender) {
		return ledgerEntry{}, fmt.Errorf("the word of %q is not an approval", sender)
	}
	e := ledgerEntry{ID: randomHex(), At: time.Now().In(ist).Format(time.RFC3339), Via: via, Quote: quote, Sender: sender,
		Scope: scope, To: to, SlackTS: card, SharedBy: sharedBy, Grant: grant, ApprovalStatement: statement, Voice: voiceProofFrom(ctx), Device: deviceProofFrom(ctx)}
	lines := []ledgerEntry{e}
	return e, inTx(ctx, s.writer, func(tx *sql.Tx) error { return insertLedger(ctx, tx, lines) })
}

// ledgerAdd appends an approval by sender, whose word must count; a production approval needs an admin, the full sha and an expiry, and an expiry must be a future RFC 3339 time.
func (s *store) ledgerAdd(ctx context.Context, quote, sender string, scope map[string]any, to, expires, card string) (ledgerEntry, error) {
	return s.ledgerAddWithStatement(ctx, quote, sender, scope, to, expires, card, nil)
}

func (s *store) ledgerAddWithStatement(ctx context.Context, quote, sender string, scope map[string]any, to, expires, card string, statement *approvalStatement) (ledgerEntry, error) {
	if !wordCounts(sender) {
		return ledgerEntry{}, fmt.Errorf("the word of %q is not an approval", sender)
	}
	if scope["kind"] == "production" {
		if !isAdmin(sender) {
			return ledgerEntry{}, fmt.Errorf("a production approval is an admin's, not %q's", sender)
		}
		sha, _ := scope["sha"].(string)
		if !fullSHA.MatchString(sha) || expires == "" {
			return ledgerEntry{}, errors.New("a production approval needs the full 40-hex sha and an expiry")
		}
	}
	if expires != "" {
		if t, err := time.Parse(time.RFC3339, expires); err != nil || !t.After(time.Now()) {
			return ledgerEntry{}, fmt.Errorf("expiry %q is not a future RFC 3339 time, such as 2026-12-17T23:59:00+05:30", expires)
		}
	}
	e := ledgerEntry{ID: randomHex(), At: time.Now().In(ist).Format(time.RFC3339), Via: "front-desk", Quote: quote, Sender: sender,
		Scope: scope, To: to, SlackTS: card, Expires: expires, ApprovalStatement: statement}
	return e, s.appendRecord(ctx, "ledger", e)
}

// ledgerRead is every line of the ledger. A line that is not a JSON object fails the read, so an approval is never spent
// or matched on a partial view.
func (s *store) ledgerRead(ctx context.Context) ([]map[string]any, error) {
	raw, err := s.records(ctx, "ledger")
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(raw))
	for n, line := range raw {
		var l map[string]any
		if err := json.Unmarshal(line, &l); err != nil || l == nil {
			return nil, fmt.Errorf("ledger line %d is not a JSON object", n+1)
		}
		out = append(out, l)
	}
	return out, nil
}

// ledgerLines is the part of each ledger line that closes a post, or none when the ledger cannot be read.
func (s *store) ledgerLines(ctx context.Context) []ledgerLine {
	out, err := s.ledgerLinesStrict(ctx)
	if err != nil {
		slog.Error(fmt.Sprintf("read the ledger: %v", err))
	}
	return out
}

// ledgerLinesStrict is ledgerLines with the read error; a line that does not decode is skipped.
func (s *store) ledgerLinesStrict(ctx context.Context) ([]ledgerLine, error) {
	return readLedger(ctx, s.db)
}

func readLedger(ctx context.Context, db dbReader) ([]ledgerLine, error) {
	raw, err := recordLines(ctx, db, "ledger")
	if err != nil {
		return nil, err
	}
	var out []ledgerLine
	revoked := map[string]bool{}
	for _, line := range raw {
		var l ledgerLine
		if json.Unmarshal(line, &l) == nil {
			out = append(out, l)
			revoked[l.Revoked] = l.Revoked != ""
		}
	}
	// historical revocations still apply to the approval and all stages it authorized
	return slices.DeleteFunc(out, func(l ledgerLine) bool { return l.ID != "" && (revoked[l.ID] || l.Press != "" && revoked[l.Press]) }), nil
}

// expired: past its expiry. An expiry that cannot be read counts as past, the safe side.
func expired(l map[string]any, now time.Time) bool {
	s, ok := l["expires"].(string)
	if !ok {
		return l["expires"] != nil
	}
	t, err := time.Parse(time.RFC3339, s)
	return err != nil || !t.After(now)
}

func standingApproval(line map[string]any) bool {
	scope, _ := line["scope"].(map[string]any)
	return scope["standing"] == true || line["standing"] == true
}

type ledgerMatchState struct {
	used, revoked      map[any]bool
	sourceFingerprints map[string]bool
}

func newLedgerMatchState(lines []map[string]any) ledgerMatchState {
	state := ledgerMatchState{used: map[any]bool{}, revoked: map[any]bool{}, sourceFingerprints: map[string]bool{}}
	for _, line := range lines {
		if id, ok := line["used"]; ok && ledgerKey(id) {
			state.used[id] = true
		}
		if id, ok := line["revoked"]; ok && ledgerKey(id) {
			state.used[id], state.revoked[id] = true, true
		}
		if id, ok := line["id"].(string); ok && hasSourceFingerprint(line) {
			state.sourceFingerprints[id] = true
		}
	}
	return state
}

func hasSourceFingerprint(line map[string]any) bool {
	scope, _ := line["scope"].(map[string]any)
	_, tied := scope["fingerprint"]
	return tied
}

func (state ledgerMatchState) scopeUsable(line map[string]any) bool {
	press, _ := line["press"].(string)
	return !hasSourceFingerprint(line) && (press == "" || !state.sourceFingerprints[press])
}

func (state ledgerMatchState) eligible(line map[string]any, now func() time.Time) bool {
	return state.unused(line) && !expired(line, now()) && state.scopeUsable(line)
}

func (state ledgerMatchState) unused(line map[string]any) bool {
	id, hasID := line["id"]
	press := line["press"]
	return hasID && ledgerKey(id) && !state.used[id] && (press == nil || ledgerKey(press) && !state.revoked[press])
}

func (state ledgerMatchState) active(line map[string]any, now time.Time) bool {
	id, _ := line["id"].(string)
	press := line["press"]
	return !state.revoked[id] && (press == nil || ledgerKey(press) && !state.revoked[press]) && !expired(line, now)
}

func ledgerKey(value any) bool { return value == nil || reflect.TypeOf(value).Comparable() }

// ledgerMatch returns eligible approvals whose scope has every key of scope with the same value. A teammate's answer on
// a card an admin shared with them (shared_by) is that one card's alone: it matches only a scope that names the card, so a
// feature-wide match never finds it for another card of the feature.
func (s *store) ledgerMatch(ctx context.Context, scope map[string]any) ([]map[string]any, error) {
	lines, err := s.ledgerRead(ctx)
	if err != nil {
		return nil, err
	}
	return newLedgerMatchState(lines).matchLedgerLines(lines, scope, time.Now), nil
}

func (state ledgerMatchState) matchLedgerLines(lines []map[string]any, scope map[string]any, now func() time.Time) []map[string]any {
	var out []map[string]any
	for _, l := range lines {
		have, _ := l["scope"].(map[string]any)
		if !state.eligible(l, now) {
			continue
		}
		if _, shared := l["shared_by"]; shared && (scope["card"] == nil || scope["card"] != l["slack_ts"]) {
			continue
		}
		match := true
		for k, v := range scope {
			match = match && reflect.DeepEqual(have[k], v)
		}
		if match {
			out = append(out, l)
		}
	}
	return out
}

// ledgerGet is the approval with this id, spent or not: the last one when an id was written twice.
func (s *store) ledgerGet(ctx context.Context, id string) (map[string]any, error) {
	lines, err := s.ledgerRead(ctx)
	if err != nil {
		return nil, err
	}
	return findLedgerApproval(lines, id)
}

func findLedgerApproval(lines []map[string]any, id string) (map[string]any, error) {
	var found map[string]any
	revoked := map[any]bool{}
	for _, l := range lines {
		if l["revoked"] == id {
			return nil, fmt.Errorf("approval %s is revoked", id)
		}
		if r, ok := l["revoked"]; ok {
			revoked[r] = true
		}
		if _, spent := l["used"]; !spent && l["id"] == id {
			found = l
		}
	}
	if found == nil {
		return nil, fmt.Errorf("unknown approval %s", id)
	}
	if p := found["press"]; p != nil && revoked[p] {
		return nil, fmt.Errorf("approval %s came from press %v, which is revoked", id, p)
	}
	return found, nil
}

// ledgerUse spends an approval once: one statement writes the used line only while no other line names it.
func (s *store) ledgerUse(ctx context.Context, id, by string) (map[string]any, error) {
	return s.ledgerSpend(ctx, id, by, false)
}

const pluginSpendPrefix = "plugin-request:"
const ledgerRevocation = `json_type(line, '$.revoked') = 'text' AND json_extract(line, '$.revoked') IN (?, ?)`

func (s *store) ledgerUseForPlugin(ctx context.Context, id, requestID string) (bool, error) {
	line, err := s.ledgerSpend(ctx, id, pluginSpendPrefix+requestID, true)
	return line != nil && line["used"] == id, err
}

func (s *store) ledgerReleaseForPlugin(ctx context.Context, id, requestID string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM ledger WHERE n = (SELECT max(n) FROM ledger WHERE json_valid(line)
		AND json_extract(line, '$.used') = ? AND json_extract(line, '$.by') = ?)`, id, pluginSpendPrefix+requestID)
	if err != nil {
		return err
	}
	if count, err := res.RowsAffected(); err != nil || count == 0 {
		return errors.Join(fmt.Errorf("no spend for approval %s by request %s was released", id, requestID), err)
	}
	return nil
}

func (s *store) ledgerSpend(ctx context.Context, id, by string, allowBatch bool) (map[string]any, error) {
	lines, err := s.ledgerRead(ctx)
	if err != nil {
		return nil, err
	}
	return s.ledgerSpendFrom(ctx, lines, id, by, allowBatch)
}

func (s *store) ledgerSpendFrom(ctx context.Context, lines []map[string]any, id, by string, allowBatch bool) (map[string]any, error) {
	var found map[string]any
	for _, l := range lines {
		if l["used"] == id {
			usedBy, _ := l["by"].(string)
			if allowBatch && strings.HasPrefix(usedBy, pluginSpendPrefix) {
				approval, err := findLedgerApproval(lines, id)
				if err != nil {
					return nil, err
				}
				if expired(approval, time.Now()) {
					return nil, fmt.Errorf("approval %s has expired", id)
				}
				if standingApproval(approval) {
					return nil, fmt.Errorf("approval %s is a standing line, which is never spent: check it with ledger match", id)
				}
				if !newLedgerMatchState(lines).scopeUsable(approval) {
					return nil, fmt.Errorf("approval %s no longer matches", id)
				}
				press, _ := approval["press"].(string)
				if err := writeLocked(ctx, s.writer, func(conn *sql.Conn) error {
					var revoked bool
					err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM ledger
						WHERE json_valid(line) AND `+ledgerRevocation+`)`, id, cmp.Or(press, id)).Scan(&revoked)
					if err == nil && revoked {
						return fmt.Errorf("approval %s is revoked", id)
					}
					return err
				}); err != nil {
					return nil, err
				}
				return l, nil
			}
			return nil, fmt.Errorf("approval %s is already used", id)
		}
		if l["id"] == id {
			found = l
		}
	}
	switch {
	case found == nil:
		return nil, fmt.Errorf("unknown approval %s", id)
	case expired(found, time.Now()):
		return nil, fmt.Errorf("approval %s has expired", id)
	case standingApproval(found):
		return nil, fmt.Errorf("approval %s is a standing line, which is never spent: check it with ledger match", id)
	}
	if !newLedgerMatchState(lines).scopeUsable(found) {
		return nil, fmt.Errorf("approval %s no longer matches", id)
	}
	press, _ := found["press"].(string)
	raw, err := json.Marshal(map[string]string{"used": id, "at": time.Now().In(ist).Format(time.RFC3339), "by": by})
	if err != nil {
		return nil, err
	}
	// The insert also checks for a revoke, of the line or of the press it came from (stages.go), so a revoke that commits
	// after the read above still wins.
	res, err := s.writer.ExecContext(ctx, `INSERT INTO ledger (line) SELECT ? WHERE NOT EXISTS (
		SELECT 1 FROM ledger WHERE json_valid(line) AND (json_type(line, '$.used') = 'text' AND json_extract(line, '$.used') = ?
		OR `+ledgerRevocation+`))`, string(raw), id, id, cmp.Or(press, id))
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return nil, errors.Join(fmt.Errorf("approval %s is already used or revoked", id), err)
	}
	return found, nil
}

// ledgerRevoke ends an approval, standing lines included, on an admin's word, so it never matches or spends again.
func (s *store) ledgerRevoke(ctx context.Context, id, sender, quote string) error {
	if !isAdmin(sender) {
		return fmt.Errorf("only an admin revokes an approval, not %q", sender)
	}
	if _, err := s.ledgerGet(ctx, id); err != nil {
		return err
	}
	return s.appendRecord(ctx, "ledger", map[string]string{"revoked": id, "at": time.Now().In(ist).Format(time.RFC3339), "sender": sender, "quote": quote})
}

// approvingMessage is a Front desk message as saved in a desk's inbox, which holds the sender the dashboard backend
// verified, so nothing typed into a session or a message can name another. It counts only from an admin, on any desk, or
// from the owner of the desk it is in.
func approvingMessage(ctx context.Context, st *store, id string) (InboxLine, error) {
	m, err := wordMessage(ctx, st, id)
	if err != nil {
		return InboxLine{}, err
	}
	if m.Spoken {
		return InboxLine{}, fmt.Errorf("message %s was spoken in a voice call, and spoken words are never an approval by themselves: answer the card naming it, and say the read-back the service gives", id)
	}
	return m.InboxLine, nil
}

// wordMessage is a message whose sender's word counts on the desk it is in, spoken or typed.
func wordMessage(ctx context.Context, st *store, id string) (storedMessage, error) {
	m, ok, err := st.findMessage(ctx, id)
	if err != nil {
		return storedMessage{}, err
	}
	if !ok {
		return storedMessage{}, fmt.Errorf("no message %s in any desk's inbox", id)
	}
	if own, _ := deskIDOf(m.Sender); !wordCounts(m.Sender) || !isAdmin(m.Sender) && own != st.ownerOf(m.Desk) {
		return storedMessage{}, fmt.Errorf("message %s is from %q, whose word is not an approval on this desk", id, m.Sender)
	}
	return m, nil
}

// runLedgerCommand is `frontdesk-service ledger add|match|get|use`; it opens tasks.db itself, so it needs no running service.
func runLedgerCommand(ctx context.Context, st *store, args []string, out io.Writer) error {
	usage := errors.New(`usage: frontdesk-service ledger add --message <id of the message that approves> --quote "<their exact words>" --scope '<json>' --to <session> [--expires <RFC 3339>]
       frontdesk-service ledger match --scope '<json>'
       frontdesk-service ledger get <id>
       frontdesk-service ledger use <id> <by>
       frontdesk-service ledger revoke <id> --message <id of the admin's message> --quote "<their exact words>"`)
	if len(args) == 0 {
		return usage
	}
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	fs := flag.NewFlagSet("ledger "+args[0], flag.ContinueOnError)
	fs.SetOutput(out)
	message, quote, scopeText, to, expires := fs.String("message", "", ""), fs.String("quote", "", ""), fs.String("scope", "", ""), fs.String("to", "", ""), fs.String("expires", "", "")
	var scope map[string]any
	parse := func() error {
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(*scopeText), &scope); err != nil || scope == nil {
			return errors.New("--scope must be a JSON object")
		}
		return nil
	}
	switch args[0] {
	case "add":
		if err := parse(); err != nil {
			return err
		}
		if *message == "" || *quote == "" || *to == "" {
			return usage
		}
		said, err := approvingMessage(ctx, st, *message)
		if err != nil {
			return err
		}
		if !strings.Contains(said.Text, *quote) {
			return fmt.Errorf("message %s does not say %q: quote its exact words", *message, *quote)
		}
		e, err := st.ledgerAdd(ctx, *quote, said.Sender, scope, *to, *expires, "")
		if err != nil {
			return err
		}
		return enc.Encode(e)
	case "match":
		if err := parse(); err != nil {
			return err
		}
		lines, err := st.ledgerMatch(ctx, scope)
		for _, l := range lines {
			if err := enc.Encode(l); err != nil {
				return err
			}
		}
		return err
	case "revoke":
		if len(args) < 2 {
			return usage
		}
		if err := fs.Parse(args[2:]); err != nil {
			return err
		}
		if *message == "" || *quote == "" {
			return usage
		}
		said, err := approvingMessage(ctx, st, *message)
		if err != nil {
			return err
		}
		if !strings.Contains(said.Text, *quote) {
			return fmt.Errorf("message %s does not say %q: quote its exact words", *message, *quote)
		}
		if err := st.ledgerRevoke(ctx, args[1], said.Sender, *quote); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "revoked %s\n", args[1])
		return err
	case "use":
		if len(args) != 3 {
			return usage
		}
		l, err := st.ledgerUse(ctx, args[1], args[2])
		if err != nil {
			return err
		}
		return enc.Encode(l)
	case "get":
		if len(args) != 2 {
			return usage
		}
		l, err := st.ledgerGet(ctx, args[1])
		if err != nil {
			return err
		}
		return enc.Encode(l)
	}
	return usage
}

// phoneKinds are the answers the Post iPhone app may give: never close, backlog or done.
var phoneKinds = map[string]bool{"approve": true, "choose": true, "changes": true}

// deviceProof is what an answer from a phone rests on: the gate checked it was signed by that phone's Face ID key.
type deviceProof struct {
	Device string `json:"device"` // "iPhone: <its name>" or "Mac: <its name>"
}

type deviceProofKey struct{}

func withDeviceProof(ctx context.Context, p deviceProof) context.Context {
	return context.WithValue(ctx, deviceProofKey{}, &p)
}

func deviceProofFrom(ctx context.Context) *deviceProof {
	p, _ := ctx.Value(deviceProofKey{}).(*deviceProof)
	return p
}

// insertLedger writes ledger lines inside tx, so they are written together or not at all.
func insertLedger(ctx context.Context, tx *sql.Tx, lines []ledgerEntry) error {
	for _, l := range lines {
		raw, err := json.Marshal(l)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO ledger (line) VALUES (?)", string(raw)); err != nil {
			return err
		}
	}
	return nil
}
