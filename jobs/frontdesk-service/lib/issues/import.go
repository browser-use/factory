package issues

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var exportTables = [...]string{"issue", "review", "review_lane", "review_finding", "issue_state", "issue_state_history", "review_outcome", "deploy"}

type labels []string

func (l *labels) UnmarshalJSON(b []byte) error {
	var v []*string
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*l = nil
	for _, s := range v {
		if s == nil {
			return errors.New("pr_labels must not contain null")
		}
		*l = append(*l, *s)
	}
	if v != nil && *l == nil {
		*l = labels{}
	}
	return nil
}

type ImportCount struct {
	Table         string
	Read, Written int64
}

func (s *Store) Import(ctx context.Context, client *http.Client, from, token string, replace, dryRun bool) ([]ImportCount, error) {
	base, err := url.Parse(from)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("--from must be an HTTPS URL without credentials, query or fragment")
	}
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return nil, errors.New("invalid export token")
	}
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if replace {
		for index := len(exportTables) - 1; index >= 0; index-- {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+exportTables[index]); err != nil {
				return nil, err
			}
		}
	} else {
		for _, table := range exportTables {
			var present bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+`)`).Scan(&present); err != nil {
				return nil, err
			}
			if present {
				return nil, fmt.Errorf("%s is not empty; use --replace to replace the issue data", table)
			}
		}
	}
	counts := make([]ImportCount, 0, len(exportTables))
	for _, table := range exportTables {
		count := ImportCount{Table: table}
		err := importTable(ctx, tx, &noRedirect, base.JoinPath("admin", "factory", "export", table), token, &count)
		counts = append(counts, count)
		if err != nil {
			return counts, fmt.Errorf("%s: %w", table, err)
		}
	}
	if dryRun {
		return counts, tx.Rollback()
	}
	if err := tx.Commit(); err != nil {
		return counts, err
	}
	for index := range counts {
		counts[index].Written = counts[index].Read
	}
	return counts, nil
}

type importColumn struct{ name, kind string }

func importColumns(ctx context.Context, tx *sql.Tx, table string) ([]importColumn, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name, type FROM pragma_table_info(?1) ORDER BY cid`, table)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var columns []importColumn
	for rows.Next() {
		var column importColumn
		if err := rows.Scan(&column.name, &column.kind); err != nil {
			return nil, err
		}
		columns = append(columns, column)
	}
	return columns, rows.Err()
}

func importTable(ctx context.Context, tx *sql.Tx, client *http.Client, endpoint *url.URL, token string, count *ImportCount) error {
	columns, err := importColumns(ctx, tx, count.Table)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(columns))
	for _, column := range columns {
		names = append(names, quoteIdentifier(column.name))
	}
	if len(names) == 0 {
		return errors.New("target table is missing")
	}
	query := strings.Join([]string{"INSERT INTO", quoteIdentifier(count.Table), "(" + strings.Join(names, ",") + ")", "VALUES (" + strings.Repeat("?,", len(names)-1) + "?)"}, " ")
	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return errors.New("could not construct export request")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/x-ndjson")
	response, err := client.Do(request)
	if err != nil {
		return errors.New("export request failed")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("export returned HTTP %d", response.StatusCode)
	}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 64<<10), 8<<20)
	values := make([]any, len(columns))
	footer := false
	for scanner.Scan() {
		if footer {
			return errors.New("unexpected data after count footer")
		}
		var row map[string]json.RawMessage
		if json.Unmarshal(scanner.Bytes(), &row) != nil || row == nil {
			return fmt.Errorf("invalid JSON on line %d", count.Read+1)
		}
		if raw, ok := row["count"]; ok {
			var expected *int64
			if len(row) != 1 || json.Unmarshal(raw, &expected) != nil || expected == nil {
				return errors.New("invalid count footer")
			}
			if *expected != count.Read {
				return fmt.Errorf("count mismatch: footer=%d read=%d", *expected, count.Read)
			}
			footer = true
			continue
		}
		count.Read++
		if len(row) != len(columns) {
			return fmt.Errorf("unexpected columns on row %d", count.Read)
		}
		for index, column := range columns {
			value, err := column.decode(row[column.name])
			if err != nil || column.name == "id" && value == nil {
				return fmt.Errorf("invalid %s on row %d", column.name, count.Read)
			}
			values[index] = value
		}
		result, err := stmt.ExecContext(ctx, values...)
		if err != nil {
			return fmt.Errorf("insert row %d: %w", count.Read, err)
		}
		written, err := result.RowsAffected()
		if err != nil || written != 1 {
			return fmt.Errorf("row %d: expected one row written", count.Read)
		}
	}
	if scanner.Err() != nil {
		return errors.New("could not read export stream")
	}
	if !footer {
		return errors.New("missing count footer")
	}
	return nil
}

func quoteIdentifier(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

func (column importColumn) decode(raw json.RawMessage) (any, error) {
	if string(raw) == "null" {
		return nil, nil
	}
	switch column.kind {
	case "INTEGER":
		var value int64
		err := json.Unmarshal(raw, &value)
		return value, err
	case "REAL":
		var value float64
		err := json.Unmarshal(raw, &value)
		return value, err
	case "BOOLEAN":
		var value bool
		err := json.Unmarshal(raw, &value)
		return value, err
	}
	switch column.name {
	case "lanes", "failed_lanes", "pr_labels":
		var value labels
		return string(raw), json.Unmarshal(raw, &value)
	case "prs":
		var value []int32
		return string(raw), json.Unmarshal(raw, &value)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	switch column.kind {
	case "TIMESTAMP":
		stamp, err := time.Parse(time.RFC3339Nano, value)
		return storedTime(stamp), err
	case "BLOB":
		encoded, ok := strings.CutPrefix(value, `\x`)
		if !ok {
			return nil, errors.New("expected PostgreSQL hex bytea")
		}
		return hex.DecodeString(encoded)
	}
	return value, nil
}
