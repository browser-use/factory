package frontdesk

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// openChat connects to the chat stream and returns the events it sends, as data lines.
func openChat(t *testing.T, srv *httptest.Server, query string) (events chan string, code int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/conversation/stream"+query, nil)
	req.Header.Set("Authorization", bearer)
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	events = make(chan string, 100)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			if l, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				events <- l
			}
		}
		close(events)
	}()
	return events, resp.StatusCode
}

func nextChat(t *testing.T, events chan string, want string) string {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case l, ok := <-events:
			if !ok {
				t.Fatalf("stream closed before %q", want)
			}
			if strings.Contains(l, want) {
				return l
			}
		case <-deadline:
			t.Fatalf("no event with %q", want)
		}
	}
}

// The stream follows the same desk rules as the conversation page.
func TestConversationStreamRespectsDesks(t *testing.T) {
	_, cfg := fixture(t)
	srv := httptest.NewServer(newHandler(cfg))
	t.Cleanup(srv.Close) // after the readers close
	if _, code := openChat(t, srv, "?as=lena.w@staff.example.com&desk=admin"); code != 403 {
		t.Errorf("a teammate reading Admin's desk = %d", code)
	}
	if _, code := openChat(t, srv, "?as=admin&page_size=0"); code != 400 {
		t.Errorf("page_size 0 = %d", code)
	}
	events, code := openChat(t, srv, "?as=lena.w@staff.example.com")
	if code != 200 {
		t.Fatalf("a teammate's own empty desk = %d", code)
	}
	nextChat(t, events, `"items":[]`)
	// their first message creates the desk, and the open stream follows it
	req, _ := http.NewRequest("POST", srv.URL+"/messages", strings.NewReader(`{"sender":"lena.w@staff.example.com","text":"first words"}`))
	req.Header.Set("Authorization", bearer)
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 202 {
		t.Fatalf("post: %v %v", err, resp)
	}
	nextChat(t, events, "first words")
}

// The reply-visible log counts a finished reply with text directly above the message it answers, wherever it is on the page.
func TestPageAnswersFindsRepliesToMessages(t *testing.T) {
	asked := time.Now().Add(-time.Minute).Format(time.RFC3339)
	page := `{"items":[{"id":"new","role":"user"},{"id":"later","role":"front-desk","text":"more"},{"id":"r","role":"front-desk","text":"hi"},{"id":"m","role":"user","at":"` + asked + `"}]}`
	got := pageAnswers([]byte(page))
	if len(got) != 1 || got[0].id != "r" || got[0].waited < time.Minute || got[0].waited > 2*time.Minute {
		t.Fatalf("got %+v", got)
	}
	for _, page := range []string{
		`{"items":[{"id":"r","role":"front-desk","text":"hi","running":true},{"id":"m","role":"user"}]}`,
		`{"items":[{"id":"silent","role":"front-desk"},{"id":"m","role":"user"}]}`,
		`{"items":[{"role":"front-desk","text":"no id"},{"id":"m","role":"user"}]}`,
		`{"items":[{"id":"r","role":"front-desk","text":"hi"}]}`,
		`{"items":[{"id":"r","role":"front-desk","text":"[quiet]"},{"id":"g","role":"user","sender":"github"}]}`,
		`{"items":[{"id":"r","role":"front-desk","text":"ok"},{"id":"c","role":"user","sender":"local-codex"}]}`,
		`{"items":[{"id":"r","role":"front-desk","text":"ok"},{"id":"k","role":"user","sender":"factory-cards"}]}`,
	} {
		if got := pageAnswers([]byte(page)); len(got) != 0 {
			t.Errorf("%s counted: %+v", page, got)
		}
	}
}
