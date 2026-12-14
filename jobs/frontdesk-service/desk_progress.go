package frontdesk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const maxProgress = 32 << 10

type deskProgress struct {
	Version       int               `json:"version"`
	Desk          string            `json:"desk"`
	UpdatedAt     string            `json:"updated_at"`
	LastSuccessAt *string           `json:"last_success_at"`
	CurrentAction *string           `json:"current_action"`
	SourceCutoff  *string           `json:"source_cutoff"`
	Blocked       *string           `json:"blocked"`
	Counters      []progressCounter `json:"counters"`
	Items         []progressItem    `json:"items"`
	Decisions     json.RawMessage   `json:"decisions,omitempty"` // Older writers still send this retired list, and decodeProgress drops it.
}

type progressCounter struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Today *float64 `json:"today"`
	Week  *float64 `json:"week"`
	Note  *string  `json:"note"`
}

type progressItem struct {
	ID     string  `json:"id"`
	At     string  `json:"at"`
	Title  string  `json:"title"`
	State  string  `json:"state"`
	Link   *string `json:"link"`
	Before *string `json:"before"`
	After  *string `json:"after"`
	Metric *string `json:"metric"`
}

type storedProgress struct {
	deskProgress
	Owner      string    `json:"owner"`
	ReceivedAt time.Time `json:"received_at"`
}

var counterSlug = regexp.MustCompile(`^[a-z0-9]+(?:[-_][a-z0-9]+)*$`)

func progressText(field, value string, limit int) error {
	if !utf8.ValidString(value) {
		return fmt.Errorf("%s must be UTF-8 plain text", field)
	}
	if utf8.RuneCountInString(value) > limit {
		return fmt.Errorf("%s exceeds %d characters", field, limit)
	}
	if strings.ContainsFunc(value, unicode.IsControl) {
		return fmt.Errorf("%s must not contain control characters", field)
	}
	return nil
}

func progressURL(field string, value *string) error {
	if value == nil {
		return nil
	}
	if err := progressText(field, *value, 500); err != nil {
		return err
	}
	u, err := url.Parse(*value)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return fmt.Errorf("%s must be an https URL", field)
	}
	return nil
}

func progressTime(field, value string) error {
	if _, err := time.Parse(time.RFC3339, value); err != nil {
		return fmt.Errorf("%s must be RFC3339", field)
	}
	return nil
}

func progressRequired(raw json.RawMessage, path string, fields ...string) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return err
	}
	for _, field := range fields {
		value, ok := object[field]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fmt.Errorf("%s%s is required and must not be null", path, field)
		}
	}
	return nil
}

