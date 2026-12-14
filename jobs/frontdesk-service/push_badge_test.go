package frontdesk

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// pushDevice is a browser that subscribes and reads what it is pushed, the way the service worker does.
type pushDevice struct {
	key    *ecdh.PrivateKey
	secret []byte
	mu     sync.Mutex
	got    []pushMessage
}

func (d *pushDevice) read(body []byte) error {
	salt, keyLen := body[:16], int(body[20])
	serverKey, sealed := body[21:21+keyLen], body[21+keyLen:]
	remote, err := ecdh.P256().NewPublicKey(serverKey)
	if err != nil {
		return err
	}
	shared, err := d.key.ECDH(remote)
	if err != nil {
		return err
	}
	info := append(append([]byte("WebPush: info\x00"), d.key.PublicKey().Bytes()...), serverKey...)
	ikm, _ := hkdf.Key(sha256.New, shared, d.secret, string(info), 32)
	cek, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return err
	}
	text := strings.TrimRight(string(plain), "\x00")
	var m pushMessage
	if err := json.Unmarshal([]byte(text[:len(text)-1]), &m); err != nil { // the last byte is the record's delimiter
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.got = append(d.got, m)
	return nil
}

// A push tells each device its owner's own count, the same list the page shows, as it stands when the push goes out.
func TestPushCarriesEachOwnersOpenCards(t *testing.T) {
	dir := t.TempDir()
	allowed := filepath.Join(dir, "allowed")
	os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600)
	posts := `{"ts":"1.1","feature":"a","task":"a","note":"one","at":1793840000,"images":[]}
{"ts":"2.2","feature":"b","task":"b","note":"two","at":1793850000,"images":[]}
{"ts":"3.3","feature":"c","task":"c","note":"answered","at":1793860000,"images":[]}
`
	os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(posts), 0o600)
	answered := filepath.Join(dir, "answered.jsonl")
	os.WriteFile(answered, []byte(`{"ts":"3.3","kind":"approved"}`+"\n"), 0o600)
	p, err := newPusher(filepath.Join(dir, "vapid.json"), filepath.Join(dir, "push-subscriptions.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.allowed = func(string) bool { return true }
	st, _ := deriveStore(t)
	syncCardFiles(t, st, dir)
	s := newServer(config{key: "k", login: "admin", allowedIPs: allowed, push: p, store: st, approvalsDir: dir})

	devices := map[string]*pushDevice{}
	done := make(chan struct{}, 10)
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if err := devices[r.URL.Path].read(body); err != nil {
			t.Error(err)
		}
		w.WriteHeader(201)
		done <- struct{}{}
	}))
	t.Cleanup(service.Close)
	h := s.handler()
	for path, login := range map[string]string{"/admin": "admin", "/lena": "lena.w@staff.example.com"} {
		key, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		d := &pushDevice{key: key, secret: make([]byte, 16)}
		rand.Read(d.secret)
		devices[path] = d
		raw, _ := json.Marshal(map[string]string{"sender": login, "endpoint": service.URL + path,
			"p256dh": base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), "auth": base64.RawURLEncoding.EncodeToString(d.secret)})
		if w := pushCall(h, "POST", "/push/subscriptions", string(raw)); w.Code != 200 {
			t.Fatalf("subscribe: %d %s", w.Code, w.Body)
		}
	}
	last := func(path string, want int) {
		t.Helper()
		<-done
		d := devices[path]
		d.mu.Lock()
		defer d.mu.Unlock()
		if got := d.got[len(d.got)-1].OpenCards; got != want {
			t.Fatalf("%s got %d open cards, want %d", path, got, want)
		}
		if raw, _ := json.Marshal(d.got[len(d.got)-1]); !strings.Contains(string(raw), `"open_cards":`) {
			t.Fatalf("zero must still be sent, so it clears the badge: %s", raw)
		}
	}

	if w := adminNotify(s, `{"title":"Sign in","severity":"needs","task":"a","url":"/factory?card=1.1"}`); w.Code != 200 {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	last("/admin", 2)

	// a card answered elsewhere is gone from the very next push
	os.WriteFile(answered, []byte(`{"ts":"3.3","kind":"approved"}`+"\n"+`{"ts":"1.1","kind":"approved"}`+"\n"), 0o600)
	syncCardFiles(t, st, dir)
	if w := adminNotify(s, `{"title":"Critical","severity":"critical"}`); w.Code != 200 {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	last("/admin", 1)

	// a teammate's page shows no cards, so their badge counts none even if something reaches them
	s.notes.push.sendTo(context.Background(), func(o pushSub) bool { return o.Login != "admin" }, pushMessage{Title: "t"}, s.notes.openCards)
	last("/lena", 0)

	// the test notification must not clear the real count
	raw, _ := json.Marshal(map[string]string{"sender": "admin", "endpoint": service.URL + "/admin"})
	if w := pushCall(h, "POST", "/push/test", string(raw)); w.Code != 200 {
		t.Fatalf("test: %d %s", w.Code, w.Body)
	}
	last("/admin", 1)
}
