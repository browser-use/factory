package frontdesk

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Explainers: the pages, PDFs and Markdown files posted with --fyi to a person, listed under the toolbar's Explainers icon,
// which counts those they haven't read. One explainer is a task's file and its re-posts under
// the same name, as on the Artifacts page; opening any of its files marks it read for that person, on every device, a
// later re-post makes it unread again, and the person can mark one unread or all read. Only the last week's.

const explainerSchema = `
CREATE TABLE IF NOT EXISTS explainer_reads (
	login   TEXT NOT NULL,
	task_id TEXT NOT NULL,
	name    TEXT NOT NULL, -- the file's label without a re-post number, lower case (explainerName)
	at      TEXT NOT NULL, -- when they last read it; the zero time when they marked it unread
	PRIMARY KEY (login, task_id, name)
);`

// explainerWindow is how far back the list looks.
const explainerWindow = 7 * 24 * time.Hour

// explainersReadBefore: everything posted before reads were kept for everyone counts as read without a row.
var explainersReadBefore = time.Date(2026, 11, 27, 18, 30, 0, 0, time.UTC)

// explainerTypes are the files an explainer is made of: a page, a PDF or Markdown; pictures and videos are a task's evidence.
var explainerTypes = []string{"text/html", "application/pdf", "text/markdown"}

// Explainer is one explainer: its newest file, which the list opens, and whether the person has read it.
type Explainer struct {
	TaskImage
	Task      string `json:"task"`
	TaskTitle string `json:"task_title"`
	Read      bool   `json:"read"`
}

// explainerName is what makes re-posts of a file one explainer: its label without a trailing number, in lower case.
func explainerName(label string) string {
	return repost.ReplaceAllString(strings.ToLower(strings.TrimSpace(label)), "")
}

