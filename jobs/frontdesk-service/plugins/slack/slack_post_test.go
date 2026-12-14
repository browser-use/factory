package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestSlackPost(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // the sent log
	var got map[string]any
	srv := httptest.NewServer(fakeSlackPlaces(testPlaces, testUsers, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat.postMessage":
			if r.Method != http.MethodPost {
				t.Errorf("method %s", r.Method)
			}
			_ = json.NewDecoder(r.Body).Decode(&got)
			w.Write([]byte(`{"ok":true,"channel":"D1","ts":"1.2"}`))
		case "/chat.getPermalink":
			if r.URL.Query().Get("channel") != "D1" || r.URL.Query().Get("message_ts") != "1.2" {
				t.Errorf("permalink query %s", r.URL.RawQuery)
			}
			w.Write([]byte(`{"ok":true,"permalink":"https://example.slack.com/archives/D1/p12"}`))
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	}))
	defer srv.Close()
	link, err := testConfig.Post(context.Background(), srv.URL+"/", "bot", "U7654321", Mrkdwn("**Why:** see [the logs](https://x.example/a(b))"), "", false)
	if err != nil || link != "https://example.slack.com/archives/D1/p12" {
		t.Fatalf("%s %v", link, err)
	}
	if got["channel"] != "U7654321" || got["text"] != "*Why:* see <https://x.example/a(b)|the logs>" || got["unfurl_links"] != false {
		t.Fatalf("posted %v", got)
	}
	for _, bad := range []string{"", "#project-one", "u123"} {
		if _, err := testConfig.Post(context.Background(), srv.URL+"/", "bot", bad, "x", "", false); err == nil {
			t.Errorf("%q: posted", bad)
		}
	}

	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"ok":false,"error":"not_in_channel"}`))
	}))
	defer refused.Close()
	if _, err := testConfig.Post(context.Background(), refused.URL+"/", "bot", "C7654321", "x", "", false); err == nil || !strings.Contains(err.Error(), "not_in_channel") {
		t.Fatalf("refusal: %v", err)
	}
	if err := testConfig.RunPost([]string{"--channel", "C1234567"}, io.Discard, io.Discard, nil); err == nil {
		t.Fatal("slack-post without text")
	}
	if err := testConfig.RunPost([]string{"--channel", "C1234567", "--text", "x", "--broadcast"}, io.Discard, io.Discard, nil); err == nil {
		t.Fatal("slack-post --broadcast without --thread")
	}
	if _, err := testConfig.Post(context.Background(), srv.URL+"/", "bot", "C7654321", "x", "", true); err == nil {
		t.Fatal("broadcast without a thread posted")
	}
	for _, broadcast := range []bool{true, false} {
		got = nil
		if _, err := testConfig.Post(context.Background(), srv.URL+"/", "bot", "C7654321", "x", "946684800.000003", broadcast); err != nil {
			t.Fatal(err)
		}
		if _, sent := got["reply_broadcast"]; got["thread_ts"] != "946684800.000003" || sent != broadcast || (broadcast && got["reply_broadcast"] != true) {
			t.Fatalf("broadcast %v posted %v", broadcast, got)
		}
	}
}

func TestSlackDelete(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // the sent log
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat.delete" || r.Method != http.MethodPost {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		if got["ts"] == "9.9" {
			w.Write([]byte(`{"ok":false,"error":"cant_delete_message"}`))
			return
		}
		w.Write([]byte(`{"ok":true,"channel":"C1234567","ts":"1.2"}`))
	}))
	defer srv.Close()
	if err := testConfig.Delete(context.Background(), srv.URL+"/", "C1234567", "1.2"); err != nil || got["channel"] != "C1234567" || got["ts"] != "1.2" {
		t.Fatalf("%v %v", got, err)
	}
	// someone else's message: Slack refuses the bot, and the refusal is the error
	if err := testConfig.Delete(context.Background(), srv.URL+"/", "C1234567", "9.9"); err == nil || !strings.Contains(err.Error(), "cant_delete_message") {
		t.Fatalf("refusal: %v", err)
	}
	for _, bad := range [][2]string{{"#project-one", "1.2"}, {"C1234567", "x"}, {"C1234567", ""}} {
		if err := testConfig.Delete(context.Background(), srv.URL+"/", bad[0], bad[1]); err == nil {
			t.Errorf("%q: deleted", bad)
		}
	}
	if err := testConfig.RunDelete([]string{"--channel", "C1234567"}, io.Discard, io.Discard); err == nil {
		t.Fatal("slack-delete without ts")
	}
}

// An image or a PDF goes up in Slack's three calls and is recorded as the bot's post; any other file, or one over 20 MB, is refused.
func TestSlackUpload(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // the sent log
	image, name := []byte("RIFF\x02\x00\x00\x00WEBPVP8 "), "meme.webp"
	var calls []string
	var done url.Values
	var srv *httptest.Server
	srv = httptest.NewServer(fakeSlackPlaces(testPlaces, testUsers, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/files.getUploadURLExternal":
			if r.FormValue("filename") != name || r.FormValue("length") != strconv.Itoa(len(image)) {
				t.Errorf("upload url form %v", r.Form)
			}
			w.Write([]byte(`{"ok":true,"upload_url":"` + srv.URL + `/upload","file_id":"F1"}`))
		case "/upload":
			if body, _ := io.ReadAll(r.Body); !bytes.Equal(body, image) {
				t.Errorf("uploaded %q", body)
			}
			w.Write([]byte("OK"))
		case "/files.completeUploadExternal":
			_ = r.ParseForm()
			done = r.PostForm
			w.Write([]byte(`{"ok":true,"files":[{"id":"F1","permalink":"https://example.slack.com/files/U1/F1/meme.webp"}]}`))
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "meme.webp")
	os.WriteFile(path, image, 0o600)
	link, err := testConfig.Upload(context.Background(), srv.URL+"/", "C7654321", path, "*new*", "946684800.000003")
	if err != nil || link != "https://example.slack.com/files/U1/F1/meme.webp" {
		t.Fatalf("%s %v", link, err)
	}
	if strings.Join(calls, ", ") != "POST /files.getUploadURLExternal, POST /upload, POST /files.completeUploadExternal" {
		t.Fatalf("calls %v", calls)
	}
	if done.Get("files") != `[{"id":"F1"}]` || done.Get("channel_id") != "C7654321" || done.Get("thread_ts") != "946684800.000003" || done.Get("initial_comment") != "*new*" {
		t.Fatalf("complete form %v", done)
	}
	sent, _ := os.ReadFile(filepath.Join(testConfig.StateDir(), "sent.jsonl"))
	if !strings.Contains(string(sent), `"action":"post","as":"bot","channel":"C7654321","thread_ts":"946684800.000003","text":"[meme.webp] *new*","link":"https://example.slack.com/files/U1/F1/meme.webp"`) {
		t.Fatalf("sent log %s", sent)
	}
	image, name, path = []byte("%PDF-1.7\n"), "report.pdf", filepath.Join(t.TempDir(), "report.pdf")
	os.WriteFile(path, image, 0o600)
	calls = nil
	if _, err := testConfig.Upload(context.Background(), srv.URL+"/", "C7654321", path, "", ""); err != nil || len(calls) != 3 {
		t.Fatalf("PDF upload: %v %v", calls, err)
	}
	for _, refused := range [][]byte{[]byte("plain text"), append([]byte("%PDF-1.7\n"), make([]byte, maxSlackFile)...)} {
		os.WriteFile(path, refused, 0o600)
		calls = nil
		if _, err := testConfig.Upload(context.Background(), srv.URL+"/", "C7654321", path, "", ""); err == nil || len(calls) != 0 {
			t.Fatalf("uploaded %d bytes starting %q: %v %v", len(refused), refused[:10], calls, err)
		}
	}
	if err := testConfig.RunPost([]string{"--channel", "C1234567", "--file", path, "--thread", "1.2", "--broadcast"}, io.Discard, io.Discard, nil); err == nil {
		t.Fatal("slack-post --file --broadcast")
	}
}
