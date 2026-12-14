package slack

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func TestSlackReads(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != "GET" || r.URL.Path != "/conversations.history" || r.URL.Query().Get("channel") != "C1" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		w.Write([]byte(`{"ok":true,"messages":[]}`))
	}))
	defer upstream.Close()
	s := &Reader{api: upstream.URL + "/"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /slack/{method}", ReadHandler(s))
	for _, method := range []string{"chat.postMessage", "reactions.add", "chat.update", "chat.delete", "files.upload", "conversations.invite", "unknown", "conversations.history/../chat.postMessage"} {
		if _, err := s.Call(context.Background(), method, nil); !errors.Is(err, errSlackWrite) {
			t.Errorf("%s: got %v", method, err)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/slack/"+url.PathEscape(method), nil))
		if w.Code != http.StatusForbidden || w.Header().Get("Content-Type") != "application/json" ||
			w.Body.String() != "{\"error\":\""+method+": Slack method is not allowed for reads\"}\n" {
			t.Errorf("%s: status %d, body %s", method, w.Code, w.Body)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("refused methods made %d requests", hits.Load())
	}
	if _, err := s.Call(context.Background(), "conversations.history", url.Values{"channel": {"C1"}}); err != nil {
		t.Fatal(err)
	}

}
