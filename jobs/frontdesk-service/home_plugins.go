package frontdesk

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// checkHomePlugins records the daemon's composition and refuses to omit a plugin
// that has previously served this home. Commands and workers do not call it.
func checkHomePlugins(ctx context.Context, home string, registrations []Registration) error {
	path := tasksDB(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	db, err := openTasksWriter(path)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	return writeLocked(ctx, db, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS home_plugins (name TEXT PRIMARY KEY, first_seen TEXT NOT NULL)`); err != nil {
			return err
		}
		current := make(map[string]bool, len(registrations))
		for _, r := range registrations {
			current[r.descriptor.Name] = true
		}
		rows, err := conn.QueryContext(ctx, `SELECT name FROM home_plugins ORDER BY name`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		var missing []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			if !current[name] {
				missing = append(missing, name)
			}
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return err
		}
		if len(missing) > 0 {
			return fmt.Errorf("cannot serve home: previously registered plugins missing: %s", strings.Join(missing, ", "))
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		for _, r := range registrations {
			if _, err := conn.ExecContext(ctx, `INSERT OR IGNORE INTO home_plugins (name, first_seen) VALUES (?, ?)`, r.descriptor.Name, now); err != nil {
				return err
			}
		}
		return nil
	})
}
