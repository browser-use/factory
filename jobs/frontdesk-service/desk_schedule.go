package frontdesk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type deskSchedule struct {
	At    string `json:"at"`
	Every string `json:"every,omitempty"`
	// Weekday (mon to sun) makes a daily schedule run only on that day of the week.
	Weekday   string `json:"weekday,omitempty"`
	TZ        string `json:"tz"`
	Enabled   bool   `json:"enabled"`
	LastFired string `json:"last_fired"`
	// Worker makes each daily run a fresh worker whose cards go to the owner's desk, instead of a wake line to the desk.
	Worker bool `json:"worker,omitempty"`
}

var scheduleTime = regexp.MustCompile(`^(?:[01][0-9]|2[0-3]):[0-5][0-9]$`)

func scheduleAt(s *deskSchedule, now time.Time) time.Time {
	loc, err := time.LoadLocation(s.TZ)
	if err != nil {
		return time.Time{}
	}
	local := now.In(loc)
	var hour, minute int
	if !scheduleTime.MatchString(s.At) {
		return time.Time{}
	}
	_, _ = fmt.Sscanf(s.At, "%d:%d", &hour, &minute)
	at := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, loc)
	if at.Hour() != hour || at.Minute() != minute {
		start, end := at.ZoneBounds()
		if at.Hour()*60+at.Minute() < hour*60+minute {
			return end
		}
		return start
	}
	return at
}

func nextRun(s *deskSchedule, now time.Time) time.Time {
	if s == nil || !s.Enabled {
		return time.Time{}
	}
	if s.Every != "" {
		return nextIntervalRun(s, now)
	}
	at := scheduleAt(s, now)
	if at.IsZero() {
		return at
	}
	local := now.In(at.Location())
	for day := 0; day <= 8; day++ { // 8: a time zone can skip a whole day
		date := time.Date(local.Year(), local.Month(), local.Day()+day, 12, 0, 0, 0, at.Location())
		if s.Weekday != "" && weekdayName(date.Weekday()) != s.Weekday || day == 0 && s.LastFired == date.Format("2006-01-02") {
			continue
		}
		return scheduleAt(s, date)
	}
	return time.Time{}
}

func weekdayName(w time.Weekday) string { return strings.ToLower(w.String()[:3]) }

func scheduleWeekday(weekday string) error {
	for w := time.Sunday; w <= time.Saturday; w++ {
		if weekday == "" || weekday == weekdayName(w) {
			return nil
		}
	}
	return errors.New("weekday must be one of mon, tue, wed, thu, fri, sat, sun")
}

func scheduleEvery(every string) (time.Duration, error) {
	if every == "" {
		return 0, nil
	}
	interval, err := time.ParseDuration(every)
	if err != nil || interval < 15*time.Minute || interval > 12*time.Hour || interval%time.Minute != 0 || (24*time.Hour)%interval != 0 {
		return 0, errors.New("every must be a whole number of minutes from 15m to 12h that divides 24h")
	}
	return interval, nil
}

func nextIntervalRun(s *deskSchedule, now time.Time) time.Time {
	interval, err := scheduleEvery(s.Every)
	base := scheduleAt(s, now)
	if err != nil || interval == 0 || base.IsZero() {
		return time.Time{}
	}
	local := now.In(base.Location())
	var hour, minute int
	_, _ = fmt.Sscanf(s.At, "%d:%d", &hour, &minute)
	var latest, next time.Time
	for day := -1; day <= 1; day++ {
		date := time.Date(local.Year(), local.Month(), local.Day()+day, 12, 0, 0, 0, base.Location())
		for offset := 0; offset < 1440; offset += int(interval / time.Minute) {
			minutes := (hour*60 + minute + offset) % 1440
			slot := *s
			slot.At = fmt.Sprintf("%02d:%02d", minutes/60, minutes%60)
			at := scheduleAt(&slot, date)
			// Include both instants when the clock repeats an hour.
			for _, candidate := range []time.Time{at, at.Add(time.Hour)} {
				if candidate.Hour() != at.Hour() || candidate.Minute() != at.Minute() {
					continue
				}
				if !candidate.After(now) {
					if latest.IsZero() || candidate.After(latest) {
						latest = candidate
					}
				} else if next.IsZero() || candidate.Before(next) {
					next = candidate
				}
			}
		}
	}
	if !latest.IsZero() && latest.Format("2006-01-02T15:04Z07:00") != s.LastFired {
		return latest
	}
	return next
}

