package frontdesk

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// The voice providers' keys never reach this service: the configured voice endpoints supply them. Each call here only mints
// what one browser needs for one session; the audio then goes between the browser and the provider.
var (
	openAIVoice = env("FRONTDESK_OPENAI_VOICE_URL", "")
	geminiVoice = env("FRONTDESK_GEMINI_VOICE_URL", "")
)

// voiceResumeHandle is a Gemini session handle as the app hands it back: opaque, URL-safe text (the body limit bounds it).
var voiceResumeHandle = regexp.MustCompile(`^[A-Za-z0-9_.:/+=-]+$`)

const (
	voiceModel       = "gpt-live-transcribe"
	voiceSecretTTL   = 60
	voiceUnavailable = "The speech engine is unavailable"
	// maxOffer bounds a browser's WebRTC offer; a real one with one audio track and a data channel is a few kilobytes.
	maxOffer = 32 << 10
	// maxVoiceAnswer bounds a provider's answer; a real one (an SDP answer, a token) is a few kilobytes.
	maxVoiceAnswer = 256 << 10
)

var voiceHTTP = &http.Client{
	Timeout: factoryWriteTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type voiceSession struct {
	Secret    string `json:"secret"`
	ExpiresAt int64  `json:"expires_at"`
	Model     string `json:"model"`
}

// voiceAllowed refuses the test login outside the staging gate, where it may try dictation and calls. The request's own
// gate decides: the service answers the production and the staging gate at once.

// voicePost sends one JSON call to a provider through its integration and decodes the answer; any other status, a body
// that is not JSON, or a redirect is the engine being unavailable.
func voicePost(ctx context.Context, url string, body, out any) (int, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := voiceHTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return resp.StatusCode, errors.New("refused")
	}
	// one byte past the limit tells a body that ends at it from one cut there
	raw, err = io.ReadAll(io.LimitReader(resp.Body, maxVoiceAnswer+1))
	if err != nil || len(raw) > maxVoiceAnswer {
		return resp.StatusCode, errors.New("answer too large")
	}
	return resp.StatusCode, decodeOne(bytes.NewReader(raw), out)
}

// decodeOne decodes exactly one JSON value: anything after it, such as a second object or stray text, is an error.
func decodeOne(r io.Reader, out any) error {
	dec := json.NewDecoder(r)
	if err := dec.Decode(out); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("more than one JSON value")
	}
	return nil
}

// factoryVoice mints a one-minute OpenAI transcription secret for dictation in the chat box.
func factoryVoice(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var out struct {
		Value     string `json:"value"`
		ExpiresAt int64  `json:"expires_at"`
	}
	start := time.Now()
	status, err := voicePost(r.Context(), openAIVoice+"/v1/realtime/client_secrets", map[string]any{
		"expires_after": map[string]any{"anchor": "created_at", "seconds": voiceSecretTTL},
		"session": map[string]any{
			"type": "transcription",
			"audio": map[string]any{"input": map[string]any{
				"format":         map[string]any{"type": "audio/pcm", "rate": 24000},
				"transcription":  map[string]any{"model": voiceModel},
				"turn_detection": nil,
			}},
		},
	}, &out)
	if err != nil || !strings.HasPrefix(out.Value, "ek_") {
		slog.Warn("factory.voice_session_failed", "status", status)
		factoryError(w, 502, voiceUnavailable)
		return
	}
	slog.Info("factory.voice_session", "ms", time.Since(start).Milliseconds())
	factoryJSON(w, 200, voiceSession{Secret: out.Value, ExpiresAt: out.ExpiresAt, Model: voiceModel})
}

// voiceCall is what a browser needs to start one voice call with its engine: OpenAI's WebRTC answer to its offer for
// GPT-Live, or a one-use token, the socket and the setup to send for Gemini 4 Live.
type voiceCall struct {
	Engine string          `json:"engine"`
	Model  string          `json:"model"`
	SDP    string          `json:"sdp,omitempty"`
	Token  string          `json:"token,omitempty"`
	URL    string          `json:"url,omitempty"`
	Setup  json.RawMessage `json:"setup,omitempty"`
	// Seed is the message the page sends Gemini after its setup: the call's earlier turns (voice_seed.go).
	Seed json.RawMessage `json:"seed,omitempty"`
}

// voiceEngine is one voice provider behind the Talk button (Settings › General › Voice engine); a new provider is one
// more of these.
type voiceEngine interface {
	// voice is the person's GPT-Live voice (voice_choice.go), which other engines ignore
	start(ctx context.Context, offer string, seed []seedTurn, resume, instructions string, speakFirst bool, voice string) (voiceCall, int, error)
	needsOffer() bool
	resumes() bool
}

