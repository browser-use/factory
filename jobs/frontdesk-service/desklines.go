package frontdesk

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// Desk lines: the service tells the desk that asked for a task (Admin's when nobody did) when a card of the task is posted,
// when it is answered, and when the task's worker has waited blocked with no card open for blockedGrace. Each is one line in
// the desk's inbox (messages.go), so it reaches the session through its frontdesk channel, also after a restart. The
// sender is never a person, so a line is data and never an approval.
const (
	deskLinesSender = "factory-cards"
	blockedGrace    = 2 * time.Minute // a worker posting its card right after it stops is not reported as waiting without one
	blockedEvery    = time.Hour       // a desk hears of a task's waiting worker at most this often, across runs and restarts
)

// tellDesk saves one line for the desk of the named task. Its id comes from the event, so telling an event again (a retry)
// adds nothing.
func (s *store) tellDesk(ctx context.Context, task, event, text string) error {
	desk := cmp.Or(s.askerOf(ctx, task), primaryAdminLogin)
	return s.tellDeskLine(ctx, desk, event, text)
}

func (s *store) tellDeskLine(ctx context.Context, desk, event, text string) error {
	line := InboxLine{ID: fixedID("desk-line-" + event), At: s.now().In(ist), Sender: deskLinesSender, Text: text}
	if err := s.addMessage(ctx, desk, line); err != nil {
		return fmt.Errorf("desk line %s for %s: %w", event, desk, err)
	}
	return nil
}

// tellCard tells the task's desk what its card row says now: posted, and answered once it is. It reads the row, not the
// write, so a retried write tells what an earlier failed try did not, and an answer saved before its post is told with it.
func (s *store) tellCard(ctx context.Context, ts string) error {
	var task, title, kind, answeredAt, answer, by, sender, chatAnswer, desk string
	err := s.db.QueryRowContext(ctx, `SELECT c.task, c.title, c.kind, c.answered_at, c.answer, c.answered_by, c.sender,
		COALESCE(c.chat_answer, ''), COALESCE(q.desk, '') FROM cards c LEFT JOIN chat_questions q ON q.card = c.ts WHERE c.ts = ?`, ts).
		Scan(&task, &title, &kind, &answeredAt, &answer, &by, &sender, &chatAnswer, &desk)
	if err != nil || task == "" {
		return err // no post yet: the post tells
	}
	what := cmp.Or(title, kind)
	if desk == "" {
		desk = cmp.Or(s.askerOf(ctx, task), primaryAdminLogin)
	}
	if err := s.tellDeskLine(ctx, desk, "posted-"+ts, fmt.Sprintf("card posted · %s · %s · %s%s", task, what, cardPage, ts)); err != nil {
		return err
	}
	if answeredAt == "" || answer == "replaced" { // a replaced card's successor tells its own post
		return nil
	}
	detail := answer + " by " + cmp.Or(sender, by, "unknown")
	if chatAnswer != "" {
		// the page reads the answer as the last field before the link (factory-ui CardLine), so the words hold no " · " and
		// no line break
		words := strings.ReplaceAll(strings.Join(strings.Fields(chatAnswer), " "), " · ", " – ")
		detail = "in chat: “" + firstRunes(words, 300) + "”"
	}
	return s.tellDeskLine(ctx, desk, "answered-"+ts, fmt.Sprintf("card answered · %s · %s · %s · %s%s", task, what, detail, cardPage, ts))
}

// reportRunes is the most of a report's note its message keeps, so the line stays under a desk message's size limit.
const reportRunes = 1500

// tellReport puts an --fyi in the chat of the task's desk as one message: "report posted · <task> · <title> · <id>/<media>
// ...", then its note. Only the task's own FYI files are named. Its id comes from the post's tag, so a retry adds nothing.
func (s *store) tellReport(ctx context.Context, task, tag, title, body string, ids []string) error {
	task = cmp.Or(s.taskID(ctx, task), task)
	files, err := s.reportFiles(ctx, task, ids)
	if err != nil {
		return err
	}
	title = strings.ReplaceAll(cmp.Or(title, task), " · ", " - ")
	return s.tellDesk(ctx, task, "report-"+tag, fmt.Sprintf("report posted · %s · %s · %s\n%s", task, title, strings.Join(files, " "), firstRunes(redact(strings.TrimSpace(body)), reportRunes)))
}

