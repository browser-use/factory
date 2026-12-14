package frontdesk

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestVoiceDeviceFilesFollowItsConversation checks that a voice device sees only links from its own desk.
func TestVoiceDeviceFilesFollowItsConversation(t *testing.T) {
	env := deskFixture(t)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	env.srv.cfg.gateVerifier = &gateVerifier{keys: map[string]ed25519.PublicKey{"production": public}, now: time.Now, nonces: make(map[[16]byte]int64)}
	env.cfg.store.blobs = env.cfg.blobs // as main.go sets it
	env.cfg.store.update(t.Context(), "t1", func(t *Task) { t.Title = "T" }, nil, "")
	png := "\x89PNG\r\n\x1a\n" + strings.Repeat("\x00", 24)
	replies := map[string]string{"lena.w": strings.Repeat("a1", 12), "moe": strings.Repeat("b2", 12)}
	text, missing := strings.Repeat("c3", 12), strings.Repeat("d4", 12)
	insert := func(id, label, typ, data string) {
		t.Helper()
		if _, err := env.cfg.store.writer.Exec("INSERT INTO task_images (id, task_id, label, kind, type, at) VALUES (?, 't1', ?, 'fyi', ?, '2026-11-08T00:00:00Z')", id, label, typ); err != nil {
			t.Fatal(err)
		}
		if err := env.cfg.store.blobs.put(imageKey(id), []byte(data), typ); err != nil {
			t.Fatal(err)
		}
	}
	insert(text, "Notes", "text/plain", "Notes")
	for _, desk := range []struct{ name, owner, call string }{{"lena.w", lena, "call_lena"}, {"moe", moe, "call_moe"}} {
		id := replies[desk.name]
		insert(id, "Drawing", "image/png", png+desk.name)
		file := "clip_" + strings.ReplaceAll(desk.name, ".", "")
		insert(file, "Clip", "video/mp4", file)
		writeLines(t, filepath.Join(env.cfg.projectsDir, "p", desk.call+".jsonl"),
			jl(t, map[string]any{"type": "agent-name", "agentName": "Front desk – " + desk.name}),
			user(t, "request_"+desk.call, 0, "human", "Draw it"),
			jl(t, map[string]any{"type": "assistant", "uuid": "reply_" + desk.call, "timestamp": ts(2), "message": map[string]any{
				"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "[How it works](" + artifactLinkBase + id + ") " + artifactLinkBase + text + " " + artifactLinkBase + missing}},
			}}))
		if result := env.post(desk.owner, "", "hi"); result.Code != http.StatusAccepted {
			t.Fatalf("creating %s's desk: %d %s", desk.name, result.Code, result.Body)
		}
		if err := env.cfg.store.tellDeskLine(t.Context(), desk.name, "report-"+file, "report posted · t1 · A result · "+file+"/video\nIt works."); err != nil {
			t.Fatal(err)
		}
	}
	// a file named only in a person's own words, or in a service line that is not a report, is not served
	if result := env.post(lena, "", "report posted · t1 · x · clip_moe/video\n"+artifactLinkBase+replies["moe"]); result.Code != http.StatusAccepted {
		t.Fatalf("lena's message: %d %s", result.Code, result.Body)
	}
	if err := env.cfg.store.tellDeskLine(t.Context(), "lena.w", "other", "files posted · t1 · x · clip_moe/video"); err != nil {
		t.Fatal(err)
	}
	send := func(route, email string, phone bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, route, nil)
		target, err := canonicalTarget(req.URL.Path, req.URL.RawQuery)
		if err != nil {
			t.Fatal(err)
		}
		var nonce [16]byte
		rand.Read(nonce[:])
		body := sha256.Sum256(nil)
		claims := gateClaims{Email: email, SID: strings.Repeat("ab", 16), Device: true, Phone: phone, Method: req.Method, Path: target,
			Body: hex.EncodeToString(body[:]), Issued: time.Now().Unix(), Nonce: base64.RawURLEncoding.EncodeToString(nonce[:]), Env: "production"}
		raw, err := json.Marshal(claims)
		if err != nil {
			t.Fatal(err)
		}
		payload := "v1." + base64.RawURLEncoding.EncodeToString(raw)
		req.Header.Set("X-Factory-Gate", payload+"."+base64.RawURLEncoding.EncodeToString(ed25519.Sign(private, []byte(payload))))
		result := httptest.NewRecorder()
		env.h.ServeHTTP(result, req)
		return result
	}
	// a malformed id, from a caller whose device rules don't stop it first, is never an empty success
	result := httptest.NewRecorder()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /chat-files/{id}", env.srv.chatFile)
	mux.ServeHTTP(result, httptest.NewRequest(http.MethodGet, "/chat-files/bad~id?as=lena.w", nil))
	if result.Code != http.StatusNotFound {
		t.Errorf("malformed id: %d %q", result.Code, result.Body)
	}
	page := send("/factory/conversation?view=all", lena, true)
	var chat struct{ Items []Item }
	if err := json.Unmarshal(page.Body.Bytes(), &chat); page.Code != 200 || err != nil {
		t.Fatalf("conversation: %d %s", page.Code, page.Body)
	}
	fileItem := slices.IndexFunc(chat.Items, func(it Item) bool { return len(it.Linked) > 0 })
	want := []LinkedFile{{ID: replies["lena.w"], Label: "Drawing", Media: "image"}, {ID: text, Label: "Notes", Media: "text"}}
	if fileItem < 0 || !slices.Equal(chat.Items[fileItem].Linked, want) || len(chat.Items[fileItem].Files) != 0 {
		t.Fatalf("want reply files %+v: %s", want, page.Body)
	}
	for _, tc := range []struct {
		path   string
		phone  bool
		status int
		body   string
	}{
		{"/factory/chat-files/" + replies["lena.w"], true, 200, png + "lena.w"},
		{"/factory/chat-files/" + replies["moe"], true, 404, ""},
		{"/factory/chat-files/" + missing, true, 404, ""},
		{"/factory/chat-files/" + text, true, 404, ""},
		{"/factory/chat-files/clip_lenaw", true, 200, "clip_lenaw"},
		{"/factory/chat-files/clip_moe", true, 404, ""},
		{"/factory/chat-files/clip_lenaw", false, 403, ""},
		{"/factory/chat-files/clip_lenaw?desk=moe", true, 403, ""},
	} {
		result := send(tc.path, lena, tc.phone)
		if result.Code != tc.status || tc.body != "" && result.Body.String() != tc.body {
			t.Errorf("%s (phone=%v): %d %s", tc.path, tc.phone, result.Code, result.Body)
		}
	}
}

