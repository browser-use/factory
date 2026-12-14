package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const voiceFixtureKey = "sk-fixture-long-lived-openai-key"
const voiceFixtureSecret = "ek_fixture_short"
const factoryVoicePath = "/voice/session"

// factoryVoiceTestMux sends both providers' integrations to one fixture server, which answers by path.
func factoryVoiceTestMux(t *testing.T, environment string, handler http.HandlerFunc) (http.Handler, *atomic.Int32) {
	t.Helper()
	t.Setenv("FRONTDESK_GATE_ENV", environment)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Goog-Api-Key") != "" {
			t.Error("the service sent a provider credential; the integration adds it")
		}
		handler(w, r)
	}))
	t.Cleanup(upstream.Close)
	openAI, gemini := openAIVoice, geminiVoice
	openAIVoice, geminiVoice = upstream.URL, upstream.URL
	t.Cleanup(func() { openAIVoice, geminiVoice = openAI, gemini })
	return newServer(config{}).factoryRoutes(http.NewServeMux()), &calls
}

func TestFactoryVoiceSession(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	h, _ := factoryVoiceTestMux(t, "production", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/realtime/client_secrets" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("wrong OpenAI request: %s %s, content type %q", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
		}
		var got, want any
		const request = `{"expires_after":{"anchor":"created_at","seconds":60},"session":{"type":"transcription","audio":{"input":{"format":{"type":"audio/pcm","rate":24000},"transcription":{"model":"gpt-live-transcribe"},"turn_detection":null}}}}`
		if err := json.Unmarshal([]byte(request), &want); err != nil {
			t.Error(err)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil || !reflect.DeepEqual(got, want) {
			t.Error("wrong OpenAI transcription request")
		}
		_, _ = io.WriteString(w, `{"value":"`+voiceFixtureSecret+`","expires_at":1795440000,"session":{"ignored":"`+voiceFixtureKey+`"}}`)
	})
	w := factoryTestCall(h, "POST", factoryVoicePath, "", factoryAdminUser)
	var got, want any
	const response = `{"secret":"` + voiceFixtureSecret + `","expires_at":1795440000,"model":"gpt-live-transcribe"}`
	if err := json.Unmarshal([]byte(response), &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 || !reflect.DeepEqual(got, want) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("wanted only the speech session and no-store; got status %d, cache control %q", w.Code, w.Header().Get("Cache-Control"))
	}
	if strings.Contains(logs.String(), voiceFixtureKey) || strings.Contains(logs.String(), voiceFixtureSecret) {
		t.Fatal("voice credentials were logged")
	}
}

func TestFactoryVoiceAccess(t *testing.T) {
	for _, test := range []struct {
		name, env string
		user      gateUser
		status    int
	}{
		{"no gate identity", "staging", gateUser{}, 401},
		{"outsider", "staging", gateUser{Email: "outsider@example.com"}, 403},
		{"read only", "staging", gateUser{Email: factoryCheck}, 403},
		{"staff", "production", gateUser{Email: "lena.w@staff.example.com"}, 200},
		{"production gate test flag", "production", gateUser{Email: "lena.w@staff.example.com", Test: true}, 403},
	} {
		t.Run(test.name, func(t *testing.T) {
			h, calls := factoryVoiceTestMux(t, test.env, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, `{"value":"`+voiceFixtureSecret+`","expires_at":1}`)
			})
			req := factoryTestRequest("POST", factoryVoicePath, "", test.user)
			req.Header.Set("Authorization", "Bearer not-a-gate-identity")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			var wantCalls int32
			if test.status == 200 {
				wantCalls = 1
			}
			if w.Code != test.status || calls.Load() != wantCalls {
				t.Fatalf("got status %d and %d upstream calls; want %d and %d", w.Code, calls.Load(), test.status, wantCalls)
			}
		})
	}
}

func TestFactoryVoiceUpstreamFailure(t *testing.T) {
	for _, test := range []struct {
		name, body string
		status     int
	}{
		{"error", `{"error":{"message":"` + voiceFixtureKey + ` ` + voiceFixtureSecret + `"}}`, 401},
		{"redirect", "", 307},
		{"not a secret", `{"value":"not-ephemeral"}`, 200},
		{"garbage", `<html>`, 200},
	} {
		t.Run(test.name, func(t *testing.T) {
			key := voiceFixtureKey
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })
			h, calls := factoryVoiceTestMux(t, "staging", func(w http.ResponseWriter, r *http.Request) {
				if test.status == 307 {
					w.Header().Set("Location", "https://example.com/redirected")
				}
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			})
			w := factoryTestCall(h, "POST", factoryVoicePath, "", factoryAdminUser)
			if w.Code != 502 || w.Body.String() != "{\"detail\":\"The speech engine is unavailable\"}\n" || calls.Load() != 1 {
				t.Fatalf("wanted a generic 502 and no retry/redirect; got status %d and %d upstream calls", w.Code, calls.Load())
			}
			if strings.Contains(logs.String(), key) || strings.Contains(logs.String(), voiceFixtureSecret) {
				t.Fatal("voice credentials were logged")
			}
		})
	}
}

