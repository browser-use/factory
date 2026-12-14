package frontdesk

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const maxLayoutBody = 16 << 10
const layoutTimestamp = "2006-01-02T15:04:05.000000000Z"

var layoutName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
var layoutOptionName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9-]{0,39}$`)

func (s *server) serveFactoryLayout(w http.ResponseWriter, r *http.Request) {
	email := ownLayoutEmail(r)
	write := r.Method == http.MethodPost
	if query := r.URL.Query(); !write && query.Has("desk") {
		if !validDeskQuery(query) {
			factoryError(w, 422, "Invalid desk")
			return
		}
		who := factoryViewer(r)
		visible, ok := s.visibleDesks(who)
		if !ok {
			factoryError(w, 503, factoryUnavailable)
			return
		}
		email = ""
		for _, desk := range visible {
			if desk.id == query.Get("desk") {
				email = s.desks.ownerOf(desk.id) + staffSuffix
				break
			}
		}
		if email == "" {
			factoryError(w, 403, "not your desk")
			return
		}
	}
	ctx := r.Context()
	db, err := openLayoutDB(ctx, s.cfg.alertsPath)
	if err != nil {
		layoutUnavailable(w, r, err)
		return
	}
	defer func() { _ = db.Close() }()
	w.Header().Set("Cache-Control", "no-store")
	var saved json.RawMessage
	if write {
		body, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, maxLayoutBody))
		var envelope map[string]json.RawMessage
		if readErr != nil || !utf8.Valid(body) || json.Unmarshal(body, &envelope) != nil || len(envelope) != 1 || !validLayout(envelope["layout"]) {
			factoryError(w, 422, "Invalid Front desk layout")
			return
		}
		saved = envelope["layout"]
		_, err = db.ExecContext(ctx, saveLayoutSQL, email, string(saved), time.Now().UTC().Format(layoutTimestamp))
	} else {
		var layout string
		err = db.QueryRowContext(ctx, `SELECT layout FROM front_desk_layout WHERE email = ?`, email).Scan(&layout)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		} else {
			saved = json.RawMessage(layout)
		}
	}
	if err != nil {
		layoutUnavailable(w, r, err)
		return
	}
	factoryJSON(w, 200, map[string]json.RawMessage{"layout": saved})
}

func ownLayoutEmail(r *http.Request) string {
	user, _ := gateUserFrom(r)
	email := factoryEmail(user)
	if email == factoryCheck {
		return primaryAdminLogin + staffSuffix
	}
	return email
}

func layoutUnavailable(w http.ResponseWriter, r *http.Request, err error) {
	slog.ErrorContext(r.Context(), "front_desk_layout_failed", "error", err)
	factoryError(w, 503, "Layout store unavailable")
}

func openLayoutDB(ctx context.Context, path string) (*sql.DB, error) {
	if path == "" {
		return nil, errors.New("no tasks database configured")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS front_desk_layout (
		email TEXT PRIMARY KEY NOT NULL, layout TEXT NOT NULL, updated_at TEXT NOT NULL
	)`); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.ExecContext(ctx, voiceChoiceSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.ExecContext(ctx, panesSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

const saveLayoutSQL = `INSERT INTO front_desk_layout (email, layout, updated_at) VALUES (?, ?, ?)
	ON CONFLICT (email) DO UPDATE SET layout = excluded.layout, updated_at = excluded.updated_at`

// reportStyles are the Report styles a person picks in Settings › Appearance (factory-ui lib/appearance.ts), the default
// first.
var reportStyles = []string{"quiet", "artifact"}

// reportStyleOf is the Report style a saved layout holds: the report field of the look its chat panel keeps
// (`mode:dark.report:artifact`, factory-ui formatLook), the last valid one as factory-ui parseLook reads it, Quiet when it
// has none.
func reportStyleOf(layout json.RawMessage) string {
	var saved struct {
		Panels []struct {
			ID      string         `json:"id"`
			Options map[string]any `json:"options"`
		} `json:"panels"`
	}
	if json.Unmarshal(layout, &saved) != nil {
		return reportStyles[0]
	}
	style := reportStyles[0]
	for _, p := range saved.Panels {
		look, ok := p.Options["look"].(string)
		if p.ID != "chat" || !ok {
			continue
		}
		for _, part := range strings.Split(look, ".") {
			// a field is its first two ":" pieces, as parseLook destructures them
			if kv := strings.Split(part, ":"); len(kv) > 1 && kv[0] == "report" && slices.Contains(reportStyles, kv[1]) {
				style = kv[1]
			}
		}
		break
	}
	return style
}

func runLayoutCommand(ctx context.Context, path string, args []string, out io.Writer) error {
	if len(args) == 2 && args[0] == "report" {
		// the layouts live only where the Factory runs: anywhere else there is no store to read, and a made-up Quiet
		// would look like an answer, so the store is read as it is, never made
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("no Factory layout store at %s: run layout report on factory-host: %w", path, err)
		}
		db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		var table int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'front_desk_layout'`).Scan(&table); err != nil {
			return err
		}
		if table == 0 {
			return fmt.Errorf("no Factory layouts in %s: run layout report on factory-host", path)
		}
		var layout string
		err = db.QueryRowContext(ctx, `SELECT layout FROM front_desk_layout WHERE email = ?`, args[1]+staffSuffix).Scan(&layout)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		_, err = fmt.Fprintln(out, reportStyleOf(json.RawMessage(layout)))
		return err
	}
	if len(args) != 2 || args[0] != "import" {
		return errors.New("usage: frontdesk-service layout import <file.jsonl> | layout report <login>")
	}
	file, err := os.Open(args[1])
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	db, err := openLayoutDB(ctx, path)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	rows := 0
	reader := bufio.NewReader(file)
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("line %d: %w", rows+1, err)
		}
		if len(line) == 0 {
			break
		}
		var row struct {
			Email     string          `json:"email"`
			Layout    json.RawMessage `json:"layout"`
			UpdatedAt time.Time       `json:"updated_at"`
		}
		if err := json.Unmarshal(line, &row); err != nil {
			return fmt.Errorf("line %d: %w", rows+1, err)
		}
		email := factoryEmail(gateUser{Email: row.Email})
		if !factoryStaffEmail(email) || email == factoryCheck || row.UpdatedAt.IsZero() || !validLayout(row.Layout) {
			return fmt.Errorf("line %d: invalid layout row", rows+1)
		}
		if _, err := tx.ExecContext(ctx, saveLayoutSQL+` WHERE excluded.updated_at > front_desk_layout.updated_at`,
			email, string(row.Layout), row.UpdatedAt.UTC().Format(layoutTimestamp)); err != nil {
			return fmt.Errorf("line %d: %w", rows+1, err)
		}
		rows++
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Processed %d layout rows\n", rows)
	return err
}

func validLayout(layout json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if !utf8.Valid(layout) || json.Unmarshal(layout, &fields) != nil || len(fields) != 1 || !validLayoutEscapes(layout) {
		return false
	}
	var panels []map[string]json.RawMessage
	if json.Unmarshal(fields["panels"], &panels) != nil || panels == nil || len(panels) > 50 {
		return false
	}
	for _, panel := range panels {
		var id, slot string
		if json.Unmarshal(panel["id"], &id) != nil || !layoutName.MatchString(id) ||
			json.Unmarshal(panel["slot"], &slot) != nil || !layoutName.MatchString(slot) {
			return false
		}
		options, hasOptions := panel["options"]
		if hasOptions && (len(panel) != 3 || !validLayoutOptions(options)) || !hasOptions && len(panel) != 2 {
			return false
		}
	}
	return true
}

func validLayoutEscapes(raw []byte) bool {
	for {
		index := bytes.IndexByte(raw, '\\')
		if index < 0 {
			return true
		}
		if raw[index+1] != 'u' {
			raw = raw[index+2:]
			continue
		}
		code, _ := strconv.ParseUint(string(raw[index+2:index+6]), 16, 16)
		raw = raw[index+6:]
		if code == 0 || 0xdc00 <= code && code <= 0xdfff {
			return false
		}
		if 0xd800 <= code && code <= 0xdbff {
			if len(raw) < 6 || raw[0] != '\\' || raw[1] != 'u' {
				return false
			}
			low, _ := strconv.ParseUint(string(raw[2:6]), 16, 16)
			if low < 0xdc00 || low > 0xdfff {
				return false
			}
			raw = raw[6:]
		}
	}
}

func validLayoutOptions(raw json.RawMessage) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var options map[string]any
	if decoder.Decode(&options) != nil || options == nil || len(options) > 20 {
		return false
	}
	for name, value := range options {
		if !layoutOptionName.MatchString(name) {
			return false
		}
		switch value := value.(type) {
		case string:
			if utf8.RuneCountInString(value) > 200 || strings.ContainsRune(value, 0) {
				return false
			}
		case json.Number:
			if !validLayoutNumber(value.String()) {
				return false
			}
		case bool:
		default:
			return false
		}
	}
	return true
}

func validLayoutNumber(number string) bool {
	var exponent int
	if at := strings.IndexAny(number, "eE"); at >= 0 {
		var err error
		exponent, err = strconv.Atoi(number[at+1:])
		if err != nil || exponent < -1_000_000 || exponent > 1_000_000 {
			return false
		}
		number = number[:at]
	}
	whole, frac, _ := strings.Cut(strings.TrimPrefix(number, "-"), ".")
	digits := whole + frac
	leading := len(digits) - len(strings.TrimLeft(digits, "0"))
	return len(frac)-exponent <= 16383 && (leading == len(digits) || len(whole)+exponent-leading <= 131072)
}
