package frontdesk

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
)

// The append-only records that were JSON-lines files are tables of the same shape: one row per line, kept as the JSON it was
// written as, in order. Each table here is written and read only through appendRecord and records.
const recordSchema = `
CREATE TABLE IF NOT EXISTS plugin_records (
 n INTEGER PRIMARY KEY AUTOINCREMENT,
 plugin TEXT NOT NULL,
 stream TEXT NOT NULL,
 line TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS plugin_records_stream ON plugin_records(plugin, stream, n);
CREATE TABLE IF NOT EXISTS plugin_keyed_state (
 plugin TEXT NOT NULL,
 key TEXT NOT NULL,
 value TEXT NOT NULL,
 PRIMARY KEY(plugin, key)
);
CREATE TABLE IF NOT EXISTS ledger (
	n    INTEGER PRIMARY KEY AUTOINCREMENT,
	line TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS resume_pending (
	n    INTEGER PRIMARY KEY AUTOINCREMENT,
	line TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS resumed (
	n    INTEGER PRIMARY KEY AUTOINCREMENT,
	line TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS investigations (
	n    INTEGER PRIMARY KEY AUTOINCREMENT,
	line TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS reaped_waiting (
	n    INTEGER PRIMARY KEY AUTOINCREMENT,
	line TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS compare_reads (
	n    INTEGER PRIMARY KEY AUTOINCREMENT,
	line TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS verdicts (
	n    INTEGER PRIMARY KEY AUTOINCREMENT,
	line TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS promotions (
	n    INTEGER PRIMARY KEY AUTOINCREMENT,
	line TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS parity (
	n    INTEGER PRIMARY KEY AUTOINCREMENT,
	line TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS lanes (
	n    INTEGER PRIMARY KEY AUTOINCREMENT,
	line TEXT NOT NULL
);`

// recordFiles is each record table and the file it was, relative to home; openHomeStore copies a file in once. A strict
// file's readers refused a line that was not JSON, so its copy does too; the queues' readers skipped one, and so does theirs.
var recordFiles = []struct {
	table, file string
	strict      bool
}{
	{"ledger", "factory-notes/approvals.jsonl", true},
	{"resume_pending", ".local/state/approvals/resume-pending.jsonl", false},
	{"resumed", ".local/state/approvals/resumed.jsonl", false},
	{"investigations", ".local/state/approvals/investigate.jsonl", false},
}

// appendRecord writes v as the newest line of table.
func (s *store) appendRecord(ctx context.Context, table string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.writer.ExecContext(ctx, "INSERT INTO "+table+" (line) VALUES (?)", string(raw)) //nolint:gosec // table is one of the constant names above.
	return err
}

// records is every line of table, oldest first.
func (s *store) records(ctx context.Context, table string) ([][]byte, error) {
	return recordLines(ctx, s.db, table)
}

func recordLines(ctx context.Context, db dbReader, table string) ([][]byte, error) {
	rows, err := db.QueryContext(ctx, "SELECT line FROM "+table+" ORDER BY n")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out [][]byte
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return nil, err
		}
		out = append(out, []byte(line))
	}
	return out, rows.Err()
}

// recordsAs is every line of table decoded as T, oldest first. A line that does not decode is skipped, as the file readers
// did, and a read that fails is logged and reads as none.
func recordsAs[T any](ctx context.Context, st *store, table string) []T {
	raw, err := st.records(ctx, table)
	if err != nil {
		slog.Error(fmt.Sprintf("read %s: %v", table, err))
		return nil
	}
	var out []T
	for _, line := range raw {
		var v T
		if json.Unmarshal(line, &v) == nil {
			out = append(out, v)
		}
	}
	return out
}

func readRecordsAs[T any](ctx context.Context, st *store, table string) ([]T, error) {
	raw, err := st.records(ctx, table)
	if err != nil {
		return nil, err
	}
	out := make([]T, len(raw))
	for index, line := range raw {
		if err := json.Unmarshal(line, &out[index]); err != nil {
			return nil, fmt.Errorf("read %s line %d: %w", table, index+1, err)
		}
	}
	return out, nil
}

// openHomeStoreReadOnly opens tasks.db under home for reads only: no schema, no copy, no write. It works where the state
// directory is mounted read-only, as in a side chat, since the service keeps the WAL files in place.
func openHomeStoreReadOnly(ctx context.Context, home string) (*store, error) {
	// A lookup past its deadline must not read the database, because a read creates WAL files in the state directory.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := filepath.Join(home, ".local", "state", "front-desk", "tasks.db")
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return &store{db: db, writer: db, subs: map[*liveSub]struct{}{}}, nil
}

// openHomeStore opens tasks.db under home, the one store Litestream backs up, and copies in each record file once.
func openHomeStore(registrations []Registration, ctx context.Context, home string) (*store, error) {
	state := filepath.Join(home, ".local", "state", "front-desk")
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, err
	}
	st, err := openStore(registrations, ctx, filepath.Join(state, "tasks.db"))
	if err != nil {
		return nil, err
	}
	if err := importMessages(ctx, st.writer, state); err != nil {
		_ = st.close()
		return nil, fmt.Errorf("copy the desks' inbox files into messages: %w", err)
	}
	for _, r := range recordFiles {
		if err := importRecords(ctx, st.writer, r.table, filepath.Join(home, r.file), r.strict); err != nil {
			_ = st.close()
			return nil, fmt.Errorf("copy %s into %s: %w", r.file, r.table, err)
		}
	}
	return st, nil
}

// importRecords copies a record file into its table, every line exactly as written (blank lines hold nothing and are left
// out), while the table is empty: once, since nothing writes the file any more. A table with rows never reads the file, and a
// missing file has nothing to copy. The copy holds the write lock from its check to its last row, so two processes opening
// a new store at once copy it once between them.
func importRecords(ctx context.Context, db *sql.DB, table, path string, strict bool) error {
	empty := func(q interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}) (bool, error) {
		var n int
		err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n)
		return n == 0, err
	}
	if ok, err := empty(db); err != nil || !ok {
		return err
	}
	raw, err := os.ReadFile(path) //nolint:gosec // The record path is one of the fixed files above, under the operator home.
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return writeLocked(ctx, db, func(conn *sql.Conn) error {
		if ok, err := empty(conn); err != nil || !ok {
			return err
		}
		for i, line := range bytes.Split(raw, []byte("\n")) {
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			if !json.Valid(line) {
				if !strict {
					continue
				}
				return fmt.Errorf("line %d is not JSON", i+1)
			}
			if _, err := conn.ExecContext(ctx, "INSERT INTO "+table+" (line) VALUES (?)", string(line)); err != nil { //nolint:gosec // table is one of the constant names above.
				return err
			}
		}
		return nil
	})
}

// writeLocked runs fn in a transaction that takes the write lock at its start (BEGIN IMMEDIATE), waiting for it as long as
// the busy timeout allows, so a check fn makes still holds when it writes, whichever process opened the store.
func writeLocked(ctx context.Context, db *sql.DB, fn func(*sql.Conn) error) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	if err := fn(conn); err != nil {
		_, rerr := conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		return errors.Join(err, rerr)
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		// A failed commit (such as a cancelled context) must not return the connection to the pool mid-transaction.
		_, rerr := conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		return errors.Join(err, rerr)
	}
	return nil
}
