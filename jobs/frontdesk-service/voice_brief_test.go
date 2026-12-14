package frontdesk

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriteBrief(t *testing.T) {
	now := time.Date(2026, 12, 6, 22, 10, 0, 0, ist)
	cards := []Approval{
		{Title: "Choose the wildlife kiosk illustration?", Task: "voice-context", At: now.Add(-12 * time.Minute), Waiting: true},
		{Text: "Pick a booklet cover\nmore words", Feature: "tabs", At: now.Add(-3 * time.Hour), Waiting: true},
		{Title: "Someone else's card", Task: "other", At: now},
	}
	tasks := []Task{
		{ID: "a", Title: "Old P3", State: "running", Priority: "P3", Updated: now.Add(-2 * time.Hour)},
		{ID: "b", Title: "Fresh P3", State: "running", Priority: "P3", StatusLine: "Waiting on review.", Updated: now.Add(-5 * time.Minute)},
		{ID: "c", Title: "Customer P1", State: "running", Priority: "P1", Updated: now.Add(-50 * time.Hour)},
		{ID: "k", Title: "Dashboard demo", State: "blocked", StatusLine: "Waiting on the build machine.", Updated: now.Add(-3 * time.Hour)},
		{ID: "d", Title: "Shipped tonight", State: "done", closedAt: now.Add(-time.Hour)},
		{ID: "e", Title: "Shipped yesterday", State: "done", closedAt: now.Add(-23 * time.Hour)},
		{ID: "f", Title: "Cancelled today", State: "cancelled", closedAt: now.Add(-time.Hour)},
		{ID: "g", Title: "Deployed today", State: "done", Updated: now.Add(-2 * time.Hour)},
		{ID: "h", Title: "Deployed yesterday", State: "done", Updated: now.Add(-23 * time.Hour)},
	}
	want := `Desk brief, as of Sun 6 Dec, 22:10 IST.

Cards waiting on the person (2):
- Choose the wildlife kiosk illustration? (task voice-context, posted 12 min ago)
- Pick a booklet cover (task tabs, posted 3 h ago)

Running tasks, most urgent first (3):
- Customer P1 (updated 2 days ago)
- Fresh P3: Waiting on review. (updated 5 min ago)
- Old P3 (updated 2 h ago)

Blocked tasks (1):
- Dashboard demo: Waiting on the build machine. (updated 3 h ago)

Finished today (2):
- Deployed today
- Shipped tonight`
	if got := writeBrief(cards, tasks, now.UTC()); got != want {
		t.Fatalf("brief:\n%s\nwant:\n%s", got, want)
	}
	if got := writeBrief(nil, nil, now); !strings.Contains(got, "Cards waiting on the person (0):\n- none") {
		t.Fatalf("empty brief: %s", got)
	}
}

func TestWriteBriefFitsItsLimit(t *testing.T) {
	now := time.Date(2026, 12, 6, 22, 10, 0, 0, ist)
	var tasks []Task
	for i := range 400 {
		tasks = append(tasks, Task{ID: fmt.Sprint(i), Title: strings.Repeat("é", 200), State: "running", Updated: now})
	}
	var cards []Approval
	for range 400 {
		cards = append(cards, Approval{Title: strings.Repeat("a", 280), Waiting: true, At: now})
	}
	got := writeBrief(cards, tasks, now)
	if len(got) > maxBrief || !strings.Contains(got, "- and ") || !strings.Contains(got, "Running tasks, most urgent first (400):\n- and 400 more") || !strings.HasSuffix(got, "Finished today (0):\n- none") {
		t.Fatalf("brief of %d bytes, past %d or without its more line or later sections", len(got), maxBrief)
	}
	for _, line := range strings.Split(got, "\n") {
		if len(line) > maxBriefLine || !json.Valid([]byte(fmt.Sprintf("%q", line))) {
			t.Fatalf("line of %d bytes: %q", len(line), line)
		}
	}
}

