package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func chatFileID(row int64) string { return chatFilePrefix + strconv.FormatInt(row, 10) }

// A screenshot dropped into a card's chat is stored, shown beside the words, served to the page, and named to the worker by path.
func TestCardChatTakesFiles(t *testing.T) {
	ans, st, _, _ := chatFixture(t)
	home := t.TempDir()
	filesDir := filepath.Join(home, "files")
	allowed := filepath.Join(home, "allowed")
	if err := os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHandler(config{key: "k", login: "admin", allowedIPs: allowed, store: st, approvalsDir: ans.dir, answers: ans,
		filesDir: filesDir, blobs: dirBlobs(filepath.Join(home, "blobs"))})
	post := func(sender, text string, files ...[2]string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("sender", sender)
		_ = mw.WriteField("text", text)
		for _, f := range files {
			part, _ := mw.CreateFormFile("files", f[0])
			_, _ = part.Write([]byte(f[1]))
		}
		_ = mw.Close()
		r := httptest.NewRequest("POST", "/approvals/1.1/chat?as=admin", &buf)
		r.Header.Set("Authorization", "Bearer k")
		r.Header.Set("X-Forwarded-For", "203.0.113.7")
		r.Header.Set("Content-Type", mw.FormDataContentType())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := post("dana@staff.example.com", "no", [2]string{"a.png", pngHead + "x"}); w.Code != 403 {
		t.Fatalf("a stranger wrote: %d", w.Code)
	}
	if entries, _ := os.ReadDir(filepath.Join(filesDir, "card-chat")); len(entries) != 0 {
		t.Fatalf("a refused upload left %d folders", len(entries))
	}
	if w := post("admin", "", [2]string{"shot.png", pngHead + "data"}); w.Code != 200 {
		t.Fatalf("image only: %d %s", w.Code, w.Body)
	}

	var view cardChatView
	if err := json.Unmarshal(approvalsCall(h, "GET", "/approvals/1.1/chat?as=admin", "").Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Messages) != 1 || len(view.Messages[0].Attached) != 1 || view.Messages[0].Attached[0].Type != "image/png" || view.Messages[0].Attached[0].Name != "shot.png" {
		t.Fatalf("view: %+v", view.Messages)
	}
	raw, _ := json.Marshal(view)
	if strings.Contains(string(raw), filesDir) {
		t.Fatal("the page saw a path on the VM")
	}

	id := view.Messages[0].ID
	w := approvalsCall(h, "GET", "/files/"+chatFileID(id)+"/0?as=dana%40your-org.com", "")
	if w.Code != 200 || w.Body.String() != pngHead+"data" || w.Header().Get("Content-Type") != "image/png" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "inline") {
		t.Fatalf("file: %d %q %v", w.Code, w.Body, w.Header())
	}
	for _, bad := range []string{"/files/" + chatFileID(id) + "/1", "/files/chat-0/0", "/files/chat-x/0", "/files/" + chatFileID(id+1) + "/0"} {
		if code := approvalsCall(h, "GET", bad+"?as=admin", "").Code; code != 404 {
			t.Errorf("%s: %d", bad, code)
		}
	}

	var sent []string
	ans.chatWorker = func(context.Context, string) (string, string, error) { return "rows-worker", workerLive, nil }
	ans.sendChat = func(_ context.Context, _, text string) error { sent = append(sent, text); return nil }
	ans.deliverChat(context.Background())
	rows, _ := st.chatOf(context.Background(), "1.1")
	if len(sent) != 1 || !strings.Contains(sent[0], "attached shot.png (image/png): read it at "+rows[0].Files[0].Path) {
		t.Fatalf("worker note: %v", sent)
	}
}

// A card chat made before attachments gains the column, and its rows read as having none.
func TestCardChatFilesMigration(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	if err := st.addChat(ctx, "1.1", "admin", "old words", false, nil); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"ALTER TABLE card_chat DROP COLUMN files"} {
		if _, err := st.writer.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrateCardChatFiles(ctx, st.writer); err != nil {
		t.Fatal(err)
	}
	if err := migrateCardChatFiles(ctx, st.writer); err != nil {
		t.Fatal("not idempotent:", err)
	}
	rows, err := st.chatOf(ctx, "1.1")
	if err != nil || len(rows) != 1 || len(rows[0].Files) != 0 {
		t.Fatalf("%v %+v", err, rows)
	}
}
