package frontdesk

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// gptLiveVoices are OpenAI's voices for GPT-Live calls. Each person picks one (Settings › General, or by telling their
// desk: voice-set); a person who hasn't gets defaultVoice.
var gptLiveVoices = map[string]bool{
	"alloy": true, "ash": true, "ballad": true, "cedar": true, "coral": true,
	"echo": true, "marin": true, "sage": true, "shimmer": true, "verse": true,
}

const defaultVoice = "marin"

// The voice is kept beside the layouts rather than in one: a person who never saved a layout (their page is factory-ui's
// default for them) still has a voice, and setting it never writes a layout over their page's default.
const voiceChoiceSchema = `CREATE TABLE IF NOT EXISTS front_desk_voice (
	email TEXT PRIMARY KEY NOT NULL, voice TEXT NOT NULL, updated_at TEXT NOT NULL
)`

type voiceChoiceStore interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// loadVoice is the person's GPT-Live voice: their pick, or defaultVoice.
func loadVoice(ctx context.Context, db voiceChoiceStore, email string) (string, error) {
	var voice string
	err := db.QueryRowContext(ctx, `SELECT voice FROM front_desk_voice WHERE email = ?`, email).Scan(&voice)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !gptLiveVoices[voice] {
		return defaultVoice, nil
	}
	return voice, err
}

func saveVoice(ctx context.Context, db voiceChoiceStore, email, voice string) error {
	if !gptLiveVoices[voice] {
		return fmt.Errorf("unknown voice %q", voice)
	}
	_, err := db.ExecContext(ctx, `INSERT INTO front_desk_voice (email, voice, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (email) DO UPDATE SET voice = excluded.voice, updated_at = excluded.updated_at`,
		email, voice, time.Now().UTC().Format(layoutTimestamp))
	return err
}

// voiceReadWait caps the voice read at a call's start: a store held by a writer gives the default voice rather than delay
// or fail the call.
const voiceReadWait = 300 * time.Millisecond

// callVoice is the GPT-Live voice for the caller's call, the one their Settings show (ownLayoutEmail); a store that
// can't be read in voiceReadWait gives the default voice, so a call never fails or waits over its voice.
func (s *server) callVoice(r *http.Request) string {
	email := ownLayoutEmail(r)
	if email == "" {
		return defaultVoice
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), voiceReadWait)
	defer cancel()
	db, err := openLayoutDB(ctx, s.cfg.alertsPath)
	if err != nil {
		return defaultVoice
	}
	defer func() { _ = db.Close() }()
	voice, err := loadVoice(ctx, db, email)
	if err != nil {
		return defaultVoice
	}
	return voice
}

const voiceSetUsage = "usage: frontdesk-service voice-set -desk <id> <voice>; voices: alloy, ash, ballad, cedar, coral, echo, marin, sage, shimmer, verse"

// runVoiceSet sets the GPT-Live voice of a desk's owner, which a desk runs on its owner's word ("switch my voice to
// Shimmer"); their next call uses it, and Settings shows it. A loop desk sets its owner's voice: a person has one voice.
func runVoiceSet(ctx context.Context, registry, dbPath string, args []string, out io.Writer) error {
	if len(args) != 3 || args[0] != "-desk" {
		return errors.New(voiceSetUsage)
	}
	id, voice := args[1], strings.ToLower(strings.TrimSpace(args[2]))
	if !gptLiveVoices[voice] {
		return fmt.Errorf("unknown voice %q; %s", args[2], voiceSetUsage)
	}
	email, err := deskOwnerEmail(registry, id)
	if err != nil {
		return err
	}
	db, err := openLayoutDB(ctx, dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if err := saveVoice(ctx, db, email, voice); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s's voice is %s from their next call\n", strings.TrimSuffix(email, staffSuffix), voice)
	return err
}

// deskOwnerEmail is the email of the person who owns desk id, as their Factory sign-in names them: Admin for his desk,
// else the registry's owner of a desk that is not removed.
func deskOwnerEmail(registry, id string) (string, error) {
	if id == primaryAdminLogin {
		return primaryAdminLogin + staffSuffix, nil
	}
	raw, err := os.ReadFile(registry) //nolint:gosec // The registry path is fixed under the user's state directory.
	if err != nil {
		return "", err
	}
	d := &desks{}
	if err := json.Unmarshal(raw, &d.records); err != nil {
		return "", err
	}
	if i := d.find(id); i < 0 || d.records[i].Removed {
		return "", fmt.Errorf("no desk %q", id)
	}
	owner := d.ownerOf(id)
	if owner == primaryAdminLogin {
		return primaryAdminLogin + staffSuffix, nil
	}
	i := d.find(owner)
	if i < 0 || !factoryStaffEmail(factoryEmail(gateUser{Email: d.records[i].Email})) {
		return "", fmt.Errorf("desk %q has no owner email", id)
	}
	return factoryEmail(gateUser{Email: d.records[i].Email}), nil
}
