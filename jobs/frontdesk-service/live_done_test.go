package frontdesk

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// The Done folder pages through finished tasks, newest finished first; open tasks never show in it.
func TestLiveTasksDonePages(t *testing.T) {
	_, cfg := fixture(t)
	cfg.store = testStore(t)
	ctx := context.Background()
	for i := range 5 {
		id := fmt.Sprintf("t%d", i)
		cfg.store.update(ctx, id, newTask(id), nil, "")
	}
	for _, id := range []string{"t3", "t0", "t4", "t1"} { // closed in this order, so newest first is t1, t4, t0, t3
		closeIf(cfg.store, id, "done")
	}
	closeIf(cfg.store, "t4", "cancelled") // t4 is now the newest
	h := newHandler(cfg)
	page := func(q string) (ids []string, total int) {
		w := do(h, "GET", "/live/tasks?as=admin&done=1"+q, bearer, "")
		var body struct {
			Total int    `json:"total"`
			Tasks []Task `json:"tasks"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatalf("%s: %d %s", q, w.Code, w.Body)
		}
		for _, x := range body.Tasks {
			ids = append(ids, x.ID)
		}
		return ids, body.Total
	}
	if ids, total := page("&limit=3"); fmt.Sprint(ids) != "[t4 t1 t0]" || total != 4 {
		t.Errorf("first page: %v of %d", ids, total)
	}
	if ids, _ := page("&limit=3&offset=3"); fmt.Sprint(ids) != "[t3]" {
		t.Errorf("second page: %v", ids)
	}
	if ids, _ := page("&offset=9"); len(ids) != 0 {
		t.Errorf("past the end: %v", ids)
	}
	for _, q := range []string{"&limit=0", "&limit=101", "&offset=-1", "&offset=x"} {
		if w := do(h, "GET", "/live/tasks?as=admin&done=1"+q, bearer, ""); w.Code != 400 {
			t.Errorf("%s: %d", q, w.Code)
		}
		// the plain list ignores paging, as it always did
		if w := do(h, "GET", "/live/tasks?as=admin"+q, bearer, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"t2"`) {
			t.Errorf("plain list with %s: %d", q, w.Code)
		}
	}
}
