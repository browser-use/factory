package frontdesk

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// schemaRows lists sqlite_master as "type name" lines with their SQL.
func schemaRows(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	rows, err := db.Query(`SELECT type, name, COALESCE(sql, '') FROM sqlite_master`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var kind, name, text string
		if err := rows.Scan(&kind, &name, &text); err != nil {
			t.Fatal(err)
		}
		out[kind+" "+name] = text
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func openSchema(t *testing.T, path string, registrations []Registration) map[string]string {
	t.Helper()
	s, err := openStoreWithPlugins(context.Background(), path, registrations)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.close() }()
	return schemaRows(t, s.db)
}

func TestStoreDropsLegacyTaskStallTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	db, err := openTasksWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE task_stalls (task_id TEXT);
		CREATE TABLE card_rule_wait_actions (task TEXT);
		INSERT INTO task_stalls VALUES ('task');
		INSERT INTO card_rule_wait_actions VALUES ('task');`)
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("seed legacy tables: %v; close: %v", err, closeErr)
	}
	schema := openSchema(t, path, nil)
	for _, name := range []string{"table task_stalls", "table card_rule_wait_actions"} {
		if _, exists := schema[name]; exists {
			t.Errorf("migration retained %s", name)
		}
	}
}

// The software factory registrations add exactly their own tables to the store; the core adds the rest.
func ExportTestStoreSchemaFromRegistrations(t *testing.T, registrations []Registration) {
	full := openSchema(t, filepath.Join(t.TempDir(), "full.db"), registrations)
	core := openSchema(t, filepath.Join(t.TempDir(), "core.db"), nil)
	var added []string
	for name := range full {
		if _, ok := core[name]; !ok {
			added = append(added, name)
		}
	}
	for name, text := range core {
		if full[name] != text {
			t.Fatalf("%s differs with the software factory registrations:\nfull: %s\ncore: %s", name, full[name], text)
		}
	}
	tables := 0
	for _, name := range added {
		for _, want := range []string{"customer_outbox", "reply_clocks", "join_requests"} {
			if name == "table "+want {
				tables++
			}
		}
	}
	if tables != 3 {
		slices.Sort(added)
		t.Fatalf("the software factory registrations must add their three tables, added %v", added)
	}
}

// Opening an existing store without the software factory registrations keeps their tables and rows.
func ExportTestStoreKeepsPluginTablesWhenAbsent(t *testing.T, registrations []Registration) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	s, err := openStoreWithPlugins(context.Background(), path, registrations)
	if err != nil {
		t.Fatal(err)
	}
	before := schemaRows(t, s.db)
	if err := s.close(); err != nil {
		t.Fatal(err)
	}
	db, err := openTasksWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO customer_outbox (line) VALUES ('{"id":"old","text":"hello"}')`,
		`INSERT INTO reply_clocks (channel_id, ts, thread, channel, user, people, link, text) VALUES ('C1','1','1','channel','user','U1','link','old reply')`,
		`INSERT INTO join_requests (channel_id, name, card) VALUES ('C1','channel','1.1')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = openStoreWithPlugins(context.Background(), path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.close() }()
	if !reflect.DeepEqual(schemaRows(t, s.db), before) {
		t.Fatal("opening without the software factory registrations changed the schema")
	}
	for query, want := range map[string]string{
		`SELECT line FROM customer_outbox`: `{"id":"old","text":"hello"}`,
		`SELECT text FROM reply_clocks`:    "old reply",
		`SELECT name FROM join_requests`:   "channel",
	} {
		var got string
		if err := s.db.QueryRow(query).Scan(&got); err != nil || got != want {
			t.Fatalf("%s: got %q, error %v", query, got, err)
		}
	}
}
