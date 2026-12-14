package frontdesk

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A resume mints a new token for the same Gemini session: the token's locked setup carries the handle, and the call log
// gets no second row for it.
func TestFactoryVoiceCallResume(t *testing.T) {
	var handle atomic.Value
	h, calls := factoryVoiceTestMux(t, "production", func(w http.ResponseWriter, r *http.Request) {
		var got struct {
			Setup struct {
				SessionResumption struct {
					Handle string `json:"handle"`
				} `json:"sessionResumption"`
			} `json:"bidiGenerateContentSetup"`
		}
		if r.URL.Path != "/v1beta/auth_tokens" || json.NewDecoder(r.Body).Decode(&got) != nil {
			t.Errorf("wrong Gemini token request to %s", r.URL.Path)
		}
		handle.Store(got.Setup.SessionResumption.Handle)
		_, _ = io.WriteString(w, `{"name":"auth_tokens/r1"}`)
	})
	// the call's start is already in the log; its resume adds no row
	st := testStore(t)
	if _, err := st.writer.ExecContext(t.Context(), `INSERT INTO voice_calls (call, person, desk, device, engine, started, expires)
		VALUES ('A118795E-9E4F-44C0', 'admin', 'admin', 'browser', 'gemini-live', ?, ?)`,
		time.Now().UTC().Format(timeFormat), time.Now().Add(30*time.Minute).UTC().Format(timeFormat)); err != nil {
		t.Fatal(err)
	}
	h = newServer(config{store: st}).factoryRoutes(http.NewServeMux())
	w := factoryTestCall(h, "POST", factoryVoiceCallPath, `{"engine":"gemini-live","call":"A118795E-9E4F-44C0","resume":"Cg-handle_1/x="}`, factoryAdminUser)
	var got voiceCall
	if w.Code != 200 || calls.Load() != 1 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Token != "auth_tokens/r1" ||
		handle.Load() != "Cg-handle_1/x=" || !strings.Contains(string(got.Setup), `"handle":"Cg-handle_1/x="`) || got.Seed != nil {
		t.Fatalf("got %d %s (handle %v)", w.Code, w.Body, handle.Load())
	}
	if rows, err := st.voiceCalls(t.Context(), time.Time{}, 5, time.Now()); err != nil || len(rows) != 1 {
		t.Fatalf("call log after the resume: %d rows, %v", len(rows), err)
	}
	for _, body := range []string{
		`{"engine":"gemini-live","resume":"h"}`,                                 // no call
		`{"engine":"gemini-live","call":"A118795E-9E4F","resume":""}`,           // empty handle
		`{"engine":"gpt-live","sdp":"v=0","call":"A118795E-9E4F","resume":"h"}`, // GPT-Live can't resume
		`{"engine":"gemini-live","call":"A118795E-9E4F","resume":"h&x"}`,        // not a handle
		`{"engine":"gemini-live","call":"A118795E-9E4F","resume":"h","context":"chat"}`,
		`{"engine":"gemini-live","call":"A118795E-9E4F","resume":"h","context":""}`, // a resume has its context
	} {
		if w := factoryTestCall(h, "POST", factoryVoiceCallPath, body, factoryAdminUser); w.Code != 422 || calls.Load() != 1 {
			t.Errorf("%s: got %d with %d upstream calls", body, w.Code, calls.Load())
		}
	}
}

// An end's detail is kept with its reason; an over-long one is refused.
func TestFactoryVoiceEndDetail(t *testing.T) {
	t.Setenv("FRONTDESK_GATE_ENV", "production")
	st := testStore(t)
	if _, err := st.writer.ExecContext(t.Context(), `INSERT INTO voice_calls (call, person, desk, device, engine, started, expires)
		VALUES ('A118795E-9E4F', 'admin', 'admin', 'browser', 'gemini-live', ?, ?)`,
		time.Now().UTC().Format(timeFormat), time.Now().Add(time.Hour).UTC().Format(timeFormat)); err != nil {
		t.Fatal(err)
	}
	h := newServer(config{store: st}).factoryRoutes(http.NewServeMux())
	long, _ := json.Marshal(map[string]string{"call": "A118795E-9E4F", "reason": "engine", "detail": strings.Repeat("é", voiceEndDetail+1)})
	if w := factoryTestCall(h, "POST", "/voice/end", string(long), factoryAdminUser); w.Code != 422 {
		t.Fatalf("long detail: got %d", w.Code)
	}
	// the longest detail, escaped as JSON surrogate pairs, still fits the body
	emoji := `{"call":"A118795E-9E4F","reason":"engine","detail":"` + strings.Repeat(`\ud83d\ude00`, voiceEndDetail) + `"}`
	if w := factoryTestCall(h, "POST", "/voice/end", emoji, factoryAdminUser); w.Code != 204 {
		t.Fatalf("longest detail: got %d %s", w.Code, w.Body)
	}
	if _, err := st.writer.ExecContext(t.Context(), `UPDATE voice_calls SET ended = '', reason = ''`); err != nil {
		t.Fatal(err)
	}
	if w := factoryTestCall(h, "POST", "/voice/end", `{"call":"A118795E-9E4F","reason":"engine","detail":"socket closed 1011:\n\u001b[2J internal"}`, factoryAdminUser); w.Code != 204 {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	calls, err := st.voiceCalls(t.Context(), time.Time{}, 5, time.Now())
	if err != nil || len(calls) != 1 || calls[0].Reason != "engine (socket closed 1011: [2J internal)" {
		t.Fatalf("got %+v %v", calls, err)
	}
}
