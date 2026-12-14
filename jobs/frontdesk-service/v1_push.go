package frontdesk

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

func v1Push(action string) func(*server, *factoryHandlers, http.ResponseWriter, *http.Request) {
	return func(s *server, _ *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		s.v1PushDevice(w, r, action)
	}
}

func (s *server) v1PushDevice(w http.ResponseWriter, r *http.Request, action string) {
	if !factoryJSONType(w, r, "Expected JSON") {
		return
	}
	keys := []string{"token"}
	if action == "register" {
		keys = append(keys, "topic", "env")
	}
	body := factoryBody(w, r, maxPushBody, true, keys...)
	if body == nil {
		factoryError(w, 400, "Invalid push device request")
		return
	}
	token, topic, env := body.text("token"), body.text("topic"), body.text("env")
	if !apnsDeviceToken.MatchString(token) {
		factoryError(w, 422, "token must be 64 to 200 hexadecimal characters, whole bytes")
		return
	}
	if action == "register" && (!validAPNSTopic(topic) || !validAPNSEnv(env)) {
		factoryError(w, 422, "Unsupported APNs topic or environment")
		return
	}
	user, _ := gateUserFrom(r)
	if user.App == "" && (action == "test" || action == "register" && topic != apnsPostTopic) { // a phone key (phonePush)
		factoryError(w, 403, "A phone key registers only Post's notifications")
		return
	}
	p := s.cfg.push
	if p == nil {
		factoryError(w, 503, "Notifications are not set up")
		return
	}
	token = strings.ToLower(token)
	login := factoryViewer(r)
	match := func(o pushSub) bool { return o.Kind == pushAPNS && o.Login == login && o.Token == token }
	switch action {
	case "register":
		until := time.Now().Add(pushLifetime).UTC().Format(time.RFC3339)
		live, err := p.subscribeLive(pushSub{Login: login, Kind: pushAPNS, Token: token, Topic: topic, Env: env, SID: user.SID, Until: until, Began: user.Began}, user.Began)
		if errors.Is(err, errAPNSDisabled) { // an app keeps its own alerts until a device can be reached
			factoryError(w, 503, "Notifications are not set up")
			return
		}
		if err != nil {
			slog.Error("save APNs device", "error", err)
			factoryError(w, 500, "The device was not saved")
			return
		}
		if !live {
			factoryError(w, 401, "This key's session has ended")
			return
		}
		factoryJSON(w, 200, map[string]bool{"subscribed": true})
	case "remove":
		removed, err := p.remove(match)
		if err != nil {
			slog.Error("remove APNs device", "error", err)
			factoryError(w, 500, "The device was not removed")
			return
		}
		factoryJSON(w, 200, map[string]bool{"removed": removed})
	case "test":
		subs, err := p.find(match)
		if err != nil {
			slog.Error("read APNs devices", "error", err)
			factoryError(w, 500, "The devices could not be read")
			return
		}
		if len(subs) == 0 {
			factoryJSON(w, 200, map[string]bool{"sent": false})
			return
		}
		err = s.sendPushTest(r.Context(), subs[0])
		if err != nil && !errors.Is(err, errPushGone) && !errors.Is(err, errAPNSDisabled) {
			slog.Error("send APNs test", "error", err)
			factoryError(w, 502, "The push service could not send the notification")
			return
		}
		factoryJSON(w, 200, map[string]bool{"sent": err == nil})
	}
}

// pushEnded forgets a person's devices when the gate ends a session: the ones that session's key registered, or, with
// every (staff removed, passkeys lost), all of them. Only the gate's own ended call reaches it (gate.go, the ended claim).
func (s *server) pushEnded(w http.ResponseWriter, r *http.Request) {
	user, _ := gateUserFrom(r)
	if !user.Ended {
		factoryError(w, 403, "Forbidden")
		return
	}
	if !factoryJSONType(w, r, "Expected JSON") {
		return
	}
	var body struct {
		Every *bool `json:"every"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxPushBody))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || body.Every == nil || dec.Decode(new(any)) != io.EOF {
		factoryError(w, 400, `body must be {"every": true|false}`)
		return
	}
	p := s.cfg.push
	if p == nil {
		factoryJSON(w, 200, map[string]bool{"removed": false})
		return
	}
	removed, err := p.endSessions(factoryViewer(r), user.SID, user.Issued, *body.Every)
	if err != nil {
		slog.Error("drop push devices of an ended session", "error", err)
		factoryError(w, 500, "The devices were not removed")
		return
	}
	factoryJSON(w, 200, map[string]bool{"removed": removed})
}
