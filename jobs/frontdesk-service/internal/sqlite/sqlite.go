// Package sqlite opens connections using the service's SQLite driver.
package sqlite

import (
	"database/sql"

	_ "modernc.org/sqlite"
)

func Open(dsn string) (*sql.DB, error) {
	return sql.Open("sqlite", dsn)
}