// listExplainers are the explainers posted in the last week on the tasks whose messages go to who, newest first, each
// read once they opened it after its newest file came (or it came before explainersReadBefore and they never marked it).
func (s *server) listExplainers(ctx context.Context, who string, now time.Time) ([]Explainer, error) {
	db := s.cfg.store.db
	// each file with the asker of its task, resolved as ownerIn resolves it (an alias first), in this one query
	rows, err := db.QueryContext(ctx, `SELECT i.id, i.task_id, i.label, i.type, i.at, t.title, COALESCE(a.asker, '')
		FROM task_images i JOIN tasks t ON t.id = i.task_id
		LEFT JOIN task_askers a ON a.task_id = COALESCE((SELECT task_id FROM aliases WHERE alias = i.task_id), i.task_id)
		WHERE i.kind = 'fyi' AND i.type IN (?, ?, ?) AND i.at >= ? ORDER BY i.at DESC, i.rowid DESC`,
		explainerTypes[0], explainerTypes[1], explainerTypes[2], now.Add(-explainerWindow).UTC().Format(timeFormat))
	if err != nil {
		return nil, err
	}
	var newest []Explainer
	askers := map[string]string{} // by explainer id
	seen := map[string]bool{}
	for rows.Next() {
		var e Explainer
		var typ, at, asker string
		if err := rows.Scan(&e.ID, &e.Task, &e.Label, &typ, &at, &e.TaskTitle, &asker); err != nil {
			_ = rows.Close()
			return nil, err
		}
		key := e.Task + "\x00" + explainerName(e.Label)
		if seen[key] {
			continue
		}
		seen[key] = true
		e.Kind, e.Media, e.At = "fyi", imageTypes[typ], storedTime("explainer "+e.ID, at)
		askers[e.ID] = asker
		newest = append(newest, e)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	reads := map[string]time.Time{}
	rows, err = db.QueryContext(ctx, "SELECT task_id, name, at FROM explainer_reads WHERE login = ?", who)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var task, name, at string
		if err := rows.Scan(&task, &name, &at); err != nil {
			return nil, err
		}
		reads[task+"\x00"+name] = storedTime("explainer read", at)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []Explainer{}
	for _, e := range newest {
		if !strings.EqualFold(s.askerOwner(askers[e.ID]), who) {
			continue
		}
		read, ok := reads[e.Task+"\x00"+explainerName(e.Label)]
		e.Read = (ok && !read.Before(e.At)) || (!ok && e.At.Before(explainersReadBefore))
		out = append(out, e)
	}
	return out, nil
}

// explainers serves the viewer's explainers.
func (s *server) explainers(w http.ResponseWriter, r *http.Request) {
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	if s.cfg.store == nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	list, err := s.listExplainers(context.WithoutCancel(r.Context()), who, time.Now())
	if err != nil {
		slog.Error("explainers: " + err.Error())
		fail(w, 503, "explainers unavailable")
		return
	}
	respond(w, 200, map[string]any{"as_of": time.Now().UTC(), "explainers": list})
}

// keepExplainerRead records that login read (at now) or marked unread (at the zero time) the explainer of a task's file.
func (s *server) keepExplainerRead(ctx context.Context, login, task, label string, at time.Time) error {
	// no announce follows, so no store lock: the one connection orders it
	_, err := s.cfg.store.writer.ExecContext(ctx, `INSERT INTO explainer_reads (login, task_id, name, at) VALUES (?, ?, ?, ?)
		ON CONFLICT (login, task_id, name) DO UPDATE SET at = excluded.at`, login, task, explainerName(label), at.UTC().Format(timeFormat))
	return err
}

// readExplainer marks the explainer that holds a file read for the sender the dashboard backend verified, when they open
// it. The page sends every page, PDF or Markdown file the sender opens; only an explainer's is kept.
func (s *server) readExplainer(w http.ResponseWriter, r *http.Request) { s.markExplainer(w, r, true) }

// unreadExplainer marks the explainer that holds a file unread for the sender, until they open it again.
func (s *server) unreadExplainer(w http.ResponseWriter, r *http.Request) {
	s.markExplainer(w, r, false)
}

func (s *server) markExplainer(w http.ResponseWriter, r *http.Request, read bool) {
	var body struct {
		Sender string `json:"sender"`
		ID     string `json:"id"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || !loginName.MatchString(body.Sender) || body.ID == "" || len(body.ID) > 100 {
		fail(w, 400, "body must be sender and id")
		return
	}
	if s.cfg.store == nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	ctx := context.WithoutCancel(r.Context())
	var task, label, kind, typ string
	if err := s.cfg.store.db.QueryRowContext(ctx, "SELECT task_id, label, kind, type FROM task_images WHERE id = ?", body.ID).Scan(&task, &label, &kind, &typ); err != nil || !s.seesTask(ctx, body.Sender, task) {
		fail(w, 404, "no such file")
		return
	}
	if kind != "fyi" || !slices.Contains(explainerTypes, typ) {
		respond(w, 200, map[string]bool{"ok": true}) // a picture or a card's file: opened, but no explainer to mark
		return
	}
	at := time.Time{}
	if read {
		at = time.Now()
	}
	if err := s.keepExplainerRead(r.Context(), body.Sender, task, label, at); err != nil {
		slog.Error("explainer read: " + err.Error())
		fail(w, 503, "the read could not be kept")
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}

// readAllExplainers marks every explainer listed for the sender read (Mark All as Read).
func (s *server) readAllExplainers(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sender string `json:"sender"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || !loginName.MatchString(body.Sender) {
		fail(w, 400, "body must be sender")
		return
	}
	if s.cfg.store == nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	now := time.Now()
	list, err := s.listExplainers(context.WithoutCancel(r.Context()), body.Sender, now)
	if err == nil {
		for _, e := range list {
			if err = s.keepExplainerRead(r.Context(), body.Sender, e.Task, e.Label, now); err != nil {
				break
			}
		}
	}
	if err != nil {
		slog.Error("explainers read all: " + err.Error())
		fail(w, 503, "the reads could not be kept")
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
