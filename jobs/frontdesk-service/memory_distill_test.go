package frontdesk

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDistillStartsOncePerNightWithMemoryAndFactoryOn(t *testing.T) {
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	night := at("2026-11-08T23:30:00+05:30")
	mem := []string{"/h/.claude/projects/p/memory/MEMORY.md"}
	for _, c := range []struct {
		name     string
		now      time.Time
		off      bool
		files    []string
		filesErr error
		startErr error
		before   bool // tonight's brief already exists
		want     string
		fails    bool
	}{
		{name: "memory waiting", now: night, files: mem, want: "memory-distill-20261108"},
		{name: "late restart", now: at("2026-11-08T18:25:00Z"), files: mem, want: "memory-distill-20261108"}, // 23:55 IST
		{name: "before 23:30", now: at("2026-11-08T23:29:00+05:30"), files: mem},
		{name: "after midnight", now: at("2026-11-08T19:00:00Z"), files: mem, want: "memory-distill-20261108"}, // 00:30 IST on the 9th
		{name: "morning", now: at("2026-11-09T06:00:00+05:30"), files: mem},
		{name: "day", now: at("2026-11-09T14:00:00+05:30"), files: mem},
		{name: "already started", now: night, files: mem, before: true},
		{name: "factory off", now: night, off: true, files: mem},
		{name: "no memory", now: night},
		{name: "unreadable", now: night, filesErr: errors.New("bad glob"), fails: true},
		{name: "start fails", now: night, files: mem, startErr: errors.New("no claude"), fails: true},
	} {
		notes := t.TempDir()
		brief := filepath.Join(notes, "brief-memory-distill-20261108.md")
		if c.before {
			if err := os.WriteFile(brief, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var started []string
		d := memoryDistill{notes: notes, skill: "/s/SKILL.md",
			off:   func() bool { return c.off },
			files: func() ([]string, error) { return c.files, c.filesErr },
			start: func(id, b, date string) error { started = append(started, id+" "+b+" "+date); return c.startErr },
		}
		id, err := d.once(c.now)
		if id != c.want || (err != nil) != c.fails {
			t.Errorf("%s: once = %q, %v; want %q", c.name, id, err, c.want)
		}
		_, statErr := os.Stat(brief)
		if c.want != "" {
			raw, _ := os.ReadFile(brief)
			if len(started) != 1 || started[0] != c.want+" "+brief+" 8 Nov" || !strings.Contains(string(raw), "/s/SKILL.md") {
				t.Errorf("%s: started %v, brief %q", c.name, started, raw)
			}
			if _, err := d.once(c.now); err != nil || len(started) != 1 {
				t.Errorf("%s: a second tick started again: %v %v", c.name, started, err)
			}
		} else if c.startErr == nil && len(started) != 0 {
			t.Errorf("%s: started %v", c.name, started)
		}
		if c.startErr != nil && statErr == nil {
			t.Errorf("%s: a failed start kept its brief, so no retry", c.name)
		}
	}
}

func TestDistillStartsWhenNotesChanged(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-11-08T23:30:00+05:30")
	for _, c := range []struct {
		name     string
		note     string        // a file under the notes folder
		age      time.Duration // how long ago it changed
		lastRead time.Duration // how long ago the distill last read the notes; 0 means never
		later    time.Duration // the tick runs this long after 23:30
		want     bool
	}{
		{name: "never read, retry later that night", note: "task/notes.md", age: 23*time.Hour + 55*time.Minute, later: time.Hour, want: true},
		{name: "never read, note changed today", note: "task/notes.md", age: 2 * time.Hour, want: true},
		{name: "never read, note older than a day", note: "task/notes.md", age: 25 * time.Hour},
		{name: "note changed since the last read", note: "incidents.md", age: time.Hour, lastRead: 3 * time.Hour, want: true},
		{name: "note unchanged since the last read", note: "incidents.md", age: 3 * time.Hour, lastRead: time.Hour},
		{name: "only the distill's own folder changed", note: "memory-distill/run.md", age: time.Hour},
		{name: "not a note", note: "task/state.json", age: time.Hour},
		{name: "nothing", age: time.Hour},
	} {
		notes := t.TempDir()
		touch := func(rel string, ago time.Duration) {
			path := filepath.Join(notes, rel)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, now.Add(-ago), now.Add(-ago)); err != nil {
				t.Fatal(err)
			}
		}
		if c.note != "" {
			touch(c.note, c.age)
		}
		if c.lastRead != 0 {
			touch("memory-distill/last-read", c.lastRead)
		}
		var started []string
		d := memoryDistill{notes: notes, skill: "/s/SKILL.md",
			off:   func() bool { return false },
			files: func() ([]string, error) { return nil, nil },
			start: func(id, _, _ string) error { started = append(started, id); return nil },
		}
		id, err := d.once(now.Add(c.later))
		if err != nil || (id != "") != c.want || len(started) != map[bool]int{true: 1}[c.want] {
			t.Errorf("%s: once = %q, %v, started %v; want a start: %v", c.name, id, err, started, c.want)
		}
	}
}
