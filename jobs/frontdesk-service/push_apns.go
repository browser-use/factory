package frontdesk

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"sync"
	"time"
)

const (
	pushAPNS        = "apns"
	apnsProduction  = "https://api.push.apple.com"
	apnsSandbox     = "https://api.sandbox.push.apple.com"
	apnsTokenMaxAge = 50 * time.Minute
)

var (
	errAPNSDisabled = errors.New("APNs is not configured")
	apnsDisabledLog sync.Once
	apnsDeviceToken = regexp.MustCompile(`^(?:[0-9a-fA-F]{2}){32,100}$`)
)

func validAPNSTopic(topic string) bool {
	return topic == apnsPostTopic || topic == apnsAppTopic
}

func validAPNSEnv(env string) bool {
	return env == "production" || env == "sandbox"
}

type apnsSender struct {
	keyFile string
	keyID   string
	teamID  string
	client  *http.Client
	baseURL string

	mu     sync.Mutex
	token  string
	issued time.Time
}

func (a *apnsSender) providerToken(now time.Time) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if age := now.Sub(a.issued); a.token != "" && age >= 0 && age < apnsTokenMaxAge {
		return a.token, nil
	}
	raw, err := readKey(a.keyFile)
	if err != nil {
		return "", err
	}
	block, rest := pem.Decode([]byte(raw))
	if block == nil || block.Type != "PRIVATE KEY" || len(bytes.TrimSpace(rest)) != 0 {
		return "", errors.New("APNs key must be a PEM-encoded PKCS#8 private key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	key, ok := parsed.(*ecdsa.PrivateKey)
	if err != nil || !ok || key.Curve != elliptic.P256() {
		return "", errors.New("APNs key must be a PKCS#8 EC P-256 private key")
	}
	header, err := json.Marshal(map[string]string{"alg": "ES256", "kid": a.keyID})
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(struct {
		Issuer string `json:"iss"`
		Issued int64  `json:"iat"`
	}{a.teamID, now.Unix()})
	if err != nil {
		return "", err
	}
	encode := base64.RawURLEncoding.EncodeToString
	unsigned := encode(header) + "." + encode(claims)
	digest := sha256.Sum256([]byte(unsigned))
	sigR, sigS, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return "", err
	}
	var signature [64]byte
	sigR.FillBytes(signature[:32])
	sigS.FillBytes(signature[32:])
	a.token, a.issued = unsigned+"."+encode(signature[:]), now
	return a.token, nil
}

type apnsAlert struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type apnsAPS struct {
	Alert    apnsAlert `json:"alert"`
	Badge    int       `json:"badge"`
	ThreadID string    `json:"thread-id"`
}

type apnsPayload struct {
	APS apnsAPS `json:"aps"`
	URL string  `json:"url"`
}

// ready is whether Apple push can send at all.
func (a *apnsSender) ready() bool {
	return a != nil && a.keyFile != "" && a.keyID != "" && a.teamID != ""
}

func (a *apnsSender) send(ctx context.Context, sub pushSub, m pushMessage) error {
	if !a.ready() {
		apnsDisabledLog.Do(func() { slog.Info("APNs is not configured; skipping native push notifications") })
		return errAPNSDisabled
	}
	if !apnsDeviceToken.MatchString(sub.Token) || !validAPNSTopic(sub.Topic) || !validAPNSEnv(sub.Env) {
		return errors.New("invalid APNs device registration")
	}
	now := time.Now()
	token, err := a.providerToken(now)
	if err != nil {
		return fmt.Errorf("APNs provider token: %w", err)
	}
	base := a.baseURL
	if base == "" {
		base = apnsProduction
		if sub.Env == "sandbox" {
			base = apnsSandbox
		}
	}
	payload, err := json.Marshal(apnsPayload{
		APS: apnsAPS{Alert: apnsAlert{Title: m.Title, Body: m.Body}, Badge: m.OpenCards, ThreadID: m.Tag},
		URL: m.URL,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/3/device/"+sub.Token, bytes.NewReader(payload))
	if err != nil {
		return errors.New("could not build APNs request")
	}
	req.Header.Set("Authorization", "bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("apns-topic", sub.Topic)
	req.Header.Set("apns-push-type", "alert")
	req.Header.Set("apns-expiration", strconv.FormatInt(now.Unix()+pushTTL, 10))
	if m.Tag != "" {
		req.Header.Set("apns-collapse-id", apnsCollapseID(m.Tag))
	}
	resp, err := a.client.Do(req)
	if err != nil {
		var failed *url.Error
		if errors.As(err, &failed) {
			return failed.Err
		}
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusGone:
		return errPushGone
	case http.StatusBadRequest:
		var body struct{ Reason string }
		if json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&body) == nil &&
			(body.Reason == "BadDeviceToken" || body.Reason == "Unregistered") {
			return errPushGone
		}
	}
	return fmt.Errorf("APNs answered %d", resp.StatusCode)
}

// apnsCollapseID makes a newer notification with the same tag replace the shown one, as the web tag does: a hash, so any
// tag fits Apple's 64-byte header and is safe in it.
func apnsCollapseID(tag string) string {
	sum := sha256.Sum256([]byte(tag))
	return hex.EncodeToString(sum[:16])
}
