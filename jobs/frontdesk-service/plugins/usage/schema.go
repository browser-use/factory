package usage

import (
	"context"
	"database/sql"

	"github.com/browser-use/factory/jobs/frontdesk-service/internal/sqltx"
)

const usageSchema = `
CREATE TABLE IF NOT EXISTS llm_usage (
	uid         TEXT PRIMARY KEY,
	at          TEXT NOT NULL, -- UTC, 2006-01-02T15:04:05.000Z
	service     TEXT NOT NULL,
	task        TEXT NOT NULL DEFAULT '',
	session     TEXT NOT NULL DEFAULT '', -- its name, else its id
	session_id  TEXT NOT NULL DEFAULT '',
	model       TEXT NOT NULL,
	input       INTEGER NOT NULL, -- never counts cached tokens, for every provider
	cache_read  INTEGER NOT NULL,
	cache_write INTEGER NOT NULL,
	output      INTEGER NOT NULL,
	source      TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS llm_usage_at ON llm_usage(at);
CREATE INDEX IF NOT EXISTS llm_usage_session ON llm_usage(session_id);
CREATE TABLE IF NOT EXISTS llm_usage_positions (
	source   TEXT PRIMARY KEY, -- a file's path (position: bytes read) or vm:<name> (position: unix time of its last full read)
	position INTEGER NOT NULL,
	name     TEXT NOT NULL DEFAULT '' -- a transcript's session name
);`

// CreateTables initializes usage within the local database bootstrap's write lock.
func CreateTables(ctx context.Context, conn *sql.Conn) error {
	_, err := conn.ExecContext(ctx, usageSchema)
	return err
}

// MigrateTables adds the legacy rollup columns without rewriting existing rows.
func MigrateTables(ctx context.Context, db *sql.DB) error {
	return sqltx.Run(ctx, db, func(tx *sql.Tx) error {
		// a fixed order, so a fresh database gets the same columns in the same order every time
		for _, c := range [][2]string{{"calls", "INTEGER NOT NULL DEFAULT 1"}, {"cost", "REAL"}} {
			col, def := c[0], c[1]
			var has int
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_table_info('llm_usage') WHERE name = ?", col).Scan(&has); err != nil {
				return err
			}
			if has == 0 {
				if _, err := tx.ExecContext(ctx, "ALTER TABLE llm_usage ADD COLUMN "+col+" "+def); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
