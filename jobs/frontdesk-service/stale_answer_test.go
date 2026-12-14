package frontdesk

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A desk answering a card with a message said before the card was posted is refused: those words are not an answer to it,
// and recording them would read as a fresh press by their sender. A message said after the card still approves it.
func TestApproveNeedsAMessageAfterTheCard(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	posted := time.Now().Add(-time.Hour)
	os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(`{"ts":"2.2","feature":"customer-message-abc","task":"notes","needs":true,"note":"Print the sample labels","at":`+strconv.FormatInt(posted.Unix(), 10)+`}
`), 0o600)
	st := testStore(t)
	syncCardFiles(t, st, dir)
	for id, at := range map[string]time.Time{"m-before": posted.Add(-time.Minute), "m-after": posted.Add(time.Minute)} {
		if err := st.addMessage(ctx, "admin", InboxLine{ID: id, At: at, Sender: primaryAdminLogin, Text: "please print the sample labels"}); err != nil {
			t.Fatal(err)
		}
	}
	h := adminHandler(adminTestKey, st, nil, nil, &answers{dir: dir, st: st}, nil)
	call := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/answers/2.2", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+adminTestKey)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	// a message queued before the card and released after it was still said before it
	if err := st.addMessage(ctx, "admin", InboxLine{ID: "m-queued", At: posted.Add(-time.Second), Sender: primaryAdminLogin, Text: "fine", Queued: true}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.release(ctx, "m-queued", posted.Add(time.Minute), false); !ok || err != nil {
		t.Fatalf("release: %v %v", ok, err)
	}
	// a line queued before Said existed keeps its first time when released
	old, _ := json.Marshal(InboxLine{ID: "m-old", At: posted.Add(-time.Second), Sender: primaryAdminLogin, Text: "fine", Queued: true})
	if _, err := st.writer.ExecContext(ctx, "INSERT INTO messages (desk, id, line) VALUES ('admin', 'm-old', ?)", strings.Replace(string(old), `"said":"0001-01-01T00:00:00Z",`, "", 1)); err != nil {
		t.Fatal(err)
	}
	// a draft queued before the card and changed after it is said when it was changed
	if err := st.addMessage(ctx, "admin", InboxLine{ID: "m-edit", At: posted.Add(-time.Second), Sender: primaryAdminLogin, Text: "wait", Queued: true}); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.editQueued(ctx, "admin", primaryAdminLogin, "m-edit", "yes, send it", false); !ok || err != nil {
		t.Fatalf("edit: %v %v", ok, err)
	}
	for _, id := range []string{"m-old", "m-edit"} {
		if _, ok, err := st.release(ctx, id, posted.Add(time.Minute), false); !ok || err != nil {
			t.Fatalf("release %s: %v %v", id, ok, err)
		}
	}
	for _, id := range []string{"m-before", "m-queued", "m-old"} {
		if w := call(`{"kind":"approve","message":"` + id + `"}`); w.Code != 409 {
			t.Fatalf("approved with %s, said before the card: %d %s", id, w.Code, w.Body)
		}
	}
	// nor does it answer the card in any other way: a desk closing a card itself uses answer resolved, which names nobody
	for _, kind := range []string{"cancelled", "changes", "backlog", "done", "choose"} {
		if w := call(`{"kind":"` + kind + `","text":"x","choice":"1","message":"m-before"}`); w.Code != 409 {
			t.Fatalf("%s with an earlier message: %d %s", kind, w.Code, w.Body)
		}
	}
	if ledger := ledgerOf(t, st); len(ledger) != 0 {
		t.Fatalf("a refused answer wrote the ledger: %v", ledger)
	}
	if w := call(`{"kind":"approve","message":"m-edit"}`); w.Code != 200 {
		t.Fatalf("approve with a later message: %d %s", w.Code, w.Body)
	}
	if ledger := ledgerOf(t, st); len(ledger) != 1 || ledger[0]["sender"] != primaryAdminLogin || ledger[0]["slack_ts"] != "2.2" {
		t.Fatalf("ledger: %v", ledger)
	}
}
