package frontdesk

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxRef              = 1 << 10
	maxMessageJSON      = 6*maxText + 1024
	maxPushBody         = 8 << 10
	factoryWriteTimeout = 15 * time.Second
	uploadTimeout       = 90 * time.Second
)

type factoryApprovalKey struct{}
type factoryFields map[string]json.RawMessage

func (fields factoryFields) set(key string, value any) {
	raw, err := json.Marshal(value)
	if err != nil {
		raw = nil
	}
	fields[key] = raw
}

func (fields factoryFields) text(key string) string {
	var text string
	_ = json.Unmarshal(fields[key], &text)
	return text
}

func factoryIdentityField(name string) bool {
	return strings.EqualFold(name, "as") || strings.EqualFold(name, "sender") || strings.EqualFold(name, "approval_statement")
}

func factoryBody(w http.ResponseWriter, r *http.Request, limit int64, strict bool, keys ...string) factoryFields {
	user, _ := gateUserFrom(r)
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	fields := make(factoryFields)
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		var value json.RawMessage
		if err != nil || !ok || dec.Decode(&value) != nil {
			return nil
		}
		if user.App == "" && factoryIdentityField(key) {
			continue
		}
		if strict {
			var text *string
			if fields[key] != nil || json.Unmarshal(value, &text) != nil || text == nil {
				return nil
			}
		} else {
			key = strings.ToLower(key)
		}
		if !slices.Contains(keys, key) {
			return nil
		}
		fields[key] = value
	}
	if _, err := dec.Token(); err != nil || dec.Decode(new(any)) != io.EOF {
		return nil
	}
	return fields
}

func factoryJSONType(w http.ResponseWriter, r *http.Request, detail string) bool {
	if contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); contentType == "application/json" {
		return true
	}
	factoryError(w, 415, detail)
	return false
}

var deskID = regexp.MustCompile(`^[a-z0-9._-]{1,64}$`)
var messageID = regexp.MustCompile(`^msg_[0-9a-f]{32}$`)
var threadTask = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
var alertID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var accountID = regexp.MustCompile(`^[A-Za-z0-9@._+-]{1,128}$`)

func validDeskQuery(query url.Values) bool {
	for key, values := range query {
		if strings.EqualFold(key, "desk") && (key != "desk" || len(values) != 1 || !deskID.MatchString(values[0])) {
			return false
		}
	}
	return true
}

func factoryDesk(w http.ResponseWriter, r *http.Request) bool {
	if validDeskQuery(r.URL.Query()) {
		return true
	}
	factoryError(w, 422, "Invalid desk")
	return false
}