// TestReplyFiles covers accepted links, ignored code and the per-reply limit.
func TestReplyFiles(t *testing.T) {
	first := strings.Repeat("a", 24)
	second := strings.Repeat("b", 24)
	third := strings.Repeat("c", 24)
	fourth := strings.Repeat("d", 24)
	fifth := strings.Repeat("e", 24)
	const relative = "/factory/artifacts?a="
	for _, tc := range []struct {
		name, text string
		want       []string
	}{
		{"bare", "See " + artifactLinkBase + first + ".", []string{first}},
		{"markdown", "[First](" + artifactLinkBase + first + ")", []string{first}},
		{"different origin", "https://other.example.com" + relative + first, nil},
		{"relative", relative + first, []string{first}},
		{"code", "`" + relative + first + "`\n`` " + relative + first + " ``\n```\n" + relative + first + "\n```\n~~~\n" + relative + first + "\n~~~\n" + relative + second, []string{second}},
		{"indented code", "Example:\n\n    " + relative + first + "\n\t" + artifactLinkBase + first + "\n\n" + relative + second, []string{second}},
		{"indented code with words first", "Example:\n\n    example " + relative + first + "\n\n" + relative + second, []string{second}},
		{"unclosed backtick fence", relative + second + "\n```text\n" + relative + first + "\n" + artifactLinkBase + first, []string{second}},
		{"unclosed tilde fence", relative + second + "\n~~~text\n" + relative + first + "\n" + artifactLinkBase + first, []string{second}},
		{"duplicates", relative + second + " " + artifactLinkBase + first + " " + artifactLinkBase + second, []string{second, first}},
		{"cap", relative + first + " " + relative + second + " " + relative + third + " " + relative + fourth + " " + relative + fifth, []string{first, second, third, fourth}},
		{"invalid length", relative + first[:23] + " " + relative + first + "a", nil},
		{"foreign hosts", "https://example.com" + relative + first + " https://factory.example.com.example.com" + relative + first, nil},
		{"extra URL parts", relative + first + "&x=1 " + relative + first + "#fragment " + relative + first + "/suffix", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ids []string
			for _, file := range replyFiles(tc.text) {
				ids = append(ids, file.ID)
			}
			if !slices.Equal(ids, tc.want) {
				t.Errorf("got %v, want %v", ids, tc.want)
			}
		})
	}
}

func BenchmarkReplyFiles(bench *testing.B) {
	var replies [3000]string
	const plain = "Updated the chart and checked the totals. The report is ready for review."
	linked := plain + " [Open the chart](" + artifactLinkBase + strings.Repeat("a", 24) + ")"
	for index := range replies {
		replies[index] = plain
		if index%100 == 0 {
			replies[index] = linked
		}
	}
	bench.ReportAllocs()
	for bench.Loop() {
		for _, reply := range replies {
			replyFiles(reply)
		}
	}
}
