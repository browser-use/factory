package frontdesk

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

const chatQuestionDelay = 5 * time.Minute
const chatQuestionMaxAge = time.Hour

func (d *desks) personalDesk(id string) bool {
	if id == primaryAdminLogin {
		return true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	index := d.find(id)
	if index < 0 {
		return false
	}
	record := d.records[index]
	return !record.Removed && record.Owner == "" && record.Loop == "" && wordCounts(record.Email)
}

func (s *server) followChatQuestions(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		if err := s.remindChatQuestions(ctx, time.Now()); err != nil {
			slog.Error("remind about chat questions", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *server) remindChatQuestions(ctx context.Context, now time.Time) error {
	cfg := readCardRule(s.cfg.home)
	if !cfg.partOn("chat-question-cards") {
		return nil
	}
	st := s.cfg.store
	rows, err := st.db.QueryContext(ctx, reportedQuestions+`SELECT reply_id, desk, task, question FROM questions
		WHERE carded = 0 AND at > ?3 AND at <= ?4 ORDER BY at, reply_id`,
		now.Add(-chatQuestionMaxAge).UTC().Format(timeFormat), now.UTC().Format(timeFormat),
		cfg.modTime.UTC().Format(timeFormat), now.Add(-chatQuestionDelay).UTC().Format(timeFormat))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var reply, desk, task, question string
		if err := rows.Scan(&reply, &desk, &task, &question); err != nil {
			return err
		}
		if !s.desks.personalDesk(desk) {
			continue
		}
		text := fmt.Sprintf("Your reply %s asked %s %q with no card. Post it now with frontdesk-service ask (skill front-desk, Cards and answers).", reply, desk, question)
		if err := st.addMessage(ctx, desk, InboxLine{ID: fixedID("chat-question-" + reply), At: now.In(ist), Sender: deskLinesSender, Task: task, Text: text}); err != nil {
			return err
		}
	}
	return rows.Err()
}
