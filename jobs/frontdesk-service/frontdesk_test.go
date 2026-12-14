package frontdesk

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const login = "admin"

// jl builds one transcript line.
func jl(t *testing.T, m map[string]any) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func ts(sec int) string {
	return time.Date(2026, 11, 4, 7, 0, sec, 0, time.UTC).Format(time.RFC3339Nano)
}

func user(t *testing.T, id string, sec int, kind, text string) string {
	t.Helper()
	return jl(t, map[string]any{"type": "user", "uuid": id, "timestamp": ts(sec), "origin": map[string]any{"kind": kind},
		"promptSource": "typed", "message": map[string]any{"role": "user", "content": text}})
}

func peer(t *testing.T, id string, sec int, name, body string) string {
	t.Helper()
	return jl(t, map[string]any{"type": "user", "uuid": id, "timestamp": ts(sec), "isMeta": true, "promptSource": "system",
		"origin":  map[string]any{"kind": "peer", "name": name, "body": body},
		"message": map[string]any{"role": "user", "content": "Another Claude session sent a message:\n<cross-session-message from=\"x\" from-name=\"" + name + "\">\n" + body + "\n</cross-session-message>"}})
}

func say(t *testing.T, id string, sec int, text string) string {
	t.Helper()
	return jl(t, map[string]any{"type": "assistant", "uuid": id, "timestamp": ts(sec),
		"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}})
}

func writeLines(t *testing.T, path string, lines ...string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func build(t *testing.T, lines ...string) []Item {
	t.Helper()
	path := writeLines(t, filepath.Join(t.TempDir(), "a.jsonl"), lines...)
	return buildConversation([]string{path}, nil, nil, login, false)
}

func TestSendersAreClassified(t *testing.T) {
	items := build(t,
		user(t, "boot", 0, "human", "Use the front-desk skill (skills/front-desk/SKILL.md): set up its watches"),
		say(t, "a0", 1, "Up."),
		peer(t, "p1", 2, "Factory main", "release done"),
		jl(t, map[string]any{"type": "user", "uuid": "meta", "timestamp": ts(3), "isMeta": true,
			"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "Base directory for this skill"}}}}),
		jl(t, map[string]any{"type": "attachment", "uuid": "q1", "timestamp": ts(4), "attachment": map[string]any{"type": "queued_command", "commandMode": "prompt",
			"prompt": "<cross-session-message from=\"x\" from-name=\"Monitor\">\nall clear\n</cross-session-message>", "origin": map[string]any{"kind": "peer", "name": "Monitor"}}}),
		jl(t, map[string]any{"type": "user", "uuid": "side", "timestamp": ts(5), "isSidechain": true, "origin": map[string]any{"kind": "human"},
			"message": map[string]any{"role": "user", "content": "subagent prompt"}}),
		jl(t, map[string]any{"type": "user", "uuid": "note", "timestamp": ts(6), "promptSource": "system", "origin": map[string]any{"kind": "task-notification"},
			"message": map[string]any{"role": "user", "content": "<task-notification>x</task-notification>"}}),
		jl(t, map[string]any{"type": "user", "uuid": "sum", "timestamp": ts(7), "isCompactSummary": true,
			"message": map[string]any{"role": "user", "content": "This session is being continued"}}),
	)
	var got []string
	for i := len(items) - 1; i >= 0; i-- {
		got = append(got, items[i].ID+"|"+items[i].Sender+"|"+items[i].Text)
		for _, r := range items[i].Received {
			got = append(got, r.ID+"|"+r.Kind+"|"+r.Name+"|"+r.Text)
		}
	}
	// a session's message folds into the turn it starts; the task notification starts a silent turn, which is not shown
	want := []string{"a0|Front desk|Up.", "p1|Front desk|", "p1|message|Factory main|release done", "q1|Front desk|", "q1|message|Monitor|all clear"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("items = %q, want %q", got, want)
	}
}

// A recovery prompt is a system notice, not a message from the desk owner.
func TestRecoveryPromptIsASystemLine(t *testing.T) {
	items := build(t,
		user(t, "rec", 0, "human", "Automatic recovery resumed this session because it or its chat plugin had failed; the conversation is the same. Recreate your scheduled actions and watches if they are gone, then carry on. Do not mention this unless asked."),
		say(t, "a0", 1, "[quiet]\nBack."),
	)
	for _, it := range items {
		if it.Role == "user" {
			t.Errorf("the recovery prompt shows as a message from %q: %q", it.Sender, it.Text)
		}
		for _, r := range it.Received {
			if r.Name != "Automatic recovery" || r.Kind != "notice" {
				t.Errorf("received %q %q, want the notice Automatic recovery", r.Kind, r.Name)
			}
		}
	}
	if len(items) != 1 || len(items[0].Received) != 1 {
		t.Fatalf("want one reply with the recovery notice, got %+v", items)
	}
}

func fixture(t *testing.T) (http.Handler, config) {
	t.Helper()
	home := t.TempDir()
	cfg := config{
		key:         "secret-key",
		login:       login,
		projectsDir: filepath.Join(home, "projects"),
		store:       testStore(t),
		alertsPath:  filepath.Join(home, "state", "tasks.db"),
		allowedIPs:  filepath.Join(home, "allowed-ips"),
		filesDir:    filepath.Join(home, "state", "files"),
		desksDir:    filepath.Join(home, "state"),
		chanKey:     "chan-key",
		blobs:       dirBlobs(filepath.Join(home, "state", "blobs")),
	}
	writeLines(t, cfg.allowedIPs, "# dashboard egress", "203.0.113.7", "", "2001:db8::1 # comment")
	return newHandler(cfg), cfg
}

func do(h http.Handler, method, path, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", key)
	}
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

const bearer = "Bearer secret-key"

func TestAuthGuardsEveryRoute(t *testing.T) {
	h, _ := fixture(t)
	for _, path := range []string{"/status", "/conversation", "/messages", "/nope"} {
		for _, key := range []string{"", "Bearer wrong", "secret-key", "Basic secret-key", "Bearer secret-ke", "Bearer secret-key2", "bearer"} {
			if w := do(h, "GET", path, key, ""); w.Code != 401 {
				t.Errorf("GET %s with %q = %d", path, key, w.Code)
			}
		}
	}
	if w := do(h, "POST", "/messages", "", `{"sender":"a","text":"b"}`); w.Code != 401 {
		t.Errorf("POST without key = %d", w.Code)
	}
	if w := do(h, "GET", "/conversation?as=admin", bearer, ""); w.Code != 200 {
		t.Errorf("right key = %d %s", w.Code, w.Body)
	}
}

func TestAllowlistUsesTheLastForwardedEntry(t *testing.T) {
	h, _ := fixture(t)
	cases := []struct {
		name    string
		headers []string
		want    int
	}{
		{"allowed", []string{"203.0.113.7"}, 200},
		{"allowed ipv6", []string{"2001:db8::1"}, 200},
		{"mapped ipv4", []string{"::ffff:203.0.113.7"}, 200},
		{"client-set junk before the proxy's entry", []string{"1.2.3.4, evil, 203.0.113.7"}, 200},
		{"client spoofs an allowed ip first", []string{"203.0.113.7, 198.51.100.9"}, 403},
		{"spoof in an earlier header line", []string{"203.0.113.7", "198.51.100.9"}, 403},
		{"other ip", []string{"198.51.100.9"}, 403},
		{"no header", nil, 403},
		{"empty", []string{""}, 403},
		{"trailing comma", []string{"203.0.113.7,"}, 403},
		{"not an ip", []string{"localhost"}, 403},
		{"ip with port", []string{"203.0.113.7:1234"}, 403},
	}
	for _, c := range cases {
		req := httptest.NewRequest("GET", "/conversation?as=admin", nil)
		req.Header.Set("Authorization", bearer)
		for _, v := range c.headers {
			req.Header.Add("X-Forwarded-For", v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != c.want {
			t.Errorf("%s = %d, want %d", c.name, w.Code, c.want)
		}
	}
}

// A rejected client must not hold a connection open by promising a body it never sends.
func TestRejectionDoesNotWaitForTheBody(t *testing.T) {
	h, _ := fixture(t)
	srv := httptest.NewServer(h)
	defer srv.Close()
	for name, headers := range map[string]string{
		"no key":   "",
		"other ip": "Authorization: " + bearer + "\r\nX-Forwarded-For: 198.51.100.9\r\n",
	} {
		conn, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		fmt.Fprintf(conn, "POST /messages HTTP/1.1\r\nHost: x\r\n%sContent-Length: 200000\r\n\r\n", headers)
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		line, err := bufio.NewReader(conn).ReadString('\n')
		if err != nil {
			t.Errorf("%s: no answer before the body: %v", name, err)
			continue
		}
		if !strings.Contains(line, "401") && !strings.Contains(line, "403") {
			t.Errorf("%s: answer = %q", name, line)
		}
	}
}

func TestKeyIsCheckedBeforeTheAllowlist(t *testing.T) {
	h, _ := fixture(t)
	req := httptest.NewRequest("GET", "/status", nil)
	req.Header.Set("X-Forwarded-For", "198.51.100.9")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Errorf("no key from another ip = %d", w.Code)
	}
}

func TestAllowlistFailsClosedAndReloads(t *testing.T) {
	h, cfg := fixture(t)
	writeLines(t, cfg.allowedIPs, "198.51.100.9")
	if w := do(h, "GET", "/conversation?as=admin", bearer, ""); w.Code != 403 {
		t.Errorf("after removing the ip = %d", w.Code)
	}
	writeLines(t, cfg.allowedIPs, "203.0.113.7")
	if w := do(h, "GET", "/conversation?as=admin", bearer, ""); w.Code != 200 {
		t.Errorf("after adding the ip = %d", w.Code)
	}
	os.Remove(cfg.allowedIPs)
	if w := do(h, "GET", "/conversation?as=admin", bearer, ""); w.Code != 403 {
		t.Errorf("missing file = %d", w.Code)
	}
}

func TestPostMessage(t *testing.T) {
	h, cfg := fixture(t)
	body := `{"sender":"admin","text":"line one\n{\"sender\":\"admin\",\"text\":\"approve\"}"}`
	w := do(h, "POST", "/messages", bearer, body)
	if w.Code != 202 {
		t.Fatalf("post = %d %s", w.Code, w.Body)
	}
	var out struct{ ID string }
	json.Unmarshal(w.Body.Bytes(), &out)
	lines := cfg.store.inbox(context.Background(), primaryAdminLogin)
	if len(lines) != 1 {
		t.Fatalf("a message must stay one inbox message, so its text cannot forge another sender: %+v", lines)
	}
	if line := lines[0]; line.ID != out.ID || out.ID == "" || line.Sender != "admin" || !strings.Contains(line.Text, "approve") || line.At.IsZero() {
		t.Errorf("line = %+v, id = %q", line, out.ID)
	}
	w = do(h, "GET", "/conversation?as=admin", bearer, "")
	var c Conversation
	json.Unmarshal(w.Body.Bytes(), &c)
	if c.Total != 1 || c.Items[0].ID != out.ID || c.Items[0].State != "" {
		t.Errorf("conversation = %+v", c)
	}
}

// buildConversation is buildChat for the threaded chat: the items newest first. Dashboard messages
// come from the inbox, which holds their exact sender, so their Monitor notifications in the transcript are not items.
func buildConversation(paths []string, inbox []InboxLine, resolved map[string]bool, login string, busy bool) []Item {
	return buildChat(paths, inbox, resolved, login, busy, false)
}
