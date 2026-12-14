package frontdesk

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// Notifications. Every message for a person goes through notify: it is kept for their Front desk pages (the bell's list,
// and a toast on a device without push) and pushed to every device of theirs, always. A device with push shows no toasts,
// so one notification never comes as both. Admin hears only of cards, live tasks, late changes and critical alerts
// (primaryAdminHears).

const notificationSchema = `
CREATE TABLE IF NOT EXISTS notifications (
	id       INTEGER PRIMARY KEY AUTOINCREMENT,
	at       TEXT NOT NULL,
	login    TEXT NOT NULL, -- who it is for; empty means whoever can see task_id
	task_id  TEXT NOT NULL DEFAULT '',
	severity TEXT NOT NULL, -- the kind: info is never pushed; live, done, needs, critical and late are
	title    TEXT NOT NULL, -- the plain title the list shows, with no prefix for the kind
	body     TEXT NOT NULL DEFAULT '', -- a push's second line; the list does not show it
	url      TEXT NOT NULL DEFAULT ''
);
-- a card's item and a task's Live item are found by their address
CREATE INDEX IF NOT EXISTS notifications_by_url ON notifications(url);
-- Remove the retired handoff table.
DROP TABLE IF EXISTS admin_handoffs;
-- Rows from before titles were kept plain carried the kind in the title, and a card's real title in the body. The list
-- keeps 30 days. The migration cutoff prevents rewriting later plain titles.
UPDATE notifications SET severity = 'live', title = substr(title, 7) WHERE at < '2026-11-07' AND severity = 'info' AND title LIKE 'Live: %';
UPDATE notifications SET title = body WHERE at < '2026-11-07' AND title LIKE 'Needs you: %' AND body <> '';
UPDATE notifications SET title = substr(title, 10) WHERE at < '2026-11-07' AND title LIKE 'Approve: %';
UPDATE notifications SET task_id = substr(url, 15) WHERE at < '2026-11-07' AND login <> '' AND task_id = '' AND url LIKE '/factory?task=%';
`

// notificationCleanup makes the rows from before one item per card like the ones notify keeps: a worker's reply
// on a card was an item of its own, and so was each hourly reminder. It reads the cards, so it runs after cardSchema. The list keeps 30 days.
const notificationCleanup = `
DELETE FROM notifications WHERE url LIKE '/factory?card=%&chat=1';
DELETE FROM notifications WHERE url LIKE '/factory?card=%' AND url NOT LIKE '%&%'
	AND id NOT IN (SELECT MAX(id) FROM notifications WHERE url LIKE '/factory?card=%' GROUP BY url);
DELETE FROM notifications WHERE url IN (SELECT '/factory?card=' || ts FROM cards WHERE answer = 'replaced');
`

// cardLink is the address of a card's bell item. A card has one item: a new notification at its address takes the earlier
// one's place, at the top of the list.
const cardLink = "/factory?card="

const (
	notificationsKept  = 30 * 24 * time.Hour
	notificationsShown = 50
)

// severities are the kinds of notification; the list shows each with its own icon. pushLabel is a push's second line when
// the notification has no body of its own.
var (
	severities = map[string]bool{"info": true, "live": true, "done": true, "needs": true, "critical": true, "late": true}
	pushLabel  = map[string]string{"live": "Live", "done": "Done", "needs": "Needs you", "critical": "Critical", "late": "Late"}
)

type notification struct {
	ID       int64     `json:"id"`
	At       time.Time `json:"at"`
	Severity string    `json:"severity"`
	Title    string    `json:"title"`
	Body     string    `json:"body"`
	URL      string    `json:"url"`
	Task     string    `json:"task"` // the task it is about, which the list names under the title; may be empty
	Login    string    `json:"-"`
	Tag      string    `json:"-"` // a push with the same tag replaces the earlier one on the device
	Quiet    bool      `json:"-"` // listed, never pushed
}