var voiceEngines = map[string]voiceEngine{"gpt-live": gptLive{}, "gemini-live": geminiLive{}}

type gptLive struct{}

func (gptLive) needsOffer() bool { return true }

func (gptLive) resumes() bool { return false }

func (gptLive) start(ctx context.Context, offer string, seed []seedTurn, _, instructions string, _ bool, voice string) (voiceCall, int, error) {
	var out struct {
		Transport struct {
			SDP string `json:"sdp"`
		} `json:"transport"`
	}
	const model = "gpt-live-1.1"
	session := map[string]any{
		"model":        model,
		"instructions": instructions,
		"audio":        map[string]any{"output": map[string]any{"voice": voice}},
		"delegation":   map[string]any{"type": "client", "acknowledgement_delay_ms": 800},
		"store":        false,
	}
	if len(seed) > 0 {
		session["input"] = gptLiveInput(seed)
	}
	status, err := voicePost(ctx, openAIVoice+"/v1/live/sessions", map[string]any{
		"session":   session,
		"transport": map[string]any{"type": "webrtc", "sdp": offer},
	}, &out)
	if err == nil && !strings.HasPrefix(out.Transport.SDP, "v=0") {
		err = errors.New("no SDP answer")
	}
	return voiceCall{Engine: "gpt-live", Model: model, SDP: out.Transport.SDP}, status, err
}

type geminiLive struct{}

func (geminiLive) needsOffer() bool { return false }

// Gemini resumes a dropped session: the app reconnects with the last handle Gemini gave it (sessionResumptionUpdate), on
// a new token, when the socket drops or Gemini says it will close it (goAway), so a call outlives one connection and the
// 30-minute token.
func (geminiLive) resumes() bool { return true }

const geminiModel = "models/gemini-4-live"

// geminiSetup is the session the token is locked to, which the browser sends as its first message; resume is the
// handle of the session it continues, or empty for a new one.
func geminiSetup(resume, instructions string) map[string]any {
	resumption := map[string]any{}
	if resume != "" {
		resumption["handle"] = resume
	}
	return map[string]any{
		"model":             geminiModel,
		"generationConfig":  map[string]any{"responseModalities": []string{"AUDIO"}},
		"systemInstruction": map[string]any{"parts": []any{map[string]any{"text": instructions}}},
		"tools": []any{map[string]any{"functionDeclarations": []any{map[string]any{
			"name":        "ask_front_desk",
			"description": "Pass the person's request to their Front desk, which does the work and replies; say its reply when it arrives.",
			"parameters": map[string]any{
				"type":       "OBJECT",
				"properties": map[string]any{"request": map[string]any{"type": "STRING", "description": "The person's request in their own words"}},
				"required":   []string{"request"},
			},
			"behavior": "NON_BLOCKING",
		}}}},
		"inputAudioTranscription":  map[string]any{},
		"outputAudioTranscription": map[string]any{},
		"contextWindowCompression": map[string]any{"slidingWindow": map[string]any{}},
		"sessionResumption":        resumption,
	}
}

func (geminiLive) start(ctx context.Context, _ string, seed []seedTurn, resume, instructions string, speakFirst bool, _ string) (voiceCall, int, error) {
	setup := geminiSetup(resume, instructions)
	now := time.Now().UTC()
	var out struct {
		Name string `json:"name"`
	}
	status, err := voicePost(ctx, geminiVoice+"/v1beta/auth_tokens", map[string]any{
		"uses":                     1,
		"expireTime":               now.Add(30 * time.Minute).Format(time.RFC3339),
		"newSessionExpireTime":     now.Add(time.Minute).Format(time.RFC3339),
		"bidiGenerateContentSetup": setup,
	}, &out)
	if err == nil && (out.Name == "" || strings.ContainsAny(out.Name, " &?#")) {
		err = errors.New("no token")
	}
	raw, _ := json.Marshal(map[string]any{"setup": setup}) //nolint:errchkjson // only strings, maps and slices
	return voiceCall{
		Engine: "gemini-live", Model: geminiModel, Token: out.Name, Setup: raw, Seed: geminiSeed(seed, speakFirst),
		URL: "wss://generativelanguage.googleapis.com/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContentConstrained",
	}, status, err
}