func (h *factoryHandlers) send(w http.ResponseWriter, r *http.Request) {
	user, _ := gateUserFrom(r)
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	badBody := 422
	if user.App != "" {
		badBody = 400
		if media != "application/json" && media != "multipart/form-data" {
			factoryError(w, badBody, "Send application/json, or multipart/form-data with files")
			return
		}
	}
	if !factoryDesk(w, r) {
		return
	}
	query := r.URL.Query()
	params := url.Values{}
	for _, key := range []string{"queued", "task"} {
		if values, present := query[key]; present {
			if len(values) != 1 || key == "queued" && values[0] != "1" || key == "task" && !threadTask.MatchString(values[0]) {
				detail := "Invalid task"
				if key == "queued" {
					detail = "queued must be 1"
				}
				factoryError(w, 422, detail)
				return
			}
			params.Set(key, values[0])
		}
	}
	if query.Get("chat_only") == "1" {
		params.Set("chat_only", "1")
	}
	if query.Get("spoken") == "1" {
		params.Set("spoken", "1")
		// the task records may answer it first, where the person's recent-chat setting sends the desk's state (voice_lookup.go)
		if h.chatContext(r) {
			params.Set("lookup", "1")
		}
		// the card read-back on screen, armed, when the person began to speak (voice_cards.go)
		if shown := query.Get("shown"); voicePendingID.MatchString(shown) {
			params.Set("shown", shown)
			// how long after the arm the words' transcript reached the page, in ms
			if ms := query.Get("shown_ms"); voiceShownMS.MatchString(ms) {
				params.Set("shown_ms", ms)
			}
		}
	}
	if user, _ := gateUserFrom(r); user.Voice && params.Has("shown") {
		params.Set("device", "1") // a phone or Mac key's spoken confirm: its kinds and the service's own clock (voice_cards.go)
	}
	path := "/messages?" + params.Encode()
	if user.Talk && (params.Get("spoken") != "1" || len(query["desk"]) > 0 || params.Has("shown") || media != "application/json") {
		factoryError(w, 403, "A phone sends only spoken words to its own desk")
		return
	}
	if user.App != "" && media == "multipart/form-data" || strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		h.forwardUpload(w, r, path, query.Get("desk"), user.App == "")
		return
	}
	keys := []string{"text", "ref"}
	if user.App != "" {
		keys = keys[:1]
	}
	fields := factoryBody(w, r, maxMessageJSON+6*maxRef, true, keys...)
	if fields == nil {
		detail := "body must contain text and an optional ref string"
		if user.App != "" {
			detail = "body must contain only text"
		}
		factoryError(w, badBody, detail)
		return
	}
	text := fields.text("text")
	switch {
	case strings.TrimSpace(text) == "":
		factoryError(w, badBody, "text is required")
		return
	case strings.ContainsRune(text, 0): // decoding already replaced invalid UTF-8, as in dashboard-go
		factoryError(w, badBody, "text must be valid UTF-8 without NUL")
		return
	case len(text) > maxText:
		factoryError(w, 413, fmt.Sprintf("text must be at most %d bytes", maxText))
		return
	}
	if user, _ := gateUserFrom(r); user.Talk && fields["ref"] != nil {
		factoryError(w, 403, "A phone sends only spoken words to its own desk")
		return
	}
	if fields["ref"] != nil {
		ref := fields.text("ref")
		if !validUploadRef(ref) {
			factoryError(w, 422, invalidRef)
			return
		}
		fields["ref"] = json.RawMessage(ref)
	}
	if desk := query.Get("desk"); desk != "" {
		fields.set("desk", desk)
	}
	h.writeJSON(w, r, path, fields)
}

func (h *factoryHandlers) editQueued(w http.ResponseWriter, r *http.Request) {
	id, action := r.PathValue("id"), r.PathValue("action")
	if !validDeskQuery(r.URL.Query()) || !messageID.MatchString(id) ||
		r.Method == http.MethodPost && action != "steer" && action != "up" && action != "down" {
		factoryError(w, 422, "Invalid desk, message or action")
		return
	}
	if r.Method != http.MethodDelete && !factoryJSONType(w, r, "Send application/json") {
		return
	}
	var fields factoryFields
	switch r.Method {
	case http.MethodPatch:
		fields = factoryBody(w, r, maxMessageJSON, true, "text")
		if fields["text"] == nil {
			factoryError(w, 422, `body must be {"text": string}`)
			return
		}
	case http.MethodPost:
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64))
		r.Body = io.NopCloser(bytes.NewReader(raw))
		if err != nil || len(bytes.TrimSpace(raw)) != 0 && factoryBody(w, r, 64, false) == nil {
			factoryError(w, 422, "body must be empty")
			return
		}
	}
	from, _ := factorySender(r)
	params := url.Values{"as": {from}}
	if desk := r.URL.Query().Get("desk"); desk != "" {
		params.Set("desk", desk)
	}
	path := factoryWritePath(r) + "?" + params.Encode()
	if fields == nil {
		h.call(w, r, factoryWriteTimeout, path, nil)
	} else {
		h.call(w, r, factoryWriteTimeout, path, fields)
	}
}

func factoryWritePath(r *http.Request) string {
	return strings.TrimPrefix(r.URL.Path, "/factory")
}

