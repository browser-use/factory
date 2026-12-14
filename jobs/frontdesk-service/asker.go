package frontdesk

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// A task's asker is the desk id of the person who asked for it; empty for tasks nobody asked for through a desk. It lives
// beside the task so the task table stays as it was.

const askerSchema = `
CREATE TABLE IF NOT EXISTS task_askers (
	task_id TEXT PRIMARY KEY REFERENCES tasks(id),
	asker   TEXT NOT NULL
);`

func loadAskers(ctx context.Context, tx *sql.Tx, tasks []Task) error {
	index := map[string]*Task{}
	for i := range tasks {
		index[tasks[i].ID] = &tasks[i]
	}
	rows, err := tx.QueryContext(ctx, "SELECT task_id, asker FROM task_askers")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, asker string
		if err := rows.Scan(&id, &asker); err != nil {
			return err
		}
		if t := index[id]; t != nil {
			t.Asker = asker
		}
	}
	return rows.Err()
}

// setAsker records who asked for a task and announces the change; an empty asker clears it.
func (s *store) setAsker(ctx context.Context, id, asker string) error {
	if asker != "" && !deskName.MatchString(asker) {
		return errors.New("asker must be a desk id")
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var old string
	err = tx.QueryRowContext(ctx, "SELECT asker FROM task_askers WHERE task_id = ?", id).Scan(&old)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if old == asker {
		return nil
	}
	if asker == "" {
		_, err = tx.ExecContext(ctx, "DELETE FROM task_askers WHERE task_id = ?", id)
	} else {
		_, err = tx.ExecContext(ctx, "INSERT INTO task_askers (task_id, asker) VALUES (?, ?) ON CONFLICT(task_id) DO UPDATE SET asker = excluded.asker", id, asker)
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.announce(ctx, id)
	return nil
}

// claimAsker gives a task that has no asker its parent's (issue-m-7-build: issue-m-7's), else desk ("" for none), in one
// conditional write, so it never replaces an asker set meanwhile; it returns the asker the task has after it.
func (s *store) claimAsker(ctx context.Context, id, desk string) (string, error) {
	if desk != "" && !deskName.MatchString(desk) {
		return "", errors.New("asker must be a desk id")
	}
	parent, err := s.parentAsker(ctx, id)
	if err != nil {
		return "", err
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	if asker := cmp.Or(parent, desk); asker != "" {
		res, err := s.writer.ExecContext(ctx, "INSERT INTO task_askers (task_id, asker) VALUES (?, ?) ON CONFLICT(task_id) DO NOTHING", id, asker)
		if err != nil {
			return "", err
		}
		if n, err := res.RowsAffected(); err == nil && n > 0 {
			s.announce(ctx, id)
		}
	}
	var recorded string // what the task has now: the claim, or the asker it already had
	err = s.writer.QueryRowContext(ctx, "SELECT asker FROM task_askers WHERE task_id = ?", id).Scan(&recorded)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return recorded, err
}

// checkAsker refuses an asker given to the task write (the start and task commands) that is not a desk id in the registry,
// such as a session name (front-desk, factory-main), whose tasks would then show on no desk; empty is allowed and clears it.
func (s *store) checkAsker(asker string) error {
	if asker != "" && (!deskName.MatchString(asker) || s.deskKnown != nil && !s.deskKnown(asker)) {
		return fmt.Errorf("%q is not a desk in the registry (a desk's own start or task call needs no -asker)", asker)
	}
	return nil
}

// askerOf is who asked for the task with this name, aliases resolved; empty when nobody did through a desk.
func (s *store) askerOf(ctx context.Context, name string) string {
	asker, _ := s.askerOfStrict(ctx, name)
	return asker
}

// askerOfStrict is askerOf with the error of a lookup that failed.
func (s *store) askerOfStrict(ctx context.Context, name string) (string, error) {
	if s == nil {
		return "", nil
	}
	id, err := s.taskIDStrict(ctx, name)
	if err != nil || id == "" {
		return "", err
	}
	var asker string
	err = s.db.QueryRowContext(ctx, "SELECT asker FROM task_askers WHERE task_id = ?", id).Scan(&asker)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return asker, err
}

// parentAsker is the asker of the task whose id the named task extends (issue-m-7-build: issue-m-7), aliases
// resolved first; "" for none.
func (s *store) parentAsker(ctx context.Context, name string) (string, error) {
	id, err := s.taskIDStrict(ctx, name)
	if err != nil {
		return "", err
	}
	if id == "" {
		id = name // a task not started yet has no row
	}
	var asker string
	err = s.db.QueryRowContext(ctx, `SELECT asker FROM task_askers JOIN tasks ON tasks.id = task_id
		WHERE asker != '' AND substr(?, 1, length(task_id) + 1) = task_id || '-'
		ORDER BY length(task_id) DESC LIMIT 1`, id).Scan(&asker)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return asker, err
}

// askedBy says whether the named task was asked for by this sender's own desk.
func (s *store) askedBy(ctx context.Context, name, sender string) bool {
	own, ok := deskIDOf(sender)
	return ok && s.ownerOf(s.askerOf(ctx, name)) == own
}

func (s *store) ownerOf(id string) string {
	if s.deskOwner != nil {
		return s.deskOwner(id)
	}
	return id
}
