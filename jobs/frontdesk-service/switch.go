package frontdesk

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Switch is the on/off file anyone whose word counts flips: ~/factory-notes/factory-switch.json, whether the factory works (no file
// means on; every session reads it, skill front-desk, Factory switch). This service is its only writer.
type Switch struct {
	State string `json:"state"` // "on" or "off"
	By    string `json:"by,omitempty"`
	At    string `json:"at,omitempty"`
}

// toggle is one switch: its file, what it is called, and its state before it was ever flipped.
type toggle struct {
	path, kind, name, unset string
}

func (s *server) factorySwitch() toggle {
	return toggle{s.cfg.switchPath, "factory-switch", "the factory", "on"}
}

func readSwitch(t toggle) (Switch, error) {
	raw, err := os.ReadFile(t.path)
	if errors.Is(err, os.ErrNotExist) {
		return Switch{State: t.unset}, nil
	}
	if err != nil {
		return Switch{}, err
	}
	var sw Switch
	if err := json.Unmarshal(raw, &sw); err != nil || (sw.State != "on" && sw.State != "off") {
		// an unreadable file must not silently switch anything on or off; the page shows the outage
		return Switch{}, errors.New(filepath.Base(t.path) + " is not valid")
	}
	return sw, nil
}

func (*server) getSwitch(w http.ResponseWriter, t toggle) {
	sw, err := readSwitch(t)
	if err != nil {
		fail(w, 503, err.Error())
		return
	}
	respond(w, 200, sw)
}

// setSwitch flips a switch on the word of the sender the dashboard backend verified. A change writes the file, adds
// a ledger line with the action as the quote, and tells Factory main through its inbox; asking for the state it already
// has changes nothing.
func (s *server) setSwitch(w http.ResponseWriter, r *http.Request, t toggle) {
	var body struct {
		Sender string `json:"sender"`
		State  string `json:"state"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || (body.State != "on" && body.State != "off") {
		fail(w, 400, "body must be {\"sender\": string, \"state\": \"on\"|\"off\"}")
		return
	}
	if !s.desks.mayAct(body.Sender) {
		fail(w, 403, "this sender cannot switch "+t.name)
		return
	}
	s.switchMu.Lock()
	defer s.switchMu.Unlock()
	cur, err := readSwitch(t)
	if err != nil {
		fail(w, 503, err.Error())
		return
	}
	if cur.State == body.State {
		respond(w, 200, cur)
		return
	}
	next := Switch{State: body.State, By: body.Sender, At: time.Now().In(ist).Format(time.RFC3339)}
	raw, _ := json.Marshal(next) //nolint:errchkjson // Plain struct of strings only.
	if err := writeAtomic(t.path, append(raw, '\n')); err != nil {
		fail(w, 503, "could not save the switch")
		return
	}
	// the file is the switch; the ledger line and the inbox line are its record and its notice. If either fails the file
	// goes back, so the flip is refused as a whole and a retry starts clean.
	revert := func() {
		var err error
		if cur.At == "" {
			err = os.Remove(t.path)
		} else {
			old, _ := json.Marshal(cur) //nolint:errchkjson // Plain struct of strings only.
			err = writeAtomic(t.path, append(old, '\n'))
		}
		if err != nil {
			slog.Error("revert switch", "switch", t.name, "path", t.path, "err", err) // the file keeps the refused state
		}
	}
	if s.cfg.store != nil {
		scope := map[string]any{"kind": t.kind, "state": next.State}
		if _, err := s.cfg.store.ledgerAdd(r.Context(), "Turned "+t.name+" "+next.State+" from Factory > Overview", body.Sender, scope, "Factory main", "", ""); err != nil {
			revert()
			fail(w, 502, "could not record the switch in the ledger")
			return
		}
	}
	line, _ := json.Marshal(map[string]string{"kind": t.kind, "state": next.State, "by": next.By, "at": next.At}) //nolint:errchkjson // Strings only.
	if err := appendLine(s.cfg.mainInbox, line); err != nil {
		revert()
		fail(w, 502, "could not tell Factory main")
		return
	}
	respond(w, 200, next)
}

func appendLine(path string, line []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // The append path comes from configured operator state files.
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = f.Write(append(line, '\n'))
	return err
}
