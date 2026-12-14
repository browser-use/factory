package frontdesk

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const v1TestChat = "12345678-1234-1234-1234-123456789abc"

func TestV1OpenAPI(t *testing.T) {
	file, err := os.Open("client-api-v1.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	want := map[string]bool{"POST /v1/signin/begin": true, "POST /v1/signin/finish": true,
		"POST /v1/passkey/begin": true, "POST /v1/passkey/finish": true}
	for _, route := range v1Routes {
		key := route.method + " /v1/" + route.pattern
		if want[key] {
			t.Fatalf("duplicate route: %s", key)
		}
		want[key] = true
	}
	got := map[string]bool{}
	scanner := bufio.NewScanner(file)
	var path string
	for scanner.Scan() {
		line := scanner.Text()
		if line == "components:" {
			break
		}
		if strings.HasPrefix(line, "  /") {
			path = strings.TrimSuffix(strings.TrimSpace(line), ":")
		}
		if path == "" || !strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "     ") {
			continue
		}
		switch method := strings.TrimSuffix(strings.TrimSpace(line), ":"); method {
		case "get", "put", "post", "delete", "options", "head", "patch", "trace":
			key := strings.ToUpper(method) + " " + path
			if got[key] {
				t.Fatalf("duplicate documented route: %s", key)
			}
			got[key] = true
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got, want) {
		t.Fatalf("documented routes %v; want %v", got, want)
	}
}

func v1Request(t *testing.T, key ed25519.PrivateKey, method, path, body string, claims gateClaims) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	target, err := canonicalTarget(req.URL.Path, req.URL.RawQuery)
	if err != nil {
		t.Fatal(err)
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	hash := sha256.Sum256([]byte(body))
	if claims.Email == "" {
		claims.Email = factoryAdminUser.Email
	}
	if claims.SID == "" {
		claims.SID = strings.Repeat("ab", 16)
	}
	claims.Method, claims.Path, claims.Body = method, target, hex.EncodeToString(hash[:])
	claims.Issued, claims.Nonce, claims.Env = time.Now().Unix(), base64.RawURLEncoding.EncodeToString(nonce[:]), "production"
	payload := "v1." + base64.RawURLEncoding.EncodeToString([]byte(statementJSON(t, claims)))
	req.Header.Set("X-Factory-Gate", payload+"."+base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(payload))))
	return req
}

func v1Gate(t *testing.T, s *server) ed25519.PrivateKey {
	t.Helper()
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.gateVerifier = &gateVerifier{keys: map[string]ed25519.PublicKey{"production": public}, now: time.Now, nonces: make(map[[16]byte]int64)}
	return key
}

func TestRemovedDevicePairingRoute(t *testing.T) {
	s := newServer(config{})
	key := v1Gate(t, s)
	response := httptest.NewRecorder()
	s.handler().ServeHTTP(response, v1Request(t, key, http.MethodPost, "/factory/device-pairings", `{}`, gateClaims{}))
	if response.Code != http.StatusNotFound && response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("removed route: %d %s", response.Code, response.Body)
	}
}

func TestLegacyDevicePairingCard(t *testing.T) {
	st := testStore(t)
	dir := t.TempDir()
	const id = "4.3"
	const task = "mac-helper-pairing"
	post := `{"ts":"4.3","task":"` + task + `","feature":"device-pair/old","needs":true,"decides":"taste","passkey":true,"title":"Pair an app","note":"Pair this app","at":1793840000,"choices":[["1","Approve only if your app shows this code"]]}`
	if err := st.recordCard(t.Context(), id, cardWrite{Action: "posted", Task: task, Kind: "approval", Post: post}, time.Now()); err != nil {
		t.Fatal(err)
	}
	s := newServer(config{store: st, approvalsDir: dir, answers: &answers{dir: dir, st: st}})
	key := v1Gate(t, s)
	h := s.handler()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		h.ServeHTTP(response, v1Request(t, key, method, path, body, gateClaims{}))
		return response
	}
	if listed := call(http.MethodGet, "/factory/approvals", ""); listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), `"id":"`+id+`"`) {
		t.Fatalf("legacy card listing: %d %s", listed.Code, listed.Body)
	}
}

