package frontdesk

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"testing"
)

func TestPluginRecordsIsolationAndClaim(t *testing.T) {
	ctx := context.Background()
	c := &registrationContext{home: t.TempDir()}
	a, closer, err := c.pluginContext("example/a").OpenRecords(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	b, closer2, err := c.pluginContext("example/b").OpenRecords(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer closer2.Close()
	if err := a.Append(ctx, "events", json.RawMessage(`{"n":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := a.Append(ctx, "events", json.RawMessage(`{"n":2}`)); err != nil {
		t.Fatal(err)
	}
	lines, err := a.Read(ctx, "events")
	if err != nil || len(lines) != 2 || string(lines[0]) != `{"n":1}` || string(lines[1]) != `{"n":2}` {
		t.Fatalf("lines %q: %v", lines, err)
	}
	lines, err = b.Read(ctx, "events")
	if err != nil || len(lines) != 0 {
		t.Fatalf("other plugin lines %q: %v", lines, err)
	}
	var wg sync.WaitGroup
	results := make(chan bool, 2)
	for _, records := range []PluginRecords{a, a} {
		wg.Add(1)
		go func(r PluginRecords) {
			defer wg.Done()
			ok, err := r.CompareAndSwap(ctx, "claim", nil, json.RawMessage(`1`))
			if err != nil {
				t.Error(err)
			}
			results <- ok
		}(records)
	}
	wg.Wait()
	close(results)
	count := 0
	for ok := range results {
		if ok {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("claims succeeded: %d", count)
	}
	value, found, err := a.Load(ctx, "claim")
	if err != nil || !found || !bytes.Equal(value, []byte("1")) {
		t.Fatalf("state %s, %v, %v", value, found, err)
	}
	_, found, err = b.Load(ctx, "claim")
	if err != nil || found {
		t.Fatalf("other state: %v, %v", found, err)
	}
	// B writes the same stream and key; each registration sees only its own.
	if err := b.Append(ctx, "events", json.RawMessage(`{"b":1}`)); err != nil {
		t.Fatal(err)
	}
	if ok, err := b.CompareAndSwap(ctx, "claim", nil, json.RawMessage(`"b"`)); err != nil || !ok {
		t.Fatalf("other plugin claim: %v, %v", ok, err)
	}
	if lines, err := b.Read(ctx, "events"); err != nil || len(lines) != 1 || string(lines[0]) != `{"b":1}` {
		t.Fatalf("b lines %q: %v", lines, err)
	}
	if lines, err := a.Read(ctx, "events"); err != nil || len(lines) != 2 {
		t.Fatalf("a lines after b wrote %q: %v", lines, err)
	}
	if v, found, err := b.Load(ctx, "claim"); err != nil || !found || string(v) != `"b"` {
		t.Fatalf("b state %s, %v, %v", v, found, err)
	}
	if v, _, err := a.Load(ctx, "claim"); err != nil || string(v) != "1" {
		t.Fatalf("a state after b wrote %s, %v", v, err)
	}
	ok, err := a.CompareAndSwap(ctx, "claim", json.RawMessage(`2`), nil)
	if err != nil || ok {
		t.Fatalf("wrong value deleted: %v, %v", ok, err)
	}
	ok, err = a.CompareAndSwap(ctx, "claim", value, nil)
	if err != nil || !ok {
		t.Fatalf("delete: %v, %v", ok, err)
	}
	if err := a.Append(ctx, "events", json.RawMessage(`invalid`)); err == nil {
		t.Fatal("invalid JSON accepted")
	}
}

func TestPluginRecordsDurableAcrossReopen(t *testing.T) {
	ctx := context.Background()
	c := &registrationContext{home: t.TempDir()}
	r, closer, err := c.pluginContext("example/durable").OpenRecords(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Append(ctx, "events", json.RawMessage(`{"n":1}`)); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.CompareAndSwap(ctx, "cursor", nil, json.RawMessage(`42`)); err != nil || !ok {
		t.Fatalf("store cursor: %v, %v", ok, err)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	r, closer, err = c.pluginContext("example/durable").OpenRecords(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	lines, err := r.Read(ctx, "events")
	if err != nil || len(lines) != 1 || string(lines[0]) != `{"n":1}` {
		t.Fatalf("reopened events %q: %v", lines, err)
	}
	value, found, err := r.Load(ctx, "cursor")
	if err != nil || !found || string(value) != `42` {
		t.Fatalf("reopened cursor %s, %v: %v", value, found, err)
	}
}

// A context cancelled after the last statement but before COMMIT must roll back, leaving the store writable.
func TestWriteLockedRollsBackOnFailedCommit(t *testing.T) {
	c := &registrationContext{home: t.TempDir()}
	r, closer, err := c.pluginContext("example/a").OpenRecords(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	st := r.(scopedRecords).store
	ctx, cancel := context.WithCancel(context.Background())
	err = writeLocked(ctx, st.writer, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `INSERT INTO plugin_keyed_state(plugin, key, value) VALUES ('example/a', 'k', '1')`)
		cancel()
		return err
	})
	if err == nil {
		t.Fatal("commit with a cancelled context succeeded")
	}
	if ok, err := r.CompareAndSwap(context.Background(), "k", nil, json.RawMessage(`2`)); err != nil || !ok {
		t.Fatalf("store not writable after the failed commit, or the cancelled write was kept: %v, %v", ok, err)
	}
}
