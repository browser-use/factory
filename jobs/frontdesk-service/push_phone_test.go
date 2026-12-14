package frontdesk

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A phone key may add or remove its own device for Post's notifications and nothing else on v1; ending a gate session
// drops the devices its key registered, and ending all of a person's sessions drops all of theirs.
func TestPhonePushAndEndedSessions(t *testing.T) {
	_, p := pushServer(t)
	p.apns, _ = apnsTestSender(t)
	s := newServer(config{push: p})
	key := v1Gate(t, s)
	h := s.gate(s.factoryRoutes(nil))
	phoneSID, appSID := strings.Repeat("01", 16), strings.Repeat("02", 16)
	phone := gateClaims{Device: true, Phone: true, Voice: true, Name: "iPhone", SID: phoneSID}
	mac := gateClaims{Device: true, Name: "Mac", SID: phoneSID}
	app := gateClaims{Device: true, App: "act", SID: appSID}
	web := gateClaims{SID: phoneSID}
	ended := gateClaims{SID: phoneSID, Ended: true}
	other := gateClaims{Email: "lena.w@staff.example.com", SID: phoneSID}
	call := func(method, path, body string, who gateClaims, status int, response string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, v1Request(t, key, method, path, body, who))
		if w.Code != status || response != "" && strings.TrimSpace(w.Body.String()) != response {
			t.Fatalf("%s %s: got %d %s, want %d %s", method, path, w.Code, w.Body, status, response)
		}
	}
	token := func(n int) string { return strings.Repeat(fmt.Sprintf("%02x", n), 32) }
	register := func(n int, topic string) string {
		return fmt.Sprintf(`{"token":%q,"topic":%q,"env":"production"}`, token(n), topic)
	}
	const devices, remove = factoryV1 + "push/devices", factoryV1 + "push/devices/remove"

	call("POST", devices, register(1, "com.example.post"), phone, 200, `{"subscribed":true}`)
	call("POST", devices, register(2, "app.example.personal"), phone, 403, "")
	call("POST", factoryV1+"push/test", fmt.Sprintf(`{"token":%q}`, token(1)), phone, 403, "")
	call("GET", factoryV1+"cards", "", phone, 403, "")
	call("POST", devices+"?x=1", register(2, "com.example.post"), phone, 403, "")
	call("POST", devices, register(2, "com.example.post"), mac, 403, "")
	call("POST", remove, fmt.Sprintf(`{"token":%q}`, token(1)), phone, 200, `{"removed":true}`)
	call("POST", devices, register(7, "com.example.post"), phone, 200, `{"subscribed":true}`) // the phone's token changed
	if subs, _ := p.find(func(o pushSub) bool { return o.SID == phoneSID }); len(subs) != 1 || subs[0].Token != token(7) {
		t.Fatalf("a key keeps one device: %+v", subs)
	}
	call("POST", devices, register(1, "com.example.post"), phone, 200, `{"subscribed":true}`)
	if subs, _ := p.find(func(o pushSub) bool { return o.SID == phoneSID }); len(subs) != 1 || subs[0].Token != token(1) {
		t.Fatalf("the key's new token did not replace its old one: %+v", subs)
	}
	call("POST", devices, register(3, "app.example.personal"), app, 200, `{"subscribed":true}`)
	if subs, _ := p.find(func(o pushSub) bool { return o.Token == token(1) }); len(subs) != 1 || subs[0].SID != phoneSID || subs[0].Until == "" {
		t.Fatalf("registration: %+v", subs)
	}
	call("POST", devices, register(4, "com.example.post"), other, 403, "") // web sessions have no v1
	if err := p.subscribe(pushSub{Login: "admin", Endpoint: "https://web.push.apple.com/browser"}); err != nil {
		t.Fatal(err)
	}
	if err := p.subscribe(pushSub{Login: "lena.w", Kind: pushAPNS, Token: token(5), Topic: "com.example.post", Env: "production", SID: phoneSID}); err != nil {
		t.Fatal(err)
	}
	left := func(want ...string) {
		t.Helper()
		subs, err := p.find(func(pushSub) bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, sub := range subs {
			got = append(got, sub.Login+":"+sub.Token+sub.Endpoint)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("devices left: %v, want %v", got, want)
		}
	}
	const endedPath = "/factory/push/ended"
	call("POST", endedPath, `{"every":true}`, web, 403, "") // only the gate's own ended call
	call("POST", endedPath, `{"every":false}`, phone, 403, "")
	call("POST", factoryPrefix+"messages", `{"text":"hi"}`, ended, 403, "") // the ended claim only on its own route
	call("POST", endedPath, `{"every":false}`, gateClaims{SID: phoneSID, Ended: true, Device: true}, 403, "")
	call("POST", endedPath, `{}`, ended, 400, "")
	call("POST", endedPath, `{"every":false,"more":1}`, ended, 400, "")
	call("POST", endedPath, `{"every":false}`, gateClaims{SID: strings.Repeat("03", 16), Ended: true}, 200, `{"removed":false}`)
	call("POST", endedPath, `{"every":false}`, ended, 200, `{"removed":true}`) // the phone key's session ended
	left("admin:"+token(3), "admin:https://web.push.apple.com/browser", "lena.w:"+token(5))
	// a registration the gate signed before the end, arriving after it, is refused
	call("POST", devices, register(1, "com.example.post"), phone, 401, "")
	call("POST", endedPath, `{"every":true}`, ended, 200, `{"removed":true}`) // staff removed or passkeys lost
	left("lena.w:" + token(5))
	call("POST", devices, register(3, "app.example.personal"), app, 401, "")
	// a request the gate took before the end and signed later is still refused; a new session's later one is not
	late := gateClaims{Device: true, App: "act", SID: strings.Repeat("04", 16), Began: time.Now().Add(-time.Minute).Unix()}
	call("POST", devices, register(6, "app.example.personal"), late, 401, "")
	p.mu.Lock()
	p.ended["login:admin"] -= endSkew + 1 // the end was a while ago, beyond the gates' clock difference
	p.mu.Unlock()
	call("POST", devices, register(6, "app.example.personal"), gateClaims{Device: true, App: "act", SID: strings.Repeat("05", 16)}, 200, "")
	if _, err := p.remove(func(o pushSub) bool { return o.Token == token(6) }); err != nil {
		t.Fatal(err)
	}

	// a device not registered again within the key's lifetime lapses at the next send
	subs, err := p.find(func(o pushSub) bool { return o.Login == "lena.w" })
	if err != nil || len(subs) != 1 {
		t.Fatal(subs, err)
	}
	lapsed := subs[0]
	if err := p.drop(lapsed); err != nil {
		t.Fatal(err)
	}
	lapsed.Until = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	lapsed.Login = "lena.w@staff.example.com" // the push/test caller's login
	if err := p.subscribe(lapsed); err != nil {
		t.Fatal(err)
	}
	// a test push to it says not sent and drops it too
	call("POST", factoryV1+"push/test", fmt.Sprintf(`{"token":%q}`, lapsed.Token), gateClaims{Device: true, App: "act", Email: "lena.w@staff.example.com"}, 200, `{"sent":false}`)
	left()
	if err := p.subscribe(lapsed); err != nil {
		t.Fatal(err)
	}
	p.sendTo(t.Context(), func(pushSub) bool { return true }, pushMessage{Title: "t"}, func(string) int { return 0 })
	left()
}

