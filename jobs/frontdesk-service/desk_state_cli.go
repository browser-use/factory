package frontdesk

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

func runDeskStateCommand(socket string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("desk "+args[0], flag.ContinueOnError)
	fs.SetOutput(out)
	var id, owner, file, at, tz, every, weekday, skill string
	var off, show, worker bool
	fs.StringVar(&id, "id", "", "desk id")
	switch args[0] {
	case "schedule":
		fs.StringVar(&at, "at", "", "daily time HH:MM")
		fs.StringVar(&every, "every", "", "schedule interval")
		fs.StringVar(&weekday, "weekday", "", "run the daily schedule only on this day (mon to sun)")
		fs.StringVar(&tz, "tz", "America/Los_Angeles", "time zone")
		fs.BoolVar(&off, "off", false, "disable schedule")
		fs.BoolVar(&worker, "worker", false, "start each daily run as a fresh worker instead of waking the desk")
	case "skill":
		fs.StringVar(&skill, "skill", "", "skill name")
	default:
		fs.StringVar(&owner, "owner", "", "owner's desk id for a progress-only id")
		fs.StringVar(&file, "file", "", "progress JSON file")
		fs.BoolVar(&show, "show", false, "print stored progress")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || !deskName.MatchString(id) {
		return errors.New("id must be a desk id")
	}
	path := "desks/" + id + "/" + args[0]
	var raw []byte
	var err error
	switch {
	case args[0] == "schedule":
		if !scheduleTime.MatchString(at) {
			return errors.New("at must be HH:MM from 00:00 to 23:59")
		}
		if _, err := time.LoadLocation(tz); err != nil {
			return fmt.Errorf("tz: %w", err)
		}
		if _, err := scheduleEvery(every); err != nil {
			return err
		}
		if err := scheduleWeekday(weekday); err != nil {
			return err
		}
		body := map[string]any{"at": at, "tz": tz, "every": every, "off": off, "worker": worker}
		if weekday != "" { // an older service rejects the unknown field
			body["weekday"] = weekday
		}
		raw, err = json.Marshal(body)
	case args[0] == "skill":
		raw, err = json.Marshal(map[string]string{"skill": skill})
	case args[0] == "remove":
		raw = []byte("{}")
	case show:
		if file != "" || owner != "" {
			return errors.New("show cannot use file or owner")
		}
		path += "/show"
	default:
		if file == "" {
			return errors.New("file or show is required")
		}
		f, openErr := os.Open(file) //nolint:gosec // The desk session names its own progress file on this host.
		if openErr != nil {
			return openErr
		}
		raw, err = io.ReadAll(io.LimitReader(f, maxProgress+1))
		_ = f.Close()
		if err == nil {
			_, err = decodeProgress(id, raw)
		}
		if owner != "" {
			path += "?owner=" + url.QueryEscape(owner)
		}
	}
	if err != nil {
		return err
	}
	resp, err := adminPost(socket, path, "application/json", bytes.NewReader(raw), 10*time.Second)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		reply, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("%s: %s", resp.Status, reply)
	}
	_, err = io.Copy(out, resp.Body)
	return err
}
