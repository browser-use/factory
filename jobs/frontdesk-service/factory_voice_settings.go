package frontdesk

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

const voiceEngineOption = "voiceEngine"
const voiceContextOption = "voiceChatContext"

type voiceSettings struct {
	Engine      string `json:"engine"`
	ChatContext bool   `json:"chat_context"`
	Voice       string `json:"voice"`
}

type voiceSettingsChange struct {
	Engine      *string `json:"engine"`
	ChatContext *bool   `json:"chat_context"`
	Voice       *string `json:"voice"` // set on its own: it lives beside the layout (voice_choice.go)
}

var errVoiceLayoutLimit = errors.New("voice settings exceed layout limits")
var errVoiceChatMissing = errors.New("no chat panel in layout")

func (s *server) serveVoiceSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Has("desk") {
		factoryError(w, 422, "Voice settings are for your own desk")
		return
	}
	write := r.Method == http.MethodPost
	var changes voiceSettingsChange
	if write {
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&changes) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF || !changes.valid() {
			factoryError(w, 422, "Invalid voice settings")
			return
		}
	}
	ctx, email := r.Context(), ownLayoutEmail(r)
	db, err := openLayoutDB(ctx, s.cfg.alertsPath)
	if err != nil {
		layoutUnavailable(w, r, err)
		return
	}
	defer func() { _ = db.Close() }()
	if changes.Voice != nil {
		if err := saveVoice(ctx, db, email, *changes.Voice); err != nil {
			layoutUnavailable(w, r, err)
			return
		}
	}
	layoutChange := changes.Engine != nil || changes.ChatContext != nil
	var layout string
	if layoutChange {
		layout, err = saveVoiceLayout(ctx, db, email, changes)
	} else {
		layout, err = loadVoiceLayout(ctx, db, email)
	}
	switch {
	case err == nil, !layoutChange && errors.Is(err, sql.ErrNoRows):
		settings := voiceSettingsOf(layout, email)
		if settings.Voice, err = loadVoice(ctx, db, email); err != nil {
			layoutUnavailable(w, r, err)
			return
		}
		factoryJSON(w, 200, settings)
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, errVoiceChatMissing):
		factoryError(w, 409, "Pick it once in Factory's Settings on the web; then it follows you here.")
	case errors.Is(err, errVoiceLayoutLimit):
		factoryError(w, 422, "Voice settings do not fit in the layout")
	default:
		layoutUnavailable(w, r, err)
	}
}

func (changes voiceSettingsChange) valid() bool {
	if changes.Voice != nil {
		return changes.Engine == nil && changes.ChatContext == nil && gptLiveVoices[*changes.Voice]
	}
	if changes.Engine == nil {
		return changes.ChatContext != nil
	}
	_, ok := voiceEngines[*changes.Engine]
	return ok
}

type voiceLayoutReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func loadVoiceLayout(ctx context.Context, db voiceLayoutReader, email string) (string, error) {
	var layout string
	err := db.QueryRowContext(ctx, `SELECT layout FROM front_desk_layout WHERE email = ?`, email).Scan(&layout)
	return layout, err
}

// voiceSettingsOf reads the two voice options as calls (layoutBool) and factory-ui read them: the first chat panel entry
// that sets each one, with a repeated key keeping its last value, so Settings never shows a different choice.
func voiceSettingsOf(layout, email string) voiceSettings {
	settings := voiceSettings{Engine: "gpt-live", ChatContext: email == primaryAdminLogin+staffSuffix}
	if layout == "" {
		return settings
	}
	include, set, err := layoutBool(json.RawMessage(layout), "chat", voiceContextOption)
	switch {
	case err != nil:
		settings.ChatContext = false // as voiceChatContext does for an unreadable layout
	case set:
		settings.ChatContext = include
	}
	panels, err := layoutPanels(json.RawMessage(layout))
	if err != nil {
		return settings
	}
	for _, p := range panels {
		var id, engine string
		var options map[string]json.RawMessage
		if json.Unmarshal(p["id"], &id) != nil || id != "chat" || json.Unmarshal(p["options"], &options) != nil {
			continue
		}
		if json.Unmarshal(options[voiceEngineOption], &engine) == nil {
			if _, known := voiceEngines[engine]; known {
				settings.Engine = engine
			}
			break
		}
	}
	return settings
}

func saveVoiceLayout(ctx context.Context, db *sql.DB, email string, changes voiceSettingsChange) (string, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	layout, err := loadVoiceLayout(ctx, tx, email)
	if err != nil {
		return "", err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(layout), &fields); err != nil {
		return "", err
	}
	var panels []map[string]json.RawMessage
	if err := json.Unmarshal(fields["panels"], &panels); err != nil {
		return "", err
	}
	found := false
	for _, panel := range panels {
		var id string
		if json.Unmarshal(panel["id"], &id) != nil || id != "chat" {
			continue
		}
		found = true
		options := make(map[string]json.RawMessage)
		if raw, ok := panel["options"]; ok {
			if err := json.Unmarshal(raw, &options); err != nil {
				return "", err
			}
			if options == nil {
				return "", errors.New("invalid stored chat options")
			}
		}
		if changes.Engine != nil {
			if options[voiceEngineOption], err = json.Marshal(*changes.Engine); err != nil {
				return "", err
			}
		}
		if changes.ChatContext != nil {
			if options[voiceContextOption], err = json.Marshal(*changes.ChatContext); err != nil {
				return "", err
			}
		}
		panel["options"], err = json.Marshal(options)
		if err != nil {
			return "", err
		}
	}
	if !found {
		return "", errVoiceChatMissing
	}
	fields["panels"], err = json.Marshal(panels)
	if err != nil {
		return "", err
	}
	updated, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}
	if len(updated)+len(`{"layout":}`) > maxLayoutBody || !validLayout(updated) {
		return "", errVoiceLayoutLimit
	}
	if _, err := tx.ExecContext(ctx, saveLayoutSQL, email, string(updated), time.Now().UTC().Format(layoutTimestamp)); err != nil {
		return "", err
	}
	return string(updated), tx.Commit()
}