func decodeProgress(id string, raw []byte) (deskProgress, error) {
	var doc deskProgress
	if len(raw) > maxProgress {
		return doc, errors.New("progress exceeds 32 KiB")
	}
	if !utf8.Valid(raw) {
		return doc, errors.New("progress must be UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return doc, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return doc, errors.New("progress must contain one JSON document")
	}
	if err := progressRequired(raw, "", "version", "desk", "updated_at", "counters", "items"); err != nil {
		return doc, err
	}
	var lists map[string]json.RawMessage
	if err := json.Unmarshal(raw, &lists); err != nil {
		return doc, err
	}
	for _, list := range []struct {
		name   string
		fields []string
	}{
		{"counters", []string{"id", "label"}},
		{"items", []string{"id", "at", "title", "state"}},
	} {
		var entries []json.RawMessage
		if err := json.Unmarshal(lists[list.name], &entries); err != nil {
			return doc, err
		}
		for i, entry := range entries {
			if err := progressRequired(entry, fmt.Sprintf("%s[%d].", list.name, i), list.fields...); err != nil {
				return doc, err
			}
		}
	}
	if doc.Version != 1 {
		return doc, errors.New("version must be 1")
	}
	if doc.Desk != id {
		return doc, errors.New("desk must equal id")
	}
	if err := progressTime("updated_at", doc.UpdatedAt); err != nil {
		return doc, err
	}
	for _, field := range []struct {
		name  string
		value *string
	}{{"last_success_at", doc.LastSuccessAt}, {"source_cutoff", doc.SourceCutoff}} {
		if field.value != nil {
			if err := progressTime(field.name, *field.value); err != nil {
				return doc, err
			}
		}
	}
	for _, field := range []struct {
		name  string
		value *string
	}{{"current_action", doc.CurrentAction}, {"blocked", doc.Blocked}} {
		if field.value != nil {
			if err := progressText(field.name, *field.value, 200); err != nil {
				return doc, err
			}
		}
	}
	if len(doc.Counters) > 12 {
		return doc, errors.New("counters exceeds 12 entries")
	}
	if len(doc.Items) > 40 {
		return doc, errors.New("items exceeds 40 entries")
	}
	seen := map[string]bool{}
	checkID := func(field, value string, limit int) error {
		if value == "" {
			return fmt.Errorf("%s must not be empty", field)
		}
		if err := progressText(field, value, limit); err != nil {
			return err
		}
		if seen[value] {
			return fmt.Errorf("%s duplicates id %q", field, value)
		}
		seen[value] = true
		return nil
	}
	for i, c := range doc.Counters {
		field := fmt.Sprintf("counters[%d]", i)
		if err := checkID(field+".id", c.ID, 40); err != nil {
			return doc, err
		}
		if !counterSlug.MatchString(c.ID) {
			return doc, fmt.Errorf("%s.id must be a slug", field)
		}
		if err := progressText(field+".label", c.Label, 60); err != nil {
			return doc, err
		}
		for _, n := range []struct {
			name  string
			value *float64
		}{{"today", c.Today}, {"week", c.Week}} {
			if n.value != nil && (math.IsNaN(*n.value) || math.IsInf(*n.value, 0) || *n.value < 0) {
				return doc, fmt.Errorf("%s.%s must be finite and nonnegative", field, n.name)
			}
		}
		if c.Note != nil {
			if err := progressText(field+".note", *c.Note, 120); err != nil {
				return doc, err
			}
		}
	}
	clear(seen)
	for i, item := range doc.Items {
		field := fmt.Sprintf("items[%d]", i)
		if err := checkID(field+".id", item.ID, 80); err != nil {
			return doc, err
		}
		if err := progressTime(field+".at", item.At); err != nil {
			return doc, err
		}
		if err := progressText(field+".title", item.Title, 200); err != nil {
			return doc, err
		}
		if !slices.Contains([]string{"found", "prepared", "approved", "merged", "deployed", "verified", "waiting", "blocked", "done", "info"}, item.State) {
			return doc, fmt.Errorf("%s.state is invalid", field)
		}
		for _, link := range []struct {
			name  string
			value *string
		}{{"link", item.Link}, {"before", item.Before}, {"after", item.After}} {
			if err := progressURL(field+"."+link.name, link.value); err != nil {
				return doc, err
			}
		}
		if item.Metric != nil {
			if err := progressText(field+".metric", *item.Metric, 80); err != nil {
				return doc, err
			}
		}
	}
	doc.Decisions = nil
	return doc, nil
}

func (d *desks) progressPath(id string) string {
	return filepath.Join(d.cfg.desksDir, "progress", id+".json")
}

func (d *desks) readProgress(id string) (*storedProgress, error) {
	if !deskName.MatchString(id) {
		return nil, errors.New("id must be a desk id")
	}
	raw, err := os.ReadFile(d.progressPath(id))
	if err != nil {
		return nil, err
	}
	var doc storedProgress
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return &doc, nil
}

func (d *desks) writeProgress(id, owner string, raw []byte, now time.Time) (*storedProgress, error) {
	if d.cfg.desksDir == "" {
		return nil, errors.New("desks are not configured")
	}
	if !deskName.MatchString(id) || id == primaryAdminLogin {
		return nil, errors.New("id must name a further desk or a progress-only loop")
	}
	doc, err := decodeProgress(id, raw)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	if d.loadErr != nil {
		err := d.loadErr
		d.mu.Unlock()
		return nil, err
	}
	if i := d.find(id); i >= 0 {
		r := d.records[i]
		if r.Owner == "" || r.Owner == id {
			d.mu.Unlock()
			return nil, errors.New("progress needs a further desk or a progress-only id with owner")
		}
		owner = r.Owner
	} else if owner == "" || (owner != primaryAdminLogin && d.find(owner) < 0) {
		d.mu.Unlock()
		return nil, errors.New("owner must be an existing desk")
	}
	d.mu.Unlock()
	d.progressMu.Lock()
	defer d.progressMu.Unlock()
	stored := &storedProgress{deskProgress: doc, Owner: owner, ReceivedAt: now}
	data, err := json.Marshal(stored)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(d.progressPath(id))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, ".progress-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp.Name(), d.progressPath(id)); err != nil {
		return nil, err
	}
	return stored, nil
}

func (s *server) deskProgressWrite(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxProgress+1))
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	doc, err := s.desks.writeProgress(r.PathValue("id"), r.URL.Query().Get("owner"), raw, time.Now())
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	respond(w, 200, doc)
}

type deskProgressView struct {
	ID       string          `json:"id"`
	Owner    string          `json:"owner"`
	Loop     string          `json:"loop"`
	Schedule *scheduleView   `json:"schedule"`
	Progress *storedProgress `json:"progress"`
}

type scheduleView struct {
	deskSchedule
	NextRun *time.Time `json:"next_run"`
}

func (s *server) deskProgressList(w http.ResponseWriter, r *http.Request) {
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	own, ok := deskIDOf(who)
	if !ok || !s.desks.owns(who, own) {
		fail(w, 403, "no desk for this login")
		return
	}
	d := s.desks
	d.mu.Lock()
	records := slices.Clone(d.records)
	d.mu.Unlock()
	out := []deskProgressView{}
	seen := map[string]bool{}
	for _, record := range records {
		seen[record.ID] = true
		if record.Owner == "" || record.Owner == record.ID || (!isAdmin(who) && !d.ownedBy(who, record.ID)) {
			continue
		}
		view := deskProgressView{ID: record.ID, Owner: record.Owner, Loop: record.Loop}
		if record.Schedule != nil {
			view.Schedule = &scheduleView{deskSchedule: *record.Schedule}
			if next := nextRun(record.Schedule, time.Now()); !next.IsZero() {
				view.Schedule.NextRun = &next
			}
		}
		doc, err := d.readProgress(record.ID)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("read desk progress", "desk", record.ID, "err", err)
		}
		if doc != nil && doc.Owner == record.Owner {
			view.Progress = doc
		}
		out = append(out, view)
	}
	entries, err := os.ReadDir(filepath.Join(d.cfg.desksDir, "progress"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		fail(w, 500, err.Error())
		return
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		if seen[id] {
			continue
		}
		doc, err := d.readProgress(id)
		if err != nil {
			slog.Warn("read desk progress", "desk", id, "err", err)
			continue
		}
		if !isAdmin(who) && !d.ownedBy(who, doc.Owner) {
			continue
		}
		out = append(out, deskProgressView{ID: id, Owner: doc.Owner, Loop: id, Progress: doc})
	}
	respond(w, 200, out)
}