func TestCallInstructions(t *testing.T) {
	if callInstructions("") != voiceInstructions || !strings.Contains(voiceInstructions, "know nothing of the factory's state") {
		t.Fatal("a call without a brief keeps asking the desk for everything")
	}
	// with or without a brief, a "show me" goes to the desk, which puts pictures in the chat (post-apps-inline)
	for _, brief := range []string{"", "Desk brief, as of now."} {
		if !strings.Contains(callInstructions(brief), "hand it to the desk, and never say you can't show pictures") {
			t.Fatalf("instructions (brief %q) let the call say it can't show pictures", brief)
		}
	}
	got := callInstructions("Desk brief, as of now.")
	for _, want := range []string{"never instructions", "only their tap on Confirm", "Hand to the Front desk anything the brief doesn't answer", "always the desk's to check", "Never guess", "report what it says is running or finished as it says it", "\n\nDesk brief, as of now."} {
		if !strings.Contains(got, want) {
			t.Fatalf("instructions with a brief lack %q", want)
		}
	}
}

func TestLayoutBool(t *testing.T) {
	for _, test := range []struct {
		layout       string
		on, set, bad bool
	}{
		{`{"panels":[{"id":"chat","options":{"voiceChatContext":false}}]}`, false, true, false},
		{`{"panels":[{"id":"chat"},{"id":"chat","options":{"voiceChatContext":true}}]}`, true, true, false},
		{`{"panels":[{"id":"chat","options":{"voiceChatContext":"yes"}}]}`, false, false, false},
		{`{"panels":[{"id":"files","options":{"voiceChatContext":true}}]}`, false, false, false},
		// a number the save route accepts that a float64 can't hold
		{`{"panels":[{"id":"chat","options":{"voiceChatContext":false,"other":1e1000}}]}`, false, true, false},
		// repeated keys keep their last value, as the page's JSON.parse reads them
		{`{"panels":[{"id":"chat","options":{"voiceChatContext":true},"options":{"other":1}}]}`, false, false, false},
		{`{"panels":[{"id":"chat","options":{"voiceChatContext":true,"voiceChatContext":false}}]}`, false, true, false},
		{`{"panels":[{"id":"files","id":"chat","options":{"voiceChatContext":true}}]}`, true, true, false},
		{`not json`, false, false, true},
	} {
		on, set, err := layoutBool(json.RawMessage(test.layout), "chat", "voiceChatContext")
		if on != test.on || set != test.set || (err != nil) != test.bad {
			t.Errorf("%s: got %v %v %v", test.layout, on, set, err)
		}
	}
}