type notifier struct {
	db        *sql.DB                     // the store's read pool, for every read
	writer    *sql.DB                     // the store's one writer, for every write
	push      *pusher                     // nil means no devices
	canSee    func(who, task string) bool // whether a login may see a task
	ownerOf   func(task string) string    // the login a task's messages go to; nil means Admin
	openCards func(who string) int        // how many cards a login's page shows open
	mainInbox string                      // Factory main's inbox, which hears of the factory checks' critical lines; empty tells nobody
	now       func() time.Time            // nil means time.Now; tests set it
}

func newNotifier(db, writer *sql.DB, push *pusher, canSee func(who, task string) bool, openCards func(who string) int) *notifier {
	return &notifier{db: db, writer: writer, push: push, canSee: canSee, openCards: openCards}
}

func (n *notifier) clock() time.Time {
	if n.now != nil {
		return n.now()
	}
	return time.Now()
}

// loginFor is who a message about a task is for: its owner. Admin also hears of anything critical, as the person the
// factory reports to, so a critical message on a teammate's task goes to whoever can see the task.
func (n *notifier) loginFor(task, severity string) string {
	owner := n.owner(task)
	if owner != primaryAdminLogin && severity == "critical" {
		return ""
	}
	return owner
}

// owner is the login a task's messages go to.
func (n *notifier) owner(task string) string {
	if n.ownerOf == nil || task == "" {
		return primaryAdminLogin
	}
	return n.ownerOf(task)
}

func (n *notifier) visible(who string, x notification) bool {
	if who == primaryAdminLogin && !primaryAdminHears(x) {
		return false
	}
	if x.Login != "" {
		return x.Login == who
	}
	return x.Task != "" && n.canSee(who, x.Task)
}

// primaryAdminHears is whether a notification reaches Admin's list and devices: only a card posted for him (with its reminders
// and replies), a task going live, a change of his running late, and a
// critical alert, which the factory rules require to reach him (a production check failing, a customer or security
// problem). Reports, the factory checks' lines, other alerts and stalls stay where the page already shows them. Teammates
// hear everything as before.
func primaryAdminHears(x notification) bool {
	switch {
	case strings.HasPrefix(x.URL, cardLink), x.Severity == "live", x.Severity == "late":
		return true
	case x.Severity == "critical":
		return !factoryChecks[x.Task]
	}
	return false
}

// factoryChecks are the factory's own checks that notify: their critical lines (a session down and its restart failed, a
// stuck unit) are for Factory main, not Admin.
var factoryChecks = map[string]bool{"Watchdog": true, "Chat check": true, "Router check": true}

// tellMain puts a factory check's critical line into Factory main's inbox.
func (n *notifier) tellMain(x notification) {
	if n.mainInbox == "" || x.Severity != "critical" || !factoryChecks[x.Task] {
		return
	}
	line, _ := json.Marshal(map[string]string{"kind": "critical", "text": x.Task + ": " + x.Title, "at": x.At.Format(time.RFC3339)}) //nolint:errchkjson // Strings only.
	if err := appendLine(n.mainInbox, line); err != nil {
		slog.Error(fmt.Sprintf("notify: tell Factory main: %v", err))
	}
}

// wentLive tells Admin, once per task, that a task he asked for is live: its step turned deployed, which the page shows as
// Live. The notification itself is the record that he was told. A teammate's task is left as before.
func (n *notifier) wentLive(ctx context.Context, t Task) error {
	if n.owner(t.ID) != primaryAdminLogin {
		return nil
	}
	url := "/factory?task=" + quoteAll(t.ID)
	var told int
	// rows kept before /notify stopped taking live (Dec 2026) may be about the same task, and carry another body
	if err := n.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM notifications WHERE url = ? AND severity = 'live' AND body = ?", url, wentLiveBody).
		Scan(&told); err != nil || told > 0 {
		return err
	}
	_, err := n.notify(ctx, notification{Login: primaryAdminLogin, Severity: "live", Title: cleanText(cmp.Or(t.Title, t.ID), 200), Body: wentLiveBody,
		URL: url, Task: cleanText(t.ID, 100), Tag: "live-" + t.ID})
	return err
}

