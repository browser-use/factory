package frontdesk

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Link previews: Slack and other link unfurlers fetch an artifact link without a session. A page shows them a picture with
// a public title, its kind and its date only when someone marked it for preview (opt-in): at posting with ask --preview,
// or later with `frontdesk-service preview`. Everything else, every page from before this table included, has no preview.
// The public title is stored apart from the page, so the page's own title is never read for a preview.

const linkPreviewSchema = `
CREATE TABLE IF NOT EXISTS artifact_previews (
	id       TEXT PRIMARY KEY REFERENCES task_images(id),
	title    TEXT NOT NULL,
	kind     TEXT NOT NULL,
	at       TEXT NOT NULL
);`

// maxPreviewTitle bounds the public title, in characters.
const maxPreviewTitle = 120

// artifactID is a file's id: 12 random bytes in hex (addImage).
var artifactID = regexp.MustCompile(`^[0-9a-f]{24}$`)

// What a title may not name to be shown in public: an email, a domain or an amount of money.
var (
	titleEmail = regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.-]+`)
	// any name.tld, so file names such as start.ts are refused too: refusing more is the safe side
	titleDomain = regexp.MustCompile(`(?i)\b[\w-]+\.[a-z]{2,24}\b`)
	// a currency sign before or after a number, an upper-case currency code after one, or a money word
	titleAmount = regexp.MustCompile(`[$€£₹¥¢₩₽₺₪]\s*\d|\d\s*[$€£₹¥¢₩₽₺₪]|\d[\d,.]*\s*[A-Z]{3}\b|(?i)\d[\d,.]*\s*(k|m|bn|usd|eur|gbp|inr|cad|aud|jpy|chf|cny|credits?|dollars?|euros?|rupees?|bucks)\b`)
	// salesDesk names a desk whose tasks come from customers or sales work.
	salesDesk = regexp.MustCompile(`(?i)sales|customer`)
)

// linkPreviewRefusal says why a page of this task, under this public title, gets no preview; "" allows it. Every signal it
// cannot read refuses (fails closed): a task with no recorded asker, or a store that cannot answer. A refusal is final.
func (s *store) linkPreviewRefusal(ctx context.Context, task, title string) string {
	var asker, area string
	var customer int
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT asker FROM task_askers WHERE task_id = t.id), ''),
		COALESCE((SELECT area FROM task_area WHERE task_id = t.id), ''),
		COALESCE((SELECT customer FROM task_customer WHERE task_id = t.id), 0)
		FROM tasks t WHERE t.id = ?`, task).Scan(&asker, &area, &customer)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "unknown task"
	case err != nil:
		return "store unavailable"
	}
	return linkPreviewRule(asker, area, customer != 0, title)
}

// linkPreviewRule is the one rule: who asked for the task, its area, its customer mark, and what the public title names.
func linkPreviewRule(asker, area string, customer bool, title string) string {
	switch {
	case asker == "":
		return "task has no asker"
	case salesDesk.MatchString(asker):
		return "customer or sales desk"
	case customer:
		return "customer task"
	case salesDesk.MatchString(area):
		return "customer or sales area"
	case titleEmail.MatchString(title):
		return "title names an email"
	case titleDomain.MatchString(title):
		return "title names a domain"
	case titleAmount.MatchString(title):
		return "title names an amount"
	}
	return ""
}

// cleanPreviewTitle trims the title and refuses an empty, overlong or control-character one.
func cleanPreviewTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > maxPreviewTitle || !utf8.ValidString(title) ||
		strings.IndexFunc(title, unicode.IsControl) >= 0 {
		return "", errBadTitle
	}
	return title, nil
}

// linkPreviewKind is the kind the picture names for a file, as the Artifacts page's tabs do.
func linkPreviewKind(kind, typ string, mockup bool) string {
	switch media := imageTypes[typ]; {
	case kind == "approval" && mockup:
		return "Mock-up"
	case kind == "approval":
		return "Approval"
	case media == "html":
		return "Explainer"
	case media == "pdf":
		return "PDF"
	case media == "video":
		return "Video"
	}
	return "Image"
}