func (h *factoryHandlers) sideChat(w http.ResponseWriter, r *http.Request) {
	if !factoryDesk(w, r) {
		return
	}
	if !sideChatID.MatchString(r.PathValue("chat")) {
		factoryError(w, 422, "Invalid side chat")
		return
	}
	h.forwardUpload(w, r, factoryWritePath(r), r.URL.Query().Get("desk"), true)
}

func factoryCard(w http.ResponseWriter, r *http.Request) bool {
	if slackTS.MatchString(r.PathValue("ts")) {
		return true
	}
	factoryError(w, 404, "Approval not found")
	return false
}

func (h *factoryHandlers) answerApproval(w http.ResponseWriter, r *http.Request) {
	user, _ := gateUserFrom(r)
	badBody := 422
	if user.App != "" {
		badBody = 400
		if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "application/json" {
			factoryError(w, badBody, "Send application/json")
			return
		}
	}
	if !factoryJSONType(w, r, "Send application/json") || !factoryCard(w, r) {
		return
	}
	fields := factoryBody(w, r, maxMessageJSON, user.App != "", "kind", "text", "choice")
	if fields == nil {
		factoryError(w, badBody, `body must be {"kind": string, "text"?: string, "choice"?: string}`)
		return
	}
	switch fields.text("kind") {
	case "":
		if user.App != "" {
			factoryError(w, badBody, "kind is required")
			return
		}
	case "changes":
		if strings.ContainsRune(fields.text("text"), 0) {
			factoryError(w, badBody, "text must be valid UTF-8 without NUL")
			return
		}
	case "choose":
		if choice := fields.text("choice"); len(choice) < 1 || len(choice) > 3 {
			factoryError(w, badBody, "choice must be a letter")
			return
		}
	}
	if user.App != "" {
		if !phoneKinds[fields.text("kind")] {
			factoryError(w, 403, "Answer this card in Factory")
			return
		}
		fields.set("device", "App: "+user.Device)
	} else if user.Device != "" || user.Voice {
		// the Post iPhone app or a Mac's voice helper: Front desk lets it answer only cards voice may (approvals.go)
		if !user.Voice || !phoneKinds[fields.text("kind")] {
			factoryError(w, 403, "Answer this card in Factory")
			return
		}
		fields.set("device", user.DeviceKind+": "+user.Device)
	}
	var statement approvalStatement
	if raw, err := base64.RawURLEncoding.DecodeString(user.Approval); err == nil && json.Unmarshal(raw, &statement) == nil {
		fields.set("approval_statement", &statement)
	}
	path := factoryWritePath(r)
	if user.App != "" {
		path = "/approvals/" + r.PathValue("ts") + "/answer"
	}
	h.writeJSON(w, r.WithContext(context.WithValue(r.Context(), factoryApprovalKey{}, true)), path, fields)
}

func (h *factoryHandlers) cardChat(w http.ResponseWriter, r *http.Request) {
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != "application/json" && contentType != "multipart/form-data" {
		factoryError(w, 415, "Send application/json, or multipart/form-data with files")
		return
	}
	if !factoryCard(w, r) {
		return
	}
	path := factoryWritePath(r)
	if contentType == "multipart/form-data" {
		user, _ := gateUserFrom(r)
		if user.App == "" && r.Header.Get("Sec-Fetch-Site") != "same-origin" {
			factoryError(w, 403, "Files can only be sent from the dashboard itself")
			return
		}
		h.forwardUpload(w, r, path, "", false)
		return
	}
	fields := factoryBody(w, r, maxMessageJSON, false, "text")
	if fields == nil {
		factoryError(w, 422, `body must be {"text": string}`)
		return
	}
	if strings.TrimSpace(fields.text("text")) == "" {
		factoryError(w, 422, "text is required")
		return
	}
	h.writeJSON(w, r, path, fields)
}

func (h *factoryHandlers) share(w http.ResponseWriter, r *http.Request) {
	h.jsonWrite(4096, `body must be {"teammates": [one desk id]}`, "teammates")(w, r)
}

