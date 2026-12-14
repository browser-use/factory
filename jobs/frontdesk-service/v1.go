package frontdesk

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const factoryV1 = factoryPrefix + "v1/"

var v1Routes = []struct {
	method, pattern, access string
	handle                  func(*server, *factoryHandlers, http.ResponseWriter, *http.Request)
}{
	{"GET", "tasks", "read", v1Read("live/tasks")},
	{"GET", "tasks/{id}", "read", func(_ *server, h *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		r.URL.RawQuery = url.Values{"id": {r.PathValue("id")}}.Encode()
		r.SetPathValue("path", "live/tasks")
		h.read(w, r)
	}},
	{"GET", "desks", "read", v1Read("desks")},
	{"GET", "cards", "read", v1Read("approvals")},
	{"GET", "cards/history", "read", v1Read("approvals/all")},
	{"GET", "cards/{id}/chat", "read", v1Read("approvals/{id}/chat")},
	{"POST", "cards/{id}/chat", "act", v1Write("approvals/{id}/chat", (*factoryHandlers).cardChat)},
	{"GET", "cards/{id}/page", "read", (*server).v1CardPage},
	{"POST", "cards/{id}/answer", "act", func(_ *server, h *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("ts", r.PathValue("id"))
		h.answerApproval(w, r)
	}},
	{"POST", "cards/{id}/hand-over", "act", v1Write("approvals/{id}/share", (*factoryHandlers).v1HandOver)},
	{"POST", "cards/{id}/take-back", "act", v1Write("approvals/{id}/take-back", (*factoryHandlers).takeBack)},
	{"GET", "messages", "read", v1Read("conversation")},
	{"POST", "messages", "act", func(_ *server, h *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		h.send(w, r)
	}},
	{"POST", "voice/call", "act", (*server).factoryStartVoiceCall},
	{"POST", "voice/session", "act", func(_ *server, _ *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		factoryVoice(w, r)
	}},
	{"POST", "voice/turn", "act", func(s *server, _ *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		s.factoryVoiceTurn(w, r)
	}},
	{"POST", "voice/end", "act", func(s *server, _ *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		s.factoryVoiceEnd(w, r)
	}},
	{"GET", "voice/catchup", "read", func(s *server, _ *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		s.factoryVoiceCatchup(w, r, askHaiku)
	}},
	{"GET", "voice/pending", "read", v1Read("voice/pending")},
	{"POST", "voice/pending/arm", "act", func(s *server, _ *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		s.factoryVoiceArm(w, r)
	}},
	{"POST", "voice/pending/cancel", "act", func(s *server, _ *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		s.factoryVoiceCancel(w, r)
	}},
	{"GET", "side-chats/{chat}", "read", v1Read("side-chat/{chat}")},
	{"GET", "side-chats/{chat}/stream", "read", func(s *server, h *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), v1StreamMaxAge)
		defer cancel()
		v1Read("side-chat/{chat}/stream")(s, h, w, r.WithContext(ctx))
	}},
	{"POST", "side-chats/{chat}", "act", v1Write("side-chat/{chat}", func(h *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		h.sideChat(w, r)
	})},
	{"GET", "notifications", "read", v1Read("notifications")},
	{"POST", "push/devices", "act", v1Push("register")},
	{"POST", "push/devices/remove", "act", v1Push("remove")},
	{"POST", "push/test", "act", v1Push("test")},
	{"GET", "artifacts", "read", v1Read("artifacts")},
	{"GET", "artifacts/{id}", "read", v1Read("artifacts/{id}")},
	{"GET", "settings/voice", "read", func(s *server, _ *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		s.serveVoiceSettings(w, r)
	}},
	{"POST", "settings/voice", "act", func(s *server, _ *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		s.serveVoiceSettings(w, r)
	}},
	{"GET", "settings/card-reminders", "read", v1Read("settings/card-reminders")},
	{"POST", "settings/card-reminders", "act", v1Write("settings/card-reminders", (*factoryHandlers).cardReminders)},
	{"GET", "files/{id}/{n}", "read", func(_ *server, h *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		h.file(w, r)
	}},
	{"GET", "media/{id}/{n}", "read", func(_ *server, h *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		h.file(w, r)
	}},
	{"GET", "media/{id}/{n}/preview", "read", func(_ *server, h *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		h.file(w, r)
	}},
	{"GET", "events", "read", func(s *server, _ *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		s.v1Events(w, r)
	}},
}

func v1Read(path string) func(*server, *factoryHandlers, http.ResponseWriter, *http.Request) {
	return func(_ *server, h *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("path", v1Path(path, r))
		h.read(w, r)
	}
}

func v1Path(path string, r *http.Request) string {
	return strings.NewReplacer("{id}", r.PathValue("id"), "{chat}", r.PathValue("chat")).Replace(path)
}

func v1Write(path string, next func(*factoryHandlers, http.ResponseWriter, *http.Request)) func(*server, *factoryHandlers, http.ResponseWriter, *http.Request) {
	return func(_ *server, h *factoryHandlers, w http.ResponseWriter, r *http.Request) {
		r.URL.Path = factoryPrefix + v1Path(path, r)
		r.URL.RawPath = ""
		r.SetPathValue("ts", r.PathValue("id"))
		next(h, w, r)
	}
}

