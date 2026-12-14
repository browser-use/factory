package frontdesk

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDeviceMayOnlyItsRequests checks read, call and answer permissions for each device key.
func TestDeviceMayOnlyItsRequests(t *testing.T) {
	mac, phone, voiceMac := gateClaims{Device: true}, gateClaims{Device: true, Phone: true}, gateClaims{Device: true, Voice: true}
	talkMac := gateClaims{Device: true, Talk: true} // a staging test Mac without an answer key: calls, never answers
	for _, c := range []struct {
		claims       gateClaims
		method, path string
		want         bool
	}{
		{mac, "GET", "/factory/approvals", true}, {mac, "GET", "/factory/approvals?as=x", false}, {mac, "GET", "/factory/tasks", false},
		{mac, "POST", "/factory/voice/call", false}, {mac, "POST", "/factory/approvals/1.2/answer", false},
		{phone, "POST", "/factory/voice/call", true}, {phone, "POST", "/factory/voice/end", true}, {mac, "POST", "/factory/voice/end", false}, {phone, "POST", "/factory/voice/pending/confirm", true},
		{phone, "POST", "/factory/approvals/1.2/answer", true}, {phone, "POST", "/factory/approvals/1.2/chat", false},
		{phone, "POST", "/factory/messages", false}, {phone, "POST", "/factory/voice/call?as=x", false},
		{phone, "DELETE", "/factory/approvals", false}, {phone, "GET", "/factory/notifications", true},
		{phone, "POST", "/factory/messages?spoken=1", true}, {phone, "POST", "/factory/messages?spoken=1&shown=a&shown_ms=3", true},
		{phone, "POST", "/factory/messages", false}, {phone, "POST", "/factory/messages?spoken=1&desk=bob", false},
		{phone, "POST", "/factory/messages?spoken=1&queued=1", false}, {phone, "POST", "/factory/messages?spoken=1&task=x", false},
		{phone, "GET", "/factory/conversation?offset=0&page_size=50&live=1&view=all", true},
		{phone, "GET", "/factory/voice/pending", true}, {mac, "GET", "/factory/voice/pending", false},
		{phone, "GET", "/factory/voice/catchup", true}, {mac, "GET", "/factory/voice/catchup", false},
		{voiceMac, "GET", "/factory/voice/catchup", true}, {talkMac, "GET", "/factory/voice/catchup", true},
		{phone, "GET", "/factory/voice/pending?desk=bob", false},
		{phone, "GET", "/factory/conversation?desk=bob", false}, {phone, "GET", "/factory/conversation/stream?desk=bob", false},
		{phone, "GET", "/factory/conversation/stream?page_size=100&tab=post-ios-1&view=all", true},
		{voiceMac, "GET", "/factory/conversation/stream?page_size=100&view=all", true},
		{mac, "GET", "/factory/conversation/stream?page_size=100&view=all", false},
		{phone, "GET", "/factory/conversation/stream?live=1", false},
		{mac, "POST", "/factory/messages?spoken=1", false}, {mac, "GET", "/factory/conversation?offset=0", false},
		{voiceMac, "POST", "/factory/voice/call", true}, {voiceMac, "POST", "/factory/voice/pending/confirm", true},
		{voiceMac, "POST", "/factory/approvals/1.2/answer", true}, {voiceMac, "POST", "/factory/approvals/1.2/chat", false},
		{voiceMac, "POST", "/factory/messages?spoken=1", true}, {voiceMac, "POST", "/factory/messages", false},
		{voiceMac, "GET", "/factory/voice/pending", true}, {voiceMac, "GET", "/factory/helper/latest", true},
		{voiceMac, "GET", "/factory/conversation?offset=0&page_size=50&live=1&view=all", true}, {voiceMac, "GET", "/factory/tasks", false},
		{phone, "GET", "/factory/media/call_1/0", true}, {voiceMac, "GET", "/factory/media/call_1/0/preview", true},
		{mac, "GET", "/factory/media/call_1/0", false}, {phone, "GET", "/factory/media/call_1/0?x=1", false},
		{phone, "GET", "/factory/media/call_1/0?", false}, {phone, "GET", "/factory/media/call_1/0/facts", false},
		{phone, "GET", "/factory/chat-media/call_1/0", false}, {phone, "HEAD", "/factory/media/call_1/0", false},
		{talkMac, "GET", "/factory/chat-files/clip_1", true},
		{phone, "GET", "/factory/chat-files/clip_1?x=1", false}, {phone, "GET", "/factory/chat-files/../x", false},
		{gateClaims{Voice: true}, "POST", "/factory/voice/call", false}, // voice only ever rides on a device key
		{talkMac, "POST", "/factory/voice/call", true}, {talkMac, "POST", "/factory/voice/end", true},
		{talkMac, "POST", "/factory/messages?spoken=1", true}, {talkMac, "GET", "/factory/voice/pending", true},
		{talkMac, "POST", "/factory/voice/pending/confirm", false}, {talkMac, "POST", "/factory/approvals/1.2/answer", false},
		{talkMac, "POST", "/factory/messages", false}, {gateClaims{Talk: true}, "POST", "/factory/voice/call", false},
		{phone, "GET", "/factory/voice/settings", true}, {phone, "POST", "/factory/voice/settings", true},
		{talkMac, "GET", "/factory/voice/settings", true}, {talkMac, "POST", "/factory/voice/settings", true},
		{mac, "GET", "/factory/voice/settings", false}, {mac, "POST", "/factory/voice/settings", false},
		{voiceMac, "GET", "/factory/voice/settings?desk=admin", false}, {voiceMac, "POST", "/factory/voice/settings?desk=admin", false},
	} {
		if got := deviceMay(c.claims, httptest.NewRequest(c.method, c.path, nil)); got != c.want {
			t.Errorf("%+v %s %s = %v, want %v", c.claims, c.method, c.path, got, c.want)
		}
	}
}

