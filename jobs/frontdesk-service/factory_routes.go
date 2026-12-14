package frontdesk

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const factoryUnavailable = "Factory unavailable"
const factoryMaxReply = 32 << 20

var factoryCheck = env("FRONTDESK_HEALTH_VIEWER", "")

type factoryHandlers struct {
	// chatContext is the person's recent-chat setting as a call reads it (voice_brief.go)
	chatContext func(*http.Request) bool
	service     *http.ServeMux
	streaming   chan struct{}
	files       chan struct{}
}

// factoryRoutes serves /factory/** for the gate (gate.go), which verifies the envelope once for the whole mux.
func (s *server) factoryRoutes(service *http.ServeMux) *http.ServeMux {
	mux := http.NewServeMux()
	h := &factoryHandlers{service: service, streaming: make(chan struct{}, 100), files: make(chan struct{}, 50),
		chatContext: func(r *http.Request) bool { return s.voiceChatContext(r, "") }}
	add := func(pattern string, next func(http.ResponseWriter, *http.Request)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			u, ok := gateUserFrom(r)
			if !ok {
				factoryError(w, 401, "Unauthorized")
				return
			}
			if _, ok := factorySender(r); !ok {
				factoryError(w, 403, "Only a signed-in staff session can access Front desk")
				return
			}
			if factoryCheck != "" && factoryEmail(u) == factoryCheck && r.Method != http.MethodGet && r.Method != http.MethodHead {
				factoryError(w, 403, "Read-only account")
				return
			}
			next(w, r)
		})
	}
	add("GET /factory/{path...}", h.read)
	for _, route := range v1Routes {
		add(route.method+" "+factoryV1+route.pattern, func(w http.ResponseWriter, r *http.Request) {
			route.handle(s, h, w, r)
		})
	}
	add("GET /factory/layout", s.serveFactoryLayout)
	add("POST /factory/layout", s.serveFactoryLayout)
	add("GET /factory/panes", s.serveFactoryPanes)
	add("POST /factory/panes", s.serveFactoryPanes)
	add("GET /factory/voice/settings", s.serveVoiceSettings)
	add("POST /factory/voice/settings", s.serveVoiceSettings)
	add("GET /factory/media/{id}/{n}", h.file)
	add("GET /factory/media/{id}/{n}/preview", h.file)
	add("GET /factory/task-images/{id}", h.file)
	add("GET /factory/images/{id}", h.file)
	add("GET /factory/videos/{id}", h.file)
	add("GET /factory/videos/{id}/preview", h.file)
	add("GET /factory/chat-files/{id}", h.file)
	add("POST /factory/messages", h.send)
	add("PATCH /factory/messages/{id}", h.editQueued)
	add("DELETE /factory/messages/{id}", h.editQueued)
	add("POST /factory/messages/{id}/{action}", h.editQueued)
	add("POST /factory/side-chat/{chat}", h.sideChat)
	add("POST /factory/alerts/{id}/{action}", h.alertAction)
	add("POST /factory/switch", h.jsonWrite(1024, `body must be {"state": "on"|"off"}`, "state"))
	add("POST /factory/approvals/{ts}/answer", h.answerApproval)
	add("POST /factory/approvals/{ts}/step-up", s.refreshStepUp)
	add("POST /factory/approvals/{ts}/share", h.share)
	add("POST /factory/approvals/{ts}/take-back", h.takeBack)
	add("POST /factory/approvals/{ts}/chat", h.cardChat)
	add("POST /factory/push/subscriptions", h.jsonWrite(maxPushBody, "Not a push device", "endpoint", "p256dh", "auth"))
	add("POST /factory/push/ended", s.pushEnded)
	add("POST /factory/push/test", h.jsonWrite(maxPushBody, "Not a push device", "endpoint"))
	add("POST /factory/settings/card-reminders", h.cardReminders)
	add("POST /factory/explainers/read", h.jsonWrite(maxPushBody, "Send the id of a file", "id"))
	add("POST /factory/explainers/unread", h.jsonWrite(maxPushBody, "Send the id of a file", "id"))
	add("POST /factory/explainers/read-all", h.jsonWrite(maxPushBody, "Send an empty object"))
	add("POST /factory/notes/file", factoryOnlyAdmin("change notes", h.jsonWrite(6<<20+4096, `body must be {"path", "text"}`, "path", "text")))
	add("POST /factory/account-logins", factoryOnlyAdmin("add accounts", h.accountLogin))
	add("POST /factory/account-logins/{id}", factoryOnlyAdmin("add accounts", h.accountLogin))
	add("GET /factory/account-logins/{id}", factoryOnlyAdmin("add accounts", h.accountLoginStatus))
	add("POST /factory/ai-usage/order", factoryOnlyAdmin("order accounts", h.accountChange))
	add("POST /factory/ai-usage/remove", factoryOnlyAdmin("remove accounts", h.accountChange))
	add("POST /factory/desk-accounts", factoryOnlyAdmin("pick desk accounts", h.jsonWrite(4096, `body must be {"desk", "account"}`, "desk", "account")))
	add("POST /factory/desk-accounts/restart", factoryOnlyAdmin("restart desks", h.jsonWrite(4096, `body must be {"desk"}`, "desk")))
	add("POST /factory/voice/session", factoryVoice)
	add("GET /factory/voice/catchup", func(w http.ResponseWriter, r *http.Request) {
		s.factoryVoiceCatchup(w, r, askHaiku)
	})
	add("POST /factory/voice/call", func(w http.ResponseWriter, r *http.Request) {
		s.factoryStartVoiceCall(h, w, r)
	})
	add("POST /factory/voice/turn", s.factoryVoiceTurn)
	add("POST /factory/voice/end", s.factoryVoiceEnd)
	add("POST /factory/voice/pending/cancel", s.factoryVoiceCancel)
	add("POST /factory/voice/pending/arm", s.factoryVoiceArm)
	add("POST /factory/voice/pending/confirm", s.factoryVoiceConfirm)
	add("POST /factory/reconnected", h.reconnected)
	add("POST /factory/crosstalk/off", h.crosstalkOff)
	if s.cfg.issueStore != nil {
		s.cfg.issueStore.MountFactory(add, func(r *http.Request) string {
			user, _ := gateUserFrom(r)
			return factoryEmail(user)
		}, factoryAdmin)
	}
	return mux
}