func TestV1Access(t *testing.T) {
	s := newServer(config{})
	key := v1Gate(t, s)
	call := func(method, path string, claims gateClaims, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		s.gate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, _ := gateUserFrom(r)
			if user.App != claims.App || user.Device != claims.Name || !user.Key {
				t.Errorf("wrong verified user: %+v", user)
			}
			w.WriteHeader(200)
		})).ServeHTTP(w, v1Request(t, key, method, path, "", claims))
		if w.Code != want {
			t.Errorf("%s %s (%+v): %d %s, want %d", method, path, claims, w.Code, w.Body, want)
		}
	}
	for _, route := range v1Routes {
		path := factoryV1 + strings.NewReplacer("{id}", "1.2", "{n}", "0", "{chat}", v1TestChat).Replace(route.pattern)
		for _, claims := range []gateClaims{{}, {Device: true}, {Device: true, Phone: true}, {Device: true, App: "admin"}} {
			want := 403
			if claims.Phone && (route.pattern == "push/devices" || route.pattern == "push/devices/remove") {
				want = 200 // a phone key's only v1 use (phonePush)
			}
			call(route.method, path, claims, want)
		}
		for _, app := range []string{"read", "act"} {
			want := 200
			if route.method == "POST" && app == "read" {
				want = 403
			}
			call(route.method, path, gateClaims{Device: true, App: app, Name: "Client"}, want)
		}
		if route.method == "GET" {
			app := gateClaims{Device: true, App: "read"}
			call("HEAD", path, app, 405)
			call("GET", path+"/unknown/extra", app, 404)
			call("GET", path+"?unknown=1", app, 400)
		}
	}
	app := gateClaims{Device: true, App: "act"}
	for _, tc := range []struct{ method, path string }{
		{"GET", "approvals"}, {"GET", "conversation"}, {"POST", "messages"},
		{"POST", "voice/session"}, {"GET", "live/stream"}, {"GET", "helper/latest"},
	} {
		call(tc.method, factoryPrefix+tc.path, app, 403)
	}
	for _, invalid := range []gateClaims{
		{App: "read"}, {Device: true, App: "read", Phone: true}, {Device: true, App: "read", Voice: true},
		{Device: true, App: "read", Talk: true}, {Device: true, App: "read", Approval: "proof"},
	} {
		call("GET", factoryV1+"cards", invalid, 403)
	}
	call("POST", factoryV1+"cards/1.2/answer", gateClaims{Device: true, App: "read", Approval: "proof"}, 403)
	call("POST", factoryV1+"messages", gateClaims{Device: true, App: "act", Approval: "proof"}, 403)
	call("GET", factoryV1+"messages?desk=other&task=thread&offset=1&page_size=2", app, 200)
	call("GET", factoryV1+"messages?view=all&live=1", app, 200)
	call("POST", factoryV1+"messages?desk=other&task=thread", app, 200)
	for _, route := range []struct{ method, path string }{
		{"POST", "messages"}, {"GET", "side-chats/" + v1TestChat},
		{"GET", "side-chats/" + v1TestChat + "/stream"}, {"POST", "side-chats/" + v1TestChat},
	} {
		call(route.method, factoryV1+route.path+"?desk=one&desk=two", app, 400)
		call(route.method, factoryV1+route.path+"?desk=other", app, 200)
		call(route.method, factoryV1+route.path+"?as=other", app, 400)
	}
	call("POST", factoryV1+"messages?task=one&task=two", app, 400)
	call("POST", factoryV1+"messages?spoken=1&shown=abcdef12&shown_ms=12000", app, 200)
	for _, key := range []string{"spoken", "shown", "shown_ms"} {
		call("POST", factoryV1+"messages?"+key+"=1&"+key+"=2", app, 400)
		call("GET", factoryV1+"messages?"+key+"=1", app, 400)
	}
	for _, route := range v1Routes {
		if strings.HasPrefix(route.pattern, "voice/") {
			call(route.method, factoryV1+route.pattern+"?desk=other", app, 400)
		}
	}
	call("GET", factoryV1+"artifacts?tab=pdfs&q=report&offset=2&limit=3", app, 200)
	for path, keys := range map[string][]string{
		"messages":  {"desk", "task", "offset", "page_size", "view", "live"},
		"artifacts": {"tab", "q", "offset", "limit"},
	} {
		for _, key := range keys {
			call("GET", factoryV1+path+"?"+key+"=1&"+key+"=2", app, 400)
		}
	}
	for _, tc := range []struct{ method, path string }{
		{"GET", "messages?live=0"}, {"GET", "messages?view=all&task=thread"}, {"GET", "messages?view=other"},
		{"GET", "messages?as=other"}, {"GET", "tasks/1.2?id=other"},
		{"GET", "cards?waiting=0"}, {"GET", "cards?all=1"}, {"GET", "cards?"}, {"GET", "events?desk=other"},
		{"GET", "media/msg/0?offset=1"}, {"POST", "messages?chat_only=1"}, {"POST", "cards/1.2/answer?offset=1"},
		{"POST", "messages?offset=1"}, {"POST", "cards/1.2/chat?desk=other"}, {"POST", "settings/voice?desk=other"},
	} {
		call(tc.method, factoryV1+tc.path, app, 400)
	}
	call("HEAD", factoryV1+"cards", app, 405)
	call("POST", factoryV1+"events", app, 405)
	call("GET", factoryV1+"unknown", app, 404)
	call("GET", factoryV1+"settings", app, 404)
	call("GET", factoryV1+"tasks/1%2F2", app, 404)
	call("GET", factoryV1+"cards/1%2F2/page", app, 404)
	call("GET", factoryV1+"media/file%2F0", app, 404)
	call("GET", factoryV1+"side-chats/one%2Ftwo", app, 404)
}

