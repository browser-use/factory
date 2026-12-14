package frontdesk

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func cardServer(t *testing.T) (http.Handler, config) {
	t.Helper()
	_, cfg := fixture(t)
	cfg.store = testStore(t)
	cfg.store.blobs = cfg.blobs
	if err := cfg.store.update(context.Background(), "change-task", func(task *Task) {
		task.Title, task.Session = "Task", "Worker"
	}, nil, ""); err != nil {
		t.Fatal(err)
	}
	image, err := cfg.store.addImage(context.Background(), "change-task", "Proposal", "", "approval", "image/png", time.Now(), strings.NewReader(pngHead))
	if err != nil {
		t.Fatal(err)
	}
	for id, typ := range map[string]string{"proposal-pdf": "application/pdf", "proposal-video": "video/mp4"} {
		if err := cfg.blobs.put(imageKey(id), []byte(id), typ); err != nil {
			t.Fatal(err)
		}
		if err := cfg.store.recordImage(context.Background(), "change-task", id, "Proposal", "", "approval", typ, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	cfg.approvalsDir = t.TempDir()
	writeLines(t, filepath.Join(cfg.approvalsDir, "posts.jsonl"), `{"ts":"1.1","task":"change-task","title":"The proposal","note":"Original note","images":["`+image+`","proposal-pdf","proposal-video"],"at":1}`)
	return newHandler(cfg), cfg
}

func refUploadTo(h http.Handler, desk string, refs []string, text string, file bool) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("sender", "admin")
	mw.WriteField("desk", desk)
	mw.WriteField("text", text)
	for _, ref := range refs {
		mw.WriteField("ref", ref)
	}
	if file {
		p, _ := mw.CreateFormFile("files", "note.txt")
		p.Write([]byte("change"))
	}
	mw.Close()
	req := httptest.NewRequest("POST", "/messages", &buf)
	req.Header.Set("Authorization", bearer)
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

type cardChannelTransport struct{ plugin *fakePlugin }

func (c cardChannelTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	c.plugin.ServeHTTP(w, r)
	return w.Result(), nil
}

func TestCardReferenceRejectsTeammateDestination(t *testing.T) {
	for _, multipart := range []bool{false, true} {
		t.Run(map[bool]string{false: "json", true: "multipart"}[multipart], func(t *testing.T) {
			_, cfg := cardServer(t)
			plugin := &fakePlugin{status: http.StatusOK}
			srv := newServer(cfg)
			srv.desks.records = []deskRecord{{ID: "lena.w", Email: lena, Port: firstDeskPort}}
			h := srv.handler()
			var w *httptest.ResponseRecorder
			if multipart {
				w = refUploadTo(h, "lena.w", []string{`{"card":"1.1"}`}, "change", true)
			} else {
				w = do(h, "POST", "/messages", bearer, `{"sender":"admin","desk":"lena.w","text":"change","ref":{"card":"1.1"}}`)
			}
			if w.Code != 400 || !strings.Contains(w.Body.String(), "card references are for your own desk") {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			for _, desk := range []string{primaryAdminLogin, "lena.w"} {
				if lines := cfg.store.inbox(context.Background(), desk); len(lines) != 0 {
					t.Fatalf("refused message saved for %s: %+v", desk, lines)
				}
			}
			target, _ := srv.desks.lookup("lena.w")
			delivery := newDeliverer(cfg.store, target.id, target.deliveredOK, "http://channel/event", cfg.chanKey)
			delivery.client = &http.Client{Transport: cardChannelTransport{plugin}}
			delivery.flush(context.Background())
			if ids := plugin.ids(); ids != "" {
				t.Fatalf("refused message delivered to channel: %s", ids)
			}
			if entries, _ := os.ReadDir(cfg.filesDir); len(entries) != 0 {
				t.Fatalf("refused message left files: %v", entries)
			}
		})
	}
}

func TestCardReferenceVisibility(t *testing.T) {
	h, _ := cardServer(t)
	w := do(h, "POST", "/messages", bearer, `{"sender":"dana@staff.example.com","text":"change","ref":{"card":"1.1"}}`)
	if w.Code != 409 {
		t.Fatalf("a teammate named a card of no task of theirs: %d %s", w.Code, w.Body)
	}
	ref := &CardRef{Card: "1.1", Title: "Title"}
	items := buildConversation(nil, []InboxLine{{Sender: "dana@staff.example.com", Ref: ref}}, nil, "admin", false)
	if len(items) != 1 || items[0].Ref == nil {
		t.Fatalf("a teammate's own reference: %+v", items)
	}
}
