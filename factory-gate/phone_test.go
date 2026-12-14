package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// phoneSigner stands in for the iPhone's Secure Enclave answer key.
type phoneSigner struct{ key *ecdsa.PrivateKey }

func newPhoneSigner(t *testing.T) phoneSigner {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return phoneSigner{key}
}

func (s phoneSigner) public(t *testing.T) string {
	t.Helper()
	public, err := s.key.PublicKey.ECDH()
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(public.Bytes())
}

// proof signs an answer to card with body, as the app does after Face ID.
func (s phoneSigner) proof(t *testing.T, card, body string, issued time.Time, nonce string) string {
	t.Helper()
	digest := sha256.Sum256(phoneAnswerMessage(card, []byte(body), issued.Unix(), nonce))
	r, sig, err := ecdsa.Sign(rand.Reader, s.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 64)
	r.FillBytes(raw[:32])
	sig.FillBytes(raw[32:])
	encoded, _ := json.Marshal(phoneAnswerProof{Issued: issued.Unix(), Nonce: nonce, Sig: base64.RawURLEncoding.EncodeToString(raw)})
	return base64.RawURLEncoding.EncodeToString(encoded)
}

func freshNonce() string {
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	return base64.RawURLEncoding.EncodeToString(nonce)
}

func TestPromisePhoneKeys(t *testing.T) {
	t.Log(promisePhoneKeys)
	f := newForwardFixture(t)
	var claims []map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		parts := strings.Split(incoming.Header.Get("X-Factory-Gate"), ".")
		payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var got map[string]any
		_ = json.Unmarshal(payload, &got)
		claims = append(claims, got)
		if strings.HasPrefix(incoming.URL.Path, "/factory/chat-") && !strings.HasSuffix(incoming.URL.Path, "/mine") &&
			incoming.URL.Path != "/factory/chat-pictures/"+strings.Repeat("a1", 32) {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		if strings.HasPrefix(incoming.URL.Path, "/factory/media/") && incoming.URL.Path != "/factory/media/call_1/0" &&
			incoming.URL.Path != "/factory/media/call_1/0/preview" {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		writer.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)
	forwardTo(f, upstream)
	owner, _ := f.ready(staffEmail)
	signer := newPhoneSigner(t)
	mac := f.existingDevice(staffEmail, session{Device: "Mac"})
	phone := f.existingDevice(staffEmail, session{Device: "iPhone", Phone: true, AnswerKey: signer.public(t)})

	if list := f.call("GET", "/sessions", firstIP, owner, "", 200).Body.String(); !strings.Contains(list, `"device":"iPhone","phone":true`) {
		t.Fatal(list)
	}

	// The phone reads and runs its calls; a Mac key still only reads.
	f.call("GET", "/fd/approvals", otherIP, phone, "", 200)
	f.call("GET", "/fd/voice/pending", otherIP, phone, "", 200)
	f.call("GET", "/fd/voice/pending", otherIP, mac, "", http.StatusForbidden)
	f.call("GET", "/fd/voice/settings", otherIP, phone, "", 200)
	f.call("POST", "/fd/voice/settings", otherIP, phone, `{"chat_context":false}`, 200)
	f.call("GET", "/fd/voice/settings", otherIP, mac, "", http.StatusForbidden)
	f.call("POST", "/fd/voice/settings", otherIP, mac, `{"chat_context":false}`, http.StatusForbidden)
	f.call("GET", "/fd/voice/settings?desk=approver", otherIP, phone, "", http.StatusForbidden)
	f.call("GET", "/fd/voice/catchup", otherIP, phone, "", 200)
	f.call("GET", "/fd/voice/catchup", otherIP, mac, "", http.StatusForbidden)
	f.call("GET", "/fd/helper/latest", otherIP, phone, "", http.StatusForbidden) // the Mac helper release is a Mac key read only
	f.call("GET", "/fd/helper/download", otherIP, phone, "", http.StatusForbidden)
	f.call("GET", "/fd/voice/pending?desk=member", otherIP, phone, "", http.StatusForbidden)
	f.call("POST", "/fd/voice/call", otherIP, phone, `{"engine":"gpt-live"}`, 200)
	confirm := func(body, proof string, want int) {
		t.Helper()
		f.callHeaders("POST", "/fd/voice/pending/confirm", phone, body, want,
			map[string]string{"X-Real-IP": otherIP, "Origin": testOrigin, answerHeader: proof})
	}
	confirmBody := `{"id":"rb1"}`
	confirm(confirmBody, "", http.StatusForbidden) // the tap on a read-back needs Face ID too
	confirm(confirmBody, signer.proof(t, "1.2", confirmBody, f.now, freshNonce()), http.StatusForbidden)
	confirm(`{"id":"rb2"}`, signer.proof(t, phoneConfirmCard, confirmBody, f.now, freshNonce()), http.StatusForbidden)
	confirm(confirmBody, signer.proof(t, phoneConfirmCard, confirmBody, f.now, freshNonce()), 200)
	if last := claims[len(claims)-1]; last["device"] != true || last["phone"] != true || last["device_name"] != "iPhone" {
		t.Fatalf("phone claims = %v", last)
	}
	f.call("POST", "/fd/voice/call", otherIP, mac, `{}`, http.StatusForbidden)

	// Its call says the person's words to their own desk, marked spoken, as plain JSON text, and reads the replies.
	jsonHeaders := map[string]string{"X-Real-IP": otherIP, "Origin": testOrigin, "Content-Type": "application/json"}
	f.callHeaders("POST", "/fd/messages?spoken=1", phone, `{"text":"what's waiting?"}`, 200, jsonHeaders)
	// a spoken confirm names the read-back it was said over (Front desk checks the card and the timing)
	f.callHeaders("POST", "/fd/messages?spoken=1&shown=abc&shown_ms=12400", phone, `{"text":"confirm"}`, 200, jsonHeaders)
	f.call("GET", "/fd/conversation?offset=0&page_size=50&live=1&view=all", otherIP, phone, "", 200)
	f.call("GET", "/fd/conversation/stream?page_size=100&tab=post-ios-1&view=all", otherIP, phone, "", 200)
	f.call("GET", "/fd/conversation/stream?page_size=100&view=all", otherIP, mac, "", http.StatusForbidden)
	for _, suffix := range []string{"", "/preview"} {
		path := "/fd/media/call_1/0" + suffix
		f.call("GET", path, otherIP, phone, "", http.StatusOK)
		if got := claims[len(claims)-1]["path"]; got != "/factory/media/call_1/0"+suffix {
			t.Fatalf("signed media path = %v", got)
		}
		f.call("GET", "/fd/media/other_desk/0"+suffix, otherIP, phone, "", http.StatusNotFound)
		f.call("GET", path, otherIP, mac, "", http.StatusForbidden)
		f.call("GET", path+"?desk=member", otherIP, phone, "", http.StatusForbidden)
	}
	// pictures and task files of its own chat, which Front desk checks against its conversation
	for _, path := range []string{"/fd/chat-pictures/" + strings.Repeat("a1", 32), "/fd/chat-files/mine"} {
		f.call("GET", path, otherIP, phone, "", http.StatusOK)
		if got := claims[len(claims)-1]["path"]; got != strings.Replace(path, "/fd/", "/factory/", 1) {
			t.Fatalf("signed path = %v", got)
		}
		f.call("GET", path, otherIP, mac, "", http.StatusForbidden)
	}
	f.call("GET", "/fd/chat-files/theirs", otherIP, phone, "", http.StatusNotFound)
	for _, refused := range []struct{ method, path, body string }{
		{"GET", "/fd/chat-pictures/abc", ""},
		{"GET", "/fd/chat-pictures/" + strings.Repeat("A1", 32), ""},
		{"GET", "/fd/chat-files/mine?x=1", ""},
		{"HEAD", "/fd/chat-files/mine", ""},
		{"POST", "/fd/messages", `{"text":"typed"}`},
		{"POST", "/fd/messages?spoken=0", `{"text":"typed"}`},
		{"POST", "/fd/messages?spoken=1&desk=member", `{"text":"other desk"}`},
		{"POST", "/fd/messages?spoken=1&queued=1", `{"text":"queued"}`},
		{"POST", "/fd/messages?spoken=1&spoken=1", `{"text":"twice"}`},
		{"POST", "/fd/messages?spoken=1", `{"text":"with a card","ref":"{\"card\":\"1.2\"}"}`},
		{"POST", "/fd/messages?spoken=1", `{"text":"  "}`},
		{"POST", "/fd/messages?spoken=1", `["text"]`},
		{"GET", "/fd/conversation?desk=member", ""},
		{"GET", "/fd/conversation?as=member", ""},
		{"GET", "/fd/conversation/stream?desk=member", ""},
		{"GET", "/fd/conversation/stream?as=member", ""},
		{"GET", "/fd/conversation/stream?view=all&view=all", ""},
		{"GET", "/fd/conversation/stream?live=1", ""},
		{"GET", "/fd/media/call_1/0/facts", ""},
		{"GET", "/fd/media/call_1/-1", ""},
		{"HEAD", "/fd/media/call_1/0", ""},
	} {
		f.callHeaders(refused.method, refused.path, phone, refused.body, http.StatusForbidden, jsonHeaders)
	}
	f.callHeaders("POST", "/fd/messages?spoken=1", phone, "text=hi", http.StatusForbidden,
		map[string]string{"X-Real-IP": otherIP, "Origin": testOrigin, "Content-Type": "application/x-www-form-urlencoded"})
	f.callHeaders("POST", "/fd/messages?spoken=1", mac, `{"text":"hi"}`, http.StatusForbidden, jsonHeaders)
	f.call("GET", "/fd/conversation?offset=0", otherIP, mac, "", http.StatusForbidden)
	for _, refused := range []struct{ method, path string }{
		{"POST", "/fd/messages"}, {"POST", "/fd/voice/call?as=x"}, {"GET", "/fd/tasks"}, {"POST", "/fd/approvals/1.2/chat"},
		{"POST", "/fd/crosstalk/off"}, {"GET", "/sessions"},
	} {
		f.call(refused.method, refused.path, otherIP, phone, "{}", http.StatusForbidden)
	}

	// An answer needs the answer key's signature over this card and this body, once, within a minute.
	reached := len(claims)
	answer := func(card, body, proof string, want int) {
		t.Helper()
		f.callHeaders("POST", "/fd/approvals/"+card+"/answer", phone, body, want,
			map[string]string{"X-Real-IP": otherIP, "Origin": testOrigin, answerHeader: proof})
	}
	body := `{"kind":"choose","choice":"2","version":""}`
	nonce := freshNonce()
	good := signer.proof(t, "1.2", body, f.now, nonce)
	answer("1.2", body, "", http.StatusForbidden)
	answer("1.3", body, good, http.StatusForbidden)                                          // another card
	answer("1.2", `{"kind":"choose","choice":"1","version":""}`, good, http.StatusForbidden) // another choice
	answer("1.2", body, newPhoneSigner(t).proof(t, "1.2", body, f.now, freshNonce()), http.StatusForbidden)
	answer("1.2", body, signer.proof(t, "1.2", body, f.now.Add(-2*time.Minute), freshNonce()), http.StatusForbidden)
	cancel := `{"kind":"cancelled"}`
	answer("1.2", cancel, signer.proof(t, "1.2", cancel, f.now, freshNonce()), http.StatusForbidden)
	if len(claims) != reached {
		t.Fatalf("a refused answer reached Front desk: %v", claims[reached:])
	}
	answer("1.2", body, good, 200)
	if last := claims[len(claims)-1]; last["phone"] != true || last["approval"] != nil {
		t.Fatalf("answer claims = %v", last)
	}
	answer("1.2", body, good, http.StatusForbidden) // the same signed answer again
	padded := freshNonce()
	answer("1.2", body, signer.proof(t, "1.2", body, f.now, padded), 200)
	answer("1.2", body, signer.proof(t, "1.2", body, f.now, padded+"\n"), http.StatusForbidden) // the same nonce bytes
	changes := `{"kind":"changes","text":"bigger buttons"}`
	answer("1.2", changes, signer.proof(t, "1.2", changes, f.now.Add(-30*time.Second), freshNonce()), 200)

	// A Mac key can't answer even with a signature.
	f.callHeaders("POST", "/fd/approvals/1.2/answer", mac, body, http.StatusForbidden,
		map[string]string{"X-Real-IP": otherIP, "Origin": testOrigin, answerHeader: signer.proof(t, "1.2", body, f.now, freshNonce())})
}

// A Mac with an answer key is a voice key: it runs its owner's calls and answers with its signature like a phone,
// keeps the Mac helper's release reads, and is marked as a voice key that is not a phone; a Mac without one still
// only reads.
func TestMacVoiceKey(t *testing.T) {
	f := newForwardFixture(t)
	var claims []map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		parts := strings.Split(incoming.Header.Get("X-Factory-Gate"), ".")
		payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var got map[string]any
		_ = json.Unmarshal(payload, &got)
		claims = append(claims, got)
		writer.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)
	forwardTo(f, upstream)
	f.ready(staffEmail)
	signer := newPhoneSigner(t)
	mac := f.existingDevice(staffEmail, session{Device: "Studio", AnswerKey: signer.public(t)})
	plain := f.existingDevice(staffEmail, session{Device: "Old Mac"})

	f.call("GET", "/fd/approvals", otherIP, mac, "", 200)
	f.call("GET", "/fd/helper/latest", otherIP, mac, "", 200)
	f.call("GET", "/fd/voice/pending", otherIP, mac, "", 200)
	f.call("GET", "/fd/voice/catchup", otherIP, mac, "", 200)
	f.call("POST", "/fd/voice/call", otherIP, mac, `{"engine":"gemini-live"}`, 200)
	if last := claims[len(claims)-1]; last["device"] != true || last["voice"] != true || last["phone"] != nil || last["device_name"] != "Studio" {
		t.Fatalf("Mac voice claims = %v", last)
	}
	jsonHeaders := map[string]string{"X-Real-IP": otherIP, "Origin": testOrigin, "Content-Type": "application/json"}
	f.callHeaders("POST", "/fd/messages?spoken=1", mac, `{"text":"what's waiting?"}`, 200, jsonHeaders)
	f.callHeaders("POST", "/fd/messages", mac, `{"text":"typed"}`, http.StatusForbidden, jsonHeaders)
	f.callHeaders("POST", "/fd/messages?spoken=1", mac, `{"text":"with a card","ref":"{\"card\":\"1.2\"}"}`, http.StatusForbidden, jsonHeaders)
	for _, refused := range []struct{ method, path string }{
		{"GET", "/fd/tasks"}, {"POST", "/fd/approvals/1.2/chat"}, {"GET", "/sessions"},
	} {
		f.call(refused.method, refused.path, otherIP, mac, "{}", http.StatusForbidden)
	}

	answer := func(key *http.Cookie, body, proof string, want int) {
		t.Helper()
		f.callHeaders("POST", "/fd/approvals/1.2/answer", key, body, want,
			map[string]string{"X-Real-IP": otherIP, "Origin": testOrigin, answerHeader: proof})
	}
	choose := `{"kind":"choose","choice":"2","version":""}`
	answer(mac, choose, "", http.StatusForbidden)
	answer(mac, choose, newPhoneSigner(t).proof(t, "1.2", choose, f.now, freshNonce()), http.StatusForbidden)
	cancel := `{"kind":"cancelled"}`
	answer(mac, cancel, signer.proof(t, "1.2", cancel, f.now, freshNonce()), http.StatusForbidden)
	answer(mac, choose, signer.proof(t, "1.2", choose, f.now, freshNonce()), 200)

	// A Mac without an answer key still only reads, even with someone's signature.
	f.call("GET", "/fd/helper/latest", otherIP, plain, "", 200)
	f.call("GET", "/fd/voice/pending", otherIP, plain, "", http.StatusForbidden)
	f.call("POST", "/fd/voice/call", otherIP, plain, `{}`, http.StatusForbidden)
	f.callHeaders("POST", "/fd/messages?spoken=1", plain, `{"text":"hi"}`, http.StatusForbidden, jsonHeaders)
	answer(plain, choose, signer.proof(t, "1.2", choose, f.now, freshNonce()), http.StatusForbidden)
}
