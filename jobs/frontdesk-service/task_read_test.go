package frontdesk

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// One task read alone shows what the full snapshot shows of it: events, images, versions, timing and state, including a
// card posted under an alias that shows another task's image, and a card's wait.
func TestTaskMatchesSnapshot(t *testing.T) {
	s := testStore(t)
	s.blobs = dirBlobs(t.TempDir())
	ctx := context.Background()
	now := time.Now()
	s.clock = func() time.Time { return now } // both reads then time the stages to the same second
	at := now.Add(-time.Hour)
	images := map[string]string{}
	for _, id := range []string{"a", "b"} {
		s.update(ctx, id, newTask("Task "+id), &TaskEvent{Text: id + " one"}, id+"1")
		s.update(ctx, id, nil, &TaskEvent{Text: id + " two"}, id+"2")
		if err := s.setAsked(ctx, id, at, false); err != nil {
			t.Fatal(err)
		}
		im, err := s.addImage(ctx, id, "shot", "", "fyi", "image/webp", at, strings.NewReader("x"))
		if err != nil {
			t.Fatal(err)
		}
		images[id] = im
	}
	if _, err := s.writer.ExecContext(ctx, "INSERT INTO aliases (alias, task_id) VALUES ('a-card', 'a')"); err != nil {
		t.Fatal(err)
	}
	for i, p := range []postLine{
		{TS: "1.1", Task: "a-card", At: float64(at.Unix() + 60), Images: []string{images["b"]}},
		{TS: "2.1", Task: "a", At: float64(at.Unix() + 120), Images: []string{images["a"]}},
	} {
		raw, _ := json.Marshal(p)
		posted := at.Add(time.Duration(i+1) * time.Minute).UTC().Format(timeFormat)
		if _, err := s.writer.ExecContext(ctx, "INSERT INTO cards (ts, task, kind, posted_at, answered_at, post) VALUES (?, ?, 'approval', ?, '', ?)", p.TS, p.Task, posted, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := s.snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.AsOf.Equal(now) {
		t.Fatalf("snapshot timed at %v, want the store clock %v", snap.AsOf, now)
	}
	for _, want := range snap.Tasks {
		got, err := s.task(ctx, want.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Timing == nil || want.Timing == nil {
			t.Fatalf("%s timing: %+v want %+v", want.ID, got.Timing, want.Timing)
		}
		if len(got.Events) != 2 || len(got.Images) != 1 || (want.ID == "a" && len(got.Versions) != 2) || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s alone:\n%+v\nsnapshot:\n%+v", want.ID, got, want)
		}
	}
	if _, err := s.task(ctx, ""); err == nil {
		t.Fatal("an empty id must find no task")
	}
	if _, err := s.task(ctx, "missing"); err == nil {
		t.Fatal("a missing task must be an error")
	}
}