// A registration racing the end of its session never outlives it.
func TestPushEndRacesRegistration(t *testing.T) {
	_, p := pushServer(t)
	p.apns, _ = apnsTestSender(t)
	// a later end wins over an older one delivered after it
	now := time.Now().Unix()
	if _, err := p.endSessions("lena.w", "", now+100, true); err != nil {
		t.Fatal(err)
	}
	if _, err := p.endSessions("lena.w", "", now, true); err != nil {
		t.Fatal(err)
	}
	if live, err := p.subscribeLive(pushSub{Login: "lena.w", Kind: pushAPNS, Token: strings.Repeat("cd", 32), Topic: "com.example.post", Env: "production", SID: strings.Repeat("0a", 16)}, now+50); live || err != nil {
		t.Fatalf("a request begun between two ends registered: %v %v", live, err)
	}
	// an end delivered after a new session registered leaves that session's device
	fresh := pushSub{Login: "lena.w", Kind: pushAPNS, Token: strings.Repeat("ef", 32), Topic: "com.example.post", Env: "production", SID: strings.Repeat("0b", 16), Began: now + 200}
	if live, err := p.subscribeLive(fresh, fresh.Began); !live || err != nil {
		t.Fatal(live, err)
	}
	if _, err := p.endSessions("lena.w", "", now+150, true); err != nil {
		t.Fatal(err)
	}
	if left, _ := p.find(func(o pushSub) bool { return o.Login == "lena.w" }); len(left) != 1 || left[0].Token != fresh.Token {
		t.Fatalf("a late end dropped a newer session's device: %+v", left)
	}
	for i := range 200 {
		sid := fmt.Sprintf("%032x", i)
		sub := pushSub{Login: "admin", Kind: pushAPNS, Token: strings.Repeat("ab", 32), Topic: "com.example.post", Env: "production", SID: sid}
		done := make(chan error, 1)
		go func() {
			_, err := p.subscribeLive(sub, time.Now().Unix())
			done <- err
		}()
		if _, err := p.endSessions("admin", sid, time.Now().Unix(), false); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if left, _ := p.find(func(o pushSub) bool { return o.SID == sid }); len(left) != 0 {
			t.Fatalf("round %d: the ended session's device outlived its end", i)
		}
	}
}
