package frontdesk

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSnapshotCache(t *testing.T) {
	working := agent{Name: "worker", State: "working", Status: "busy", PID: 1}
	waiting := working
	waiting.Status = "idle"
	other := agent{Name: "other", State: "working", PID: 2}
	for _, tc := range []struct {
		name                 string
		initial              agent
		change               func(*testing.T, *store, string, *time.Time, Tasks)
		builds               int
		title, state, thread string
	}{
		{
			name: "unchanged", builds: 1, title: "Original", state: "running",
		},
		{
			name: "store write", builds: 2, title: "Updated", state: "running",
			change: func(t *testing.T, s *store, _ string, _ *time.Time, _ Tasks) {
				if err := s.update(t.Context(), "a", newTask("Updated"), nil, ""); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "external write", builds: 2, title: "External", state: "running",
			change: func(t *testing.T, _ *store, path string, _ *time.Time, _ Tasks) {
				db, err := sql.Open("sqlite", path)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				if _, err := db.ExecContext(t.Context(), "UPDATE tasks SET title = 'External' WHERE id = 'a'"); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "new live facts", initial: working, builds: 2, title: "Original", state: "running", thread: "waiting",
			change: func(t *testing.T, s *store, _ string, _ *time.Time, snap Tasks) {
				if snap.Tasks[0].Thread != "working" {
					t.Fatalf("initial thread = %q, want working", snap.Tasks[0].Thread)
				}
				before, err := s.writes(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if err := s.syncThreads(t.Context(), []agent{waiting}); err != nil {
					t.Fatal(err)
				}
				if after, err := s.writes(t.Context()); err != nil || after != before {
					t.Fatalf("thread-only change wrote to DB: before %v, after %v, err %v", before, after, err)
				}
			},
		},
		{
			name: "session seen", initial: other, builds: 2, title: "Original", state: "running", thread: "finished",
			change: func(t *testing.T, s *store, _ string, _ *time.Time, snap Tasks) {
				if snap.Tasks[0].State != "stopped" {
					t.Fatalf("initial state = %q, want stopped", snap.Tasks[0].State)
				}
				s.sawSession("worker")
			},
		},
		{
			name: "expired", builds: 2, title: "Original", state: "running",
			change: func(_ *testing.T, _ *store, _ string, now *time.Time, _ Tasks) {
				*now = now.Add(snapshotMaxAge)
			},
		},
		{
			name: "caller mutation", builds: 1, title: "Original", state: "running",
			change: func(_ *testing.T, _ *store, _ string, _ *time.Time, snap Tasks) {
				snap.Tasks[0].Title = "Mutated"
				snap.Tasks[0].Events[0].Text = "Mutated"
				snap.Tasks[0].Events = append(snap.Tasks[0].Events, TaskEvent{Text: "Added"})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tasks.db")
			s, err := openStore(DefaultPlugins(), t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.close()
			now := time.Now()
			s.clock = func() time.Time { return now }
			if err := s.update(t.Context(), "a", func(task *Task) {
				task.Title, task.Session = "Original", "worker"
			}, &TaskEvent{Text: "Original event"}, ""); err != nil {
				t.Fatal(err)
			}
			if tc.initial.Name != "" {
				if err := s.syncThreads(t.Context(), []agent{tc.initial}); err != nil {
					t.Fatal(err)
				}
				now = now.Add(snapshotMaxAge)
			}
			builds := 0
			s.snapshotBuilt = func() { builds++ }
			first, err := s.snapshot(t.Context())
			if err != nil || len(first.Tasks) != 1 {
				t.Fatalf("first snapshot: %+v, %v", first, err)
			}
			if tc.change != nil {
				tc.change(t, s, path, &now, first)
			}
			second, err := s.snapshot(t.Context())
			if err != nil || len(second.Tasks) != 1 {
				t.Fatalf("second snapshot: %+v, %v", second, err)
			}
			task := second.Tasks[0]
			if task.Title != tc.title || task.State != tc.state || task.Thread != tc.thread || len(task.Events) != 1 || task.Events[0].Text != "Original event" {
				t.Errorf("second task: %+v, want title %q, state %q, thread %q and original event", task, tc.title, tc.state, tc.thread)
			}
			if builds != tc.builds {
				t.Errorf("built %d snapshots, want %d", builds, tc.builds)
			}
		})
	}
}

func TestSnapshotRereadsEventsOnlyOnceOneIsAdded(t *testing.T) {
	s := testStore(t)
	if err := s.update(t.Context(), "a", newTask("A"), &TaskEvent{Text: "First"}, ""); err != nil {
		t.Fatal(err)
	}
	texts := func() []string {
		t.Helper()
		snap, err := s.snapshot(t.Context())
		if err != nil || len(snap.Tasks) != 1 {
			t.Fatalf("snapshot: %+v, %v", snap, err)
		}
		var texts []string
		for _, e := range snap.Tasks[0].Events {
			texts = append(texts, e.Text)
		}
		return texts
	}
	texts()
	// the write makes the next snapshot a new build, and only a build that reads no events keeps the old text
	if _, err := s.writer.ExecContext(t.Context(), "UPDATE events SET text = 'Changed'"); err != nil {
		t.Fatal(err)
	}
	if got := texts(); !slices.Equal(got, []string{"First"}) {
		t.Errorf("events with none added: %q, want the ones read before", got)
	}
	if err := s.update(t.Context(), "a", nil, &TaskEvent{Text: "Second"}, ""); err != nil {
		t.Fatal(err)
	}
	if got := texts(); !slices.Equal(got, []string{"Second", "Changed"}) {
		t.Errorf("events after one was added: %q, want both read again, newest first", got)
	}
}

func TestSnapshotConcurrentBuild(t *testing.T) {
	s := testStore(t)
	builds := 0
	s.snapshotBuilt = func() { builds++ }
	start := make(chan struct{})
	var callers sync.WaitGroup
	for range 10 {
		callers.Go(func() {
			<-start
			if snap, err := s.snapshot(t.Context()); err != nil || snap.Tasks == nil {
				t.Errorf("snapshot: %+v, %v", snap, err)
			}
		})
	}
	close(start)
	callers.Wait()
	if builds != 1 {
		t.Errorf("built %d snapshots, want 1", builds)
	}
}

func TestSnapshotCloneFields(t *testing.T) {
	for _, tc := range []struct {
		typ    reflect.Type
		fields string
	}{
		{reflect.TypeFor[Tasks](), "Tasks Done"},
		{reflect.TypeFor[DoneCount](), ""},
		{reflect.TypeFor[Task](), "Events Timing Images Versions"},
		{reflect.TypeFor[TaskEvent](), "issuesVersion"},
		{reflect.TypeFor[TaskImage](), ""},
		{reflect.TypeFor[Version](), "Images"},
		{reflect.TypeFor[Timing](), "DoneAt Stages"},
		{reflect.TypeFor[StageTime](), ""},
	} {
		var fields []string
		for field := range tc.typ.Fields() {
			switch field.Type.Kind() {
			case reflect.Slice, reflect.Pointer, reflect.Map:
				fields = append(fields, field.Name)
			}
		}
		if got := strings.Join(fields, " "); got != tc.fields {
			t.Errorf("%v reference fields: %q, want %q; update the snapshot clone for new fields", tc.typ, got, tc.fields)
		}
	}

	version, done := int64(1), time.Now()
	original := Task{
		Events:   []TaskEvent{{issuesVersion: &version}},
		Images:   []TaskImage{{ID: "image"}},
		Versions: []Version{{N: 1, Images: []TaskImage{{ID: "version image"}}}},
		Timing:   &Timing{DoneAt: &done, Stages: []StageTime{{Seconds: 1}}},
	}
	cloned := original.clone()
	if !reflect.DeepEqual(original, cloned) {
		t.Fatalf("clone changed the task: %+v vs %+v", cloned, original)
	}
	if &cloned.Events[0] == &original.Events[0] || cloned.Events[0].issuesVersion == &version ||
		&cloned.Images[0] == &original.Images[0] || &cloned.Versions[0] == &original.Versions[0] ||
		&cloned.Versions[0].Images[0] == &original.Versions[0].Images[0] || cloned.Timing == original.Timing ||
		cloned.Timing.DoneAt == &done || &cloned.Timing.Stages[0] == &original.Timing.Stages[0] {
		t.Fatal("clone shares mutable data with the original")
	}
}
