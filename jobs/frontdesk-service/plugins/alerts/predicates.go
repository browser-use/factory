package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type CheckConfig struct {
	ScheduledPath string
	BackupOK      func(string) bool
	Machine       func(context.Context, string, string) (bool, error)
}

func (cfg CheckConfig) Run(ctx context.Context, args []string, now time.Time) (bool, error) {
	switch {
	case len(args) == 3 && args[0] == "fresh":
		return CheckFresh(args[1], args[2], now)
	case len(args) == 2 && args[0] == "backup-ok":
		return cfg.BackupOK(args[1]), nil
	case len(args) == 2 && args[0] == "scheduled":
		return CheckScheduled(cfg.ScheduledPath, args[1])
	case len(args) == 3 && args[0] == "factory-vm":
		return cfg.Machine(ctx, args[1], args[2])
	}
	return false, errors.New("usage: frontdesk-service alert-check fresh <file> <seconds> | backup-ok <state folder> | scheduled <job> | factory-vm <kind> <vm>")
}

func CheckCommand(program string, args ...string) string {
	parts := []string{program, "alert-check"}
	for _, arg := range args {
		parts = append(parts, "'"+strings.ReplaceAll(arg, "'", `'\''`)+"'")
	}
	return strings.Join(parts, " ")
}

func CheckFresh(path, age string, now time.Time) (bool, error) {
	seconds, err := strconv.Atoi(age)
	if err != nil {
		return false, err
	}
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return now.Sub(info.ModTime()) <= time.Duration(seconds)*time.Second, nil
}

func CheckScheduled(path, job string) (bool, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // The inbox path comes from the operator home.
	if err != nil {
		return false, err
	}
	last := ""
	for _, line := range strings.Split(string(raw), "\n") {
		var e struct{ Job, Event string }
		if json.Unmarshal([]byte(line), &e) == nil && e.Job == job && e.Event != "test" {
			last = e.Event
		}
	}
	if last == "" {
		return false, fmt.Errorf("no event from job %s", job)
	}
	return last == "recovered", nil
}
