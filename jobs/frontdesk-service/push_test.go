package frontdesk

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDevice is a browser's keys for a subscription, as base64url.
func fakeDevice(t *testing.T) (p256dh, auth string) {
	t.Helper()
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	secret := make([]byte, 16)
	rand.Read(secret)
	return base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()), base64.RawURLEncoding.EncodeToString(secret)
}

// fakePushService answers each push with status and records who it was for.
type fakePushService struct {
	*httptest.Server
	mu     sync.Mutex
	status int
	hits   []*http.Request
	got    chan struct{}
}

func newFakePushService(t *testing.T) *fakePushService {
	f := &fakePushService{status: 201, got: make(chan struct{}, 10)}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		f.mu.Lock()
		f.hits = append(f.hits, r)
		code := f.status
		f.mu.Unlock()
		w.WriteHeader(code)
		f.got <- struct{}{}
	}))
	t.Cleanup(f.Close)
	return f
}

func pushServer(t *testing.T) (http.Handler, *pusher) {
	t.Helper()
	dir := t.TempDir()
	allowed := filepath.Join(dir, "allowed")
	os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600)
	p, err := newPusher(filepath.Join(dir, "vapid.json"), filepath.Join(dir, "push-subscriptions.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.allowed = func(string) bool { return true }
	return newHandler(config{key: "k", login: "admin", allowedIPs: allowed, push: p}), p
}

func pushCall(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer k")
	r.Header.Set("X-Forwarded-For", "203.0.113.7")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func subscribeBody(t *testing.T, sender, endpoint string) string {
	t.Helper()
	p256dh, auth := fakeDevice(t)
	raw, _ := json.Marshal(map[string]string{"sender": sender, "endpoint": endpoint, "p256dh": p256dh, "auth": auth})
	return string(raw)
}

func TestVAPIDKeysArePrivateAndKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vapid.json")
	first, err := loadVAPIDKeys(path)
	if err != nil || first.Public == "" || first.Private == "" {
		t.Fatalf("keys %v, err %v", first.Public, err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, err %v", fi.Mode(), err)
	}
	again, err := loadVAPIDKeys(path)
	if err != nil || again != first {
		t.Fatalf("keys changed on the second read, err %v", err)
	}
	os.Chmod(path, 0o644)
	if _, err := loadVAPIDKeys(path); err == nil {
		t.Fatal("a key file others can read was accepted")
	}
}

func TestSubscriptionsFileIsNotReadableByOthers(t *testing.T) {
	h, p := pushServer(t)
	if w := pushCall(h, "POST", "/push/subscriptions", subscribeBody(t, "admin", "https://example.test/a")); w.Code != 200 {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	fi, err := os.Stat(p.subsPath)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("subscriptions file mode %v", fi.Mode())
	}
	// and it stays private when it is rewritten
	if w := pushCall(h, "POST", "/push/subscriptions", subscribeBody(t, "admin", "https://example.test/b")); w.Code != 200 {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if fi, _ := os.Stat(p.subsPath); fi.Mode().Perm() != 0o600 {
		t.Fatalf("rewritten subscriptions file mode %v", fi.Mode())
	}
}

func TestSubscribeRefusesBadInput(t *testing.T) {
	h, p := pushServer(t)
	p.allowed = nil // the real list
	p256dh, auth := fakeDevice(t)
	for name, body := range map[string]map[string]string{
		"not a push service": {"sender": "admin", "endpoint": "https://169.254.169.254/latest", "p256dh": p256dh, "auth": auth},
		"plain http":         {"sender": "admin", "endpoint": "http://fcm.googleapis.com/x", "p256dh": p256dh, "auth": auth},
		"bad keys":           {"sender": "admin", "endpoint": "https://fcm.googleapis.com/x", "p256dh": "abc", "auth": auth},
		"no sender":          {"sender": "", "endpoint": "https://fcm.googleapis.com/x", "p256dh": p256dh, "auth": auth},
	} {
		raw, _ := json.Marshal(body)
		if w := pushCall(h, "POST", "/push/subscriptions", string(raw)); w.Code != 400 {
			t.Errorf("%s: got %d %s", name, w.Code, w.Body)
		}
	}
	raw, _ := json.Marshal(map[string]string{"sender": "admin", "endpoint": "https://web.push.apple.com/abc", "p256dh": p256dh, "auth": auth})
	if w := pushCall(h, "POST", "/push/subscriptions", string(raw)); w.Code != 200 {
		t.Fatalf("apple: got %d %s", w.Code, w.Body)
	}
}

func TestPushTestGoesOnlyToTheSendersOwnDevice(t *testing.T) {
	h, _ := pushServer(t)
	f := newFakePushService(t)
	pushCall(h, "POST", "/push/subscriptions", subscribeBody(t, "admin", f.URL+"/admin"))
	pushCall(h, "POST", "/push/subscriptions", subscribeBody(t, "lena.w", f.URL+"/lena"))
	test := func(sender, endpoint string) string {
		raw, _ := json.Marshal(map[string]string{"sender": sender, "endpoint": endpoint})
		return strings.TrimSpace(pushCall(h, "POST", "/push/test", string(raw)).Body.String())
	}
	if got := test("lena.w", f.URL+"/admin"); got != `{"sent":false}` {
		t.Fatalf("a teammate reached Admin's device: %s", got)
	}
	if got := test("admin", f.URL+"/admin"); got != `{"sent":true}` {
		t.Fatalf("got %s", got)
	}
	if len(f.hits) != 1 || f.hits[0].URL.Path != "/admin" {
		t.Fatalf("hits %v", f.hits)
	}
	r := f.hits[0]
	if r.Header.Get("Content-Encoding") != "aes128gcm" || r.Header.Get("Urgency") != "high" || !strings.HasPrefix(r.Header.Get("Authorization"), "vapid t=") {
		t.Fatalf("headers %v", r.Header)
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("dial timeout")
}

func TestSendErrorNeverNamesTheDevice(t *testing.T) {
	p, err := newPusher(filepath.Join(t.TempDir(), "vapid.json"), filepath.Join(t.TempDir(), "subs.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.client.Transport = failingTransport{}
	p256dh, auth := fakeDevice(t)
	err = p.send(context.Background(), pushSub{Endpoint: "https://fcm.googleapis.com/fcm/send/DEVICE_TOKEN", P256dh: p256dh, Auth: auth}, pushMessage{Title: "t"})
	if err == nil || strings.Contains(err.Error(), "DEVICE_TOKEN") {
		t.Fatalf("got %v", err)
	}
}

// taskDoneFixture has task "a" on session "w", asked for by lena.w and seen working, with a device each for Admin, Lena and
// another teammate.
func taskDoneFixture(t *testing.T) (*store, *fakePushService) {
	t.Helper()
	dir := t.TempDir()
	allowed := filepath.Join(dir, "allowed")
	os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600)
	p, err := newPusher(filepath.Join(dir, "vapid.json"), filepath.Join(dir, "push-subscriptions.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.allowed = func(string) bool { return true }
	s, _ := deriveStore(t)
	if err := s.setAsker(context.Background(), "a", "lena.w"); err != nil {
		t.Fatal(err)
	}
	h := newHandler(config{key: "k", login: "admin", allowedIPs: allowed, push: p, store: s})
	f := newFakePushService(t)
	pushCall(h, "POST", "/push/subscriptions", subscribeBody(t, "admin", f.URL+"/admin"))
	pushCall(h, "POST", "/push/subscriptions", subscribeBody(t, "lena.w@staff.example.com", f.URL+"/lena"))
	pushCall(h, "POST", "/push/subscriptions", subscribeBody(t, "omar@staff.example.com", f.URL+"/omar"))
	s.syncThreads(context.Background(), liveW)
	return s, f
}

func pushedTo(f *fakePushService) []string {
	time.Sleep(100 * time.Millisecond) // a late push, if there were one, would be in by now
	f.mu.Lock()
	defer f.mu.Unlock()
	paths := []string{}
	for _, hit := range f.hits {
		paths = append(paths, hit.URL.Path)
	}
	slices.Sort(paths)
	return paths
}

func TestTaskTurningDoneNotifiesNobody(t *testing.T) {
	s, f := taskDoneFixture(t)
	if err := s.update(context.Background(), "a", nil, &TaskEvent{Text: "done", Kind: "done"}, ""); err != nil {
		t.Fatal(err)
	}
	s.syncThreads(context.Background(), liveW)
	if got := pushedTo(f); len(got) != 0 {
		t.Fatalf("a task turning done pushed to %v", got)
	}
}