func TestVoiceDeviceMediaFollowsItsConversation(t *testing.T) {
	env := deskFixture(t)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	env.srv.cfg.gateVerifier = &gateVerifier{keys: map[string]ed25519.PublicKey{"production": public}, now: time.Now, nonces: make(map[[16]byte]int64)}
	for _, desk := range []struct{ name, owner, id string }{
		{"lena.w", lena, "call_lena"}, {"moe", moe, "call_moe"}, {"alice", "alice@staff.example.com", "call_test"},
	} {
		key := "chat-media/" + desk.id
		if err := env.cfg.blobs.put(key, []byte(desk.id), "video/mp4"); err != nil {
			t.Fatal(err)
		}
		if err := env.cfg.blobs.put(stillKey(key), []byte(desk.id+" preview"), "image/webp"); err != nil {
			t.Fatal(err)
		}
		row := mediaRow{name: "clip.mp4", typ: "video/mp4", key: key, size: int64(len(desk.id))}
		for slot := range 2 {
			if err := env.cfg.store.addMedia(t.Context(), desk.id, slot, row); err != nil {
				t.Fatal(err)
			}
		}
		writeLines(t, filepath.Join(env.cfg.projectsDir, "p", desk.id+".jsonl"),
			jl(t, map[string]any{"type": "agent-name", "agentName": "Front desk – " + desk.name}),
			user(t, "request_"+desk.id, 0, "human", "Send a clip"),
			jl(t, map[string]any{"type": "assistant", "uuid": "reply_" + desk.id, "timestamp": ts(2), "message": map[string]any{
				"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Here's the clip."},
					map[string]any{"type": "tool_use", "name": "SendUserFile", "id": desk.id, "input": map[string]any{"files": []string{"/tmp/clip.mp4"}}}},
			}}))
		if result := env.post(desk.owner, "", "hi"); result.Code != http.StatusAccepted {
			t.Fatalf("creating %s's desk: %d %s", desk.name, result.Code, result.Body)
		}
	}
	send := func(route, email string, phone, voice bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, route, nil)
		target, err := canonicalTarget(req.URL.Path, req.URL.RawQuery)
		if err != nil {
			t.Fatal(err)
		}
		var nonce [16]byte
		rand.Read(nonce[:])
		body := sha256.Sum256(nil)
		claims := gateClaims{Email: email, SID: strings.Repeat("ab", 16), Device: true, Phone: phone, Voice: voice,
			Method: req.Method, Path: target, Body: hex.EncodeToString(body[:]), Issued: time.Now().Unix(),
			Nonce: base64.RawURLEncoding.EncodeToString(nonce[:]), Env: "production"}
		raw, err := json.Marshal(claims)
		if err != nil {
			t.Fatal(err)
		}
		payload := "v1." + base64.RawURLEncoding.EncodeToString(raw)
		req.Header.Set("X-Factory-Gate", payload+"."+base64.RawURLEncoding.EncodeToString(ed25519.Sign(private, []byte(payload))))
		result := httptest.NewRecorder()
		env.h.ServeHTTP(result, req)
		return result
	}
	if result := send("/factory/conversation?view=all&live=1", lena, true, false); result.Code != http.StatusOK ||
		!strings.Contains(result.Body.String(), `"media":[{"id":"call_lena","n":0`) || strings.Contains(result.Body.String(), "call_moe") {
		t.Fatalf("phone conversation: %d %s", result.Code, result.Body)
	}
	for _, tc := range []struct {
		path, email  string
		phone, voice bool
		status       int
		body         string
	}{
		{"call_lena/0", lena, true, false, 200, "call_lena"},
		{"call_lena/0/preview", lena, true, false, 200, "call_lena preview"},
		{"call_lena/0", lena, false, true, 200, "call_lena"},
		{"call_test/0", "alice@staff.example.com", true, false, 200, "call_test"},
		{"call_test/0/preview", "alice@staff.example.com", true, false, 200, "call_test preview"},
		{"call_moe/0", lena, true, false, 404, ""},
		{"call_moe/0/preview", lena, true, false, 404, ""},
		{"call_lena/1", lena, true, false, 404, ""},
		{"call_lena/0", lena, false, false, 403, ""},
		{"call_lena/0?desk=lena.w", lena, true, false, 403, ""},
	} {
		result := send("/factory/media/"+tc.path, tc.email, tc.phone, tc.voice)
		if result.Code != tc.status || tc.body != "" && result.Body.String() != tc.body {
			t.Errorf("%s as %s (phone=%v, voice=%v): %d %s", tc.path, tc.email, tc.phone, tc.voice, result.Code, result.Body)
		}
	}
}