// wentLiveBody is a Live item's second line, which also tells it from any other live item about the task.
const wentLiveBody = "Shipped and live"

// notify keeps x for the pages to show, and pushes it to every device of whoever may see it, unless it is info or quiet.
// On a card it is the card's one item: it replaces the card's earlier item and those of every earlier version of it.
func (n *notifier) notify(ctx context.Context, x notification) (notification, error) {
	x.At = n.clock().UTC()
	err := inTx(ctx, n.writer, func(tx *sql.Tx) error {
		if card, ok := strings.CutPrefix(x.URL, cardLink); ok && slackTS.MatchString(card) {
			if _, err := tx.ExecContext(ctx, `WITH RECURSIVE older(ts) AS (
					SELECT ts FROM cards WHERE answer = 'replaced' AND answered_by = ?1
					UNION SELECT c.ts FROM cards c JOIN older o ON c.answered_by = o.ts WHERE c.answer = 'replaced')
				DELETE FROM notifications WHERE url = ?2 OR url IN (SELECT ?3 || ts FROM older)`, card, x.URL, cardLink); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, "INSERT INTO notifications (at, login, task_id, severity, title, body, url) VALUES (?, ?, ?, ?, ?, ?, ?)",
			x.At.Format(timeFormat), x.Login, x.Task, x.Severity, x.Title, x.Body, x.URL)
		if err != nil {
			return err
		}
		x.ID, err = res.LastInsertId()
		return err
	})
	if err != nil {
		return x, err
	}
	if _, err := n.writer.ExecContext(ctx, "DELETE FROM notifications WHERE at < ?", x.At.Add(-notificationsKept).Format(timeFormat)); err != nil {
		slog.Error(fmt.Sprintf("notifications: %v", err))
	}
	n.pushNotification(ctx, x, pushLabel[x.Severity])
	return x, nil
}

func (n *notifier) pushNotification(ctx context.Context, x notification, label string) {
	if label != "" && !x.Quiet && n.push != nil {
		body := x.Body
		if body == "" {
			body = label
			if x.Task != "" {
				body += " · " + x.Task
			}
		}
		m := pushMessage{Title: trimTo(x.Title, 120), Body: trimTo(body, 200), URL: x.URL, Tag: x.Tag}
		go n.push.sendTo(ctx, func(o pushSub) bool { return n.visible(o.Login, x) }, m, n.openCards)
	}
}

