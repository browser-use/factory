package frontdesk

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The Face ID switch: on, every card but a passkey or exe.dev one takes voice
// and Post; "test" only for test logins and desks; off, as before. A card outside taste and admin's word needs Face ID.
func TestVoiceFaceIDSwitch(t *testing.T) {
	money := postLine{Decides: "money"}
	for _, c := range []struct {
		mode, who string
		ok        bool
	}{
		{"", primaryAdminLogin, false}, {"off", primaryAdminLogin, false}, {"test", primaryAdminLogin, false},
		{"on", primaryAdminLogin, true},
	} {
		t.Setenv("FRONTDESK_VOICE_FACE_ID", c.mode)
		if got := voiceTapOnly(money, "approve", c.who) == ""; got != c.ok {
			t.Errorf("switch %q for %s: voice may approve a money card = %v, want %v", c.mode, c.who, got, c.ok)
		}
	}
	t.Setenv("FRONTDESK_VOICE_FACE_ID", "on")
	for _, p := range []postLine{{Decides: "taste", Passkey: true}, {Decides: "money", Passkey: true}, {Decides: "taste", StepUp: "x"}} {
		if voiceTapOnly(p, "approve", primaryAdminLogin) == "" {
			t.Errorf("voice may approve %+v", p)
		}
	}
	// an exe.dev sign-in takes nothing by voice or Post, not even changes
	for _, kind := range []string{"changes", "done", "backlog", "cancelled"} {
		if voiceTapOnly(postLine{Decides: "taste", StepUp: "x"}, kind, primaryAdminLogin) == "" {
			t.Errorf("voice may %s an exe.dev card", kind)
		}
	}
	for _, p := range []postLine{
		{Decides: "security"}, {Decides: "message"}, {Decides: "delete"}, {Decides: "one-way"}, {Decides: "money"}, {},
	} {
		if voiceTapOnly(p, "choose", primaryAdminLogin) != "" || !voiceNeedsFaceID(p, "approve") {
			t.Errorf("%+v: not voice with Face ID", p)
		}
		if voiceNeedsFaceID(p, "changes") {
			t.Errorf("%+v: changes need Face ID", p)
		}
	}
	for _, p := range []postLine{{Decides: "taste"}, {Decides: "admin-word"}} {
		if voiceNeedsFaceID(p, "approve") {
			t.Errorf("%+v needs Face ID", p)
		}
	}
}

// With the switch on, the Post app answers every card but a passkey one (its answers are always Face ID signed), still
// only to approve, choose or ask for changes, and the list says so.
func TestPhoneAnswersEveryCardWithFaceID(t *testing.T) {
	t.Setenv("FRONTDESK_VOICE_FACE_ID", "on")
	dir := t.TempDir()
	allowed := filepath.Join(dir, "allowed")
	_ = os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600)
	s := testStore(t)
	posts := `{"ts":"4.1","feature":"ph-taste","task":"ph-taste","needs":true,"decides":"taste","title":"Which look?","note":"pick","at":1793840000,"choices":[["1","rows"],["2","cards"]]}
{"ts":"4.2","feature":"ph-money","task":"ph-money","needs":true,"decides":"money","title":"Spend?","note":"spend","at":1793840000}
{"ts":"4.3","feature":"ph-key","task":"ph-key","needs":true,"decides":"money","passkey":true,"title":"Key?","note":"key","at":1793840000}
{"ts":"4.4","feature":"ph-old","task":"ph-old","needs":true,"title":"No category","note":"old","at":1793840000}
`
	_ = os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(posts), 0o600)
	syncCardFiles(t, s, dir)
	h := newHandler(config{key: "k", login: "admin", allowedIPs: allowed, store: s, approvalsDir: dir, answers: &answers{dir: dir, st: s}})
	var listed struct {
		Approvals []struct {
			ID           string `json:"id"`
			VoiceDecides bool   `json:"voice_decides"`
		} `json:"approvals"`
	}
	if err := json.Unmarshal(approvalsCall(h, "GET", "/approvals?as=admin", "").Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	decides := map[string]bool{}
	for _, a := range listed.Approvals {
		decides[a.ID] = a.VoiceDecides
	}
	if want := map[string]bool{"4.1": true, "4.2": true, "4.3": false, "4.4": true}; !maps.Equal(decides, want) {
		t.Fatalf("voice_decides = %v, want %v", decides, want)
	}
	answer := func(ts, body string) int { return approvalsCall(h, "POST", "/approvals/"+ts+"/answer", body).Code }
	for _, refused := range []struct{ ts, body string }{
		{"4.3", `{"sender":"admin","kind":"approve","device":"iPhone: Pocket"}`},
		{"4.2", `{"sender":"admin","kind":"cancelled","device":"iPhone: Pocket"}`},
		{"4.2", `{"sender":"admin","kind":"backlog","device":"iPhone: Pocket"}`},
	} {
		if code := answer(refused.ts, refused.body); code != http.StatusForbidden {
			t.Errorf("%s %s = %d, want 403", refused.ts, refused.body, code)
		}
	}
	for _, ts := range []string{"4.2", "4.4"} {
		if code := answer(ts, `{"sender":"admin","kind":"approve","device":"iPhone: Pocket"}`); code != 200 {
			t.Fatalf("%s from the phone = %d", ts, code)
		}
	}
	raw, err := s.records(context.Background(), "ledger")
	if err != nil {
		t.Fatal(err)
	}
	phoneLines := 0
	for _, line := range raw {
		if strings.Contains(string(line), `"device":{"device":"iPhone: Pocket"}`) {
			phoneLines++
		}
	}
	if phoneLines != 2 {
		t.Fatalf("ledger lines naming the phone = %d, want 2: %s", phoneLines, raw)
	}
}

