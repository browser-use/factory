package frontdesk

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A phone reads only the open tasks (?open=1), the list and the stream's snapshot alike (ios-safari-perf).
func TestLiveTasksOpenOnly(t *testing.T) {
	_, cfg := fixture(t)
	cfg.store = testStore(t)
	ctx := context.Background()
	for i := range 4 {
		id := fmt.Sprintf("t%d", i)
		cfg.store.update(ctx, id, newTask(id), nil, "")
	}
	closeIf(cfg.store, "t1", "done")
	closeIf(cfg.store, "t3", "cancelled")
	h := newHandler(cfg)
	ids := func(q string) []string {
		w := do(h, "GET", "/live/tasks?as=admin"+q, bearer, "")
		var body struct {
			Tasks []Task `json:"tasks"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatalf("%s: %d %s", q, w.Code, w.Body)
		}
		var out []string
		for _, x := range body.Tasks {
			out = append(out, x.ID)
		}
		return out
	}
	if got := fmt.Sprint(len(ids(""))); got != "4" {
		t.Errorf("whole list: %s tasks", got)
	}
	if got := ids("&open=1"); strings.Contains(fmt.Sprint(got), "t1") || strings.Contains(fmt.Sprint(got), "t3") || len(got) != 2 {
		t.Errorf("open list: %v", got)
	}
	// the whole list is unchanged by an open read before it (the snapshot is shared)
	if got := fmt.Sprint(len(ids(""))); got != "4" {
		t.Errorf("whole list after an open read: %s tasks", got)
	}
}

func TestLiveStreamOpenSnapshot(t *testing.T) {
	_, cfg := fixture(t)
	cfg.store = testStore(t)
	ctx := context.Background()
	for _, id := range []string{"a", "b"} {
		cfg.store.update(ctx, id, newTask(id), nil, "")
	}
	closeIf(cfg.store, "b", "done")
	s := &server{cfg: cfg, desks: &desks{}}
	srv := httptest.NewServer(http.HandlerFunc(s.liveStream))
	defer srv.Close()
	snapshot := func(q string) string {
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(c, http.MethodGet, srv.URL+"/live/stream?as=admin"+q, nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		lines := bufio.NewScanner(res.Body)
		lines.Buffer(nil, 1<<20)
		snap := false
		for lines.Scan() {
			l := lines.Text()
			if l == "event: snapshot" {
				snap = true
			} else if snap && strings.HasPrefix(l, "data: ") {
				return l
			}
		}
		t.Fatalf("no snapshot: %v", lines.Err())
		return ""
	}
	if all := snapshot(""); !strings.Contains(all, `"id":"a"`) || !strings.Contains(all, `"id":"b"`) {
		t.Errorf("whole snapshot: %s", all)
	}
	if open := snapshot("&open=1"); !strings.Contains(open, `"id":"a"`) || strings.Contains(open, `"id":"b"`) {
		t.Errorf("open snapshot: %s", open)
	}
}

// The open list says how many finished tasks it left out, by who asked, so the page's Done count needs no whole list
// (web-desk-light).
func TestLiveTasksOpenDoneCounts(t *testing.T) {
	_, cfg := fixture(t)
	cfg.store = testStore(t)
	ctx := context.Background()
	for id, asker := range map[string]string{"a1": "admin", "a2": "admin", "a3": "admin", "b1": "bob", "c1": ""} {
		cfg.store.update(ctx, id, newTask(id), nil, "")
		if asker != "" {
			if err := cfg.store.setAsker(ctx, id, asker); err != nil {
				t.Fatal(err)
			}
		}
	}
	closeIf(cfg.store, "a1", "done")
	closeIf(cfg.store, "a2", "cancelled")
	closeIf(cfg.store, "b1", "done")
	closeIf(cfg.store, "c1", "done")
	h := newHandler(cfg)
	w := do(h, "GET", "/live/tasks?as=admin&open=1", bearer, "")
	var body Tasks
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := fmt.Sprint(body.Done); got != "[{  1} {admin  2} {bob  1}]" {
		t.Errorf("done counts: %s", got)
	}
	if len(body.Tasks) != 1 || body.Tasks[0].ID != "a3" {
		t.Errorf("open tasks: %v", body.Tasks)
	}
	// one task alone, only when the viewer may see it
	w = do(h, "GET", "/live/tasks?as=admin&id=a1", bearer, "")
	var one Tasks
	if err := json.Unmarshal(w.Body.Bytes(), &one); err != nil || len(one.Tasks) != 1 || one.Tasks[0].ID != "a1" || one.Done != nil {
		t.Errorf("one task: %s", w.Body)
	}
	w = do(h, "GET", "/live/tasks?as=admin&id=nope", bearer, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"tasks":[]`) {
		t.Errorf("missing task: %d %s", w.Code, w.Body)
	}
	// the whole list carries no counts
	w = do(h, "GET", "/live/tasks?as=admin", bearer, "")
	if strings.Contains(w.Body.String(), `"done":`) {
		t.Errorf("whole list has counts: %s", w.Body)
	}
}

// An open list reports an empty finished list so clients need not request the whole list.
func TestLiveTasksOpenNoneDone(t *testing.T) {
	_, cfg := fixture(t)
	cfg.store = testStore(t)
	cfg.store.update(context.Background(), "a", newTask("a"), nil, "")
	w := do(newHandler(cfg), "GET", "/live/tasks?as=admin&open=1", bearer, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"done":[]`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}
