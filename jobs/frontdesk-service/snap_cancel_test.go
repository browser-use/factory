package frontdesk

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A caller waiting for another's snapshot build gives up when its context ends.
func TestSnapshotWaitEndsWithContext(t *testing.T) {
	s := testStore(t)
	if _, err := s.snapshot(t.Context()); err != nil { // makes the turn
		t.Fatal(err)
	}
	s.snapshotTurn <- struct{}{} // a build in progress
	defer func() { <-s.snapshotTurn }()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := s.snapshot(ctx); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err %v, want the deadline", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("still waiting after its context ended")
	}
}