func TestV1DataRewrites(t *testing.T) {
	for _, route := range []struct{ method, v1, legacy, query, body string }{
		{"GET", "tasks", "/live/tasks", "as=admin", ""},
		{"GET", "tasks/task+1", "/live/tasks", "as=admin&id=task%2B1", ""},
		{"GET", "desks", "/desks", "as=admin", ""},
		{"GET", "cards", "/approvals", "as=admin&waiting=1", ""},
		{"GET", "cards/history", "/approvals/all", "as=admin", ""},
		{"GET", "cards/1.2/chat", "/approvals/1.2/chat", "as=admin", ""},
		{"GET", "side-chats/" + v1TestChat + "?desk=other", "/side-chat/" + v1TestChat, "as=admin&desk=other", ""},
		{"GET", "messages?desk=other&task=thread&offset=2&page_size=3", "/conversation", "as=admin&desk=other&offset=2&page_size=3&task=thread", ""},
		{"GET", "notifications", "/notifications", "as=admin", ""},
		{"GET", "artifacts?tab=pdfs&offset=2&limit=3&q=a%2Bb", "/artifacts", "as=admin&limit=3&offset=2&q=a%2Bb&tab=pdfs", ""},
		{"GET", "artifacts/file", "/artifacts/file", "as=admin", ""},
		{"GET", "settings/card-reminders", "/settings/card-reminders", "as=admin", ""},
		{"GET", "media/file/0", "/chat-media/file/0", "as=admin", ""},
		{"GET", "media/file/0/preview", "/chat-media/file/0/preview", "as=admin", ""},
		{"POST", "messages", "/messages", "", `{"sender":"admin","text":"hello"}`},
		{"POST", "messages?desk=other&task=thread", "/messages", "task=thread", `{"desk":"other","sender":"admin","text":"hello"}`},
		{"POST", "messages?spoken=1&shown=abcdef12&shown_ms=12000", "/messages", "shown=abcdef12&shown_ms=12000&spoken=1", `{"sender":"admin","text":"hello"}`},
		{"POST", "messages?spoken=1&shown=invalid&shown_ms=12000", "/messages", "spoken=1", `{"sender":"admin","text":"hello"}`},
		{"POST", "messages?spoken=1&shown=abcdef12&shown_ms=-1", "/messages", "shown=abcdef12&spoken=1", `{"sender":"admin","text":"hello"}`},
		{"POST", "messages?shown=abcdef12&shown_ms=12000", "/messages", "", `{"sender":"admin","text":"hello"}`},
	} {
		t.Run(route.v1, func(t *testing.T) {
			service := http.NewServeMux()
			service.HandleFunc(route.method+" "+route.legacy, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || r.URL.RawQuery != route.query || string(body) != route.body {
					t.Errorf("rewrite: %s %q (%v)", r.URL, body, err)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{}`)
			})
			requestBody := ""
			if route.method == "POST" {
				requestBody = `{"text":"hello"}`
			}
			user := gateUser{Email: factoryAdminUser.Email, App: "read", Key: true}
			if route.method == "POST" {
				user.App = "act"
			}
			w := factoryTestCall(newServer(config{}).factoryRoutes(service), route.method, "/v1/"+route.v1, requestBody, user)
			if w.Code != 200 || w.Body.String() != `{}` {
				t.Fatalf("response: %d %s", w.Code, w.Body)
			}
		})
	}
	user := gateUser{Email: "alice@staff.example.com", App: "read", Key: true}
	files := http.NewServeMux()
	files.HandleFunc("GET /files/{id}/{n}", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("as") != "alice@staff.example.com" || r.PathValue("id") != "msg_1" || r.PathValue("n") != "2" {
			t.Errorf("wrong file read: %s", r.URL)
		}
		if r.Header.Get("Range") != "bytes=0-2" {
			t.Errorf("range not forwarded: %q", r.Header.Get("Range"))
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Range", "bytes 0-2/8")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, "own")
	})
	request := factoryTestRequest("GET", "/v1/files/msg_1/2", "", user)
	request.Header.Set("Range", "bytes=0-2")
	w := httptest.NewRecorder()
	newServer(config{}).factoryRoutes(files).ServeHTTP(w, request)
	if w.Code != http.StatusPartialContent || w.Body.String() != "own" {
		t.Errorf("test app own file range: %d %s", w.Code, w.Body)
	}
	for _, suffix := range []string{"", "/preview"} {
		service := http.NewServeMux()
		service.HandleFunc("GET /chat-media/{id}/{n}"+suffix, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("as") != "alice@staff.example.com" {
				t.Errorf("wrong viewer: %s", r.URL)
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = io.WriteString(w, "file")
		})
		w := factoryTestCall(newServer(config{}).factoryRoutes(service), "GET", "/v1/media/file/0"+suffix, "", user)
		if w.Code != 200 || w.Body.String() != "file" {
			t.Errorf("test app media %s: %d %s", suffix, w.Code, w.Body)
		}
	}
}

func TestV1ReadVisibility(t *testing.T) {
	st := testStore(t)
	s := newServer(config{store: st, login: primaryAdminLogin, alertsPath: filepath.Join(t.TempDir(), "layout.db")})
	s.desks.records = []deskRecord{{ID: "lena.w", Email: lena}, {ID: "moe", Email: moe}}
	for task, asker := range map[string]string{"own-task": "lena.w", "other-task": "moe"} {
		if err := st.update(t.Context(), task, newTask(task), nil, ""); err != nil {
			t.Fatal(err)
		}
		if err := st.setAsker(t.Context(), task, asker); err != nil {
			t.Fatal(err)
		}
		if err := st.addMessage(t.Context(), asker, InboxLine{ID: task, Task: task, Text: task}); err != nil {
			t.Fatal(err)
		}
	}
	key := v1Gate(t, s)
	handler := s.handler()
	for _, test := range []struct {
		path, contains, excludes string
		status                   int
	}{
		{"desks", `"id":"lena.w"`, `"id":"moe"`, 200},
		{"tasks", `"id":"own-task"`, `"id":"other-task"`, 200},
		{"tasks/own-task", `"id":"own-task"`, "", 200},
		{"tasks/other-task", `"tasks":[]`, "other-task", 200},
		{"messages?desk=moe", "", "other-task", 403},
		{"messages?task=own-task", "own-task", "other-task", 200},
		{"messages?task=other-task", `"total":0`, "other-task", 200},
		{"settings/voice", `"chat_context":`, "", 200},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, v1Request(t, key, "GET", factoryV1+test.path, "", gateClaims{Device: true, App: "read", Email: lena}))
		body := w.Body.String()
		if w.Code != test.status || !strings.Contains(body, test.contains) || test.excludes != "" && strings.Contains(body, test.excludes) {
			t.Errorf("%s: %d %s", test.path, w.Code, body)
		}
	}
}

func TestV1MessagesWholeLiveConversation(t *testing.T) {
	st := testStore(t)
	projects, sessions := t.TempDir(), t.TempDir()
	s := newServer(config{store: st, login: primaryAdminLogin, projectsDir: projects, sessionsDir: sessions})
	key, handler := v1Gate(t, s), s.handler()
	status := `{"pid":` + strconv.Itoa(os.Getpid()) + `,"name":"` + frontDesk + `","status":"busy"}`
	if err := os.WriteFile(filepath.Join(sessions, "1.json"), []byte(status), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(projects, "project", "chat.jsonl")
	if err := st.update(t.Context(), "investigation", newTask("Investigate"), nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.setAsker(t.Context(), "investigation", primaryAdminLogin); err != nil {
		t.Fatal(err)
	}
	at, _ := time.Parse(time.RFC3339Nano, ts(0))
	question := InboxLine{ID: "question", At: at, Sender: primaryAdminLogin, Text: "[quiet] Please check", Task: "investigation"}
	if err := st.addMessage(t.Context(), primaryAdminLogin, question); err != nil {
		t.Fatal(err)
	}
	start := pageLine(t, question.ID, 0, question.Sender, question.Text)
	marker := `{"type":"agent-name","agentName":"Front desk"}`
	writeLines(t, path, marker, start, toolCall(t, "working", 2, "Read"))
	read := func(query string) Conversation {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, v1Request(t, key, "GET", factoryV1+"messages?"+query, "", gateClaims{Device: true, App: "read"}))
		var page Conversation
		if err := json.Unmarshal(w.Body.Bytes(), &page); w.Code != 200 || err != nil {
			t.Fatalf("%s: %d %s (%v)", query, w.Code, w.Body, err)
		}
		return page
	}
	const newest = "view=all&live=1&page_size=1"
	if page := read(newest); len(page.Items) != 1 || !page.Items[0].Running || page.Items[0].Text != "" || page.Next == nil || *page.Next != 1 {
		t.Fatalf("running turn and older cursor: %+v", page)
	}
	if page := read(newest + "&offset=1"); len(page.Items) != 1 || page.Items[0].Text != "[quiet] Please check" || page.Items[0].Quiet || page.Next != nil {
		t.Fatalf("older page keeps the person's literal words: %+v", page)
	}
	writeLines(t, path, marker, start, ended(t, "answer", 3, "[task: investigation]\n[notify] Reproduced. [quiet] is a tag."))
	if page := read(newest); len(page.Items) != 1 || page.Items[0].ID != "answer" || page.Items[0].Task != "investigation" || page.Items[0].Text != "Reproduced. [quiet] is a tag." || page.Items[0].Running || page.Items[0].Quiet {
		t.Fatalf("finished threaded reply on the same feed: %+v", page)
	}
	if page := read("page_size=1"); len(page.Items) != 1 || page.Items[0].ID == "answer" {
		t.Fatalf("thread summary should not substitute for the whole conversation: %+v", page)
	}
	if _, err := st.addSay(t.Context(), primaryAdminLogin, "[task: investigation]\r\n[quiet] [notify] No change.", time.Now()); err != nil {
		t.Fatal(err)
	}
	if page := read(newest); len(page.Items) != 1 || page.Items[0].Text != "No change." || !page.Items[0].Quiet || !page.Items[0].Said || page.Items[0].Auto {
		t.Fatalf("said reply with control tags: %+v", page)
	}
}

func TestV1CardPage(t *testing.T) {
	st := testStore(t)
	st.blobs = dirBlobs(t.TempDir())
	s := newServer(config{store: st, login: primaryAdminLogin, answers: &answers{st: st}, docsDir: "../.."})
	s.desks.records = []deskRecord{{ID: "another"}}
	ctx, now := t.Context(), time.Now()
	for _, task := range []string{"own", "other"} {
		st.update(ctx, task, newTask(task), nil, "")
	}
	addImage := func(task, media, body string) string {
		t.Helper()
		id, err := st.addImage(ctx, task, "Attachment", "", "approval", media, now, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	const postedPage = "<!doctype html><main>Posted page</main>"
	const inlinePage = "<!doctype html><main><h1>Inline page</h1></main>"
	text := addImage("own", "text/plain", "Not a page")
	first := addImage("own", "text/html", postedPage)
	second := addImage("own", "text/html", "<main>Second page</main>")
	other := addImage("other", "text/html", "<main>Another viewer's page</main>")
	for index, post := range []postLine{
		{TS: "1.1", Task: "own", Desk: primaryAdminLogin, Explainer: true, Images: []string{text, first, second}},
		{TS: "1.2", Task: "own", Desk: primaryAdminLogin, Todo: true, Title: "Inline page", Page: inlinePage, Images: []string{second}},
		{TS: "1.3", Task: "own", Desk: primaryAdminLogin},
		{TS: "1.4", Task: "other", Desk: "another", Explainer: true, Images: []string{other}},
		{TS: "1.5", Task: "own", Desk: primaryAdminLogin, Images: []string{text}},
		{TS: "1.6", Task: "other", Desk: "alice", Explainer: true, Images: []string{other}},
		{TS: "1.7", Task: "other", Desk: "another", Todo: true, Title: "Other desk inline page", Page: inlinePage},
	} {
		post.At = float64(now.Unix() - int64(index))
		raw, err := json.Marshal(post)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.writeCard(ctx, post.TS, cardWrite{Action: "posted", Task: post.Task, Kind: "approval", Post: string(raw)}, now); err != nil {
			t.Fatal(err)
		}
	}
	key, handler := v1Gate(t, s), s.handler()
	for _, tc := range []struct {
		name, id, body string
		status         int
	}{
		{"posted", "1.1", postedPage, http.StatusOK},
		{"inline", "1.2", inlinePage, http.StatusOK},
		{"no page", "1.3", "", http.StatusNotFound},
		{"another viewer", "1.4", "", http.StatusNotFound},
		{"HTML not on card", "1.5", "", http.StatusNotFound},
		{"inline page of a card not waiting on the viewer", "1.7", "", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, v1Request(t, key, "GET", factoryV1+"cards/"+tc.id+"/page", "", gateClaims{Device: true, App: "read"}))
			if w.Code != tc.status {
				t.Fatalf("status = %d; want %d", w.Code, tc.status)
			}
			if tc.status != http.StatusOK {
				return
			}
			if got := w.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Errorf("Content-Type = %q", got)
			}
			if !strings.Contains(w.Body.String(), tc.body) || tc.name == "posted" && w.Body.String() != tc.body {
				t.Errorf("page does not match %q", tc.body)
			}
			if w.Header().Get("Content-Disposition") != "attachment" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Content-Security-Policy") != filePolicy {
				t.Errorf("page is missing safety headers: %v", w.Header())
			}
		})
	}
}

func v1TestUpload(t *testing.T) (string, string) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("text", "with files"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one.pdf", "two.pdf"} {
		part, err := form.CreateFormFile("files", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(part, "%PDF-1.4 example"); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	return body.String(), form.FormDataContentType()
}

func TestV1Writes(t *testing.T) {
	st := testStore(t)
	dir := t.TempDir()
	posts := `{"ts":"4.1","feature":"app-ordinary","needs":true,"decides":"taste","note":"approve","at":1793840000}
{"ts":"4.2","feature":"app-passkey","needs":true,"decides":"taste","passkey":true,"note":"key","at":1793840000}
{"ts":"4.4","feature":"app-step-up","needs":true,"decides":"taste","step_up":"step","note":"tap","at":1793840000}
{"ts":"4.5","feature":"app-choices","needs":true,"decides":"taste","note":"choose","at":1793840000,"choices":[["1","rows"],["2","cards"]]}
{"ts":"4.6","feature":"app-change","needs":true,"decides":"taste","note":"change","at":1793840000}
{"ts":"4.7","feature":"app-chat","needs":true,"decides":"taste","note":"chat","at":1793840000}
`
	if err := os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(posts), 0o600); err != nil {
		t.Fatal(err)
	}
	syncCardFiles(t, st, dir)
	s := newServer(config{store: st, approvalsDir: dir, answers: &answers{dir: dir, st: st},
		filesDir: filepath.Join(dir, "files"), blobs: dirBlobs(filepath.Join(dir, "blobs")),
		alertsPath: filepath.Join(dir, "layout.db"), projectsDir: t.TempDir()})
	key := v1Gate(t, s)
	h := s.handler()
	call := func(path, body, ctype string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r := v1Request(t, key, "POST", factoryV1+path, body, gateClaims{Device: true, App: "act", Name: "Pocket"})
		r.Header.Set("Content-Type", ctype)
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s (%s): %d %s; want %d", path, ctype, w.Code, w.Body, want)
		}
		return w
	}
	for _, body := range []string{`{}`, `[]`, `{"text":true}`, `{"text":null}`, `{"text":" "}`, `{"text":"\u0000"}`, `{"text":"x","text":"y"}`, `{"text":"hello","ref":"file"}`, `{"text":"hello","sender":"other"}`, `{"text":"hello","spoken":true}`} {
		call("messages", body, "application/json", 400)
	}
	call("messages", `{"text":"hello"}`, "multipart/form-data; boundary=file", 422)
	call("messages?desk=Invalid", `{"text":"hello"}`, "application/json", 422)
	call("messages?task=Invalid", `{"text":"hello"}`, "application/json", 422)
	call("messages", `{"text":"hello"}`, "application/json", 202)
	if err := st.update(t.Context(), "app-thread", newTask("App thread"), nil, ""); err != nil {
		t.Fatal(err)
	}
	upload, contentType := v1TestUpload(t)
	call("messages?desk="+primaryAdminLogin+"&task=app-thread", upload, contentType, 202)
	foundMessage, foundUpload := false, false
	for _, message := range st.inbox(t.Context(), primaryAdminLogin) {
		if message.Text == "hello" && message.Sender == primaryAdminLogin && !message.Spoken {
			foundMessage = true
		}
		if message.Text == "with files" && message.Sender == primaryAdminLogin && message.Task == "app-thread" && len(message.Files) == 2 &&
			message.Files[0].Name == "one.pdf" && message.Files[1].Name == "two.pdf" {
			foundUpload = true
		}
	}
	if !foundMessage || !foundUpload {
		t.Fatalf("messages on the owner's desk: JSON=%t multipart=%t", foundMessage, foundUpload)
	}
	for _, query := range []string{"offset=-1", "page_size=0", "page_size=bad"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, v1Request(t, key, "GET", factoryV1+"messages?"+query, "", gateClaims{Device: true, App: "read"}))
		if w.Code != 400 {
			t.Errorf("bad pagination %s: %d %s", query, w.Code, w.Body)
		}
	}
	for _, id := range []string{"4.2", "4.4"} {
		w := call("cards/"+id+"/answer", `{"kind":"approve"}`, "application/json", 403)
		if !strings.Contains(w.Body.String(), "Answer this card in Factory") {
			t.Error(w.Body)
		}
	}
	for _, kind := range []string{"backlog", "done", "cancelled"} {
		call("cards/4.1/answer", `{"kind":"`+kind+`"}`, "application/json", 403)
	}
	call("cards/4.1/answer", `{"kind":"approve","device":"spoof"}`, "application/json", 400)
	call("cards/4.1/answer", `{}`, "application/json", 400)
	call("cards/4.1/answer", `{"kind":7}`, "application/json", 400)
	call("cards/4.5/answer", `{"kind":"choose","choice":"bad choice"}`, "application/json", 400)
	call("cards/4.6/answer", `{"kind":"changes","text":"\u0000"}`, "application/json", 400)
	call("cards/4.1/answer", `{"kind":"approve","version":"none"}`, "application/json", 400)
	call("cards/4.1/answer", `{"kind":"approve"}`, "text/plain", 400)
	call("cards/4.9/answer", `{"kind":"approve"}`, "application/json", 404)
	call("cards/4.1/answer", `{"kind":"approve"}`, "application/json", 200)
	call("cards/4.5/answer", `{"kind":"choose","choice":"2"}`, "application/json", 200)
	call("cards/4.6/answer", `{"kind":"changes","text":"less"}`, "application/json", 200)
	raw, err := st.records(t.Context(), "ledger")
	if err != nil || len(raw) != 2 {
		t.Fatalf("ledger: %s (%v)", raw, err)
	}
	for _, line := range raw {
		if !strings.Contains(string(line), `"device":{"device":"App: Pocket"}`) || !strings.Contains(string(line), `"sender":"admin"`) {
			t.Errorf("wrong attribution: %s", line)
		}
	}
	call("cards/4.7/chat", `{"text":"beside the card"}`, "application/json", 200)
	call("cards/4.7/chat", upload, contentType, 200)
	call("side-chats/"+v1TestChat, upload, contentType, 409)
	call("side-chats/not-a-uuid", upload, contentType, 422)
	call("cards/4.9/take-back", `{}`, "application/json", 404)
	call("cards/4.9/hand-over", `{"teammate":"other"}`, "application/json", 404)
	call("settings/voice", `{"chat_context":true}`, "application/json", 409)
	call("settings/card-reminders", `{"every":"never"}`, "application/json", 200)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, v1Request(t, key, "POST", factoryV1+"cards/4.7/hand-over", `{"teammate":"other"}`, gateClaims{Device: true, App: "act", Email: lena}))
	if w.Code != 403 || !strings.Contains(w.Body.String(), "only an admin can hand over a card") {
		t.Fatalf("non-admin hand-over: %d %s", w.Code, w.Body)
	}
}

func TestV1PasskeyApproval(t *testing.T) {
	s, statement := statementFixture(t, nil)
	key := v1Gate(t, s)
	h := s.handler()
	listed := httptest.NewRecorder()
	h.ServeHTTP(listed, v1Request(t, key, "GET", factoryV1+"cards", "", gateClaims{Device: true, App: "read"}))
	var cards struct{ Approvals []Approval }
	if err := json.Unmarshal(listed.Body.Bytes(), &cards); err != nil || listed.Code != 200 || len(cards.Approvals) != 1 ||
		cards.Approvals[0].ID != statement.Card || !cards.Approvals[0].Passkey {
		t.Fatalf("passkey card not listed: %d %s (%v)", listed.Code, listed.Body, err)
	}
	answer := httptest.NewRecorder()
	h.ServeHTTP(answer, v1Request(t, key, "POST", factoryV1+"cards/"+statement.Card+"/answer", `{"kind":"approve"}`, gateClaims{
		Device: true, App: "act", Name: "Pocket", Approval: base64.RawURLEncoding.EncodeToString([]byte(statementJSON(t, statement))),
	}))
	if answer.Code != 200 {
		t.Fatalf("passkey answer: %d %s", answer.Code, answer.Body)
	}
	ledger := s.cfg.store.ledgerLines(t.Context())
	if len(ledger) != 1 || ledger[0].ApprovalStatement == nil || ledger[0].ApprovalStatement.Sig != statement.Sig {
		t.Fatalf("signed approval not recorded: %+v", ledger)
	}
}

type v1EventWriter struct {
	*httptest.ResponseRecorder
	events chan string
}

func (w v1EventWriter) Flush() {
	w.events <- w.Body.String()
	w.Body.Reset()
}

func TestV1Voice(t *testing.T) {
	previous := voiceHTTP
	voiceHTTP = &http.Client{Transport: voiceTokenTransport{}}
	t.Cleanup(func() { voiceHTTP = previous })
	st, answers, postAnswer, said := voiceCardsFixture(t)
	dir := t.TempDir()
	s := newServer(config{store: st, answers: answers, login: primaryAdminLogin, alertsPath: filepath.Join(dir, "tasks.db"), filesDir: dir})
	key := v1Gate(t, s)
	handler := s.handler()
	request := func(method, path, access, body string, status int, contains string) {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, v1Request(t, key, method, factoryV1+path, body, gateClaims{Device: true, App: access}))
		if w.Code != status || !strings.Contains(w.Body.String(), contains) {
			t.Fatalf("%s %s (%s): %d %s, want %d containing %q", method, path, access, w.Code, w.Body, status, contains)
		}
	}
	const start = `{"engine":"gemini-live","call":"call-test"}`
	for _, path := range []string{"voice/call", "voice/session", "voice/turn", "voice/end", "voice/pending/arm", "voice/pending/cancel"} {
		request("POST", path, "read", `{}`, 403, "")
	}
	request("POST", "voice/pending/confirm", "act", `{}`, 404, "")
	request("GET", "voice/catchup", "read", "", 200, `"due":false`)
	request("POST", "voice/session", "act", "", 502, voiceUnavailable)
	request("POST", "voice/call", "act", start, 200, `"token":"auth_tokens/abc123"`)
	request("POST", "voice/turn", "act", `{"call":"call-test","engine":"gemini-live","turn":1,"now":10,"page":{"speech_end":9}}`, 204, "")
	request("POST", "voice/end", "act", `{"call":"call-test","reason":"user"}`, 204, "")

	said("msg_ask", "go with option two on the layout")
	if w := postAnswer("3.1", `{"kind":"choose","choice":"2","message":"msg_ask"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	request("GET", "voice/pending", "read", "", 200, `"spoken":false`)
	id := shownID(answers)
	request("POST", "voice/pending/arm", "act", `{"id":"`+id+`"}`, 204, "")
	request("GET", "voice/pending", "read", "", 200, `"armed":true`)
	request("POST", "messages?spoken=1&shown="+id+"&shown_ms=12000", "act", `{"text":"confirm"}`, 202, `"id"`)
	if cardClosed(t, answers, "3.1") {
		t.Fatal("spoken app message answered the card")
	}
	request("POST", "voice/pending/cancel", "act", `{}`, 204, "")
	request("GET", "voice/pending", "read", "", 200, `"pending":null`)
}

func TestV1Events(t *testing.T) {
	st := testStore(t)
	s := newServer(config{store: st, login: primaryAdminLogin})
	s.desks.records = []deskRecord{{ID: "another"}}
	own := cardWrite{Action: "posted", Task: "own", Kind: "approval", Post: `{"ts":"1.1","task":"own","desk":"admin","title":"Original"}`}
	if err := st.writeCard(t.Context(), "1.1", own, time.Time{}); err != nil {
		t.Fatal(err)
	}
	key := v1Gate(t, s)
	previous := heartbeat
	heartbeat = 40 * time.Millisecond
	t.Cleanup(func() { heartbeat = previous })
	req := v1Request(t, key, "GET", factoryV1+"events", "", gateClaims{Device: true, App: "read"})
	events := make(chan string, 100)
	w := v1EventWriter{httptest.NewRecorder(), events}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	go func() {
		defer close(done)
		defer close(events)
		s.handler().ServeHTTP(w, req.WithContext(ctx))
	}()
	wait := func(want string) {
		t.Helper()
		timeout := time.After(3 * time.Second)
		for {
			select {
			case event := <-events:
				if event == want {
					return
				}
				if event != heartbeatEvent {
					t.Fatalf("unexpected event %q before %q", event, want)
				}
			case <-timeout:
				t.Fatalf("missing event %q", want)
			}
		}
	}
	wait(heartbeatEvent)
	if w.Code != 200 || w.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %d %v", w.Code, w.Header())
	}
	other := cardWrite{Action: "posted", Task: "other", Kind: "approval", Post: `{"ts":"2.2","task":"other","desk":"another"}`}
	if err := st.writeCard(t.Context(), "2.2", other, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := st.addMessage(t.Context(), "another", InboxLine{ID: "other", Text: "not yours"}); err != nil {
		t.Fatal(err)
	}
	quiet := time.After(3 * chatWatchGap)
quietDesk:
	for {
		select {
		case event := <-events:
			if event != heartbeatEvent {
				t.Fatalf("other desk produced %q", event)
			}
		case <-quiet:
			break quietDesk
		}
	}
	if err := st.update(t.Context(), "own-task", newTask("Visible task"), nil, ""); err != nil {
		t.Fatal(err)
	}
	wait("event: tasks\ndata: {}\n\n")
	if err := st.writeCard(t.Context(), "1.1", cardWrite{Action: "answered", Answer: "approved"}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	wait("event: cards\ndata: {}\n\n")
	if err := st.addMessage(t.Context(), primaryAdminLogin, InboxLine{ID: "own", Text: "yours"}); err != nil {
		t.Fatal(err)
	}
	wait("event: messages\ndata: {}\n\n")
}

func TestV1StreamsMaxAge(t *testing.T) {
	previous := v1StreamMaxAge
	v1StreamMaxAge = 100 * time.Millisecond
	t.Cleanup(func() { v1StreamMaxAge = previous })
	s := newServer(config{store: testStore(t), login: primaryAdminLogin})
	if _, err := s.sides.begin(sideForkID(primaryAdminLogin, v1TestChat), time.Now()); err != nil {
		t.Fatal(err)
	}
	key := v1Gate(t, s)
	for _, stream := range []struct{ path, prefix string }{
		{"events", heartbeatEvent}, {"side-chats/" + v1TestChat + "/stream?desk=" + primaryAdminLogin, heartbeatEvent + "event: reply\ndata: {"},
	} {
		t.Run(stream.path, func(t *testing.T) {
			req := v1Request(t, key, "GET", factoryV1+stream.path, "", gateClaims{Device: true, App: "read"})
			w := httptest.NewRecorder()
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			t.Cleanup(func() { cancel(); <-done })
			go func() {
				defer close(done)
				s.handler().ServeHTTP(w, req.WithContext(ctx))
			}()
			select {
			case <-done:
				if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/event-stream" || !strings.HasPrefix(w.Body.String(), stream.prefix) {
					t.Fatalf("stream: %d %q", w.Code, w.Body.String())
				}
			case <-time.After(v1StreamMaxAge + time.Second):
				t.Fatal("stream did not end at the v1 max age")
			}
		})
	}
}
