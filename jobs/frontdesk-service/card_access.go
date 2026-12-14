package frontdesk

import "context"

func (s *server) mayAnswerCard(ctx context.Context, sender, ts string) bool {
	post, found, err := s.cfg.answers.post(ctx, ts)
	switch {
	case err != nil || !found:
		return s.desks.mayAct(sender)
	case post.Desk != "":
		return s.seesTask(ctx, sender, post.taskName()) &&
			(s.answerable(sender, post.Desk) || s.cfg.store.sharedTo(ctx, post, sender))
	default:
		return s.desks.mayAct(sender) && s.seesTask(ctx, sender, post.taskName())
	}
}

func (s *server) seesCard(ctx context.Context, who, ts string) bool {
	post, found, err := s.cfg.answers.post(ctx, ts)
	return err == nil && (!found || s.seesTask(ctx, who, post.taskName()))
}

func (s *server) seesTask(ctx context.Context, _ string, task string) bool {
	_, err := s.cfg.store.askerOfStrict(ctx, task)
	return err == nil
}