const voiceOffer = "v=0\r\no=- 1 2 IN IP4 127.0.0.1\r\n"
const factoryVoiceCallPath = "/voice/call"

func TestFactoryVoiceCallGPTLive(t *testing.T) {
	h, calls := factoryVoiceTestMux(t, "production", func(w http.ResponseWriter, r *http.Request) {
		var got struct {
			Session struct {
				Model        string `json:"model"`
				Instructions string `json:"instructions"`
				Audio        struct {
					Output struct {
						Voice string `json:"voice"`
					} `json:"output"`
				} `json:"audio"`
				Delegation struct {
					Type string `json:"type"`
				} `json:"delegation"`
			} `json:"session"`
			Transport struct {
				Type string `json:"type"`
				SDP  string `json:"sdp"`
			} `json:"transport"`
		}
		if r.URL.Path != "/v1/live/sessions" || json.NewDecoder(r.Body).Decode(&got) != nil || got.Session.Model != "gpt-live-1.1" || got.Session.Audio.Output.Voice != "marin" ||
			got.Session.Delegation.Type != "client" || got.Transport.Type != "webrtc" || got.Transport.SDP != voiceOffer ||
			!strings.Contains(got.Session.Instructions, "only their tap on Confirm or their own \"confirm\" after that counts") {
			t.Errorf("wrong GPT-Live request to %s: %+v", r.URL.Path, got)
		}
		w.WriteHeader(201)
		_, _ = io.WriteString(w, `{"session":{"id":"live_1"},"transport":{"type":"webrtc","sdp":"v=0 answer"}}`)
	})
	body, _ := json.Marshal(map[string]string{"engine": "gpt-live", "sdp": voiceOffer})
	w := factoryTestCall(h, "POST", factoryVoiceCallPath, string(body), factoryAdminUser)
	if w.Code != 200 || calls.Load() != 1 || strings.TrimSpace(w.Body.String()) != `{"engine":"gpt-live","model":"gpt-live-1.1","sdp":"v=0 answer"}` || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestFactoryVoiceCallGemini(t *testing.T) {
	h, _ := factoryVoiceTestMux(t, "production", func(w http.ResponseWriter, r *http.Request) {
		var got struct {
			Uses  int `json:"uses"`
			Setup struct {
				Model string `json:"model"`
				Tools []struct {
					FunctionDeclarations []struct {
						Name     string `json:"name"`
						Behavior string `json:"behavior"`
					} `json:"functionDeclarations"`
				} `json:"tools"`
			} `json:"bidiGenerateContentSetup"`
			NewSessionExpireTime string `json:"newSessionExpireTime"`
		}
		if r.URL.Path != "/v1beta/auth_tokens" || json.NewDecoder(r.Body).Decode(&got) != nil || got.Uses != 1 || got.Setup.Model != geminiModel ||
			len(got.Setup.Tools) != 1 || got.Setup.Tools[0].FunctionDeclarations[0].Name != "ask_front_desk" || got.NewSessionExpireTime == "" {
			t.Errorf("wrong Gemini token request to %s: %+v", r.URL.Path, got)
		}
		_, _ = io.WriteString(w, `{"name":"auth_tokens/abc123"}`)
	})
	w := factoryTestCall(h, "POST", factoryVoiceCallPath, `{"engine":"gemini-live"}`, factoryAdminUser)
	var got voiceCall
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Token != "auth_tokens/abc123" || got.Model != geminiModel ||
		!strings.HasPrefix(got.URL, "wss://generativelanguage.googleapis.com/") || !strings.Contains(string(got.Setup), `"ask_front_desk"`) {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

type voiceTokenTransport struct{}

func (voiceTokenTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"name":"auth_tokens/abc123"}`))}, nil
}

func TestFactoryVoiceCallChatContext(t *testing.T) {
	previous := voiceHTTP
	voiceHTTP = &http.Client{Transport: voiceTokenTransport{}}
	t.Cleanup(func() { voiceHTTP = previous })

	service := http.NewServeMux()
	service.HandleFunc("/conversation", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"items":[{"id":"1","role":"user","text":"Written chat"},{"id":"2","role":"user","text":"Spoken turn","spoken":true}]}`)
	})
	for _, test := range []struct {
		name, saved, context string
		device, unavailable  bool
		wantChat             bool
	}{
		{name: "device saved off", saved: "false", context: `,"context":"chat"`, device: true},
		{name: "device saved on", saved: "true", device: true, wantChat: true},
		{name: "device overrides invalid context string", saved: "true", context: `,"context":"invalid"`, device: true, wantChat: true},
		{name: "device defaults", device: true, wantChat: true},
		{name: "device store unavailable", context: `,"context":"chat"`, device: true, unavailable: true},
		{name: "browser opts in", saved: "false", context: `,"context":"chat"`, wantChat: true},
		{name: "browser omits context", saved: "true", wantChat: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var cfg config
			if !test.unavailable {
				cfg.alertsPath = filepath.Join(t.TempDir(), "tasks.db")
			}
			server := newServer(cfg)
			handler := server.factoryRoutes(service)
			user := factoryAdminUser
			if test.saved != "" {
				if test.saved == "true" {
					user = gateUser{Email: secondaryAdminFixture}
				}
				layout := `{"layout":{"panels":[{"id":"chat","slot":"main","options":{"voiceChatContext":` + test.saved + `}}]}}`
				if response := factoryTestCall(handler, "POST", "/layout", layout, user); response.Code != 200 {
					t.Fatalf("saving layout: %d %s", response.Code, response.Body)
				}
			}
			user.Key, user.Voice, user.Talk = test.device, test.device, test.device
			response := factoryTestCall(handler, "POST", factoryVoiceCallPath, `{"engine":"gemini-live"`+test.context+`}`, user)
			var call voiceCall
			if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &call) != nil {
				t.Fatalf("starting call: %d %s", response.Code, response.Body)
			}
			if seed := string(call.Seed); !strings.Contains(seed, "Spoken turn") || strings.Contains(seed, "Written chat") != test.wantChat {
				t.Errorf("seed = %s; want spoken turn and written chat = %t", seed, test.wantChat)
			}
		})
	}
}

