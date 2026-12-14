package frontdesk

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

// Each person chooses how often an open card's notification comes again (Settings › Notifications on the dashboard). A
// person who never chose gets it hourly. Never means the first notification only.

const reminderSchema = `
CREATE TABLE IF NOT EXISTS card_reminders (
	login TEXT PRIMARY KEY,
	every TEXT NOT NULL -- a key of reminderEvery
);
`

// reminderEvery is how long each choice waits between an open card's notifications; 0 is never.
var reminderEvery = map[string]time.Duration{"hour": time.Hour, "4h": 4 * time.Hour, "day": 24 * time.Hour, "never": 0}

const defaultReminder = "hour"

// reminder is a login's choice, or the default.
func (n *notifier) reminder(ctx context.Context, login string) (string, error) {
	var every string
	err := n.db.QueryRowContext(ctx, "SELECT every FROM card_reminders WHERE login = ?", login).Scan(&every)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultReminder, nil
	}
	return every, err
}

// getReminder serves the viewer's choice.
func (s *server) getReminder(w http.ResponseWriter, r *http.Request) {
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	if s.notes == nil {
		fail(w, 503, "settings unavailable")
		return
	}
	every, err := s.notes.reminder(r.Context(), who)
	if err != nil {
		slog.Error(fmt.Sprintf("card reminders: %v", err))
		fail(w, 503, "the setting could not be read")
		return
	}
	respond(w, 200, map[string]string{"every": every})
}

// setReminder keeps the choice of the sender the dashboard backend verified.
func (s *server) setReminder(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sender string `json:"sender"`
		Every  string `json:"every"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || !loginName.MatchString(body.Sender) {
		fail(w, 400, "body must be sender and every")
		return
	}
	if s.notes == nil {
		fail(w, 503, "settings unavailable")
		return
	}
	if _, ok := reminderEvery[body.Every]; !ok {
		fail(w, 400, "every must be hour, 4h, day or never")
		return
	}
	if _, err := s.notes.writer.ExecContext(r.Context(), "INSERT INTO card_reminders (login, every) VALUES (?, ?) ON CONFLICT (login) DO UPDATE SET every = excluded.every",
		body.Sender, body.Every); err != nil {
		slog.Error(fmt.Sprintf("card reminders: %v", err))
		fail(w, 500, "the setting was not saved")
		return
	}
	respond(w, 200, map[string]string{"every": body.Every})
}