var (
	errNoArtifact = errors.New("no such artifact")
	errBadTitle   = fmt.Errorf("the public title is 1 to %d characters on one line", maxPreviewTitle)
)

// refusedError is a page the rule refuses, with the signal that refused it.
type refusedError struct{ signal string }

func (e refusedError) Error() string { return "no preview: " + e.signal }

// setLinkPreview marks one posted file for preview under a public title, unless the rule refuses it.
func (s *store) setLinkPreview(ctx context.Context, id, title string) (string, error) {
	title, err := cleanPreviewTitle(title)
	if err != nil {
		return "", err
	}
	if !artifactID.MatchString(id) {
		return "", errNoArtifact
	}
	var task, label, kind, typ string
	err = s.db.QueryRowContext(ctx, "SELECT task_id, label, kind, type FROM task_images WHERE id = ?", id).Scan(&task, &label, &kind, &typ)
	if errors.Is(err, sql.ErrNoRows) || strings.HasSuffix(label, " first screen") {
		return "", errNoArtifact
	}
	if err != nil {
		return "", err
	}
	signal := s.linkPreviewRefusal(ctx, task, title)
	if signal != "" {
		slog.Info("artifact_preview.refused", "artifact", id, "signal", signal)
		return "", refusedError{signal}
	}
	mockup := mockLabel.MatchString(label)
	if !mockup {
		if mockup, err = s.offersChoices(ctx, id); err != nil {
			return "", err
		}
	}
	shown := linkPreviewKind(kind, typ, mockup)
	s.writing.Lock()
	defer s.writing.Unlock()
	if _, err := s.writer.ExecContext(ctx, `INSERT INTO artifact_previews (id, title, kind, at) VALUES (?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET title = excluded.title, kind = excluded.kind, at = excluded.at`,
		id, title, shown, time.Now().UTC().Format(timeFormat)); err != nil {
		return "", err
	}
	// the title is not logged: the row keeps it, and logs leave the VM
	slog.Info("artifact_preview.set", "artifact", id, "task", task)
	return shown, nil
}