func TestFactoryVoiceCallRefuses(t *testing.T) {
	for _, test := range []struct {
		name, body, answer string
		status             int
		calls              int32
	}{
		{"unknown engine", `{"engine":"other"}`, "", 422, 0},
		{"GPT-Live without offer", `{"engine":"gpt-live"}`, "", 422, 0},
		{"Gemini with offer", `{"engine":"gemini-live","sdp":"v=0"}`, "", 422, 0},
		{"not an offer", `{"engine":"gpt-live","sdp":"hello"}`, "", 422, 0},
		{"unknown field", `{"engine":"gemini-live","model":"x"}`, "", 422, 0},
		{"trailing data", `{"engine":"gemini-live"} garbage`, "", 422, 0},
		{"second object", `{"engine":"gemini-live"}{"engine":"gpt-live"}`, "", 422, 0},
		{"Gemini answer with trailing data", `{"engine":"gemini-live"}`, `{"name":"auth_tokens/a"} garbage`, 502, 1},
		{"Gemini answer past the limit", `{"engine":"gemini-live"}`, `{"name":"auth_tokens/a"}` + strings.Repeat(" ", maxVoiceAnswer) + " garbage", 502, 1},
		{"GPT-Live answer without SDP", `{"engine":"gpt-live","sdp":"v=0"}`, `{"transport":{"sdp":""}}`, 502, 1},
		{"Gemini answer without token", `{"engine":"gemini-live"}`, `{"name":""}`, 502, 1},
		{"Gemini token with a query", `{"engine":"gemini-live"}`, `{"name":"a&key=b"}`, 502, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			h, calls := factoryVoiceTestMux(t, "production", func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, test.answer)
			})
			w := factoryTestCall(h, "POST", factoryVoiceCallPath, test.body, factoryAdminUser)
			if w.Code != test.status || calls.Load() != test.calls {
				t.Fatalf("got %d with %d upstream calls: %s", w.Code, calls.Load(), w.Body)
			}
		})
	}
}

func TestSpokenWordsNeverApprove(t *testing.T) {
	e := deskFixture(t)
	ctx := context.Background()
	if err := e.cfg.store.addMessage(ctx, primaryAdminLogin, InboxLine{ID: "msg_spoken", Sender: primaryAdminLogin, Text: "approve it", At: time.Now(), Spoken: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := approvingMessage(ctx, e.cfg.store, "msg_spoken"); err == nil || !strings.Contains(err.Error(), "spoken") {
		t.Fatalf("a spoken message approved: %v", err)
	}
	if got := withFiles(InboxLine{Text: "approve it", Spoken: true}); !strings.HasPrefix(got, "approve it\n\nSpoken in a voice call") {
		t.Fatalf("the desk is not told the words were spoken: %q", got)
	}
}

func TestSpokenMessageShowsAsSpoken(t *testing.T) {
	e := deskFixture(t)
	for _, q := range []string{"/messages?spoken=1", "/messages"} {
		raw, _ := json.Marshal(map[string]string{"sender": lena, "desk": "lena.w", "text": "said at " + q})
		if w := e.call("POST", q, string(raw)); w.Code != 202 {
			t.Fatal(w.Code, w.Body)
		}
	}
	c, code := e.conversation(lena, "lena.w")
	got := map[string]bool{}
	for _, it := range c.Items {
		if strings.HasPrefix(it.Text, "said at ") {
			got[it.Text] = it.Spoken
		}
	}
	if code != 200 || len(got) != 2 || !got["said at /messages?spoken=1"] || got["said at /messages"] {
		t.Fatalf("spoken marks in the chat: %v (status %d)", got, code)
	}
}