func (d *desks) setSchedule(id, at, tz, every, weekday string, off, worker bool) (deskRecord, error) {
	if !scheduleTime.MatchString(at) {
		return deskRecord{}, errors.New("at must be HH:MM from 00:00 to 23:59")
	}
	if tz == "" {
		tz = "America/Los_Angeles"
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return deskRecord{}, fmt.Errorf("tz: %w", err)
	}
	if _, err := scheduleEvery(every); err != nil {
		return deskRecord{}, err
	}
	if err := scheduleWeekday(weekday); err != nil {
		return deskRecord{}, err
	}
	if weekday != "" && every != "" {
		return deskRecord{}, errors.New("weekday needs a daily schedule, not every")
	}
	if worker && every != "" {
		return deskRecord{}, errors.New("a worker schedule runs once a day")
	}
	if worker && len(loopRunID(id, "2006-01-02")) > 64 {
		return deskRecord{}, errors.New("a worker schedule's desk id must leave room for -YYYYMMDD in a 64-character task id")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.loadErr != nil {
		return deskRecord{}, d.loadErr
	}
	i := d.find(id)
	// A removed loop desk keeps only a worker schedule: it has no session to wake.
	if i < 0 || d.records[i].Removed && !worker || worker && d.records[i].Owner == "" {
		return deskRecord{}, errors.New("schedule needs a registered desk, and a worker schedule a further one")
	}
	old := d.records[i].Schedule
	schedule := &deskSchedule{At: at, TZ: tz, Every: every, Weekday: weekday, Enabled: !off, Worker: worker}
	// Preserve the last firing only when the interval stays the same.
	if old != nil && old.Every == every {
		schedule.LastFired = old.LastFired
	}
	d.records[i].Schedule = schedule
	if err := d.save(); err != nil {
		d.records[i].Schedule = old
		return deskRecord{}, err
	}
	return d.records[i], nil
}

func (s *server) scheduleLoop(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	s.runSchedules(ctx, tick.C)
}

func (s *server) runSchedules(ctx context.Context, ticks <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case now, ok := <-ticks:
			if !ok {
				return
			}
			if err := s.fireSchedules(ctx, now); err != nil {
				slog.Error("desk schedule", "err", err)
			}
		}
	}
}

// deskCheckSender wakes Admin's desk for its hourly check of the asks. The line is hidden from the chat (systemSenders).
const deskCheckSender = "desk-check"

// scheduleSender sends a desk with a schedule its run-your-loop line, which only the desk reads (deskOnlySenders).
const scheduleSender = "factory-schedule"

// deskCheckText opens every check line; the items the service found follow it.
const deskCheckText = "Read ~/factory-live/skills/front-desk/SKILL.md and check the asks only if you no longer remember it."

// deskCheckFull is how often the check goes out with nothing listed, for what only the desk can see (a worker waiting on the
// user with no card, a question left in chat).
const deskCheckFull = 6 * time.Hour

// fireDeskCheck sends the check at most once an hour, when the desk is free: when a task Admin asked for finished or a card
// was answered since the last check (the line lists them), and otherwise every deskCheckFull. Its id is the hour's, so a
// restart adds nothing.
func (s *server) fireDeskCheck(ctx context.Context, now time.Time) error {
	hour := now.In(ist).Format("2006-01-02T15")
	x := s.desks.layout(primaryAdminLogin, true)
	if hour == s.deskChecked {
		return nil
	}
	if _, busy := frontDeskState(s.cfg.sessionsDir, x.session); busy {
		return nil
	}
	// the cut-off is taken before the reads and kept in the line (its Said), so the next check starts where this one read
	// from: what finishes while this one is being written is the next one's
	cutoff := time.Now().In(ist)
	last, sent := s.cfg.store.lastDeskCheck(ctx)
	var since time.Time // with no check line yet there is nothing to list since
	if sent {
		since = last.Add(-deskCheckOverlap)
	}
	items, err := s.cfg.store.deskCheckItems(ctx, since, cutoff)
	if err != nil {
		return fmt.Errorf("desk check: %w", err)
	}
	if len(items) == 0 && sent && now.Sub(last) < deskCheckFull {
		s.deskChecked = hour
		return nil
	}
	text := deskCheckText
	if len(items) > 0 {
		text += "\nSince the last check:\n" + strings.Join(items, "\n")
	}
	if err := s.deliver(ctx, x, InboxLine{ID: fixedID("desk-check-" + hour), Sender: deskCheckSender, Text: text, Said: cutoff}); err != nil {
		return fmt.Errorf("desk check: %w", err)
	}
	s.deskChecked = hour
	s.wake(x, false, now)
	return nil
}