// clearLinkPreview takes a page's preview off. It never runs the rule, so it works whatever the task has become since; an
// id never marked, or already off, is off too.
func (s *store) clearLinkPreview(ctx context.Context, id string) error {
	if !artifactID.MatchString(id) {
		return errNoArtifact
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	if _, err := s.writer.ExecContext(ctx, "DELETE FROM artifact_previews WHERE id = ?", id); err != nil {
		return err
	}
	slog.Info("artifact_preview.off", "artifact", id)
	return nil
}

// offersChoices says whether a card that posted this file offers choices, which makes it a mock-up. Only marking reads
// the cards, never the public read.
func (s *store) offersChoices(ctx context.Context, id string) (bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT post FROM cards WHERE post LIKE ?", "%"+id+"%")
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	choices := false
	for rows.Next() {
		var raw string
		var p postLine
		if rows.Scan(&raw) == nil && json.Unmarshal([]byte(raw), &p) == nil && len(p.Choices) > 0 {
			choices = true
		}
	}
	return choices, rows.Err()
}

// LinkPreview is all a preview shows: the public title, the kind and the day the file was posted.
type LinkPreview struct {
	Title string `json:"title"`
	Kind  string `json:"kind"`
	Date  string `json:"date"`
}

// linkPreview reads one file's preview by its primary key; false for a wrong id, a page not marked, or one whose task the
// rule refuses now (a task marked customer after the page was marked).
func (s *store) linkPreview(ctx context.Context, id string) (LinkPreview, bool) {
	if !artifactID.MatchString(id) {
		return LinkPreview{}, false
	}
	var p LinkPreview
	var task, at string
	err := s.db.QueryRowContext(ctx, `SELECT p.title, p.kind, i.task_id, i.at FROM artifact_previews p
		JOIN task_images i ON i.id = p.id WHERE p.id = ?`, id).Scan(&p.Title, &p.Kind, &task, &at)
	if err != nil {
		// the same policy read as a marked page, so a miss takes about as long
		_ = s.linkPreviewRefusal(ctx, "", "")
		return LinkPreview{}, false
	}
	if s.linkPreviewRefusal(ctx, task, p.Title) != "" {
		return LinkPreview{}, false
	}
	posted := storedTime("image "+id, at)
	if posted.IsZero() {
		return LinkPreview{}, false
	}
	p.Date = posted.In(ist).Format("2 Jan 2006")
	return p, true
}

// artifactPreview serves GET /artifact-previews/{id} to the dashboard backend (the bearer key, like every route): the
// preview, or one 404 for every id without one, so a wrong id and a page not marked answer alike.
func (s *server) artifactPreview(w http.ResponseWriter, r *http.Request) {
	if s.cfg.store == nil {
		fail(w, 404, "no preview")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	p, ok := s.cfg.store.linkPreview(ctx, r.PathValue("id"))
	if !ok {
		fail(w, 404, "no preview")
		return
	}
	respond(w, 200, p)
}

// linkPreviewOffHandler is the admin socket's POST /artifact-previews/{id}/off: `frontdesk-service preview -off`.
func linkPreviewOffHandler(tasks *store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if tasks == nil {
			fail(w, 503, "tasks unavailable")
			return
		}
		switch err := tasks.clearLinkPreview(r.Context(), r.PathValue("id")); {
		case errors.Is(err, errNoArtifact):
			fail(w, 400, "an artifact id is 24 lowercase hex characters")
		case err != nil:
			fail(w, 503, err.Error())
		default:
			respond(w, 200, map[string]string{"id": r.PathValue("id"), "preview": "off"})
		}
	}
}

// linkPreviewHandler is the admin socket's POST /artifact-previews/{id}: `frontdesk-service preview` and ask --preview.
func linkPreviewHandler(tasks *store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Title string }
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil || tasks == nil {
			fail(w, 400, `body must be {"title"}`)
			return
		}
		kind, err := tasks.setLinkPreview(r.Context(), r.PathValue("id"), body.Title)
		var refused refusedError
		switch {
		case errors.As(err, &refused):
			fail(w, 409, err.Error())
		case errors.Is(err, errNoArtifact):
			fail(w, 404, err.Error())
		case errors.Is(err, errBadTitle):
			fail(w, 400, err.Error())
		case err != nil:
			fail(w, 503, err.Error())
		default:
			respond(w, 200, map[string]string{"id": r.PathValue("id"), "kind": kind})
		}
	}
}

const linkPreviewUsage = `usage: frontdesk-service preview <artifact id> -title "<public title>"
       frontdesk-service preview <artifact id> -off

Marks an already posted page for link previews: Slack then shows the public title, its kind and its date with a picture.
The page's own title is not used. The rule refuses customer and sales tasks, test desks, tasks with no asker, and a public
title naming an email, a domain or an amount, and a refusal is final.

-off takes the preview off in the service at once, whatever the task has become. Our side can still show the page's tags
for about a minute and its picture for about 6 minutes (caches); copies Slack or others already fetched stay.`

// runLinkPreview is `frontdesk-service preview`.
func runLinkPreview(socket string, args []string, out io.Writer) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New(linkPreviewUsage)
	}
	fs := flag.NewFlagSet("preview", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	title := fs.String("title", "", "")
	off := fs.Bool("off", false, "")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		return errors.New(linkPreviewUsage)
	}
	titled := false // -title given, even empty
	fs.Visit(func(f *flag.Flag) { titled = titled || f.Name == "title" })
	if titled == *off || (titled && *title == "") {
		return errors.New(linkPreviewUsage)
	}
	if *off {
		if _, err := postAdminReply(socket, "/artifact-previews/"+args[0]+"/off", []byte("{}")); err != nil {
			return err
		}
		_, err := fmt.Fprintf(out, "preview off: %s\n", args[0])
		return err
	}
	return postLinkPreview(socket, args[0], *title, out)
}

func postLinkPreview(socket, id, title string, out io.Writer) error {
	raw, err := json.Marshal(map[string]string{"title": title})
	if err != nil {
		return err
	}
	reply, err := postAdminReply(socket, "/artifact-previews/"+id, raw)
	if err != nil {
		return err
	}
	var r struct{ Kind string }
	_ = json.Unmarshal(reply, &r)
	_, err = fmt.Fprintf(out, "preview on: %s (%s)\n", id, r.Kind)
	return err
}
