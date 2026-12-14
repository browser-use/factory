package frontdesk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// dailyReport starts the daily-report worker from 21:40 IST each day, so the report posts by 22:00; its fields are swapped in tests.
type dailyReport struct {
	notes string                              // ~/factory-notes, where each day's brief is written
	skill string                              // the daily-report skill file the brief points to
	off   func() bool                         // the factory switch says off
	start func(id, title, brief string) error // starts the day's task from its brief
	alert func(text string) error             // tells Factory main
}

func newDailyReport(home, adminSocket string) dailyReport {
	notes := filepath.Join(home, "factory-notes")
	return dailyReport{
		notes: notes,
		skill: filepath.Join(home, "factory-live", "skills", "daily-report", "SKILL.md"),
		off:   func() bool { return factoryOff(filepath.Join(notes, "factory-switch.json")) },
		start: func(id, title, brief string) error {
			return runStartCommand(adminSocket, home, []string{id, "-title", title, "-brief", brief, "-area", "Factory", "-asker", "admin"}, io.Discard)
		},
		alert: func(text string) error {
			return sendToSession(context.Background(), filepath.Join(home, "software-factory"), factoryMainSession, text)
		},
	}
}

// once starts the day's task between 21:40 and midnight IST while the factory is on, and returns its id; the day's brief marks it started.
func (d dailyReport) once(now time.Time) (string, error) {
	day := now.In(ist)
	if day.Hour()*60+day.Minute() < 21*60+40 || d.off() {
		return "", nil
	}
	id := "daily-report-" + day.Format("20060102")
	brief := filepath.Join(d.notes, "brief-"+id+".md")
	if _, err := os.Stat(brief); !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if _, err := os.Stat(d.skill); err != nil {
		slog.Warn(fmt.Sprintf("maintenance: daily report: %v; the worker reads the skill when it runs", err))
	}
	date := day.Format("2 Jan 2006")
	text := "Use the daily-report skill (" + d.skill + ") for " + date + ".\n"
	if err := writeAtomic(brief, []byte(text)); err != nil {
		return "", err
	}
	if err := d.start(id, "Factory daily report "+date, brief); err != nil {
		err = fmt.Errorf("start %s: %w", id, err)
		if aerr := d.alert("The daily report did not start: " + err.Error()); aerr != nil {
			_ = os.Remove(brief) // Factory main was not told, so the next tick tries the start again.
			return "", errors.Join(err, aerr)
		}
		return "", err
	}
	return id, nil
}

// run checks every minute, so the report starts by 21:41 IST and a later restart still starts it.
func (d dailyReport) run(ctx context.Context) {
	for {
		if id, err := d.once(time.Now()); err != nil {
			slog.Error(fmt.Sprintf("maintenance: daily report: %v", err))
		} else if id != "" {
			slog.Info("maintenance: started " + id)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}
