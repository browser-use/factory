package frontdesk

import (
	"context"
	"database/sql"
	"io"
	"path/filepath"
	"testing"
	"time"
)

// A store transaction that reads and then writes must not fail because an alert was written to the file in between.
func TestStoreTransactionsWaitForAlertWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	st, err := openStore(DefaultPlugins(), context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	raised := make(chan error, 1)
	err = inTx(context.Background(), st.writer, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow("SELECT COUNT(*) FROM tasks").Scan(&n); err != nil {
			return err
		}
		go func() {
			raised <- runAlertCommand(context.Background(), path, []string{"raise", "--key", "k", "--title", "t", "--source", "s", "--cause", "c", "--link", "L=https://example.com", "--review"}, io.Discard)
		}()
		time.Sleep(200 * time.Millisecond)
		_, err := tx.Exec("INSERT INTO tasks (id, title, updated) VALUES (?, ?, ?)", "t1", "T", "2026-11-08T00:00:00.000000000Z")
		return err
	})
	if err != nil {
		t.Fatalf("store write: %v", err)
	}
	if err := <-raised; err != nil {
		t.Fatalf("alert: %v", err)
	}
}
