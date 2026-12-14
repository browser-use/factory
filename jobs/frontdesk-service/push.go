package frontdesk

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
)

// Native phone notifications for the installed Front desk page. The page subscribes a device; notify (notify.go) decides
// what reaches which devices. A test goes only to the device that asked. The VAPID keys and the subscriptions are each a
// private file, read when used.

const (
	pushTTL     = 24 * 60 * 60 // seconds a push service keeps a notification for a phone that is off
	pushTimeout = 10 * time.Second
	// pushSubject tells the push service who sends; Apple requires a mailto or https address.

)

var errPushGone = errors.New("the push service no longer knows this device")

type pushSub struct {
	Login    string `json:"login"`
	Endpoint string `json:"endpoint,omitempty"`
	P256dh   string `json:"p256dh,omitempty"`
	Auth     string `json:"auth,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Token    string `json:"token,omitempty"`
	Topic    string `json:"topic,omitempty"`
	Env      string `json:"env,omitempty"`
	// SID is the gate session (its hash) whose key registered the device, so ending that session drops it (pushEnded);
	// Until is when it lapses unless the key registers it again (pushLifetime).
	// Began is when the gate took the registering request (its clock), so an end of all the person's sessions drops only
	// the devices registered before it.
	SID   string `json:"sid,omitempty"`
	Until string `json:"until,omitempty"`
	Began int64  `json:"began,omitempty"`
	// Added tells a registration from the same device registered again, so a late "gone" answer drops only the old one.
	Added string `json:"added,omitempty"`
}

// pushMessage is what the service worker turns into a notification.
type pushMessage struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
	Tag   string `json:"tag,omitempty"`
	// OpenCards is how many cards wait on this device's owner, for the app icon's badge.
	OpenCards int `json:"open_cards"`
}

type vapidKeys struct {
	Public  string `json:"public"`
	Private string `json:"private"`
}

type pusher struct {
	keys     vapidKeys
	subsPath string
	client   *http.Client
	apns     *apnsSender
	allowed  func(endpoint string) bool // nil means pushEndpointAllowed; tests point it at their own server

	mu sync.Mutex // guards the subscriptions file and ended
	// ended holds the sessions (by SID) and people (by login, with the gate time of the end) whose sessions recently
	// ended, so a registration signed before the end that arrives after it is refused (endedFor).
	ended map[string]int64
}

// pushLifetime is a device key's idle lifetime (factory-gate devices.go deviceIdle): its app registers the device at each
// launch, so a device not registered again in that time belongs to a key that has lapsed, or whose end was missed.
const pushLifetime = 30 * 24 * time.Hour

// endedFor is how long an ended session is remembered: longer than a request takes from the gate. endSkew covers the
// clocks of the gate's instances (Lambda, NTP-synced): a request that began on one up to that much after the end on
// another is refused too, and the app's retry registers a new session's device a little later.
const (
	endedFor = 10 * time.Minute
	endSkew  = 10
)

// endSessions forgets login's devices that session sid registered (every: all of them), and refuses for a while the
// registrations the gate took before the end (subscribeLive), under the same lock so none lands in between.
func (p *pusher) endSessions(login, sid string, issued int64, every bool) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if p.ended == nil {
		p.ended = make(map[string]int64)
	}
	for key, at := range p.ended {
		if now.Sub(time.Unix(at, 0)) > endedFor {
			delete(p.ended, key)
		}
	}
	if every {
		p.ended["login:"+login] = max(p.ended["login:"+login], issued)
	} else {
		p.ended["sid:"+sid] = issued
	}
	return p.removeLocked(func(o pushSub) bool {
		return o.Login == login && (every && o.Began <= issued+endSkew || o.SID != "" && o.SID == sid)
	})
}

// subscribeLive records sub unless its session has ended: its SID ended, or the gate took the request (began) at or
// before an end of all of login's sessions. False when refused.
func (p *pusher) subscribeLive(sub pushSub, began int64) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.apns.ready() {
		return false, errAPNSDisabled
	}
	_, sidEnded := p.ended["sid:"+sub.SID]
	at, loginEnded := p.ended["login:"+sub.Login]
	if sidEnded || loginEnded && began <= at+endSkew {
		return false, nil
	}
	return true, p.subscribeLocked(sub)
}

func newPusher(keysPath, subsPath string) (*pusher, error) {
	keys, err := loadVAPIDKeys(keysPath)
	if err != nil {
		return nil, err
	}
	// a push service has no reason to redirect; following one would send the notification wherever it points
	client := &http.Client{Timeout: pushTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &pusher{keys: keys, subsPath: subsPath, client: client}, nil
}

// loadVAPIDKeys reads the key pair, generating it the first time. Replacing the keys would cut off every device, so a file
// that exists is never rewritten.
func loadVAPIDKeys(path string) (vapidKeys, error) {
	var keys vapidKeys
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if keys.Private, keys.Public, err = webpush.GenerateVAPIDKeys(); err != nil {
			return keys, err
		}
		raw, err := json.Marshal(keys)
		if err != nil {
			return keys, err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // The key path comes from operator push configuration.
		if err != nil {
			return keys, err
		}
		_, err = f.Write(raw)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return keys, err
	}
	raw, err := readKey(path) // refuses anything but mode 0600
	if err != nil {
		return keys, err
	}
	if err := json.Unmarshal([]byte(raw), &keys); err != nil || keys.Public == "" || keys.Private == "" {
		return keys, errors.New("VAPID key file is not valid")
	}
	return keys, nil
}

// pushEndpointAllowed admits only the browsers' own push services, since the service sends to whatever address a page gives.
func pushEndpointAllowed(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Port() != "" || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "fcm.googleapis.com" || strings.HasSuffix(host, ".push.apple.com") ||
		strings.HasSuffix(host, ".push.services.mozilla.com") || strings.HasSuffix(host, ".notify.windows.com")
}

func validPushKey(key string, size int) bool {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(key, "="))
	return err == nil && len(raw) == size
}

// The caller holds mu. A missing file is no subscriptions.
func (p *pusher) readSubs() ([]pushSub, error) {
	raw, err := os.ReadFile(p.subsPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var subs []pushSub
	return subs, json.Unmarshal(raw, &subs)
}

// The caller holds mu. CreateTemp makes the file mode 0600, and the rename keeps it, so only this user can read the keys.
func (p *pusher) writeSubs(subs []pushSub) error {
	raw, err := json.Marshal(subs)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p.subsPath), ".push-subscriptions-*")
	if err != nil {
		return err
	}
	defer func(name string) { _ = os.Remove(name) }(f.Name())
	_, err = f.Write(raw)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), p.subsPath)
}

// subscribe records a device for login; a device already known, under any login, now belongs to this one.
func (p *pusher) subscribe(sub pushSub) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.subscribeLocked(sub)
}

// The caller holds mu.
func (p *pusher) subscribeLocked(sub pushSub) error {
	subs, err := p.readSubs()
	if err != nil {
		return err
	}
	// a device is one registration, and a key one device: a key's new token replaces its old one
	subs = slices.DeleteFunc(subs, func(o pushSub) bool {
		return o.Kind == sub.Kind && (sub.Kind == pushAPNS && (o.Token == sub.Token || sub.SID != "" && o.Login == sub.Login && o.SID == sub.SID) ||
			sub.Kind == "" && o.Endpoint == sub.Endpoint)
	})
	sub.Added = time.Now().UTC().Format(time.RFC3339Nano)
	return p.writeSubs(append(subs, sub))
}

func (p *pusher) find(match func(pushSub) bool) ([]pushSub, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	subs, err := p.readSubs()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(subs, func(o pushSub) bool { return !match(o) }), nil
}

// drop forgets exactly this registration, so a late answer about it cannot remove the same device registered anew.
func (p *pusher) drop(sub pushSub) error {
	_, err := p.remove(func(o pushSub) bool { return o == sub })
	return err
}

func (p *pusher) remove(match func(pushSub) bool) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.removeLocked(match)
}

// The caller holds mu.
func (p *pusher) removeLocked(match func(pushSub) bool) (bool, error) {
	subs, err := p.readSubs()
	if err != nil {
		return false, err
	}
	kept := slices.DeleteFunc(subs, match)
	if len(kept) == len(subs) {
		return false, nil
	}
	return true, p.writeSubs(kept)
}

// send delivers one notification, and forgets a device the push service says is gone.
func (p *pusher) send(ctx context.Context, sub pushSub, m pushMessage) error {
	var err error
	until, lapse := time.Parse(time.RFC3339, sub.Until)
	switch {
	case lapse == nil && time.Now().After(until): // not registered again within its key's lifetime: as good as gone
		err = errPushGone
	case sub.Kind == "":
		err = p.sendWebPush(ctx, sub, m)
	case sub.Kind == pushAPNS:
		err = p.apns.send(ctx, sub, m)
	default:
		return errors.New("unknown push device kind")
	}
	if errors.Is(err, errPushGone) {
		if dropErr := p.drop(sub); dropErr != nil {
			return dropErr
		}
	}
	return err
}

func (p *pusher) sendWebPush(ctx context.Context, sub pushSub, m pushMessage) error {
	payload, err := json.Marshal(m)
	if err != nil {
		return err
	}
	resp, err := webpush.SendNotificationWithContext(ctx, payload, &webpush.Subscription{
		Endpoint: sub.Endpoint,
		Keys:     webpush.Keys{P256dh: sub.P256dh, Auth: sub.Auth},
	}, &webpush.Options{
		HTTPClient:      p.client,
		Subscriber:      pushSubject,
		VAPIDPublicKey:  p.keys.Public,
		VAPIDPrivateKey: p.keys.Private,
		TTL:             pushTTL,
		Urgency:         webpush.UrgencyHigh,
	})
	var failed *url.Error
	if errors.As(err, &failed) {
		return failed.Err // its text holds the device's address, which must stay out of the log
	}
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return errPushGone
	case resp.StatusCode >= 300:
		reason, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		return fmt.Errorf("push service answered %d: %s", resp.StatusCode, reason)
	}
	return nil
}

func (p *pusher) sendTo(ctx context.Context, match func(pushSub) bool, m pushMessage, openCards func(login string) int) {
	subs, err := p.find(match)
	if err != nil {
		slog.Error(fmt.Sprintf("push: %v", err))
		return
	}
	for _, sub := range subs {
		m.OpenCards = openCards(sub.Login)
		if err := p.send(ctx, sub, m); err != nil && !errors.Is(err, errAPNSDisabled) {
			host := pushHost(sub.Endpoint)
			if sub.Kind == pushAPNS {
				host = pushAPNS
			}
			slog.Error(fmt.Sprintf("push to %s: %v", host, err))
		}
	}
}

func pushHost(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "?"
	}
	return u.Hostname()
}

func (s *server) pushKey(w http.ResponseWriter, r *http.Request) {
	if _, ok := viewer(r); !ok {
		fail(w, 400, "as must be a login")
		return
	}
	if s.cfg.push == nil {
		fail(w, 503, "notifications are not set up")
		return
	}
	respond(w, 200, map[string]string{"public_key": s.cfg.push.keys.Public})
}

// pushSubscribe records the signed-in person's device, on the sender the dashboard backend verified.
func (s *server) pushSubscribe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sender   string `json:"sender"`
		Endpoint string `json:"endpoint"`
		P256dh   string `json:"p256dh"`
		Auth     string `json:"auth"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		fail(w, 400, "body must be sender, endpoint, p256dh and auth")
		return
	}
	p := s.cfg.push
	switch {
	case !loginName.MatchString(body.Sender):
		fail(w, 400, "sender must be a login")
	case p == nil:
		fail(w, 503, "notifications are not set up")
	case !p.allow(body.Endpoint):
		fail(w, 400, "endpoint is not a known push service")
	case !validPushKey(body.P256dh, 65) || !validPushKey(body.Auth, 16):
		fail(w, 400, "p256dh and auth must be a browser's push keys")
	default:
		if err := p.subscribe(pushSub{Login: body.Sender, Endpoint: body.Endpoint, P256dh: body.P256dh, Auth: body.Auth}); err != nil {
			slog.Error(fmt.Sprintf("push: %v", err))
			fail(w, 500, "the device was not saved")
			return
		}
		respond(w, 200, map[string]bool{"subscribed": true})
	}
}