func (s *server) v1CardPage(h *factoryHandlers, w http.ResponseWriter, r *http.Request) {
	// Only a card the app can list: the page endpoint lets an admin see cards on every desk.
	id := r.PathValue("id")
	var card *Approval
	for _, waiting := range s.waitingApprovals(r.Context(), factoryViewer(r)) {
		if waiting.ID == id {
			card = &waiting
			break
		}
	}
	if card == nil {
		factoryError(w, http.StatusNotFound, "Not found")
		return
	}
	r.SetPathValue("path", "approvals/"+id+"/page")
	reply := &factoryReply{header: make(http.Header)}
	h.read(reply, r)
	if reply.status == http.StatusNotFound {
		for _, image := range card.Images {
			if image.Media == "html" {
				r.SetPathValue("path", "task-images/"+image.ID)
				h.read(w, r)
				return
			}
		}
	}
	if reply.status == http.StatusForbidden {
		factoryError(w, http.StatusNotFound, "Not found")
		return
	}
	maps.Copy(w.Header(), reply.header)
	w.WriteHeader(reply.status)
	_, _ = w.Write(reply.body.Bytes())
}

func v1ApprovalAnswer(r *http.Request) bool {
	card, prefixed := strings.CutPrefix(r.URL.Path, factoryV1+"cards/")
	card, suffixed := strings.CutSuffix(card, "/answer")
	return r.Method == http.MethodPost && prefixed && suffixed && slackTS.MatchString(card)
}

func v1Access(r *http.Request, app string) int {
	rest, ok := strings.CutPrefix(r.URL.Path, factoryV1)
	if !ok || (app != "read" && app != "act") {
		return http.StatusForbidden
	}
	if !factoryServicePath(rest) || strings.Contains(strings.ToLower(r.URL.EscapedPath()), "%2f") {
		return http.StatusNotFound
	}
	status := http.StatusNotFound
	parts := strings.Split(rest, "/")
	for _, route := range v1Routes {
		pattern := strings.Split(route.pattern, "/")
		if len(parts) != len(pattern) {
			continue
		}
		matches := true
		for index, segment := range pattern {
			if segment[0] != '{' && parts[index] != segment {
				matches = false
				break
			}
		}
		if !matches {
			continue
		}
		if r.Method != route.method {
			status = http.StatusMethodNotAllowed
			continue
		}
		if route.access == "act" && app != "act" {
			return http.StatusForbidden
		}
		if r.URL.RawQuery == "" && !r.URL.ForceQuery {
			return http.StatusOK
		}
		var allowed []string
		switch route.pattern {
		case "messages":
			allowed = []string{"desk", "task"}
			if route.method == "GET" {
				allowed = append(allowed, "offset", "page_size", "view", "live")
			} else {
				allowed = append(allowed, "spoken", "shown", "shown_ms")
			}
		case "side-chats/{chat}", "side-chats/{chat}/stream":
			allowed = []string{"desk"}
		case "artifacts":
			allowed = []string{"tab", "q", "offset", "limit"}
		default:
			return http.StatusBadRequest
		}
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return http.StatusBadRequest
		}
		for key, values := range query {
			if !slices.Contains(allowed, key) || len(values) != 1 {
				return http.StatusBadRequest
			}
		}
		if route.pattern == "messages" && route.method == "GET" &&
			(query.Has("live") && query.Get("live") != "1" ||
				query.Has("view") && (query.Get("view") != "all" || query.Has("task"))) {
			return http.StatusBadRequest
		}
		return http.StatusOK
	}
	return status
}

var v1StreamMaxAge = time.Minute

func (s *server) v1Events(w http.ResponseWriter, r *http.Request) {
	if s.cfg.store == nil {
		factoryError(w, 503, "cards unavailable")
		return
	}
	who := factoryViewer(r)
	x, ok := s.resolveDesk(w, who, "")
	if !ok {
		return
	}
	deadline := time.Now().Add(v1StreamMaxAge)
	ctx, cancel := context.WithDeadline(r.Context(), deadline)
	defer cancel()
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	changes, stop := s.cfg.store.subscribe()
	defer stop()
	messageMarks := func(ctx context.Context) string {
		marks := s.watchMarks(ctx, x)
		if index := strings.LastIndex(marks, ";cards="); index >= 0 {
			return marks[:index]
		}
		return marks
	}
	cardMarks := func() ([sha256.Size]byte, error) {
		raw, err := json.Marshal(s.waitingApprovals(ctx, who))
		return sha256.Sum256(raw), err
	}
	cards, err := cardMarks()
	if err != nil {
		factoryError(w, 503, "cards unavailable")
		return
	}
	marks := messageMarks(ctx)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	send := func(event string) bool {
		if ctx.Err() != nil {
			return false
		}
		writeDeadline := time.Now().Add(writeTimeout)
		if deadline.Before(writeDeadline) {
			writeDeadline = deadline
		}
		_ = rc.SetWriteDeadline(writeDeadline)
		_, err := fmt.Fprint(w, event)
		return err == nil && rc.Flush() == nil
	}
	if !send(heartbeatEvent) {
		return
	}
	watch := time.NewTicker(chatWatchGap)
	defer watch.Stop()
	beat := time.NewTicker(heartbeat)
	defer beat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stopping:
			return
		case task, ok := <-changes.tasks:
			if !ok {
				return
			}
			if len(s.desks.visibleTo(who, []Task{task})) == 1 && !send("event: tasks\ndata: {}\n\n") {
				return
			}
		case <-changes.approvals:
			current, err := cardMarks()
			if err != nil || current == cards {
				continue
			}
			cards = current
			if !send("event: cards\ndata: {}\n\n") {
				return
			}
		case <-watch.C:
			if !x.exists {
				if next, ok := s.desks.lookup(x.id); ok {
					x = next
				}
			}
			if current := messageMarks(ctx); marks != current {
				marks = current
				if !send("event: messages\ndata: {}\n\n") {
					return
				}
			}
		case <-beat.C:
			if !send(heartbeatEvent) {
				return
			}
		}
	}
}