func (s *store) reportFiles(ctx context.Context, task string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, "SELECT id, type FROM task_images WHERE task_id = ? AND kind = 'fyi'", task)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	media := map[string]string{}
	for rows.Next() {
		var id, typ string
		if err := rows.Scan(&id, &typ); err != nil {
			return nil, err
		}
		media[id] = imageTypes[typ]
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var files []string
	for _, id := range ids {
		if media[id] != "" {
			files = append(files, id+"/"+media[id])
		}
	}
	return files, nil
}

// blockedRun is a session run (its claude agents id) seen blocked: since when, and whether its desk was told.
type blockedRun struct {
	id    string
	since time.Time
	told  bool
}

// toldBlockedSince says whether the desk got a worker waiting line for the task after since.
func (s *store) toldBlockedSince(ctx context.Context, desk, task string, since time.Time) (bool, error) {
	prefix := "worker waiting · " + task + " · "
	rows, err := s.messagesWhere(ctx, "desk = ? AND json_extract(line, '$.sender') = ? AND substr(json_extract(line, '$.text'), 1, length(?)) = ?",
		desk, deskLinesSender, prefix, prefix)
	return err == nil && len(rows) > 0 && rows[len(rows)-1].At.After(since), err
}

// tellBlocked tells a task's desk once when its worker has been blocked for blockedGrace with the task unfinished and no
// card open, unless the desk heard of the task within blockedEvery, the task declares a wait, or its thread asks the person.
// The first read only learns who is blocked already, so a restart of the service tells nothing old.
func (s *store) tellBlocked(ctx context.Context, sessions map[string]agent, tasks []Task, now time.Time) {
	first := s.blocked == nil
	seen := map[string]blockedRun{}
	for name, a := range sessions {
		if a.State != "blocked" {
			continue
		}
		run, ok := s.blocked[name]
		if !ok || run.id != a.ID { // a new run under the same name is a new wait
			run = blockedRun{id: a.ID, since: now, told: first}
		}
		seen[name] = run
	}
	s.blocked = seen
	var carded map[string]bool // read only when a task is due to be told, so a quiet poll reads no cards
	for _, t := range tasks {
		run, ok := seen[t.Session]
		if t.Session == "" || !ok || run.told || now.Sub(run.since) < blockedGrace || t.State != "running" {
			continue // running: unfinished and not closed (derive)
		}
		if carded == nil {
			var err error
			if carded, err = s.openCardTasks(ctx, ""); err != nil {
				slog.Error("open cards for blocked workers", "err", err) // unknown: tell nobody now, the next read tries again
				return
			}
		}
		if carded[t.ID] {
			continue // a card is open: the person already has it
		}
		desk := cmp.Or(s.askerOf(ctx, t.ID), primaryAdminLogin)
		told, err := s.toldBlockedSince(ctx, desk, t.ID, now.Add(-blockedEvery))
		if err != nil {
			slog.Error("blocked line history", "task", t.ID, "err", err) // the history is unknown, so the next read tries again
			continue
		}
		if !told && !s.waitUntil(ctx, t.ID).After(now) {
			err := s.tellDesk(ctx, t.ID, fmt.Sprintf("blocked-%s-%s-%d", t.ID, run.id, run.since.Unix()),
				fmt.Sprintf("worker waiting · %s · %s · session %s is blocked with no card open", t.ID, t.Title, t.Session))
			if err != nil {
				slog.Error(err.Error()) // not told: the next read tries again
				continue
			}
		}
		run.told = true
		seen[t.Session] = run
	}
}
