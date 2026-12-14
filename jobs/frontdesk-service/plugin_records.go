package frontdesk

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

type scopedRecords struct {
	store  *store
	plugin string
}

func recordName(name string) error {
	if name == "" || len(name) > 255 {
		return fmt.Errorf("record name must be 1 to 255 bytes")
	}
	return nil
}

func (r scopedRecords) Read(ctx context.Context, stream string) ([][]byte, error) {
	if err := recordName(stream); err != nil {
		return nil, err
	}
	rows, err := r.store.db.QueryContext(ctx, `SELECT line FROM plugin_records WHERE plugin = ? AND stream = ? ORDER BY n`, r.plugin, stream)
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
func (r scopedRecords) Append(ctx context.Context, stream string, line json.RawMessage) error {
	if err := recordName(stream); err != nil {
		return err
	}
	if !json.Valid(line) {
		return errors.New("record must be valid JSON")
	}
	_, err := r.store.writer.ExecContext(ctx, `INSERT INTO plugin_records(plugin, stream, line) VALUES (?, ?, ?)`, r.plugin, stream, string(line))
	return err
}
func (r scopedRecords) Load(ctx context.Context, key string) (json.RawMessage, bool, error) {
	if err := recordName(key); err != nil {
		return nil, false, err
	}
	var value string
	err := r.store.db.QueryRowContext(ctx, `SELECT value FROM plugin_keyed_state WHERE plugin = ? AND key = ?`, r.plugin, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return json.RawMessage(value), true, nil
}
func (r scopedRecords) CompareAndSwap(ctx context.Context, key string, old, next json.RawMessage) (bool, error) {
	if err := recordName(key); err != nil {
		return false, err
	}
	if (old != nil && !json.Valid(old)) || (next != nil && !json.Valid(next)) {
		return false, errors.New("state must be valid JSON")
	}
	swapped := false
	err := writeLocked(ctx, r.store.writer, func(conn *sql.Conn) error {
		var value string
		err := conn.QueryRowContext(ctx, `SELECT value FROM plugin_keyed_state WHERE plugin = ? AND key = ?`, r.plugin, key).Scan(&value)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		exists := err == nil
		if (old == nil && exists) || (old != nil && (!exists || !bytes.Equal(old, []byte(value)))) {
			return nil
		}
		if next == nil {
			_, err = conn.ExecContext(ctx, `DELETE FROM plugin_keyed_state WHERE plugin = ? AND key = ?`, r.plugin, key)
		} else {
			_, err = conn.ExecContext(ctx, `INSERT INTO plugin_keyed_state(plugin, key, value) VALUES (?, ?, ?) ON CONFLICT(plugin, key) DO UPDATE SET value=excluded.value`, r.plugin, key, string(next))
		}
		if err == nil {
			swapped = true
		}
		return err
	})
	if err != nil {
		return false, err
	}
	return swapped, nil
}
