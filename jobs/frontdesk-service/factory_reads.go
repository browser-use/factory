package frontdesk

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var factoryPathSegment = regexp.MustCompile(`^[A-Za-z0-9_~@+-][A-Za-z0-9._~@+-]*$`)

func factoryServicePath(path string) bool {
	for segment := range strings.SplitSeq(path, "/") {
		if !factoryPathSegment.MatchString(segment) {
			return false
		}
	}
	return true
}

func factoryPrivateRead(path string) string {
	switch {
	case strings.HasPrefix(path, "/notes/"):
		return "Notes open for Admin only"
	case path == "/slack-log":
		return "The Slack page is Admin's only"
	case path == "/ai-usage", path == "/desk-accounts":
		return "AI usage is Admin's only"
	case path == "/live/shipped":
		return "Shipped is Admin's only"
	case path == "/live/decided", path == "/live/incidents", path == "/live/issue-waits":
		return "Stats are Admin's only"
	case strings.HasPrefix(path, "/crosstalk/"):
		return "Crosstalk is Admin's only"
	case strings.HasPrefix(path, "/account-logins/"):
		return "Only Admin can add accounts"
	}
	return ""
}

func (h *factoryHandlers) read(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		factoryError(w, 405, "Method not allowed")
		return
	}
	path := r.PathValue("path")
	if !factoryServicePath(path) || strings.Contains(strings.ToLower(r.URL.EscapedPath()), "%2f") {
		factoryError(w, 404, "No such route")
		return
	}
	path = "/" + path
	if path == "/admin/factory/shipped" {
		factoryError(w, 404, "No such route")
		return
	}
	if !factoryAdmin(r) {
		if reason := factoryPrivateRead(path); reason != "" {
			factoryError(w, 403, reason)
			return
		}
	}
	as := factoryViewer(r)
	q := r.URL.Query()
	if !validDeskQuery(q) {
		factoryError(w, 422, "Invalid desk")
		return
	}
	for key := range q {
		if factoryIdentityField(key) {
			q.Del(key)
		}
	}
	q.Set("as", as)
	if u, _ := gateUserFrom(r); u.Key && path == "/approvals" {
		q.Set("waiting", "1") // a device key reads only what waits on its owner: the count every page shows (waitsOn)
	}
	route := path + "?" + q.Encode()
	chat, chatPath := strings.CutPrefix(path, "/side-chat/")
	chat, streamPath := strings.CutSuffix(chat, "/stream")
	if path == "/live/stream" || path == "/conversation/stream" || chatPath && streamPath && sideChatID.MatchString(chat) {
		h.stream(w, r, route)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), uploadTimeout)
	defer cancel()
	req := factoryRequest(r.WithContext(ctx), http.MethodGet, route, nil, "")
	reply := &factoryReply{header: http.Header{"Cache-Control": {"no-store"}}}
	h.service.ServeHTTP(reply, req)
	if u, _ := gateUserFrom(r); u.App != "" && reply.status == http.StatusBadRequest {
		factoryError(w, 400, "Invalid query")
		return
	}
	if !factoryServiceStatus(w, path, reply.status, true) {
		return
	}
	copyFactoryHeaders(w.Header(), reply.Header(), "Content-Type", "Content-Disposition")
	w.Header().Set("Content-Length", strconv.Itoa(reply.body.Len()))
	w.Header().Set("Cache-Control", "private, no-store")
	if strings.HasPrefix(path, "/images/") || strings.HasPrefix(path, "/task-images/") || strings.HasPrefix(path, "/chat-media/") || path == "/docs/file" {
		copyFactoryHeaders(w.Header(), reply.Header(), "Cache-Control")
	}
	factorySafety(w.Header())
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(reply.body.Bytes())
}

func copyFactoryHeaders(to, from http.Header, keys ...string) {
	for _, key := range keys {
		if value := from.Get(key); value != "" {
			to.Set(key, value)
		}
	}
}

func factorySafety(h http.Header) {
	ct, _, _ := strings.Cut(h.Get("Content-Type"), ";")
	switch ct {
	case "application/json", "application/pdf", "image/png", "image/jpeg", "image/gif", "image/webp", "video/mp4", "video/webm",
		"audio/mpeg", "audio/mp4", "audio/wave", "audio/ogg":
	default:
		if !strings.HasPrefix(h.Get("Content-Disposition"), "attachment") {
			h.Set("Content-Disposition", "attachment")
		}
	}
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", filePolicy)
}

