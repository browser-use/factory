package frontdesk

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"
)

func (s *server) followDeskChat(ctx context.Context) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	marks := map[string]string{}
	var lastSweep time.Time
	s.typedSince = time.Now() // a restart never reads older words against the cards open now
	for {
		now := time.Now()
		sweep := time.Since(lastSweep) >= time.Hour // once an hour every desk is read even unchanged, so a quiet conversation closes (conversationQuiet)
		for _, x := range s.desks.all() {
			if ctx.Err() != nil {
				return
			}
			mark := s.chatMarks(ctx, x)
			if mark == marks[x.id] && !sweep {
				continue
			}
			if err := s.syncDeskChat(ctx, x.id); err != nil {
				slog.Error("sync desk chat", "desk", x.id, "err", err)
			} else {
				marks[x.id] = mark
			}
		}
		if sweep {
			lastSweep = now
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *server) syncDeskChat(ctx context.Context, desk string) error {
	items := s.deskChat(ctx, desk)
	slices.Reverse(items)
	slices.SortStableFunc(items, func(a, b Item) int { return a.At.Compare(b.At) })
	lines := map[string]InboxLine{}
	for _, line := range s.cfg.store.inbox(ctx, desk) {
		lines[line.ID] = line
	}
	countQuestions := cardRuleAtLeast(cardRuleStage(s.cfg.home), "count")
	for _, it := range items {
		if countQuestions && !s.recordedQuestions[it.ID] && it.isDeskQuestionCandidate(s.typedSince.Add(-questionLookback)) {
			if question := chatQuestion(it.Text); question != "" {
				if err := s.cfg.store.recordChatQuestion(ctx, desk, it, question); err != nil {
					slog.Error("count desk question", "desk", desk, "reply", it.ID, "err", err)
				} else {
					s.recordedQuestions[it.ID] = true
				}
			}
		}
		if it.asks != "" && !it.Running && !it.Hidden && (it.At.After(s.typedSince) || it.EditedAt.After(s.typedSince)) {
			if err := s.tellAskLines(ctx, desk, it); err != nil {
				return err
			}
		}
		line := lines[it.ID]
		if it.Task == "" && line.Ref == nil || it.Hidden || !isPerson(it) || s.typed[it.ID] || it.Queued ||
			!it.At.After(s.typedSince) || !wordCounts(it.Sender) || !isAdmin(it.Sender) && !s.desks.ownedBy(it.Sender, desk) {
			continue
		}
		if _, err := s.typedAnswer(ctx, desk, it, line); err != nil {
			return err
		}
		s.typed[it.ID] = true
	}
	return s.closeConversations(ctx, desk, items)
}

// typedPick is the option of the card that the whole of a person's message names: its number, its words, its label, its
// label's first word or, when it is the only option, yes, ok or go. Words that name two options name none.
func (p postLine) typedPick(text string) (choice string, ok bool) {
	plain := func(s string) string {
		return strings.ToLower(strings.Trim(strings.Join(strings.Fields(s), " "), ".,!"))
	}
	text = plain(text)
	choices := p.Choices
	if len(choices) == 0 {
		choices = [][2]string{{"", cmp.Or(p.ApproveLabel, "Approve")}}
	}
	for _, name := range []func(i int) string{
		func(i int) string { return choices[i][0] },
		func(i int) string {
			if i < len(p.Words) {
				return p.Words[i]
			}
			return choices[i][0] + ": " + choices[i][1]
		},
		func(i int) string { return choices[i][1] },
		func(i int) string { first, _, _ := strings.Cut(strings.TrimSpace(choices[i][1]), " "); return first },
	} {
		found := 0
		for i := range choices {
			if text != "" && plain(name(i)) == text {
				found, choice = found+1, choices[i][0]
			}
		}
		if found > 0 {
			return choice, found == 1
		}
	}
	return choices[0][0], len(choices) == 1 && slices.Contains([]string{"yes", "ok", "go"}, text)
}

// takesTyped allows legacy needs cards, except ones that only their own buttons approve.
func (p postLine) takesTyped() bool {
	return p.Needs
}

// typedAnswer closes a card when the person's message picks its option, or records other words as changes when card-rule
// enables it and the task has just one open card. A message the desk filed into the thread answers only the desk's own ask.
func (s *server) typedAnswer(ctx context.Context, desk string, it Item, line InboxLine) (string, error) {
	if line.ChatOnly || line.Spoken || line.Side != nil || line.Ref != nil && line.Ref.Chat {
		return "", nil
	}
	chatAnswers := cardRulePart(s.cfg.home, "chat-answers")
	task := it.Task
	own := line.Task != "" && line.Task == task
	if chatAnswers {
		task = cmp.Or(s.cfg.store.taskID(ctx, task), task)
		own = own || line.Task != "" && task != "" && s.cfg.store.taskID(ctx, line.Task) == task
	}
	var open []openPost
	if line.Ref != nil {
		own = true
		p, err := s.cfg.store.openCardPost(ctx, line.Ref.Card)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if err == nil {
			open = append(open, openPost{postLine: p})
		}
	} else {
		var err error
		if open, err = s.cfg.store.openPosts(ctx, task); err != nil {
			return "", err
		}
	}
	var card postLine
	var choice string
	found := 0
	said := line.saidAt() // when the person said it, which a release from the queue does not move
	if said.IsZero() {
		said = it.At
	}
	for _, p := range open {
		if p.isTodo() || p.since >= said.UTC().Format(timeFormat) {
			continue
		}
		if c, ok := p.typedPick(it.Text); ok {
			found, card, choice = found+1, p.postLine, c
		}
	}
	chatMessage := ""
	if chatAnswers && own && it.Task != "" {
		if line.Ref != nil {
			var err error
			open, err = s.cfg.store.openPosts(ctx, task)
			if err != nil {
				return "", err
			}
		}
		if len(open) > 1 {
			return "", nil
		}
		if found == 0 && len(open) == 1 && it.ID != "" && strings.TrimSpace(it.Text) != "" {
			post := open[0]
			if (line.Ref == nil || line.Ref.Card == post.TS) && !post.isTodo() && post.takesTyped() && !post.Passkey &&
				post.since < said.UTC().Format(timeFormat) {
				card, found, chatMessage = post.postLine, 1, it.ID
			}
		}
	}
	switch {
	case found != 1:
		return "", nil
	case card.Passkey:
		return "", s.cfg.store.addMessage(ctx, desk, InboxLine{
			ID: fixedID("passkey-refusal-" + it.ID), At: time.Now().In(ist), Sender: deskLinesSender,
			Task: it.Task, Text: approveOnDashboard, ChatOnly: true,
		})
	case !own || !card.takesTyped() || !isAdmin(it.Sender) && !s.cfg.store.askedBy(ctx, card.taskName(), it.Sender):
		return "", nil
	}
	kind := "choose"
	if choice == "" {
		kind = "approve"
	}
	if chatMessage != "" {
		kind = "changes"
	}
	// with chat answers on, an option's words also stand only while the card is still the task's one open card, checked
	// under the answers lock, so a card posted meanwhile leaves both open for their buttons
	var onlyOpenTask string
	if chatMessage != "" || chatAnswers && own && it.Task != "" {
		onlyOpenTask = task
	}
	_, err := s.cfg.answers.answerPost(ctx, kind, card.TS, strings.TrimSpace(it.Text), choice, it.Sender, nil, chatMessage, onlyOpenTask)
	if errors.Is(err, unfrozenCard) {
		return "", s.cfg.store.addMessage(ctx, desk, InboxLine{
			ID: fixedID("unfrozen-card-refusal-" + it.ID), At: time.Now().In(ist), Sender: deskLinesSender,
			Task: it.Task, Text: err.Error(), ChatOnly: true,
		})
	}
	var refused *answerError
	if errors.As(err, &refused) { // answered meanwhile
		slog.Info("typed answer refused", "card", card.TS, "message", it.ID, "why", refused.msg)
		return "", nil
	}
	return card.TS, err
}