// An answer from the iPhone app counts only on a card voice may answer (taste or admin-word, no passkey), only to
// approve, choose or ask for changes, and its ledger line names the phone.
func TestPhoneAnswersOnlyVoiceCards(t *testing.T) {
	dir := t.TempDir()
	allowed := filepath.Join(dir, "allowed")
	_ = os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600)
	s := testStore(t)
	posts := `{"ts":"4.1","feature":"ph-taste","task":"ph-taste","needs":true,"decides":"taste","title":"Which look?","note":"pick","at":1793840000,"choices":[["1","rows"],["2","cards"]]}
{"ts":"4.2","feature":"ph-money","task":"ph-money","needs":true,"decides":"money","title":"Spend?","note":"spend","at":1793840000}
{"ts":"4.3","feature":"ph-key","task":"ph-key","needs":true,"decides":"taste","passkey":true,"title":"Key?","note":"key","at":1793840000}
{"ts":"4.4","feature":"ph-old","task":"ph-old","needs":true,"title":"No category","note":"old","at":1793840000}
{"ts":"4.5","feature":"ph-admin","task":"ph-admin","needs":true,"decides":"admin-word","title":"Admin word?","note":"admin","at":1793840000}
`
	_ = os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(posts), 0o600)
	syncCardFiles(t, s, dir)
	h := newHandler(config{key: "k", login: "admin", allowedIPs: allowed, store: s, approvalsDir: dir, answers: &answers{dir: dir, st: s}})
	answer := func(ts, body string) int {
		return approvalsCall(h, "POST", "/approvals/"+ts+"/answer", body).Code
	}
	// the list says which cards the phone may answer, by the same rule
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
	if want := map[string]bool{"4.1": true, "4.2": false, "4.3": false, "4.4": false, "4.5": true}; !maps.Equal(decides, want) {
		t.Fatalf("voice_decides = %v, want %v", decides, want)
	}
	for _, refused := range []struct{ ts, body string }{
		{"4.2", `{"sender":"admin","kind":"approve","device":"iPhone: Pocket"}`},
		{"4.3", `{"sender":"admin","kind":"approve","device":"iPhone: Pocket"}`},
		{"4.4", `{"sender":"admin","kind":"approve","device":"iPhone: Pocket"}`},
		{"4.2", `{"sender":"admin","kind":"changes","text":"less","device":"iPhone: Pocket"}`},
		{"4.1", `{"sender":"admin","kind":"cancelled","device":"iPhone: Pocket"}`},
		{"4.1", `{"sender":"admin","kind":"backlog","device":"iPhone: Pocket"}`},
	} {
		if code := answer(refused.ts, refused.body); code != http.StatusForbidden {
			t.Errorf("%s %s = %d, want 403", refused.ts, refused.body, code)
		}
	}
	if code := answer("4.1", `{"sender":"admin","kind":"choose","choice":"2","device":"iPhone: Pocket"}`); code != 200 {
		t.Fatalf("taste choice from the phone = %d", code)
	}
	if code := answer("4.5", `{"sender":"admin","kind":"approve","device":"iPhone: Pocket"}`); code != 200 {
		t.Fatalf("admin-word approval from the phone = %d", code)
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

// The phone's tap on a call's read-back carries out only what the phone may answer.
func TestPhoneConfirmOnlyPhoneKinds(t *testing.T) {
	st, ans, call, said := voiceCardsFixture(t)
	s := newServer(config{alertsPath: filepath.Join(t.TempDir(), "tasks.db")})
	s.cfg.store, s.cfg.answers = st, ans
	h := s.factoryRoutes(s.routes())
	said("msg_ph", "close this card")
	if w := call("3.1", `{"kind":"cancelled","message":"msg_ph"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	phone := factoryAdminUser
	phone.Voice, phone.Talk, phone.DeviceKind, phone.Device = true, true, "iPhone", "Pocket"
	if w := factoryTestCall(h, "POST", "/voice/pending/confirm", `{"id":"`+shownID(ans)+`"}`, phone); w.Code != 403 || cardClosed(t, ans, "3.1") {
		t.Fatalf("phone confirm of a close = %d, closed %v", w.Code, cardClosed(t, ans, "3.1"))
	}
}

// Nor does the phone's tap carry out changes on a card voice may not approve, such as money.
func TestPhoneConfirmOnlyVoiceCards(t *testing.T) {
	st, ans, call, said := voiceCardsFixture(t)
	s := newServer(config{alertsPath: filepath.Join(t.TempDir(), "tasks.db")})
	s.cfg.store, s.cfg.answers = st, ans
	h := s.factoryRoutes(s.routes())
	said("msg_pm", "change the spend")
	if w := call("3.2", `{"kind":"changes","text":"less","message":"msg_pm"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	phone := factoryAdminUser
	phone.Voice, phone.Talk, phone.DeviceKind, phone.Device = true, true, "iPhone", "Pocket"
	if w := factoryTestCall(h, "POST", "/voice/pending/confirm", `{"id":"`+shownID(ans)+`"}`, phone); w.Code != 403 || cardClosed(t, ans, "3.2") {
		t.Fatalf("phone confirm of changes on a money card = %d %s, answered %v", w.Code, w.Body, cardClosed(t, ans, "3.2"))
	}
}

// A Mac paired with an answer key confirms a read-back like the phone, and its ledger line names the Mac.
func TestMacVoiceConfirmNamesTheMac(t *testing.T) {
	st, ans, call, said := voiceCardsFixture(t)
	s := newServer(config{alertsPath: filepath.Join(t.TempDir(), "tasks.db")})
	s.cfg.store, s.cfg.answers = st, ans
	h := s.factoryRoutes(s.routes())
	said("msg_mv", "option two")
	if w := call("3.1", `{"kind":"choose","choice":"2","message":"msg_mv"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	mac := factoryAdminUser
	mac.Key, mac.Voice, mac.Talk, mac.DeviceKind, mac.Device = true, true, true, "Mac", "Studio"
	if w := factoryTestCall(h, "POST", "/voice/pending/confirm", `{"id":"`+shownID(ans)+`"}`, mac); w.Code != 200 || !cardClosed(t, ans, "3.1") {
		t.Fatalf("Mac confirm = %d %s, closed %v", w.Code, w.Body, cardClosed(t, ans, "3.1"))
	}
	raw, err := st.records(context.Background(), "ledger")
	if err != nil {
		t.Fatal(err)
	}
	named := 0
	for _, line := range raw {
		if strings.Contains(string(line), `"device":{"device":"Mac: Studio"}`) {
			named++
		}
	}
	if named != 1 {
		t.Fatalf("ledger lines naming the Mac = %d, want 1", named)
	}
}
