package frontdesk

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

const prSchema = `
CREATE TABLE IF NOT EXISTS prs (
	repo      TEXT NOT NULL,
	number    INTEGER NOT NULL,
	task_id   TEXT NOT NULL REFERENCES tasks(id),
	head_sha  TEXT NOT NULL DEFAULT '',
	merge_sha TEXT NOT NULL DEFAULT '',
	state     TEXT NOT NULL DEFAULT 'open', -- open, merged or closed
	step      TEXT NOT NULL DEFAULT 'building',
	PRIMARY KEY (repo, number)
);`

// prRow is a pull request linked to a task, with what the last look at GitHub found.
type prRow struct {
	Repo     string
	Number   int
	TaskID   string
	HeadSHA  string
	MergeSHA string
	State    string
	Step     string
	seq      int64 // the row's rowid: pull requests linked later have higher ones
}

func (r prRow) key() prKey { return prKey{r.Repo, r.Number} }

// finished says the pull request can no longer change a step: closed, deployed, or merged in a repo whose deploys the
// tracker cannot see. linkedPRs leaves the same rows out of its unfinished list.
func (r prRow) finished() bool {
	return r.State == "closed" || r.State == "merged" && (r.Step == "deployed" || r.Repo != cloudRepo && r.Repo != factoryRepo)
}

type prKey struct {
	repo string
	n    int
}

// linkPR ties a pull request to a task and returns the task it is tied to: a pull request already tied to another task
// stays there.
func (s *store) linkPR(ctx context.Context, taskID, repo string, n int) (string, error) {
	s.writing.Lock()
	defer s.writing.Unlock()
	if _, err := s.writer.ExecContext(ctx, "INSERT OR IGNORE INTO prs (repo, number, task_id) VALUES (?, ?, ?)", repo, n, taskID); err != nil {
		return "", err
	}
	var owner string
	err := s.db.QueryRowContext(ctx, "SELECT task_id FROM prs WHERE repo = ? AND number = ?", repo, n).Scan(&owner)
	return owner, err
}

// prTask is the task a pull request is linked to and that task's session; both empty when it is linked to none.
func (s *store) prTask(ctx context.Context, repo string, n int) (id, session string, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT t.id, t.session FROM prs p JOIN tasks t ON t.id = p.task_id WHERE p.repo = ? AND p.number = ?", repo, n).Scan(&id, &session)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return id, session, err
}

func (s *store) savePR(ctx context.Context, r prRow) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	_, err := s.writer.ExecContext(ctx, "UPDATE prs SET head_sha = ?, merge_sha = ?, state = ?, step = ? WHERE repo = ? AND number = ?",
		r.HeadSHA, r.MergeSHA, r.State, r.Step, r.Repo, r.Number)
	return err
}

// linkedPRs lists the linked pull requests; unfinished keeps only those still moving: open, or merged and not yet deployed.
func (s *store) linkedPRs(ctx context.Context, unfinished bool) ([]prRow, error) {
	return readPRs(ctx, s.db, unfinished)
}

// readPRs is linkedPRs through db, a transaction or the store's connection.
func readPRs(ctx context.Context, db dbReader, unfinished bool) ([]prRow, error) {
	q, args := "SELECT repo, number, task_id, head_sha, merge_sha, state, step, rowid FROM prs", []any{}
	if unfinished {
		q += " WHERE repo != '' AND (state = 'open' OR (state = 'merged' AND step != 'deployed'))"
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []prRow
	for rows.Next() {
		var r prRow
		if err := rows.Scan(&r.Repo, &r.Number, &r.TaskID, &r.HeadSHA, &r.MergeSHA, &r.State, &r.Step, &r.seq); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// prRepos lists the repos that have a linked pull request.
func (s *store) prRepos(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT repo FROM prs WHERE repo != ''")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var repo string
		if err := rows.Scan(&repo); err != nil {
			return nil, err
		}
		out = append(out, repo)
	}
	return out, rows.Err()
}

func (s *store) linkedPR(ctx context.Context, repo string, n int) (prRow, bool, error) {
	var r prRow
	err := s.db.QueryRowContext(ctx, "SELECT repo, number, task_id, head_sha, merge_sha, state, step FROM prs WHERE repo = ? AND number = ?", repo, n).
		Scan(&r.Repo, &r.Number, &r.TaskID, &r.HeadSHA, &r.MergeSHA, &r.State, &r.Step)
	if err == sql.ErrNoRows {
		return r, false, nil
	}
	return r, err == nil, err
}

var stepOrder = map[string]int{"building": 0, "testing": 1, "deployed": 2}

type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

// dbReader is what *sql.DB and *sql.Tx share for reading.
type dbReader interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// taskOfBranch finds the open task whose id is the branch name, or its start before a slash or dash; the longest id wins.
func (s *store) taskOfBranch(ctx context.Context, branch string) string {
	var id string
	_ = s.db.QueryRowContext(ctx, `SELECT id FROM tasks WHERE (lower(id) = ?1 OR substr(?1, 1, length(id) + 1) IN (lower(id) || '/', lower(id) || '-'))
		AND id NOT IN (SELECT task_id FROM task_closed) ORDER BY length(id) DESC LIMIT 1`, strings.ToLower(branch)).Scan(&id)
	return id
}

// setPRSteps sets a step by hand on the task's merged pull requests, which is where a task's step comes from.
func (s *store) setPRSteps(ctx context.Context, taskID, step string) error {
	if _, ok := stepOrder[step]; !ok {
		return fmt.Errorf("step must be building, testing or deployed")
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	res, err := s.writer.ExecContext(ctx, "UPDATE prs SET step = ? WHERE task_id = ? AND state = 'merged'", step, taskID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("task %s has no merged pull request to set a step on; use -state done to finish it", taskID)
	}
	return nil
}

// link ties the pull request to the task unless the task has been given another session since the list was read; Front
// desk's writes take the same lock.
func (s *store) linkWorkerPR(ctx context.Context, track *tracker, taskID, session string, key prKey) error {
	s.workers.Lock()
	defer s.workers.Unlock()
	// only the session is needed: a full snapshot per pull request kept the store busy for a minute after every restart,
	// when every pull request a worker ever opened is linked again
	var now string
	err := s.db.QueryRowContext(ctx, "SELECT session FROM tasks WHERE id = ?", taskID).Scan(&now)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if now != session {
		return nil
	}
	row, known, err := s.linkedPR(ctx, key.repo, key.n)
	if err != nil {
		return err
	}
	if _, err := s.linkPR(ctx, taskID, key.repo, key.n); err != nil {
		return err
	}
	// after a restart every transcript is read from its start: a finished pull request found again has nothing to read
	if !known || !row.finished() {
		track.enqueue(key)
	}
	return nil
}
