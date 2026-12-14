package frontdesk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The nightly memory distill (skill memory-distill): from 23:30 IST, when any Claude session has written auto-memory or a note
// under ~/factory-notes changed since the last distill read them, give one
// task to the Skills session (or, while it is down, to a worker of its own), which turns those memories into one software-factory
// PR and one card for Admin. Nothing here reads or clears the memories; the session does, and only after the PR merges.

// skillsSession owns every skill change (skill skills); the night's task goes to it while it runs.
const skillsSession = "Skills"

// skillsUp says whether the Skills session has a live process or is still starting; an unread list is an error, so the next tick asks again
// rather than start a second worker beside it.
func skillsUp() (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	agents, err := readAgents(ctx)
	return slices.ContainsFunc(agents, func(a agent) bool { return a.Name == skillsSession && (a.PID > 0 || a.State == "starting") }), err
}

// memoryDistill starts that task; its fields are swapped in tests.
type memoryDistill struct {
	notes string                             // ~/factory-notes, where each night's brief is written
	skill string                             // the skill file every brief points to
	off   func() bool                        // the factory switch says off
	files func() ([]string, error)           // every auto-memory file waiting
	start func(id, brief, date string) error // starts the night's task from its brief
}

func newMemoryDistill(home, adminSocket string) memoryDistill {
	notes := filepath.Join(home, "factory-notes")
	return memoryDistill{
		notes: notes,
		skill: filepath.Join(home, "factory-live", "skills", "memory-distill", "SKILL.md"),
		off:   func() bool { return factoryOff(filepath.Join(notes, "factory-switch.json")) },
		files: func() ([]string, error) {
			return filepath.Glob(filepath.Join(home, ".claude", "projects", "*", "memory", "*.md"))
		},
		start: func(id, brief, date string) error {
			title, about := "Distill the day's memory into skills, "+date, "Moves what sessions learned today from Claude memory into the skills, as one PR for Admin to approve."
			up, err := skillsUp()
			if err != nil {
				return err
			}
			if !up {
				return runStartCommand(adminSocket, home, []string{id, "-title", title, "-brief", brief, "-area", "Factory", "-about", about}, io.Discard)
			}
			raw, _ := json.Marshal(map[string]any{"title": title, "session": skillsSession, "owner": skillsSession, "state": "running", "area": "Factory", "about": about,
				"event": map[string]string{"text": "Sent to the Skills session", "url": ""}})
			if err := postAdmin(adminSocket, "tasks/"+id, raw); err != nil {
				return fmt.Errorf("record the task: %w", err)
			}
			entry := "TASK " + id + ": read " + brief + " and do exactly what it says."
			path := filepath.Join(notes, "skills", "notes.md")
			if old, _ := os.ReadFile(path); !strings.Contains(string(old), entry) { //nolint:gosec // A fixed path under ~/factory-notes.
				if err := appendLine(path, []byte(entry)); err != nil { // a retry after a failed send adds it once
					return err
				}
			}
			return sendToSession(context.Background(), filepath.Join(home, "software-factory"), skillsSession, entry+" It is in ~/factory-notes/skills/notes.md.")
		},
	}
}

// once starts the night's task when it is between 23:30 and 06:00 IST, the factory is on, memory is waiting or notes changed, and that night's
// task has not started yet; the night is named for its evening, so a restart after midnight still runs it. The night's brief
// is the record that it started, and lets an answered card resume the task. It returns the task id it started.
func (d memoryDistill) once(now time.Time) (string, error) {
	day := now.In(ist).Add(-6 * time.Hour) // the evening this night belongs to; 23:30 IST is 17:30 here
	if day.Hour()*60+day.Minute() < 17*60+30 || d.off() {
		return "", nil
	}
	id := "memory-distill-" + day.Format("20060102")
	brief := filepath.Join(d.notes, "brief-"+id+".md")
	if _, err := os.Stat(brief); !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	files, err := d.files()
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		evening := time.Date(day.Year(), day.Month(), day.Day(), 23, 30, 0, 0, ist) // fixed for the night, so a retry sees the same notes
		if changed, err := notesChanged(d.notes, evening.Add(-24*time.Hour)); err != nil || !changed {
			return "", err
		}
	}
	text := "Read " + d.skill + " and do exactly what it says. This is task " + id + ".\n"
	if err := writeAtomic(brief, []byte(text)); err != nil {
		return "", err
	}
	if err := d.start(id, brief, day.Format("2 Jan")); err != nil {
		_ = os.Remove(brief) // the next tick tries again
		return "", err
	}
	return id, nil
}

// run checks every ten minutes, so a restart or a failed start during the night still gets that night's run.
func (d memoryDistill) run(ctx context.Context) {
	for {
		if id, err := d.once(time.Now()); err != nil {
			slog.Error(fmt.Sprintf("maintenance: memory distill: %v", err))
		} else if id != "" {
			slog.Info("maintenance: started " + id)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Minute):
		}
	}
}

// notesChanged says whether any note (*.md) under ~/factory-notes, memory-distill/ aside, changed since the distill last read
// them (it touches memory-distill/last-read), or since the given time when it never has.
func notesChanged(notes string, since time.Time) (bool, error) {
	own := filepath.Join(notes, "memory-distill")
	if info, err := os.Stat(filepath.Join(own, "last-read")); err == nil {
		since = info.ModTime()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	changed := false
	err := filepath.WalkDir(notes, func(path string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() && filepath.Ext(path) == ".md" {
			var info fs.FileInfo
			if info, err = e.Info(); err == nil && info.ModTime().After(since) {
				changed = true
				return fs.SkipAll
			}
		}
		switch {
		case errors.Is(err, fs.ErrNotExist): // removed while we walked
			return nil
		case err != nil:
			return err
		case e.IsDir() && path == own:
			return fs.SkipDir
		}
		return nil
	})
	return changed, err
}
