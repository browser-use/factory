package frontdesk

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const adminTestKey = "admin-test-key"

func TestFirstRunKeyIsPrivateAndPersistent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	key, err := loadOrCreateKey(path)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := hex.DecodeString(key)
	if err != nil || len(raw) != 32 {
		t.Fatal("expected a hex-encoded 32-byte key")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key permissions = %o", info.Mode().Perm())
	}
	if again, err := loadOrCreateKey(path); err != nil || again != key {
		t.Fatalf("restart did not retain the existing key: %v", err)
	}
}

// useAdminKey gives this test a home where the admin clients find the key the test sockets want.
func useAdminKey(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "frontdesk-service")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "key"), []byte(adminTestKey), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
}

// The writes only a desk or a job may make are refused without the key, however the caller spells them; everything a side
// chat does keeps working without it.
func TestAdminRoutesNeedTheKey(t *testing.T) {
	s, _ := notifyFixture(t)
	st := s.cfg.store
	h := adminHandler(adminTestKey, st, nil, s.notes, nil, s)
	send := func(path, auth, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	bearer := "Bearer " + adminTestKey
	if w := send("/cards/1.1", "", `{"task":"t1","kind":"ask","title":"T","post":"{\"ts\":\"1.1\",\"task\":\"t1\",\"note\":\"Real words\",\"title\":\"Real title\"}"}`); w.Code != 200 {
		t.Fatalf("posting a card without the key = %d %s", w.Code, w.Body)
	}
	protected := []struct{ path, body string }{
		{"/answers/1.1", `{"kind":"approve"}`},
		{"/notify", `{"title":"t","severity":"critical"}`},
		{"/cards/1.1/answered", `{"answer":"approved","by":"x"}`},
	}
	for _, p := range protected {
		for _, auth := range []string{"", "Bearer ", "Bearer wrong", adminTestKey} {
			w := send(p.path, auth, p.body)
			if w.Code != 403 || !strings.Contains(w.Body.String(), "service's key") {
				t.Errorf("%s with %q = %d %s", p.path, auth, w.Code, w.Body)
			}
		}
	}
	if _, err := st.openCardPost(context.Background(), "1.1"); err != nil {
		t.Errorf("a refused answer closed the card: %v", err)
	}
	// the key never answers a card through the route anyone may post on, whatever the body says
	if w := send("/cards/1.1", "", `{"action":"answered","answer":"approved","by":"x"}`); w.Code != 400 {
		t.Errorf("answering through the post route = %d %s", w.Code, w.Body)
	}
	if _, err := st.openCardPost(context.Background(), "1.1"); err != nil {
		t.Errorf("the post route closed the card: %v", err)
	}
	// a caller names only the card: what it sends cannot change the words, the kind or the link
	if w := send("/cards/1.1/notify", "", `{"title":"Fake","body":"fake","severity":"critical","url":"/factory"}`); w.Code != 200 {
		t.Errorf("a card's own notification = %d %s", w.Code, w.Body)
	}
	list, err := s.notes.recent(context.Background(), "admin")
	if err != nil || len(list) != 1 || list[0].Title != "Real title" || list[0].Severity != "needs" || list[0].URL != "/factory?card=1.1" || list[0].Task != "t1" {
		t.Errorf("notification = %+v, %v", list, err)
	}
	if w := send("/cards/9.9/notify", "", ""); w.Code != 404 {
		t.Errorf("a notification for no card = %d %s", w.Code, w.Body)
	}
	if w := send("/notify", bearer, `{"title":"t","severity":"info"}`); w.Code != 200 {
		t.Errorf("notify with the key = %d %s", w.Code, w.Body)
	}
	if w := send("/cards/1.1/answered", bearer, `{"answer":"replaced","by":"x"}`); w.Code != 200 {
		t.Errorf("closing a card with the key = %d %s", w.Code, w.Body)
	}
	if _, err := st.openCardPost(context.Background(), "1.1"); err == nil {
		t.Error("the card stayed open")
	}
	if w := send("/cards/1.1/notify", "", ""); w.Code != 404 {
		t.Errorf("a notification for an answered card = %d %s", w.Code, w.Body)
	}
	if w := send("/tasks/t2", "", `{"title":"worker"}`); w.Code != 200 {
		t.Errorf("a task write without the key = %d %s", w.Code, w.Body)
	}
	var reply map[string]string
	if w := send("/tasks/t2/wait", "", `{"until":"`+time.Now().Add(time.Hour).Format(time.RFC3339)+`","what":"x"}`); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
		t.Errorf("a wait without the key = %d %s", w.Code, w.Body)
	}
}

