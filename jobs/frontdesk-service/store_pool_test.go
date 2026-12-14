package frontdesk

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"
)

// A read never waits for the writer: while a write transaction holds it, a page's read still answers at once from the
// read pool. Before the pool every read queued on the one connection behind it (task factory-cold-reads).
func TestReadsRunBesideAWrite(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	s.update(ctx, "pool", func(t *Task) { t.Title = "Pool" }, nil, "")
	held, release := make(chan struct{}), make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	defer free() // a failed check below still lets the write finish
	done := make(chan error, 1)
	go func() {
		done <- writeLocked(ctx, s.writer, func(c *sql.Conn) error {
			if _, err := c.ExecContext(ctx, "UPDATE tasks SET title = 'Pool, held' WHERE id = 'pool'"); err != nil {
				return err
			}
			close(held)
			<-release
			return nil
		})
	}()
	select {
	case <-held:
	case err := <-done:
		t.Fatalf("the write ended before it held the writer: %v", err)
	}
	read, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var title string
	if err := s.db.QueryRowContext(read, "SELECT title FROM tasks WHERE id = 'pool'").Scan(&title); err != nil {
		t.Fatalf("a read waited for the open write: %v", err)
	}
	if title != "Pool" {
		t.Fatalf("a read saw the uncommitted write: %q", title)
	}
	free()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(ctx, "SELECT title FROM tasks WHERE id = 'pool'").Scan(&title); err != nil || title != "Pool, held" {
		t.Fatalf("after the commit a read gave %q, %v", title, err)
	}
}

// Every write still goes through the one writer: the read pool refuses writes, and the writer stays a single connection,
// so transactions, migrations and the change counters (writes) behave as before.
func TestWritesStayOnTheWriter(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, "INSERT INTO tasks (id, title, updated) VALUES ('x', 'x', 'x')"); err == nil {
		t.Fatal("the read pool accepted a write")
	}
	if n := s.writer.Stats().MaxOpenConnections; n != 1 {
		t.Fatalf("the writer may open %d connections", n)
	}
	before, err := s.writes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.update(ctx, "w", func(t *Task) { t.Title = "W" }, nil, "")
	after, err := s.writes(ctx)
	if err != nil || after == before {
		t.Fatalf("a write did not move the change counter: %v → %v, %v", before, after, err)
	}
}