// recent is the newest notifications who may see, newest first.
func (n *notifier) recent(ctx context.Context, who string) ([]notification, error) {
	rows, err := n.db.QueryContext(ctx, "SELECT id, at, login, task_id, severity, title, body, url FROM notifications WHERE login = ? OR login = '' ORDER BY id DESC LIMIT 500", who)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var all []notification
	for rows.Next() {
		var x notification
		var at string
		if err := rows.Scan(&x.ID, &at, &x.Login, &x.Task, &x.Severity, &x.Title, &x.Body, &x.URL); err != nil {
			return nil, err
		}
		x.At, _ = time.Parse(timeFormat, at)
		all = append(all, x)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []notification{}
	for _, x := range all {
		if len(out) < notificationsShown && n.visible(who, x) {
			out = append(out, x)
		}
	}
	return out, nil
}

// notifications serves the viewer's recent notifications.
func (s *server) notifications(w http.ResponseWriter, r *http.Request) {
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	if s.notes == nil {
		fail(w, 503, "notifications unavailable")
		return
	}
	list, err := s.notes.recent(context.WithoutCancel(r.Context()), who)
	if err != nil {
		slog.Error(fmt.Sprintf("notifications: %v", err))
		fail(w, 503, "notifications unavailable")
		return
	}
	respond(w, 200, map[string]any{"as_of": time.Now().UTC(), "notifications": list})
}

// canSee is whether a login may see the task with this id.
func (s *server) canSee(who, id string) bool {
	t, err := s.cfg.store.task(context.Background(), id)
	return err == nil && len(s.desks.visibleTo(who, []Task{t})) == 1
}

// ownerOf is the login a task's messages go to: the teammate whose desk asked for it, otherwise Admin.
func (s *server) ownerOf(id string) string {
	return s.ownerIn(context.Background(), id)
}

// ownerIn is ownerOf within a request's context.
func (s *server) ownerIn(ctx context.Context, id string) string {
	return s.askerOwner(s.cfg.store.askerOf(ctx, id))
}

// askerOwner is the login the messages of a task this desk asked for go to.
func (s *server) askerOwner(asker string) string {
	return cmp.Or(s.desks.emailOf(asker), primaryAdminLogin)
}

// notifyHandler keeps a bell item for notifications, or a desk message for a task report.
func notifyHandler(n *notifier, tasks *store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Title    string   `json:"title"`
			Body     string   `json:"body"`
			URL      string   `json:"url"`
			Severity string   `json:"severity"`
			Tag      string   `json:"tag"`
			Task     string   `json:"task"`
			Files    []string `json:"files"`
			Report   bool     `json:"report"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil || strings.TrimSpace(body.Title) == "" {
			fail(w, 400, "body must be title, body, url, severity and tag")
			return
		}
		if !severities[body.Severity] || body.Severity == "live" && !body.Report {
			fail(w, 400, "severity must be info, done, needs, critical or late, or live on a report (a task's own Live item comes from its deploy)")
			return
		}
		if body.URL == "" {
			body.URL = "/factory"
		}
		if body.URL != "/factory" && !strings.HasPrefix(body.URL, "/factory?") || len(body.Tag) > 100 {
			fail(w, 400, "url must be a /factory page and tag at most 100 characters")
			return
		}
		ctx := context.WithoutCancel(r.Context())
		x := notification{Login: n.loginFor(body.Task, body.Severity), Severity: body.Severity, Title: cleanText(body.Title, 200),
			Body: cleanText(body.Body, 500), URL: body.URL, Tag: body.Tag, Task: cleanText(body.Task, 100)}
		if body.Report {
			// a known task's id stays as it is, since cleanText redacts an id of 32 token characters as a credential
			x.Task = cmp.Or(tasks.taskID(ctx, body.Task), x.Task)
			if !deskName.MatchString(x.Task) || x.Tag == "" {
				fail(w, 400, "a report goes in a task's thread: name its task (ask --task <id>) and a tag")
				return
			}
			if err := tasks.tellReport(ctx, x.Task, x.Tag, x.Title, body.Body, body.Files); err != nil {
				slog.Error("post report", "task", x.Task, "err", err)
				fail(w, 500, "the report was not kept")
				return
			}
			x.URL = "/factory?task=" + quoteAll(x.Task)
			if x.Severity != "live" { // a production report is told in its thread; the task's own Live item is pushed (wentLive)
				n.pushNotification(ctx, x, pushLabel[x.Severity])
			}
			respond(w, 200, map[string]bool{"posted": true})
			return
		}
		x, err := n.notify(ctx, x)
		if err != nil {
			slog.Error(fmt.Sprintf("notify: %v", err))
			fail(w, 500, "the notification was not kept")
			return
		}
		n.tellMain(x)
		respond(w, 200, map[string]int64{"id": x.ID})
	}
}

// cardNotifyHandler is the notification of a card just posted. It needs no key, so a side chat's card notifies like any other:
// the caller names only the card, and the words, the kind and the link all come from what was posted.
func cardNotifyHandler(tasks *store, n *notifier) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ts := r.PathValue("ts")
		p, err := tasks.openCardPost(context.WithoutCancel(r.Context()), ts)
		if err != nil {
			fail(w, 404, "no open card "+ts)
			return
		}
		title := p.Title
		if title == "" {
			title = strings.TrimSpace(p.Said)
		}
		if title == "" {
			title = p.Feature
		}
		severity := "needs"
		if p.Critical {
			severity = "critical"
		}
		ctx := context.WithoutCancel(r.Context())
		login := n.loginFor(p.taskName(), severity)
		x, err := n.notify(ctx, notification{Login: login, Severity: severity, Title: cleanText(title, 200),
			Body: cleanText(p.Note, 500), URL: "/factory?card=" + ts, Tag: ts, Task: cleanText(p.taskName(), 100),
			Quiet: !p.Critical && n.remindsLater(ctx, cmp.Or(login, n.owner(p.taskName()))) && tasks.replacesFreshCard(ctx, ts)})
		if err != nil {
			slog.Error(fmt.Sprintf("notify: %v", err))
			fail(w, 500, "the notification was not kept")
			return
		}
		respond(w, 200, map[string]int64{"id": x.ID})
	}
}

// remindsLater is whether a login's open cards are pushed again (reminders.go): only then may a card skip its first push,
// since a reminder will carry it.
func (n *notifier) remindsLater(ctx context.Context, login string) bool {
	choice, err := n.reminder(ctx, login)
	return err == nil && reminderEvery[choice] > 0
}

// renotifyEvery is how long a worker that has the person's words on a card may stay silent before the card's reminders
// resume.
const renotifyEvery = time.Hour

// renotifyCards sends each open card's notification again as often as its person chose (reminders.go). The card's last
// notification is the record of when it was sent, so nothing else is kept.
func (s *server) renotifyCards(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		for _, a := range s.openApprovals(context.WithoutCancel(ctx)) {
			// the worker has the person's words: its answer comes to the bell, unless it stays silent for this long
			if a.ChatFrom == "person" && time.Since(a.ChatAt) < renotifyEvery {
				continue
			}
			if err := s.notes.again(context.WithoutCancel(ctx), a); err != nil {
				slog.Error(fmt.Sprintf("renotify %s: %v", a.ID, err))
			}
		}
	}
}

// again repeats the card's last notification once it is as old as its person's reminder choice, saying how long the card
// has waited; on never it does nothing. It has no tag, so the device alerts again instead of quietly replacing the
// earlier one. A card whose notification failed or is gone counts from its post and is sent as a plain ask.
func (n *notifier) again(ctx context.Context, card Approval) error {
	first, _, _ := strings.Cut(card.Text, "\n")
	x := notification{Severity: "needs", Title: cmp.Or(card.Title, first, card.Feature), URL: cardLink + card.ID,
		Task: cmp.Or(card.Task, card.Feature)}
	last := card.At
	var at string
	err := n.db.QueryRowContext(ctx, "SELECT at, task_id, severity, title FROM notifications WHERE url = ? ORDER BY id DESC LIMIT 1", x.URL).
		Scan(&at, &x.Task, &x.Severity, &x.Title)
	x.Login = n.loginFor(x.Task, x.Severity)
	if len(card.SharedWith) > 0 { // handed over: it reminds its teammate alone (share.go)
		x.Login = card.SharedWith[0]
	}
	if err == nil {
		last, err = time.Parse(timeFormat, at)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	// a critical card on a teammate's task reaches everyone who can see it; it reminds as its owner chose
	choice, err := n.reminder(ctx, cmp.Or(x.Login, n.owner(x.Task)))
	if err != nil {
		return err
	}
	if every := reminderEvery[choice]; every == 0 || n.clock().Sub(last) < every {
		return nil
	}
	x.Body = "Waiting " + shortDuration(int64(n.clock().Sub(card.At).Seconds()))
	_, err = n.notify(ctx, x)
	return err
}