// The task list names who asked for each task, so a desk can find its own finished ones, and when an open task's wait ends, for chat-check.
func TestTasksListNamesTheAskerWaitAndIssue(t *testing.T) {
	s, _ := notifyFixture(t)
	st := s.cfg.store
	now := st.now().Add(time.Second)
	st.clock = func() time.Time { return now }
	st.update(context.Background(), "t1", func(t *Task) { t.Title = "Lena's" }, nil, "")
	if err := st.setAsker(context.Background(), "t1", "lena.w"); err != nil {
		t.Fatal(err)
	}
	until := now.Add(time.Hour).Truncate(time.Second)
	if err := st.setWait(context.Background(), "t1", until, "CI"); err != nil {
		t.Fatal(err)
	}
	if err := st.setIssueLink(context.Background(), "t1", "m:5"); err != nil {
		t.Fatal(err)
	}
	if err := st.syncThreads(context.Background(), []agent{{ID: "a1", Name: "w", Kind: "background"}}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	adminHandler(adminTestKey, st, nil, s.notes, nil, s).ServeHTTP(w, httptest.NewRequest("GET", "/tasks", nil))
	var got []taskView
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got) != 2 || got[0].Asker != "lena.w" || got[1].Asker != "" || !got[0].WaitUntil.Equal(until) || got[0].WaitWhat != "CI" || !got[1].WaitUntil.IsZero() ||
		!slices.Equal(got[0].Issues, []string{"m:5"}) || got[1].Issues != nil {
		t.Fatalf("tasks = %d %s", w.Code, w.Body)
	}
	// a wait that has ended stays listed: chat-check resumes a worker the reaper stopped once its wait is over
	ended := now.Add(-time.Minute).Truncate(time.Second)
	if err := st.setWait(context.Background(), "t1", ended, "CI"); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	adminHandler(adminTestKey, st, nil, s.notes, nil, s).ServeHTTP(w, httptest.NewRequest("GET", "/tasks", nil))
	got = nil
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got) != 2 || !got[0].WaitUntil.Equal(ended) || got[0].WaitWhat != "CI" {
		t.Fatalf("ended wait not listed: %d %s", w.Code, w.Body)
	}
}

// Before the first read of the sessions and cards after a start, every open task reads as running, so chat-check would
// resume workers that wait on a card: the list is refused until then.
func TestTasksListWaitsForTheFirstSessionRead(t *testing.T) {
	s, _ := notifyFixture(t)
	st := testStore(t) // a store as it starts: nothing read yet
	st.update(context.Background(), "t1", func(t *Task) { t.Title = "waits on a card" }, nil, "")
	list := func() int {
		w := httptest.NewRecorder()
		adminHandler(adminTestKey, st, nil, s.notes, nil, s).ServeHTTP(w, httptest.NewRequest("GET", "/tasks", nil))
		return w.Code
	}
	if code := list(); code != 503 {
		t.Fatalf("before the first read: %d, want 503", code)
	}
	if err := st.syncThreads(context.Background(), []agent{{ID: "a1", Name: "w", Kind: "background"}}); err != nil {
		t.Fatal(err)
	}
	if code := list(); code != 200 {
		t.Fatalf("after the first read: %d, want 200", code)
	}
}