func (p *pusher) allow(endpoint string) bool {
	if p.allowed != nil {
		return p.allowed(endpoint)
	}
	return pushEndpointAllowed(endpoint)
}

// pushTest sends a test notification to one of the sender's own devices. sent false means this device is not registered
// (any more), so the page offers Enable again.
func (s *server) pushTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sender   string `json:"sender"`
		Endpoint string `json:"endpoint"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		fail(w, 400, "body must be sender and endpoint")
		return
	}
	p := s.cfg.push
	if !loginName.MatchString(body.Sender) {
		fail(w, 400, "sender must be a login")
		return
	}
	if p == nil {
		fail(w, 503, "notifications are not set up")
		return
	}
	subs, err := p.find(func(o pushSub) bool { return o.Kind == "" && o.Login == body.Sender && o.Endpoint == body.Endpoint })
	if err != nil {
		slog.Error(fmt.Sprintf("push: %v", err))
		fail(w, 500, "the devices could not be read")
		return
	}
	if len(subs) == 0 {
		respond(w, 200, map[string]bool{"sent": false})
		return
	}
	switch err := s.sendPushTest(r.Context(), subs[0]); {
	case errors.Is(err, errPushGone):
		respond(w, 200, map[string]bool{"sent": false})
	case err != nil:
		slog.Error(fmt.Sprintf("push to %s: %v", pushHost(body.Endpoint), err))
		fail(w, 502, "the push service refused the notification")
	default:
		respond(w, 200, map[string]bool{"sent": true})
	}
}

func (s *server) sendPushTest(ctx context.Context, sub pushSub) error {
	return s.cfg.push.send(ctx, sub, pushMessage{Title: "Front desk", Body: "Test notification: this device gets your cards.", URL: "/factory", OpenCards: s.waitingOn(context.WithoutCancel(ctx), sub.Login)})
}
