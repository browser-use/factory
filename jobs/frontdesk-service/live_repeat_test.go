package frontdesk

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// A run of the same line on a task (a loop once wrote one note 18,000 times) reaches the page as one line with its
// count, its first copy (the page sorts by a task's oldest event); the rows stay stored, and lines that differ or come apart are each shown.
func TestLiveTasksFoldRepeatedLines(t *testing.T) {
	_, cfg := fixture(t)
	cfg.store = testStore(t)
	ctx := context.Background()
	cfg.store.update(ctx, "t1", newTask("t1"), nil, "")
	at := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	add := func(text, kind string, n int) {
		for range n {
			at = at.Add(time.Minute)
			if err := cfg.store.update(ctx, "t1", func(*Task) {}, &TaskEvent{At: at, Text: text, Kind: kind}, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	add("Stopping the idle worker", eventNote, 1203)
	add("Built it", "", 1)
	add("Stopping the idle worker", eventNote, 2)
	add("Stopping the idle worker", "", 1) // another kind is another line
	w := do(newHandler(cfg), "GET", "/live/tasks?as=admin", bearer, "")
	var body Tasks
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Tasks) != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var got []string
	for _, e := range body.Tasks[0].Events {
		got = append(got, e.Text+" @"+e.At.Format("15:04"))
	}
	want := "[Stopping the idle worker @06:07 Stopping the idle worker ×2 @06:05 Built it @06:04 Stopping the idle worker ×1,203 @10:01]"
	if fmt.Sprint(got) != want {
		t.Errorf("served events\n got %v\nwant %s", got, want)
	}
	stored, _ := cfg.store.task(ctx, "t1")
	if len(stored.Events) != 1207 {
		t.Errorf("stored events: %d, want all 1207", len(stored.Events))
	}
}
