package frontdesk

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

// A side chat's messages and finished replies are kept, so a page opened again shows them; only its desk reads them.
func TestSideChatHistoryKeepsMessages(t *testing.T) {
	stubClaude(t, sideAnswer)
	h, cfg := fixture(t)
	sideDesk(t, cfg, "live-session")
	if w := sidePost(t, h, "admin", testChat, "When does the switch move?", map[string]string{"plan.txt": "x"}); w.Code != 202 {
		t.Fatalf("post = %d %s", w.Code, w.Body)
	}
	sideRead(t, h, testChat)
	read := func(query string) (int, struct {
		Messages []SideMessage `json:"messages"`
		Running  bool          `json:"running"`
	}) {
		req := httptest.NewRequest("GET", "/side-chat/"+testChat+query, nil)
		req.Header.Set("Authorization", bearer)
		req.Header.Set("X-Forwarded-For", "203.0.113.7")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var v struct {
			Messages []SideMessage `json:"messages"`
			Running  bool          `json:"running"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &v)
		return w.Code, v
	}
	var got []SideMessage
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		code, v := read("?as=admin")
		if code != 200 {
			t.Fatalf("history = %d", code)
		}
		if got = v.Messages; len(got) == 2 {
			if v.Running {
				t.Error("finished reply reads as running")
			}
			break
		}
	}
	if len(got) != 2 || got[0].Role != "user" || got[0].Text != "When does the switch move?" || len(got[0].Files) != 1 ||
		got[0].Files[0].Name != "plan.txt" || got[1].Role != "assistant" || got[1].Text != "Done." {
		t.Fatalf("history = %+v", got)
	}
	if code, _ := read("?as=lena.w@staff.example.com&desk=admin"); code != 403 {
		t.Errorf("teammate reading Admin's side chat = %d", code)
	}
	if code, _ := read("?as=factory-test"); code != 403 {
		t.Errorf("test login = %d", code)
	}
	if code, v := read("?as=admin&x=1"); code != 200 || len(v.Messages) != 2 {
		t.Errorf("reread = %d %d", code, len(v.Messages))
	}
	other := "11111111-2222-4333-8444-66666666666a"
	req := httptest.NewRequest("GET", "/side-chat/"+other+"?as=admin", nil)
	req.Header.Set("Authorization", bearer)
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || w.Body.String() != "{\"messages\":[],\"running\":false}\n" {
		t.Errorf("unknown chat = %d %s", w.Code, w.Body)
	}
}

// A reply that failed reads as failed after a refresh too.
func TestSideMessagesKeepFailure(t *testing.T) {
	st := testStore(t)
	fork := sideForkID("admin", testChat)
	if err := st.addSideMessage(t.Context(), fork, SideMessage{Role: "assistant", Text: "Partial", Failed: true, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	got, err := st.sideMessages(t.Context(), fork)
	if err != nil || len(got) != 1 || !got[0].Failed || got[0].Text != "Partial" {
		t.Fatalf("got %+v %v", got, err)
	}
}

// A reply that fails before saying anything is kept as failed, so a refresh still offers to send again.
func TestSideChatHistoryKeepsEmptyFailure(t *testing.T) {
	stubClaude(t, "exit 1")
	h, cfg := fixture(t)
	sideDesk(t, cfg, "live-session")
	if w := sidePost(t, h, "admin", testChat, "hi", nil); w.Code != 202 {
		t.Fatalf("post = %d %s", w.Code, w.Body)
	}
	if r, _ := sideRead(t, h, testChat); !r.Failed {
		t.Fatalf("reply = %+v", r)
	}
	got, err := cfg.store.sideMessages(t.Context(), sideForkID("admin", testChat))
	if err != nil || len(got) != 2 || got[1].Role != "assistant" || !got[1].Failed || got[1].Text != "" {
		t.Fatalf("history = %+v %v", got, err)
	}
}