// factoryVoiceCall starts one voice call with the desk (?desk=) on the engine the person picked: {"engine": "gpt-live",
// "sdp": "<offer>"} or {"engine": "gemini-live"}, with "context": "chat" when the call starts with the recent chat and the
// desk brief rather than the earlier voice turns alone, "voice" for those alone, or none for the saved setting (always used
// for device calls), and "call": the page's id for the call, which its end report names
// (voice_calls.go). "resume": a Gemini session handle continues that call's session on a new connection: no seed, and no
// new row in the call log. service is the service's routes, which read the chat.
func (s *server) factoryVoiceCall(w http.ResponseWriter, r *http.Request, service http.Handler) {
	w.Header().Set("Cache-Control", "no-store")
	if !factoryDesk(w, r) {
		return
	}
	fields := factoryBody(w, r, maxOffer+1024, true, "engine", "sdp", "context", "call", "resume", "opening")
	if fields == nil {
		factoryError(w, 422, `body must be {"engine": "gpt-live" or "gemini-live", "sdp": "<WebRTC offer, GPT-Live only>", "context": "chat" or "voice" (optional), "call": "<the page's call id>" (optional), "resume": "<Gemini session handle>" (optional, with call), "opening": "catchup" (optional)}`)
		return
	}
	body := struct{ Engine, SDP, Context, Call, Resume, Opening string }{fields.text("engine"), fields.text("sdp"), fields.text("context"),
		fields.text("call"), fields.text("resume"), fields.text("opening")}
	user, _ := gateUserFrom(r)
	if user.Key {
		body.Context = "" // the apps follow the person's saved choice (voiceChatContext)
	}
	engine, ok := voiceEngines[body.Engine]
	switch {
	case body.Opening != "" && (body.Opening != "catchup" || fields["resume"] != nil):
		factoryError(w, 422, `opening must be "catchup" on a new call or left out`)
		return
	case body.Context != "" && body.Context != "chat" && body.Context != "voice":
		factoryError(w, 422, `context must be "chat", "voice" or left out`)
		return
	case body.Call != "" && !voiceCallID.MatchString(body.Call):
		factoryError(w, 422, "call must be the page's call id")
		return
	case !ok:
		factoryError(w, 422, "Unknown voice engine")
		return
	case engine.needsOffer() != (body.SDP != ""), body.SDP != "" && !strings.HasPrefix(body.SDP, "v=0"):
		factoryError(w, 422, "GPT-Live needs the browser's WebRTC offer, and Gemini none")
		return
	case fields["resume"] != nil && (!engine.resumes() || body.Call == "" || fields["context"] != nil || !voiceResumeHandle.MatchString(body.Resume)):
		factoryError(w, 422, "resume takes a Gemini session handle and the call's id, without context")
		return
	}
	start := time.Now()
	chat := s.voiceChatContext(r, body.Context)
	// the desk brief goes with the chat: the setting that sends one sends the other (voice_brief.go); a resumed session
	// gets it fresh
	brief := ""
	if chat {
		brief = s.voiceBrief(r.Context(), factoryViewer(r), start)
	}
	if body.Resume != "" {
		// the session already holds the call's turns; its start is in the call log already
		call, status, err := engine.start(r.Context(), "", nil, body.Resume, callInstructions(brief), false, "")
		if err != nil {
			slog.Warn("factory.voice_resume_failed", "engine", body.Engine, "status", status)
			factoryError(w, 502, voiceUnavailable)
			return
		}
		slog.Info("factory.voice_resume", "engine", body.Engine, "ms", time.Since(start).Milliseconds())
		factoryJSON(w, 200, call)
		return
	}
	seed := s.voiceSeed(r, service, chat)
	seeded := time.Since(start)
	instructions := callInstructions(brief)
	person := factoryViewer(r)
	var opening catchupScript
	if body.Opening == "catchup" && body.Engine == "gemini-live" {
		opening = s.catchup.take(person, time.Now())
		if opening.text != "" {
			instructions += catchupOpening + opening.text
		}
	}
	voice := ""
	if body.Engine == "gpt-live" {
		voice = s.callVoice(r)
	}
	call, status, err := engine.start(r.Context(), body.SDP, seed, "", instructions, opening.text != "", voice)
	if err != nil {
		slog.Warn("factory.voice_call_failed", "engine", body.Engine, "status", status)
		factoryError(w, 502, voiceUnavailable)
		return
	}
	// the call log starts now, as the engine is ready for the browser (voice_calls.go)
	s.logVoiceCall(r.Context(), r, body.Call, body.Engine, time.Now())
	slog.Info("factory.voice_call", "engine", body.Engine, "ms", time.Since(start).Milliseconds(), "seed_ms", seeded.Milliseconds(),
		"seed_turns", len(seed), "context", cmp.Or(body.Context, "voice"), "chat", chat, "brief_bytes", len(brief))
	factoryJSON(w, 200, call)
}