func (h *factoryHandlers) v1HandOver(w http.ResponseWriter, r *http.Request) {
	if !factoryJSONType(w, r, "Send application/json") || !factoryCard(w, r) {
		return
	}
	fields := factoryBody(w, r, 4096, true, "teammate")
	teammate := fields.text("teammate")
	if !deskID.MatchString(teammate) {
		factoryError(w, 422, `body must be {"teammate": "desk id"}`)
		return
	}
	body, err := json.Marshal(map[string][]string{"teammates": {teammate}})
	if err != nil {
		factoryError(w, 500, "Could not hand the card over")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	h.share(w, r)
}

func (h *factoryHandlers) takeBack(w http.ResponseWriter, r *http.Request) {
	h.jsonWrite(4096, `body must be {}`)(w, r)
}

func (h *factoryHandlers) cardReminders(w http.ResponseWriter, r *http.Request) {
	h.jsonWrite(maxPushBody, "Not a push device", "every")(w, r)
}

func (h *factoryHandlers) jsonWrite(limit int64, detail string, keys ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		mediaError := "Send application/json"
		if r.URL.Path == "/factory/notes/file" {
			mediaError = "body must be JSON"
		}
		if r.URL.Path == "/factory/switch" {
			if !factoryDesk(w, r) {
				return
			}
		} else if !factoryJSONType(w, r, mediaError) {
			return
		}
		if r.PathValue("ts") != "" && !factoryCard(w, r) {
			return
		}
		fields := factoryBody(w, r, limit, false, keys...)
		if fields == nil || r.URL.Path == "/factory/push/test" && fields.text("endpoint") == "" ||
			r.URL.Path == "/factory/push/subscriptions" && (fields.text("endpoint") == "" || fields.text("auth") == "" || fields.text("p256dh") == "") ||
			r.URL.Path == "/factory/notes/file" && fields.text("path") == "" {
			factoryError(w, 422, detail)
			return
		}
		h.writeJSON(w, r, factoryWritePath(r), fields)
	}
}

func (h *factoryHandlers) reconnected(w http.ResponseWriter, r *http.Request) {
	if !factoryJSONType(w, r, "Send application/json") {
		return
	}
	fields := factoryBody(w, r, 1024, false, "phase", "ms", "read", "status", "page", "kind", "hidden")
	var ms, status *int64
	var kind *string
	var hidden *bool
	if json.Unmarshal(fields["ms"], &ms) != nil || ms == nil || json.Unmarshal(fields["status"], &status) != nil || status == nil ||
		fields["kind"] != nil && (json.Unmarshal(fields["kind"], &kind) != nil || kind != nil && !slices.Contains([]string{"abort", "timeout", "network", "http"}, *kind)) ||
		fields["hidden"] != nil && json.Unmarshal(fields["hidden"], &hidden) != nil {
		factoryError(w, 422, "Not a reconnect report")
		return
	}
	if phase := fields.text("phase"); phase == "" && (fields["phase"] == nil || string(fields["phase"]) == `""` || string(fields["phase"]) == "null") {
		fields.set("phase", "ended")
	}
	delete(fields, "kind")
	if h.writeJSON(w, r, "/health/events", fields) {
		from, _ := factorySender(r)
		kindName := "unknown"
		if kind != nil {
			kindName = *kind
		}
		event := map[string]any{"event": "dashboard.front_desk_reconnect", "email": from,
			"path": cmp.Or(fields.text("page"), "/factory"), "phase": fields.text("phase"), "ms": *ms,
			"read": fields.text("read"), "status": *status, "kind": kindName}
		if hidden != nil {
			event["hidden"] = *hidden
		}
		slog.InfoContext(r.Context(), "dashboard.front_desk_reconnect", "report", event)
	}
}

func (h *factoryHandlers) alertAction(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("action") != "close" {
		factoryError(w, 404, "Not found")
		return
	}
	if !factoryDesk(w, r) {
		return
	}
	if !alertID.MatchString(r.PathValue("id")) {
		factoryError(w, 404, "Alert not found")
		return
	}
	from, _ := factorySender(r)
	h.call(w, r, factoryWriteTimeout, factoryWritePath(r), map[string]string{"by": from})
}