// file forwards factory file reads to their corresponding service routes.
func (h *factoryHandlers) file(w http.ResponseWriter, r *http.Request) {
	path := "task-images/" + r.PathValue("id")
	switch r.Pattern {
	case "GET /factory/chat-files/{id}":
		path = "chat-files/" + r.PathValue("id")
	case "GET /factory/images/{id}":
		path = "images/" + r.PathValue("id")
	case "GET /factory/videos/{id}":
		path = "videos/" + r.PathValue("id")
	case "GET /factory/videos/{id}/preview":
		path = "videos/" + r.PathValue("id") + "/preview"
	}
	if n := r.PathValue("n"); n != "" {
		path = "chat-media/" + r.PathValue("id") + "/" + n
		if strings.HasSuffix(r.Pattern, "/preview") {
			path += "/preview"
		}
		if r.Pattern == "GET "+factoryV1+"files/{id}/{n}" {
			path = "files/" + r.PathValue("id") + "/" + n // a file the person attached (files.go)
		}
	}
	if !factoryServicePath(path) || strings.Contains(strings.ToLower(r.URL.EscapedPath()), "%2f") {
		factoryError(w, 404, "Not found")
		return
	}
	select {
	case h.files <- struct{}{}:
		defer func() { <-h.files }()
	case <-r.Context().Done():
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	as := factoryViewer(r)
	req := factoryRequest(r.WithContext(ctx), http.MethodGet, "/"+path+"?as="+url.QueryEscape(as), nil, "")
	if value := r.Header.Get("Range"); value != "" && !strings.Contains(value, ",") {
		req.Header.Set("Range", value)
	}
	user, _ := gateUserFrom(r)
	out := &factoryStreamWriter{ResponseWriter: w, header: http.Header{"Cache-Control": {"no-store"}}, route: "/" + path, media: true, device: user.Key}
	h.service.ServeHTTP(out, req)
}

func (h *factoryHandlers) stream(w http.ResponseWriter, r *http.Request, route string) {
	select {
	case h.streaming <- struct{}{}:
		defer func() { <-h.streaming }()
	default:
		factoryError(w, 503, factoryUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	req := factoryRequest(r.WithContext(ctx), http.MethodGet, route, nil, "")
	out := &factoryStreamWriter{ResponseWriter: w, header: make(http.Header), route: route}
	if user, _ := gateUserFrom(r); user.App != "" {
		out.deadline, _ = ctx.Deadline()
	}
	h.service.ServeHTTP(out, req)
}

type factoryStreamWriter struct {
	http.ResponseWriter
	header                         http.Header
	route                          string
	deadline                       time.Time
	media, device, wrote, accepted bool
}

func (w *factoryStreamWriter) Header() http.Header         { return w.header }
func (w *factoryStreamWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *factoryStreamWriter) SetWriteDeadline(deadline time.Time) error {
	if !w.deadline.IsZero() && (deadline.IsZero() || w.deadline.Before(deadline)) {
		deadline = w.deadline
	}
	return http.NewResponseController(w.ResponseWriter).SetWriteDeadline(deadline)
}

func (w *factoryStreamWriter) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.wrote = true
	hdr := w.ResponseWriter.Header()
	if w.media {
		switch status {
		case 200, 206, 416:
		case 404:
			factoryError(w.ResponseWriter, 404, "Not found")
			return
		default:
			if status == http.StatusForbidden && w.device {
				factoryError(w.ResponseWriter, 403, "Forbidden")
				return
			}
			factoryError(w.ResponseWriter, 503, factoryUnavailable)
			return
		}
		hdr.Set("Cache-Control", "private, no-store")
		copyFactoryHeaders(hdr, w.header, "Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Content-Disposition", "Cache-Control")
		factorySafety(hdr)
	} else {
		if !factoryServiceStatus(w.ResponseWriter, w.route, status, true) {
			return
		}
		if ct, _, _ := strings.Cut(w.header.Get("Content-Type"), ";"); ct != "text/event-stream" {
			factoryError(w.ResponseWriter, 503, factoryUnavailable)
			return
		}
		hdr.Set("Content-Type", "text/event-stream")
		hdr.Set("Cache-Control", "private, no-store")
		hdr.Set("X-Accel-Buffering", "no")
		hdr.Set("X-Content-Type-Options", "nosniff")
		hdr.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	}
	w.accepted = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *factoryStreamWriter) Write(data []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	if !w.accepted {
		return len(data), nil
	}
	_ = w.SetWriteDeadline(time.Now().Add(20 * time.Second))
	return w.ResponseWriter.Write(data)
}

func (w *factoryStreamWriter) FlushError() error {
	w.WriteHeader(http.StatusOK)
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *factoryStreamWriter) Flush() { _ = w.FlushError() }
