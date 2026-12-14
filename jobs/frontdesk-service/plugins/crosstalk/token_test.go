package crosstalk

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCrosstalkTokenReloadAndRenew(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "agent.token")
	now := time.Now()
	write := func(token string, age time.Duration) {
		t.Helper()
		if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now, now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	const initial, external = "initial-token-example", "external-token-example"
	write(initial, 22*time.Hour)
	var expectedHash = fmt.Sprintf("%x", sha256.Sum256([]byte(initial)))
	var proposedHash string
	accept := false
	broker := crosstalkTestBroker(func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if got := fmt.Sprintf("%x", sha256.Sum256([]byte(bearer))); got != expectedHash {
			t.Error("request used a stale token")
		}
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"agents":[],"off":null}`))
			return
		}
		var body struct {
			Hash string `json:"token_sha256"`
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/token" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Hash) != 64 {
			t.Error("invalid token renewal request")
		}
		if !accept {
			http.Error(w, "invalid token "+bearer, 403)
			return
		}
		proposedHash, expectedHash = body.Hash, body.Hash
		w.WriteHeader(204)
	})
	c := openTestClient(t, path)
	c.http.Transport = broker
	if _, err := c.Agents(ctx); err != nil {
		t.Fatal(err)
	}
	write(external, 21*time.Hour)
	expectedHash = fmt.Sprintf("%x", sha256.Sum256([]byte(external)))
	if _, err := c.Agents(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.RenewToken(ctx, now, 24*time.Hour); err != nil {
		t.Fatalf("a 21-hour token should renew only at startup: %v", err)
	}
	if err := c.RenewToken(ctx, now, 20*time.Hour); err == nil || strings.Contains(err.Error(), external) {
		t.Fatalf("expected redacted renewal error, got %v", err)
	}
	if raw, err := os.ReadFile(path); err != nil || strings.TrimSpace(string(raw)) != external {
		t.Fatal("refused rotation replaced the file")
	}
	if _, err := os.Stat(path + ".next"); !os.IsNotExist(err) {
		t.Fatal("definitively refused token is still staged")
	}
	accept = true
	if err := c.RenewToken(ctx, now, 20*time.Hour); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	newToken := strings.TrimSpace(string(raw))
	decoded, err := base64.RawURLEncoding.DecodeString(newToken)
	if err != nil || len(decoded) != 32 || fmt.Sprintf("%x", sha256.Sum256([]byte(newToken))) != proposedHash {
		t.Fatal("file does not contain the accepted renewed token")
	}
	if stat, err := os.Stat(path); err != nil || stat.Mode().Perm() != 0o600 {
		t.Fatal("renewed token is not private")
	}
	if _, err := c.Agents(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestCrosstalkRenewersShareTokenFile(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "agent.token")
	const initial = "initial-token-example"
	now := time.Now()
	const age = 20 * time.Hour
	if err := os.WriteFile(path, []byte(initial+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, now, now.Add(-2*age)); err != nil {
		t.Fatal(err)
	}
	first := openTestClient(t, path)
	second := openTestClient(t, path)
	accepted := make(chan string)
	release := make(chan struct{})
	defer close(release)
	first.http.Transport = crosstalkTestBroker(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Hash string `json:"token_sha256"`
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/token" ||
			r.Header.Get("Authorization") != "Bearer "+initial || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid token renewal request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		accepted <- body.Hash
		<-release
		w.WriteHeader(http.StatusNoContent)
	})
	second.http.Transport = crosstalkTestBroker(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("second renewer unexpectedly reached the broker: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusForbidden)
	})
	firstDone := make(chan error, 1)
	go func() { firstDone <- first.RenewToken(ctx, now, age) }()
	var acceptedHash string
	select {
	case acceptedHash = <-accepted:
	case err := <-firstDone:
		t.Fatalf("first renewer did not reach the broker: %v", err)
	}
	wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if err := second.RenewToken(wait, now, age); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("second renewer should wait for the first to promote: %v", err)
	}
	release <- struct{}{}
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	if err := second.RenewToken(ctx, now, age); err != nil {
		t.Fatalf("second renewer did not observe the promoted token: %v", err)
	}
	if current, err := readCrosstalkToken(path); err != nil || fmt.Sprintf("%x", sha256.Sum256([]byte(current))) != acceptedHash {
		t.Fatal("file does not contain the token accepted by the broker")
	}
}

type dropCrosstalkRotation struct{ broker crosstalkTestBroker }

func (transport dropCrosstalkRotation) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := transport.broker.RoundTrip(req)
	if err == nil && req.URL.Path == "/v1/token" {
		_ = resp.Body.Close()
		return nil, io.ErrUnexpectedEOF
	}
	return resp, err
}

func TestCrosstalkRecoversCommittedToken(t *testing.T) {
	for _, scenario := range []string{"next call", "startup"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "agent.token")
			const original = "old-test-token"
			if err := os.WriteFile(path, []byte(original+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			var active = fmt.Sprintf("%x", sha256.Sum256([]byte(original)))
			var attempts []string
			broker := crosstalkTestBroker(func(w http.ResponseWriter, r *http.Request) {
				token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
				attempts = append(attempts, r.URL.Path)
				if fmt.Sprintf("%x", sha256.Sum256([]byte(token))) != active {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				switch r.URL.Path {
				case "/v1/token":
					var body struct {
						Hash string `json:"token_sha256"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
					staged, err := readCrosstalkToken(path + ".next")
					if err != nil || fmt.Sprintf("%x", sha256.Sum256([]byte(staged))) != body.Hash {
						t.Fatal("rotation was sent before staging its token")
					}
					if stat, err := os.Stat(path + ".next"); err != nil || stat.Mode().Perm() != 0o600 {
						t.Fatal("staged token is not private")
					}
					active = body.Hash
					w.WriteHeader(http.StatusNoContent)
				case "/v1/agents":
					_, _ = w.Write([]byte(`{"agents":[]}`))
				case "/mcp":
					var body struct{ Method string }
					if json.NewDecoder(r.Body).Decode(&body) != nil || body.Method != "tools/call" {
						t.Fatal("retry did not replay the request body")
					}
					_, _ = w.Write([]byte(`{"result":{"structuredContent":{"message_id":"sent"}}}`))
				}
			})
			c := openTestClient(t, path)
			c.http.Transport = dropCrosstalkRotation{broker}
			if err := c.RenewToken(ctx, time.Now(), 0); err == nil {
				t.Fatal("expected the rotation response to be lost")
			}
			pending, err := readCrosstalkToken(path + ".next")
			if err != nil {
				t.Fatal(err)
			}
			if current, err := readCrosstalkToken(path); err != nil || current != original {
				t.Fatal("unconfirmed rotation replaced the current token")
			}
			wantPath := "/mcp"
			if scenario == "startup" {
				wantPath = "/v1/agents"
				var err error
				c, err = Open(Config{BaseURL: "https://crosstalk.example", TokenFile: path, Transport: broker})
				if err != nil {
					t.Fatal(err)
				}
			} else if msg, err := c.Send(ctx, "agent", "hello", ""); err != nil || msg != "sent" {
				t.Fatalf("send after uncertain renewal: %q %v", msg, err)
			}
			if strings.Join(attempts, " ") != "/v1/token "+wantPath+" "+wantPath {
				t.Fatalf("unexpected broker attempts: %v", attempts)
			}
			if current, err := readCrosstalkToken(path); err != nil || current != pending {
				t.Fatal("accepted staged token was not promoted")
			}
			if _, err := os.Stat(path + ".next"); !os.IsNotExist(err) {
				t.Fatal("promoted token is still staged")
			}
		})
	}
}

func openTestClient(t *testing.T, path string) *Client {
	t.Helper()
	client, err := Open(Config{BaseURL: "https://crosstalk.example", TokenFile: path})
	if err != nil {
		t.Fatal(err)
	}
	return client
}