const invalidRef = "ref must be a JSON object string of at most 1 KB"

func validUploadRef(ref string) bool {
	var object map[string]json.RawMessage
	return len(ref) <= maxRef && utf8.ValidString(ref) && json.Unmarshal([]byte(ref), &object) == nil && object != nil
}

func (h *factoryHandlers) forwardUpload(w http.ResponseWriter, r *http.Request, path, desk string, withRef bool) {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/form-data" || params["boundary"] == "" {
		factoryError(w, 422, invalidFactoryUpload)
		return
	}
	sender, _ := factorySender(r)
	verified := factoryUpload{sender: sender, desk: desk, withRef: withRef}
	r = r.WithContext(context.WithValue(r.Context(), factoryUploadKey{}, verified))
	h.exchange(w, r, uploadTimeout, path, r.Body, mime.FormatMediaType(mediaType, params))
}

func factoryOnlyAdmin(action string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !factoryAdmin(r) {
			factoryError(w, 403, "Only Admin can "+action)
			return
		}
		next(w, r)
	}
}

func (h *factoryHandlers) accountLogin(w http.ResponseWriter, r *http.Request) {
	if !factoryJSONType(w, r, "body must be JSON") {
		return
	}
	key := "provider"
	if id := r.PathValue("id"); id != "" {
		key = "code"
		if !loginID.MatchString(id) {
			factoryError(w, 404, "No such sign-in")
			return
		}
	}
	fields := factoryBody(w, r, 8<<10, true, key)
	if fields.text(key) == "" {
		factoryError(w, 422, `body must be {"provider": <claude, codex or google>} or {"code"}`)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.writeJSON(w, r, factoryWritePath(r), fields)
}

func (h *factoryHandlers) accountLoginStatus(w http.ResponseWriter, r *http.Request) {
	if !loginID.MatchString(r.PathValue("id")) {
		factoryError(w, 404, "No such sign-in")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.call(w, r, 10*time.Second, factoryWritePath(r)+"?as="+primaryAdminLogin, nil)
}

func (h *factoryHandlers) accountChange(w http.ResponseWriter, r *http.Request) {
	if !factoryJSONType(w, r, "body must be JSON") {
		return
	}
	var fields factoryFields
	if strings.HasSuffix(r.URL.Path, "/order") {
		// automatic (Reset) puts the listed accounts back on the router's automatic order
		fields = factoryBody(w, r, 8<<10, false, "provider", "accounts", "automatic")
		var accounts []string
		var automatic bool
		if json.Unmarshal(fields["accounts"], &accounts) != nil || len(accounts) == 0 || len(accounts) > 64 ||
			slices.ContainsFunc(accounts, func(id string) bool { return !accountID.MatchString(id) }) ||
			(fields["automatic"] != nil && json.Unmarshal(fields["automatic"], &automatic) != nil) {
			factoryError(w, 422, `body must be {"provider": <claude, codex or google>, "accounts": [ids], "automatic": <true or false>}`)
			return
		}
	} else {
		fields = factoryBody(w, r, 4<<10, false, "provider", "account")
		if !accountID.MatchString(fields.text("account")) {
			factoryError(w, 422, `body must be {"provider": <claude, codex or google>, "account": id}`)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	h.writeJSON(w, r, factoryWritePath(r), fields)
}

func (h *factoryHandlers) writeJSON(w http.ResponseWriter, r *http.Request, path string, fields factoryFields) bool {
	from, _ := factorySender(r)
	fields.set("sender", from)
	timeout := factoryWriteTimeout
	switch {
	case strings.HasPrefix(path, "/account-logins"), strings.HasPrefix(path, "/ai-usage/"):
		timeout = 40 * time.Second
	}
	return h.call(w, r, timeout, path, fields)
}