// A card that needs Face ID: a spoken confirm in a web call answers nothing (the web signs nothing) and its tap is
// refused, keeping the read-back; from Post, a spoken confirm is heard and waits, and only Post's Face ID signed confirm
// carries it out, with the spoken words and the phone on the ledger line.
func TestVoiceFaceIDCardWaitsForPost(t *testing.T) {
	ctx := context.Background()
	st, ans, call, said := voiceCardsFixture(t)
	t.Setenv("FRONTDESK_VOICE_FACE_ID", "on") // after the fixture, which pins today's rule
	s := newServer(config{alertsPath: filepath.Join(t.TempDir(), "tasks.db")})
	s.cfg.store, s.cfg.answers = st, ans
	h := s.factoryRoutes(s.routes())

	said("msg_m1", "approve the spend")
	if w := call("3.2", `{"kind":"approve","message":"msg_m1"}`); w.Code != 200 || !armShown(ans) {
		t.Fatalf("read-back: %d %s", w.Code, w.Body)
	}
	if w := factoryTestCall(h, "POST", "/voice/pending/confirm", `{"id":"`+shownID(ans)+`"}`, factoryAdminUser); w.Code != 403 || cardClosed(t, ans, "3.2") || shownID(ans) == "" {
		t.Fatalf("web tap = %d %s", w.Code, w.Body)
	}
	pend, _ := ans.voice.peek(primaryAdminLogin, primaryAdminLogin)
	if got := ans.carryOut(ctx, primaryAdminLogin, primaryAdminLogin, pend, "tap", ""); !strings.Contains(got, "needs Face ID") || cardClosed(t, ans, "3.2") {
		t.Fatalf("carried out without Face ID: %q", got)
	}
	web := InboxLine{ID: "w1", Sender: primaryAdminLogin, Text: "confirm", Spoken: true}
	if got := ans.confirmByVoice(ctx, primaryAdminLogin, web, shownID(ans), 12*time.Second); !strings.Contains(got, "needs Face ID") || cardClosed(t, ans, "3.2") {
		t.Fatalf("web spoken confirm: %q", got)
	}

	said("msg_m2", "approve the spend")
	if w := call("3.2", `{"kind":"approve","message":"msg_m2"}`); w.Code != 200 || !armShown(ans) {
		t.Fatalf("read-back: %d %s", w.Code, w.Body)
	}
	device := InboxLine{ID: "d1", Sender: primaryAdminLogin, Text: "confirm", Spoken: true, Device: true}
	if got := ans.confirmByVoice(ctx, primaryAdminLogin, device, shownID(ans), 12*time.Second); !strings.HasPrefix(got, "Heard.") || cardClosed(t, ans, "3.2") {
		t.Fatalf("device spoken confirm: %q", got)
	}
	if p, ok := ans.voice.peek(primaryAdminLogin, primaryAdminLogin); !ok || !p.Heard || p.Confirm != "confirm" || p.ConfirmID != "d1" {
		t.Fatalf("heard read-back: %+v %v", p, ok)
	}
	w := httpGetPending(h)
	if !strings.Contains(w, `"heard":true`) || !strings.Contains(w, `"face_id":true`) {
		t.Fatalf("pending view: %s", w)
	}
	phone := factoryAdminUser
	phone.Voice, phone.Talk, phone.DeviceKind, phone.Device = true, true, "iPhone", "Pocket"
	if w := factoryTestCall(h, "POST", "/voice/pending/confirm", `{"id":"`+shownID(ans)+`"}`, phone); w.Code != 200 || !cardClosed(t, ans, "3.2") {
		t.Fatalf("Post's signed confirm = %d %s", w.Code, w.Body)
	}
	raw, err := st.records(ctx, "ledger")
	if err != nil || len(raw) == 0 {
		t.Fatal(err)
	}
	last := string(raw[len(raw)-1])
	if !strings.Contains(last, `"device":{"device":"iPhone: Pocket"}`) || !strings.Contains(last, `"request":"approve the spend"`) ||
		!strings.Contains(last, `"confirm":"confirm"`) || !strings.Contains(last, `"confirm_id":"d1"`) {
		t.Fatalf("ledger line: %s", last)
	}
}

// httpGetPending is the read-back Admin's call view polls.
func httpGetPending(h http.Handler) string {
	return factoryTestCall(h, "GET", "/voice/pending", "", factoryAdminUser).Body.String()
}
