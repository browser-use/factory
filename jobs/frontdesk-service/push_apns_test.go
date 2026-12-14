package frontdesk

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func apnsTestSender(t *testing.T) (*apnsSender, *ecdsa.PublicKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "key.p8")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return &apnsSender{keyFile: path, keyID: "TESTKEY123", teamID: "3MSQMTLZWQ"}, &key.PublicKey
}

func TestPushAPNSProviderToken(t *testing.T) {
	sender, public := apnsTestSender(t)
	now := time.Unix(1796815229, 0)
	token, err := sender.providerToken(now)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatal("expected three JWT segments")
	}
	decode := func(segment string) []byte {
		t.Helper()
		raw, err := base64.RawURLEncoding.DecodeString(segment)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	var header map[string]string
	if err := json.Unmarshal(decode(parts[0]), &header); err != nil || header["alg"] != "ES256" || header["kid"] != sender.keyID {
		t.Fatalf("header = %v, err = %v", header, err)
	}
	var claims struct {
		Issuer string `json:"iss"`
		Issued int64  `json:"iat"`
	}
	if err := json.Unmarshal(decode(parts[1]), &claims); err != nil || claims.Issuer != sender.teamID || claims.Issued != now.Unix() {
		t.Fatalf("claims = %+v, err = %v", claims, err)
	}
	signature := decode(parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(signature) != 64 || !ecdsa.Verify(public, digest[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) {
		t.Fatal("invalid ES256 signature")
	}
	if cached, err := sender.providerToken(now.Add(apnsTokenMaxAge - time.Second)); err != nil || cached != token {
		t.Fatalf("token not reused before expiry: %v", err)
	}
	if err := os.Chmod(sender.keyFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := sender.providerToken(now.Add(apnsTokenMaxAge)); err == nil {
		t.Fatal("expired token reused or non-private key accepted")
	}
	if err := os.Chmod(sender.keyFile, 0o600); err != nil {
		t.Fatal(err)
	}
	if refreshed, err := sender.providerToken(now.Add(apnsTokenMaxAge)); err != nil || refreshed == token {
		t.Fatalf("token not refreshed at expiry: %v", err)
	}
}

func TestPushAPNSHTTP2(t *testing.T) {
	_, p := pushServer(t)
	sender, _ := apnsTestSender(t)
	p.apns = sender
	first := strings.Repeat("a", 64)
	start := time.Now().Unix()
	service := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 || r.Method != "POST" || r.URL.Path != "/3/device/"+first {
			t.Errorf("unexpected request: %s %s %s", r.Proto, r.Method, r.URL.Path)
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "bearer ") || r.Header.Get("Content-Type") != "application/json" ||
			r.Header.Get("apns-topic") != "com.example.post" || r.Header.Get("apns-push-type") != "alert" || r.Header.Get("apns-collapse-id") != apnsCollapseID("tag") {
			t.Error("unexpected APNs headers")
		}
		expires, err := strconv.ParseInt(r.Header.Get("apns-expiration"), 10, 64)
		if err != nil || expires < start+pushTTL || expires > time.Now().Unix()+pushTTL {
			t.Errorf("invalid expiration: %d, %v", expires, err)
		}
		body, err := io.ReadAll(r.Body)
		if want := `{"aps":{"alert":{"title":"Title","body":"Body"},"badge":0,"thread-id":"tag"},"url":"/factory?card=1.1"}`; err != nil || string(body) != want {
			t.Errorf("body = %s, err = %v", body, err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	service.EnableHTTP2 = true
	service.StartTLS()
	t.Cleanup(service.Close)
	sender.client, sender.baseURL = service.Client(), service.URL
	sub := pushSub{Kind: pushAPNS, Token: first, Topic: "com.example.post", Env: "sandbox", Login: "admin"}
	if err := p.subscribe(sub); err != nil {
		t.Fatal(err)
	}
	if err := p.send(context.Background(), sub, pushMessage{Title: "Title", Body: "Body", Tag: "tag", URL: "/factory?card=1.1"}); err != nil {
		t.Fatal(err)
	}
}

type apnsTestTransport func(*http.Request) (*http.Response, error)

func (transport apnsTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func TestPushAPNSDropsGoneDevices(t *testing.T) {
	_, p := pushServer(t)
	sender, _ := apnsTestSender(t)
	p.apns = sender
	for _, test := range []struct {
		status int
		reason string
		gone   bool
	}{{410, "", true}, {400, "BadDeviceToken", true}, {400, "Unregistered", true}, {400, "BadTopic", false}} {
		t.Run(fmt.Sprintf("%d-%s", test.status, test.reason), func(t *testing.T) {
			sub := pushSub{Kind: pushAPNS, Token: strings.Repeat("b", 64), Topic: "com.example.post", Env: "production", Login: "admin"}
			if err := p.subscribe(sub); err != nil {
				t.Fatal(err)
			}
			stored, err := p.find(func(o pushSub) bool { return o.Token == sub.Token })
			if err != nil || len(stored) != 1 {
				t.Fatalf("stored %d, %v", len(stored), err)
			}
			sub = stored[0]
			sender.client = &http.Client{Transport: apnsTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host != "api.push.apple.com" {
					t.Errorf("wrong production host: %s", req.URL.Host)
				}
				return &http.Response{StatusCode: test.status, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"reason":%q}`, test.reason)))}, nil
			})}
			err = p.send(context.Background(), sub, pushMessage{})
			if err == nil || errors.Is(err, errPushGone) != test.gone {
				t.Fatalf("send error = %v, want gone = %t", err, test.gone)
			}
			subs, err := p.find(func(o pushSub) bool { return o == sub })
			if err != nil || (len(subs) == 0) != test.gone {
				t.Fatalf("found %d subs, read error %v, want gone = %t", len(subs), err, test.gone)
			}
		})
	}
}

// A "gone" answer about a registration that was renewed meanwhile drops only the old one.
func TestPushAPNSLateGoneKeepsRenewedDevice(t *testing.T) {
	_, p := pushServer(t)
	sender, _ := apnsTestSender(t)
	p.apns = sender
	sub := pushSub{Kind: pushAPNS, Token: strings.Repeat("c", 64), Topic: "com.example.post", Env: "production", Login: "admin"}
	if err := p.subscribe(sub); err != nil {
		t.Fatal(err)
	}
	old, err := p.find(func(o pushSub) bool { return o.Token == sub.Token })
	if err != nil || len(old) != 1 {
		t.Fatalf("stored %d, %v", len(old), err)
	}
	time.Sleep(time.Millisecond)
	if err := p.subscribe(sub); err != nil {
		t.Fatal(err)
	}
	sender.client = &http.Client{Transport: apnsTestTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusGone, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})}
	if err := p.send(context.Background(), old[0], pushMessage{}); !errors.Is(err, errPushGone) {
		t.Fatalf("send error = %v", err)
	}
	if kept, err := p.find(func(o pushSub) bool { return o.Token == sub.Token }); err != nil || len(kept) != 1 || kept[0] == old[0] {
		t.Fatalf("renewed registration lost: %v %v", kept, err)
	}
}

func TestAPNSCollapseID(t *testing.T) {
	for _, tag := range []string{"tag", strings.Repeat("x", 100), "line\nbreak"} {
		id := apnsCollapseID(tag)
		if len(id) != 32 || id != apnsCollapseID(tag) || strings.ContainsAny(id, "\r\n") {
			t.Errorf("collapse id for %q: %q", tag, id)
		}
	}
	if apnsCollapseID("a") == apnsCollapseID("b") {
		t.Error("different tags share a collapse id")
	}
}

func TestPushAPNSTokenWholeBytes(t *testing.T) {
	for token, ok := range map[string]bool{strings.Repeat("a", 64): true, strings.Repeat("a", 65): false, strings.Repeat("a", 200): true, strings.Repeat("a", 202): false} {
		if apnsDeviceToken.MatchString(token) != ok {
			t.Errorf("token of %d: want %t", len(token), ok)
		}
	}
}

func TestV1PushDevices(t *testing.T) {
	_, p := pushServer(t)
	s := newServer(config{push: p})
	key := v1Gate(t, s)
	h := s.gate(s.factoryRoutes(nil))
	const register, remove, test = "push/devices", "push/devices/remove", "push/test"
	token, otherToken := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	registration := fmt.Sprintf(`{"token":%q,"topic":"com.example.post","env":"production"}`, token)
	device := fmt.Sprintf(`{"token":%q}`, strings.ToUpper(token))
	owner := gateClaims{Device: true, App: "act"}
	other := gateClaims{Device: true, App: "act", Email: "lena.w@staff.example.com"}
	read := gateClaims{Device: true, App: "read"}
	testAccount := gateClaims{Device: true, App: "act", Email: "alice@staff.example.com", Test: true}
	call := func(route, body string, who gateClaims, status int, response string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, v1Request(t, key, "POST", factoryV1+route, body, who))
		if w.Code != status || response != "" && strings.TrimSpace(w.Body.String()) != response {
			t.Fatalf("%s: got %d %s, want %d %s", route, w.Code, w.Body, status, response)
		}
	}
	for route, body := range map[string]string{register: registration, remove: device, test: device} {
		call(route, body, read, 403, "")
		call(route, body, testAccount, 401, "")
	}
	for _, invalid := range []string{
		strings.Replace(registration, "com.example.post", "com.example.bad", 1),
		strings.Replace(registration, "production", "development", 1),
		strings.Replace(registration, token, "abc", 1),
		strings.Replace(registration, token, strings.Repeat("g", 64), 1),
		strings.Replace(registration, token, strings.Repeat("a", 201), 1),
		device,
	} {
		call(register, invalid, owner, 422, "")
	}
	for _, invalid := range []string{
		registration + ` {}`,
		strings.TrimSuffix(registration, "}") + `,"env":"sandbox"}`,
		strings.TrimSuffix(registration, "}") + `,"sender":"someone"}`,
	} {
		call(register, invalid, owner, 400, "")
	}
	call(test, `{"token":null}`, owner, 400, "")
	if err := p.subscribe(pushSub{Login: "admin", Endpoint: "https://web.push.apple.com/existing"}); err != nil {
		t.Fatal(err)
	}
	call(register, registration, owner, 503, "") // Apple push isn't set up: the app keeps its own alerts
	ready, _ := apnsTestSender(t)
	p.apns = ready
	call(register, registration, owner, 200, `{"subscribed":true}`)
	p.apns = nil
	call(test, device, owner, 200, `{"sent":false}`)
	call(test, device, owner, 200, `{"sent":false}`)
	subs, err := p.find(func(pushSub) bool { return true })
	if err != nil || len(subs) != 2 {
		t.Fatalf("skipped sends did not preserve subscriptions: %v, %v", subs, err)
	}
	call(test, device, other, 200, `{"sent":false}`)
	call(remove, device, other, 200, `{"removed":false}`)
	p.apns = ready
	call(register, fmt.Sprintf(`{"token":%q,"topic":"app.example.personal","env":"sandbox"}`, strings.ToUpper(token)), other, 200, `{"subscribed":true}`)
	secondKey := other // another of the person's keys: a key keeps one device
	secondKey.SID = strings.Repeat("cd", 16)
	call(register, strings.Replace(registration, token, otherToken, 1), secondKey, 200, `{"subscribed":true}`)
	sender, _ := apnsTestSender(t)
	p.apns = sender
	hits := 0
	sender.client = &http.Client{Transport: apnsTestTransport(func(req *http.Request) (*http.Response, error) {
		hits++
		if req.URL.String() != "https://api.sandbox.push.apple.com/3/device/"+token || req.Header.Get("apns-topic") != "app.example.personal" {
			t.Errorf("wrong test device: %s, %s", req.URL, req.Header.Get("apns-topic"))
		}
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})}
	call(test, device, owner, 200, `{"sent":false}`)
	call(test, device, other, 200, `{"sent":true}`)
	call(remove, device, other, 200, `{"removed":true}`)
	call(remove, device, other, 200, `{"removed":false}`)
	call(test, device, other, 200, `{"sent":false}`)
	if hits != 1 {
		t.Fatalf("sent %d tests, want 1", hits)
	}
}