func (s *server) factoryStartVoiceCall(h *factoryHandlers, w http.ResponseWriter, r *http.Request) {
	// a new call starts with no read-back from an earlier one: a confirm in it answers nothing old (voice_cards.go)
	if person, ok := factorySender(r); ok && s.cfg.answers != nil {
		s.cfg.answers.voice.dropSender(person)
	}
	s.factoryVoiceCall(w, r, h.service)
}

func factoryEmail(u gateUser) string { return strings.ToLower(strings.TrimSpace(u.Email)) }

func factoryStaffEmail(email string) bool {
	return strings.HasSuffix(email, staffSuffix) && strings.Count(email, "@") == 1 && !strings.HasPrefix(email, "@")
}

func factorySender(r *http.Request) (string, bool) {
	u, ok := gateUserFrom(r)
	email := factoryEmail(u)
	if !ok || u.Test || !factoryStaffEmail(email) {
		return "", false
	}
	if email == primaryAdminLogin+staffSuffix {
		return primaryAdminLogin, true
	}
	return email, true
}

func factoryViewer(r *http.Request) string {
	if u, ok := gateUserFrom(r); ok && factoryCheck != "" && u.App == "" && !u.Test && factoryEmail(u) == factoryCheck {
		return primaryAdminLogin
	}
	from, _ := factorySender(r)
	return from
}

func factoryAdmin(r *http.Request) bool {
	from, ok := factorySender(r)
	return ok && from == primaryAdminLogin
}

func (h *factoryHandlers) crosstalkOff(w http.ResponseWriter, r *http.Request) {
	if !factoryAdmin(r) {
		factoryError(w, 403, "Crosstalk is Admin's only")
		return
	}
	h.call(w, r, factoryWriteTimeout, "/crosstalk/off?as="+primaryAdminLogin, nil)
}

func factoryJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) //nolint:errchkjson // The response is already committed; encoding or write failures have nowhere to go.
}

func factoryError(w http.ResponseWriter, status int, detail string) {
	factoryJSON(w, status, map[string]string{"detail": detail})
}

func factoryRequest(r *http.Request, method, route string, body io.Reader, contentType string) *http.Request {
	path, query, _ := strings.Cut(route, "?")
	next := &http.Request{
		Method: method,
		URL:    &url.URL{Path: path, RawQuery: query},
		Header: make(http.Header),
		Body:   http.NoBody,
	}
	next.RequestURI = next.URL.RequestURI()
	if contentType != "" {
		next.Header.Set("Content-Type", contentType)
	}
	if body != nil {
		next.Body = io.NopCloser(body)
	}
	return next.WithContext(r.Context())
}

type factoryReply struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *factoryReply) Header() http.Header { return w.header }
func (w *factoryReply) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *factoryReply) Write(data []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	if len(data) > factoryMaxReply-w.body.Len() {
		w.status = 503
		return 0, io.ErrShortWrite
	}
	return w.body.Write(data)
}

func (h *factoryHandlers) call(w http.ResponseWriter, r *http.Request, timeout time.Duration, path string, fields any) bool {
	var body io.Reader
	var ctype string
	if fields != nil {
		data, err := json.Marshal(fields)
		if err != nil {
			factoryError(w, 500, "Internal server error")
			return false
		}
		body, ctype = bytes.NewReader(data), "application/json"
	}
	return h.exchange(w, r, timeout, path, body, ctype)
}

func (h *factoryHandlers) exchange(w http.ResponseWriter, r *http.Request, timeout time.Duration, path string, body io.Reader, ctype string) bool {
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	req := factoryRequest(r.WithContext(ctx), r.Method, path, body, ctype)
	reply := &factoryReply{header: make(http.Header)}
	h.service.ServeHTTP(reply, req)
	if user, _ := gateUserFrom(r); user.App != "" {
		switch reply.status {
		case 400, 403, 404:
			var failure struct{ Detail, Error string }
			_ = json.Unmarshal(reply.body.Bytes(), &failure)
			factoryError(w, reply.status, cmp.Or(failure.Detail, failure.Error, http.StatusText(reply.status)))
			return false
		}
	}
	if _, upload := ctx.Value(factoryUploadKey{}).(factoryUpload); upload && (reply.status == 413 || reply.status == 422) {
		var failure struct{ Error string }
		_ = json.Unmarshal(reply.body.Bytes(), &failure)
		factoryError(w, reply.status, failure.Error)
		return false
	}
	if approved, _ := ctx.Value(factoryApprovalKey{}).(bool); approved && reply.status == 400 {
		var failure struct {
			Detail string `json:"detail"`
		}
		if json.Unmarshal(reply.body.Bytes(), &failure) == nil && (failure.Detail == dashboardApprovalRequired || failure.Detail == approvalAnswerMismatch) {
			factoryError(w, 400, failure.Detail)
			return false
		}
	}
	if !factoryServiceStatus(w, path, reply.status, false) {
		return false
	}
	if path == "/health/events" {
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	if req.Method != http.MethodPost && strings.HasPrefix(path, "/account-logins/") {
		var status AccountLogin
		_ = json.Unmarshal(reply.body.Bytes(), &status)
		status.URL, status.UserCode = "", ""
		factoryJSON(w, 200, status)
		return true
	}
	if approved, _ := ctx.Value(factoryApprovalKey{}).(bool); approved || strings.HasPrefix(path, "/alerts/") || strings.HasSuffix(path, "/chat") {
		var payload map[string]json.RawMessage
		_ = json.Unmarshal(reply.body.Bytes(), &payload)
		field := "answered"
		if strings.HasPrefix(path, "/alerts/") {
			field = "id"
		}
		factoryJSON(w, 200, map[string]json.RawMessage{field: payload[field]})
		return true
	}
	copyFactoryHeaders(w.Header(), reply.header, "Content-Type", "Cache-Control")
	w.WriteHeader(reply.status)
	_, _ = reply.body.WriteTo(w)
	return true
}