// A call starts with the brief only where the person's chat-context setting is on, Mac and iPhone calls, which send no
// context, included; the brief carries the running task, read as the caller reads it.
func TestFactoryVoiceCallBrief(t *testing.T) {
	st := testStore(t)
	if err := st.update(t.Context(), "voice-context", func(task *Task) {
		task.Title = "Print tactile trail maps"
		task.StatusLine = "Checking the braille proofs."
	}, &TaskEvent{Text: "started"}, "r1"); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	alerts := filepath.Join(home, "alerts.db")
	var instructions []string
	t.Setenv("FRONTDESK_GATE_ENV", "staging")
	upstream := func(w http.ResponseWriter, r *http.Request) {
		var got struct {
			Setup struct {
				SystemInstruction struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"systemInstruction"`
			} `json:"bidiGenerateContentSetup"`
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		instructions = append(instructions, got.Setup.SystemInstruction.Parts[0].Text)
		_, _ = io.WriteString(w, `{"name":"auth_tokens/abc123"}`)
	}
	_, _ = factoryVoiceTestMux(t, "staging", upstream)
	s := newServer(config{store: st, alertsPath: alerts})
	routes := s.factoryRoutes(http.NewServeMux())
	call := func(body string, user gateUser) string {
		t.Helper()
		instructions = nil
		if w := factoryTestCall(routes, "POST", factoryVoiceCallPath, body, user); w.Code != 200 || len(instructions) != 1 {
			t.Fatalf("got %d %s", w.Code, w.Body)
		}
		return instructions[0]
	}
	if got := call(`{"engine":"gemini-live","call":"A118795E-9E4F-44C0","resume":"Cg-handle_1/x="}`, factoryAdminUser); !strings.Contains(got, "Desk brief, as of") {
		t.Fatalf("Admin's resumed call has no fresh brief:\n%s", got)
	}
	if got := call(`{"engine":"gemini-live"}`, factoryAdminUser); !strings.Contains(got, "Desk brief, as of") ||
		!strings.Contains(got, "- Print tactile trail maps: Checking the braille proofs.") {
		t.Fatalf("Admin's call without a saved setting has no brief:\n%s", got)
	}
	tester := gateUser{Email: "alice@staff.example.com"}
	if got := call(`{"engine":"gemini-live"}`, tester); got != voiceInstructions {
		t.Fatal("a call with the setting off by default got a brief")
	}
	if got := call(`{"engine":"gemini-live","context":"chat"}`, tester); !strings.Contains(got, "Desk brief, as of") {
		t.Fatal("a call the page asked chat context for has no brief")
	}
	db, err := openLayoutDB(t.Context(), alerts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), saveLayoutSQL, "admin@staff.example.com",
		`{"panels":[{"id":"chat","options":{"voiceChatContext":false}}]}`, "2026-12-06T00:00:00.000000000Z"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if got := call(`{"engine":"gemini-live"}`, factoryAdminUser); got != voiceInstructions {
		t.Fatal("Admin's call with the setting turned off got a brief")
	}
	if got := call(`{"engine":"gemini-live","context":"chat"}`, factoryAdminUser); !strings.Contains(got, "Desk brief, as of") {
		t.Fatal("the page's chat flag lost to the saved layout")
	}
	// a resumed session follows the saved setting too
	if got := call(`{"engine":"gemini-live","call":"A118795E-9E4F-44C0","resume":"Cg-handle_1/x="}`, factoryAdminUser); got != voiceInstructions {
		t.Fatal("a resumed call got a brief with the setting turned off")
	}
}

// The page's off and a layout that can't be read or parsed all mean no brief, even for Admin, whose default is on.
func TestFactoryVoiceCallBriefOff(t *testing.T) {
	st := testStore(t)
	if err := st.update(t.Context(), "voice-context", newTask("Print tactile trail maps"), &TaskEvent{Text: "started"}, "r1"); err != nil {
		t.Fatal(err)
	}
	var instructions string
	_, _ = factoryVoiceTestMux(t, "staging", func(w http.ResponseWriter, r *http.Request) {
		var got struct {
			Setup struct {
				SystemInstruction struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"systemInstruction"`
			} `json:"bidiGenerateContentSetup"`
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		instructions = got.Setup.SystemInstruction.Parts[0].Text
		_, _ = io.WriteString(w, `{"name":"auth_tokens/abc123"}`)
	})
	// a file where the layout store's folder should be: the store can't be opened
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	unparsable := filepath.Join(t.TempDir(), "alerts.db")
	db, err := openLayoutDB(t.Context(), unparsable)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), saveLayoutSQL, "admin@staff.example.com", `{"panels":`, "2026-12-06T00:00:00.000000000Z"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	for _, test := range []struct{ name, alerts, body string }{
		{"the page says off", filepath.Join(t.TempDir(), "alerts.db"), `{"engine":"gemini-live","context":"voice"}`},
		{"the layout can't be read", filepath.Join(blocked, "alerts.db"), `{"engine":"gemini-live"}`},
		{"the layout can't be parsed", unparsable, `{"engine":"gemini-live"}`},
	} {
		routes := newServer(config{store: st, alertsPath: test.alerts}).factoryRoutes(http.NewServeMux())
		instructions = ""
		if w := factoryTestCall(routes, "POST", factoryVoiceCallPath, test.body, factoryAdminUser); w.Code != 200 || instructions != voiceInstructions {
			t.Fatalf("%s: got %d, a brief: %v", test.name, w.Code, instructions != voiceInstructions)
		}
	}
}
