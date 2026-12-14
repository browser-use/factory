package frontdesk

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"time"
	"unicode/utf8"
)

// The open panes of a person's Front desk: the side chats and files open beside the chat, their
// order, which one shows and where each was scrolled. They stay until he closes them, after a refresh and in any browser,
// so the page saves them here for each person and desk; the browser keeps only a copy for the first draw. What a pane
// points at (a side chat's id, a file line) is the page's own and is read back only by its person.
const (
	maxPanesBody = 64 << 10
	maxPanes     = 30
	maxPaneBytes = 8 << 10
)

var paneKinds = []string{"side", "file", "note", "thread", "recent"}

var paneID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

const panesSchema = `CREATE TABLE IF NOT EXISTS front_desk_panes (
	email TEXT NOT NULL, desk TEXT NOT NULL, panes TEXT NOT NULL, updated_at TEXT NOT NULL, PRIMARY KEY (email, desk)
)`

const savePanesSQL = `INSERT INTO front_desk_panes (email, desk, panes, updated_at) VALUES (?, ?, ?, ?)
	ON CONFLICT (email, desk) DO UPDATE SET panes = excluded.panes, updated_at = excluded.updated_at`

// serveFactoryPanes reads or saves the viewer's own open panes on one desk they can see.
func (s *server) serveFactoryPanes(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	id := query.Get("desk")
	if !validDeskQuery(query) || !deskID.MatchString(id) {
		factoryError(w, 422, "Invalid desk")
		return
	}
	visible, ok := s.visibleDesks(factoryViewer(r))
	if !ok {
		factoryError(w, 503, factoryUnavailable)
		return
	}
	if !slices.ContainsFunc(visible, func(d *desk) bool { return d.id == id }) {
		factoryError(w, 403, "not your desk")
		return
	}
	email := ownLayoutEmail(r)
	ctx := r.Context()
	var saved json.RawMessage
	if r.Method == http.MethodPost {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPanesBody))
		var envelope map[string]json.RawMessage
		if err != nil || !utf8.Valid(body) || json.Unmarshal(body, &envelope) != nil || len(envelope) != 1 || !validPanes(envelope["panes"]) {
			factoryError(w, 422, "Invalid open panes")
			return
		}
		saved = envelope["panes"]
	}
	db, err := openLayoutDB(ctx, s.cfg.alertsPath)
	if err != nil {
		layoutUnavailable(w, r, err)
		return
	}
	defer func() { _ = db.Close() }()
	w.Header().Set("Cache-Control", "no-store")
	if saved != nil {
		_, err = db.ExecContext(ctx, savePanesSQL, email, id, string(saved), time.Now().UTC().Format(layoutTimestamp))
	} else {
		var panes string
		err = db.QueryRowContext(ctx, `SELECT panes FROM front_desk_panes WHERE email = ? AND desk = ?`, email, id).Scan(&panes)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		} else if err == nil {
			saved = json.RawMessage(panes)
		}
	}
	if err != nil {
		layoutUnavailable(w, r, err)
		return
	}
	factoryJSON(w, 200, map[string]json.RawMessage{"panes": saved})
}

// validPanes: {"open": [{"id", "kind", ...}], "focus": "<id>"} (focus may be left out), at most maxPanes panes of
// maxPaneBytes each, unique ids and a focus among them (or empty). The rest of each pane is the page's and only needs to be
// a small JSON object.
func validPanes(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || !validLayoutEscapes(raw) {
		return false
	}
	var open []json.RawMessage
	var focus string
	for name, value := range fields {
		switch {
		case name == "open" && bytes.HasPrefix(value, []byte("[")) && json.Unmarshal(value, &open) == nil:
		case name == "focus" && bytes.HasPrefix(value, []byte(`"`)) && json.Unmarshal(value, &focus) == nil:
		default:
			return false
		}
	}
	if open == nil || len(open) > maxPanes {
		return false
	}
	seen := map[string]bool{}
	for _, p := range open {
		var obj map[string]json.RawMessage
		if len(p) > maxPaneBytes || json.Unmarshal(p, &obj) != nil || obj == nil {
			return false
		}
		var id, kind string
		if !bytes.HasPrefix(obj["id"], []byte(`"`)) || json.Unmarshal(obj["id"], &id) != nil || !paneID.MatchString(id) ||
			!bytes.HasPrefix(obj["kind"], []byte(`"`)) || json.Unmarshal(obj["kind"], &kind) != nil ||
			!slices.Contains(paneKinds, kind) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return focus == "" || seen[focus]
}
