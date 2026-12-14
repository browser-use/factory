package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const v1Prefix = basePath + "/v1/"

func (req *request) v1Local() func() error {
	switch req.URL.EscapedPath() {
	case v1Prefix + "passkey/begin":
		return req.beginLogin
	case v1Prefix + "passkey/finish":
		return req.finishLogin
	default:
		return nil
	}
}

func (req *request) v1() bool {
	return strings.HasPrefix(req.URL.EscapedPath(), v1Prefix)
}

func (req *request) sessionToken() string {
	if req.v1() {
		headers := req.Request.Header.Values("Authorization")
		if len(headers) == 1 {
			scheme, key, _ := strings.Cut(headers[0], " ")
			if strings.EqualFold(scheme, "Bearer") && isKey(key) {
				return key
			}
		}
	} else if cookie, err := req.Cookie(sessionCookie); err == nil {
		return cookie.Value
	}
	return ""
}

func (req *request) appCanAct() bool {
	return req.device() && req.session.value.App == "act"
}

func (req *request) dispatchV1Local(ctx context.Context, handle func() error) error {
	if req.preview {
		return rejection{http.StatusNotFound, "route not found"}
	}
	if req.Method != http.MethodPost {
		req.ResponseWriter.Header().Set("Allow", http.MethodPost)
		return rejection{http.StatusMethodNotAllowed, "method not allowed"}
	}
	if req.URL.RawQuery != "" || req.URL.ForceQuery {
		return rejection{http.StatusBadRequest, "invalid request query"}
	}
	if err := req.loadSession(ctx); err != nil {
		return err
	}
	if !req.appCanAct() {
		return rejection{http.StatusForbidden, "an act app key is required"}
	}
	if err := req.checkOrigin(); err != nil {
		return err
	}
	return handle()
}

const (
	phonePushPath    = v1Prefix + "push/devices"
	phonePushRemove  = v1Prefix + "push/devices/remove"
	pushEndedPath    = "/factory/push/ended"
	pushEndedTimeout = 8 * time.Second
	pushEndedTries   = 3
	pushEndedPause   = time.Second
	pushEndedTry     = 2 * time.Second
)

// phonePush is a phone key's only v1 use: adding or removing its own notification device.
// It reads and answers nothing; Front desk keeps the device with this key's session.
func (req *request) phonePush() bool {
	path := req.URL.EscapedPath()
	return req.phone() && req.session.value.App == "" && req.Method == http.MethodPost &&
		req.URL.RawQuery == "" && !req.URL.ForceQuery && (path == phonePushPath || path == phonePushRemove)
}

// checkPhonePush keeps a phone key's registration to Post's own notifications.
func (req *request) checkPhonePush(body []byte) error {
	if req.URL.EscapedPath() != phonePushPath {
		return nil
	}
	var device struct {
		Topic string `json:"topic"`
	}
	if req.cfg.postPushTopic == "" || json.Unmarshal(body, &device) != nil || device.Topic != req.cfg.postPushTopic {
		return rejection{http.StatusForbidden, "a phone key registers only Post's notifications"}
	}
	return nil
}

// pushEnded tells Front desk that a session ended (every: all of the person's sessions, when staff is removed or passkeys
// are lost), so it stops sending notifications to the devices that session's key registered. It signs the call as that
// session and marks it ended, a claim no forwarded request carries. Best effort: a failure is logged, and Front desk
// also drops a device its key hasn't registered again within the key's idle lifetime (push.go pushLifetime).
func (req *request) pushEnded(email, sessionID string, test, every bool) {
	if req.cfg.frontdeskURL == nil || req.signer == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), pushEndedTimeout)
	defer cancel()
	body := []byte(`{"every":` + strconv.FormatBool(every) + `}`)
	target := *req.cfg.frontdeskURL
	target.Path += pushEndedPath
	target.RawPath = ""
	sid := sha256.Sum256([]byte(sessionID))
	claims := forwardClaims{Email: email, SID: hex.EncodeToString(sid[:16]), Admin: req.cfg.admins[email], Test: test,
		Ended: true, Path: pushEndedPath}
	var err error
	for attempt := range pushEndedTries { // a brief outage or restart of Front desk; each try is signed afresh
		if attempt > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(pushEndedPause):
			}
		}
		try, stop := context.WithTimeout(ctx, pushEndedTry) // a stalled try leaves time for the next
		var upstream *http.Request
		upstream, err = http.NewRequestWithContext(try, http.MethodPost, target.String(), bytes.NewReader(body))
		if err == nil {
			upstream.Header.Set("Content-Type", "application/json")
			err = req.signEnvelope(upstream, claims, body)
		}
		if err == nil {
			var response *http.Response
			if response, err = frontdeskClient.Do(upstream); err == nil {
				_ = response.Body.Close()
				if response.StatusCode == http.StatusOK {
					stop()
					return
				}
				err = errors.New(response.Status)
			}
		}
		stop()
	}
	if err != nil {
		slog.Error("push devices of an ended session not dropped", "subject", email, "every", every, "error", err)
	}
}