// lastDeskCheck is the cut-off of the last check line to Admin's desk (its Said; a line from before cut-offs, its time); the
// line itself is the record.
func (s *store) lastDeskCheck(ctx context.Context) (time.Time, bool) {
	var at string
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(json_extract(line, '$.said'), json_extract(line, '$.at')) FROM messages
		WHERE desk = ? AND json_extract(line, '$.sender') = ? ORDER BY n DESC LIMIT 1`, primaryAdminLogin, deskCheckSender).Scan(&at); err != nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	return t, err == nil
}

// deskCheckOverlap reaches back past the last cut-off for what is recorded with an earlier time than it is written at: an
// answer typed in chat is recorded a poll later with its message's time. An item may be listed twice (the desk keeps a told
// list); the card lines (factory-cards) are the first way the desk hears of an answer, and this list is the fallback.
const deskCheckOverlap = 10 * time.Minute

// deskCheckMax caps the items one check line lists; the desk reads the rest with tasks and cards -all.
const deskCheckMax = 30

// deskCheckItems is what the desk acts on from a check since a time: each task Admin asked for (or nobody did) that
// finished, and each card answered, other than by a newer version replacing it. A zero time lists nothing.
func (s *store) deskCheckItems(ctx context.Context, since, until time.Time) ([]string, error) {
	if since.IsZero() {
		return nil, nil
	}
	after, before := since.UTC().Format(timeFormat), until.UTC().Format(timeFormat)
	var items []string
	read := func(query string, args ...any) error {
		rows, err := s.db.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				return err
			}
			items = append(items, line)
		}
		return rows.Err()
	}
	err := read(`SELECT 'finished: ' || c.task_id || ' | ' || t.title FROM task_closed c JOIN tasks t ON t.id = c.task_id
		LEFT JOIN task_askers a ON a.task_id = c.task_id
		WHERE c.closed = 'done' AND c.closed_at > ? AND c.closed_at <= ? AND COALESCE(a.asker, '') IN ('', ?) ORDER BY c.closed_at`,
		after, before, primaryAdminLogin)
	if err != nil {
		return nil, err
	}
	err = read(`SELECT 'answered: ' || ts || ' ' || task || ' ' || answer || ' | ' || title FROM cards
		WHERE answered_at > ? AND answered_at <= ? AND answer NOT IN ('', 'replaced') ORDER BY answered_at`, after, before)
	if err != nil {
		return nil, err
	}
	if len(items) > deskCheckMax {
		items = append(items[:deskCheckMax], fmt.Sprintf("and %d more since %s: read them with tasks and cards -all",
			len(items)-deskCheckMax, since.In(ist).Format("02 Jan 15:04 IST")))
	}
	return items, nil
}

func (s *server) fireSchedules(ctx context.Context, now time.Time) error {
	d := s.desks
	d.mu.Lock()
	type dueSchedule struct {
		record   deskRecord
		schedule deskSchedule
		day      string
	}
	var due []dueSchedule
	for _, r := range d.records {
		at := nextRun(r.Schedule, now)
		if at.IsZero() || now.Before(at) {
			continue
		}
		key := now.In(at.Location()).Format("2006-01-02")
		if r.Schedule.Every != "" {
			key = at.Format("2006-01-02T15:04Z07:00")
		}
		due = append(due, dueSchedule{r, *r.Schedule, key})
	}
	d.mu.Unlock()
	var errs []error
	if !s.cfg.skipDeskCheck {
		errs = append(errs, s.fireDeskCheck(ctx, now))
	}
	for _, pending := range due {
		id, schedule, day := pending.record.ID, pending.schedule, pending.day
		if schedule.Worker {
			if err := s.startLoopRun(ctx, pending.record, day); err != nil {
				errs = append(errs, fmt.Errorf("desk %s worker: %w", id, err))
				continue
			}
		} else {
			line := InboxLine{ID: fixedID("sched-" + id + "-" + day), Sender: scheduleSender, Text: fmt.Sprintf("Scheduled daily run %s %s %s: run your daily loop now; if your previous run is still unfinished, continue it instead of starting a second one.", day, schedule.At, schedule.TZ)}
			if schedule.Every != "" {
				if _, busy := frontDeskState(s.cfg.sessionsDir, d.layout(id, true).session); busy {
					continue
				}
				line.Text = fmt.Sprintf("Scheduled run %s %s (every %s): run your loop now; if your previous run is still unfinished, continue it instead of starting a second one.", day, schedule.TZ, schedule.Every)
			}
			if err := s.deliver(ctx, d.layout(id, true), line); err != nil {
				errs = append(errs, fmt.Errorf("desk %s insert: %w", id, err))
				continue
			}
		}
		d.mu.Lock()
		i := d.find(id)
		// Keep an in-flight key out of a schedule with a different interval.
		if i < 0 || d.records[i].Schedule == nil || !d.records[i].Schedule.Enabled || d.records[i].Schedule.Every != pending.schedule.Every || d.records[i].Schedule.LastFired == day {
			d.mu.Unlock()
			continue
		}
		r := &d.records[i]
		old := *r
		schedule = *r.Schedule
		schedule.LastFired = day
		r.Schedule, r.LastMessage = &schedule, now
		err := d.save()
		if err != nil {
			*r = old
			errs = append(errs, fmt.Errorf("desk %s save: %w", id, err))
		}
		d.mu.Unlock()
		if err == nil && !schedule.Worker {
			s.wake(d.layout(id, true), false, now)
		}
	}
	return errors.Join(errs...)
}

// loopRunID is the task id of a loop's run on a day (YYYY-MM-DD).
func loopRunID(loop, day string) string { return loop + "-" + strings.ReplaceAll(day, "-", "") }

// startLoopRun starts a loop's daily run as a fresh worker under the loop's skill, asked by the loop's owner so its cards land on
// the owner's desk. It starts none while any earlier run of the loop is still going (that run continues instead), or when the
// day's task already exists, so a retry after a failed save or a restart never runs the day twice.
func (s *server) startLoopRun(ctx context.Context, r deskRecord, day string) error {
	if s.cfg.startWorker == nil {
		return errors.New("workers are not configured")
	}
	task := loopRunID(r.ID, day)
	tasks, err := s.cfg.store.tasksByID(ctx)
	if err != nil {
		return err
	}
	if t, ok := tasks[task]; ok && (t.closed != "" || !launchFailed(t)) { // a closed day stays closed
		return nil
	}
	if prev := loopRunGoing(s.cfg.sessionsDir, r.ID); prev != "" {
		slog.Info("loop run skipped: an earlier run is still going", "loop", r.ID, "day", day, "running", prev)
		return nil
	}
	notes := filepath.Join(s.cfg.notesDir, r.Owner+"-desks", r.ID, "notes.md")
	text := fmt.Sprintf(`# %[1]s daily run %[2]s

You are this day's run of %[3]s's %[1]s loop (loop id %[4]s), started fresh by its schedule; the loop has no desk session of its own.

1. Read skill %[5]s (and the skills it points to), then %[6]s (what earlier runs left for you) and the loop's state files.
2. Run one daily loop as the skill says, as task %[7]s. Post every card and FYI with `+"`frontdesk-service ask ... --task %[7]s`"+`, so it lands on desk %[3]s. Spend standing scopes exactly as the skill and notes record them, each checked with `+"`ledger match`"+` first.
3. Before you stop: store progress (`+"`frontdesk-service desk progress --id %[4]s --file <path>`"+`), write what the next run needs (open threads, corrections, decisions) into %[6]s, then run `+"`frontdesk-service task %[7]s -state done`"+`.
`, r.Loop, day, r.Owner, r.ID, "`"+r.Skill+"`", notes, task)
	brief := filepath.Join(s.cfg.desksDir, "loop-runs", task+".md")
	if err := os.MkdirAll(filepath.Dir(brief), 0o750); err != nil {
		return err
	}
	if err := os.WriteFile(brief, []byte(text), 0o600); err != nil {
		return err
	}
	about := fmt.Sprintf("The %s loop's daily run for %s, under skill %s.", r.Loop, r.Owner, r.Skill)
	return s.cfg.startWorker(task, r.Loop+" daily run "+day, brief, r.Owner, about, skillModel(filepath.Join(s.cfg.docsDir, "skills", r.Skill, "SKILL.md")))
}

// launchFailed says whether the task's last worker start failed (start.go records both), so its day's run is started again.
func launchFailed(t Task) bool {
	var last TaskEvent
	for _, e := range t.Events {
		if (strings.HasPrefix(e.Text, workerStarted) || strings.HasPrefix(e.Text, workerFailed)) && !e.At.Before(last.At) {
			last = e
		}
	}
	return strings.HasPrefix(last.Text, workerFailed)
}

// loopRunGoing is the name of a live session running one of the loop's daily runs (<loop>-YYYYMMDD), or empty.
func loopRunGoing(dir, loop string) string {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, p := range paths {
		raw, err := os.ReadFile(p) //nolint:gosec // Session record paths come from the configured sessions directory.
		if err != nil {
			continue
		}
		var rec struct {
			PID  int    `json:"pid"`
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &rec) != nil || rec.PID <= 0 {
			continue
		}
		if day, ok := strings.CutPrefix(rec.Name, loop+"-"); ok && loopRunDay.MatchString(day) && processAlive(rec.PID) {
			return rec.Name
		}
	}
	return ""
}

var loopRunDay = regexp.MustCompile(`^[0-9]{8}$`)

// skillModel is the model a skill's header names, or empty for the default (no header, no model line, or "inherit").
func skillModel(path string) string {
	raw, err := os.ReadFile(path) //nolint:gosec // Skill paths come from the registry's skill names under the live export.
	if err != nil {
		return ""
	}
	head, ok := strings.CutPrefix(string(raw), "---\n")
	if !ok {
		return ""
	}
	head, _, _ = strings.Cut(head, "\n---")
	for line := range strings.SplitSeq(head, "\n") {
		if v, ok := strings.CutPrefix(line, "model:"); ok {
			if v = strings.TrimSpace(v); v != "inherit" {
				return v
			}
		}
	}
	return ""
}

func (s *server) deskAdminRoutes(mux *http.ServeMux, key string) {
	mux.HandleFunc("POST /desks/{id}/schedule", needsKey(key, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			At      string `json:"at"`
			Every   string `json:"every"`
			Weekday string `json:"weekday"`
			TZ      string `json:"tz"`
			Off     bool   `json:"off"`
			Worker  bool   `json:"worker"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			fail(w, 400, err.Error())
			return
		}
		record, err := s.desks.setSchedule(r.PathValue("id"), body.At, body.TZ, body.Every, body.Weekday, body.Off, body.Worker)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		respond(w, 200, record)
	}))
	mux.HandleFunc("POST /desks/{id}/skill", needsKey(key, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Skill string `json:"skill"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			fail(w, 400, err.Error())
			return
		}
		record, err := s.desks.setSkill(r.PathValue("id"), body.Skill)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		respond(w, 200, record)
	}))
	mux.HandleFunc("POST /desks/{id}/remove", needsKey(key, func(w http.ResponseWriter, r *http.Request) {
		if err := s.desks.removeLoopDesk(r.PathValue("id")); err != nil {
			fail(w, 400, err.Error())
			return
		}
		respond(w, 200, map[string]string{"removed": r.PathValue("id")})
	}))
	mux.HandleFunc("POST /desks/{id}/progress", needsKey(key, s.deskProgressWrite))
	mux.HandleFunc("POST /desks/{id}/progress/show", needsKey(key, func(w http.ResponseWriter, r *http.Request) {
		doc, err := s.desks.readProgress(r.PathValue("id"))
		if err != nil {
			fail(w, 404, err.Error())
			return
		}
		respond(w, 200, doc)
	}))
}
