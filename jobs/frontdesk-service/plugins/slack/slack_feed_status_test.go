package slack

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A lone failed look raises nothing; slackFeedFailures failed looks in a row raise the alert, even across a restart, and a good
// look starts the count again.
func TestFeedRaisesOnlyAfterFailedLooksInARow(t *testing.T) {
	dir := t.TempDir()
	raised := 0
	feed := func() *Feed {
		return &Feed{cfg: Config{Host: testStateHost{dir: dir}}, options: FeedOptions{Dir: dir, Failed: func(context.Context, string, error) error { raised++; return nil }}}
	}
	f := feed()
	look := func(err error) { f.setStatus(context.Background(), err) }
	blip := errors.New("dial tcp 169.254.169.254:443: connect: connection refused")

	look(blip)
	look(nil)
	if raised != 0 {
		t.Fatalf("one failed look raised %d alerts", raised)
	}
	for range slackFeedFailures - 1 {
		look(blip)
		f = feed() // a restart between looks keeps the count
	}
	if raised != 0 {
		t.Fatalf("%d failed looks raised %d alerts", slackFeedFailures-1, raised)
	}
	look(blip)
	if raised != 1 {
		t.Fatalf("%d failed looks raised %d alerts, want 1", slackFeedFailures, raised)
	}
	look(nil)
	look(blip)
	if raised != 1 {
		t.Fatalf("a failed look after a good one raised again: %d", raised)
	}
}

// When the count can't be written, a failed look raises the alert rather than never reaching slackFeedFailures.
func TestFeedRaisesWhenTheCountCannotBeKept(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(dir, nil, 0o600); err != nil { // a file where the state folder should be
		t.Fatal(err)
	}
	raised := 0
	f := &Feed{cfg: Config{Host: testStateHost{dir: dir}}, options: FeedOptions{Dir: dir, Failed: func(context.Context, string, error) error { raised++; return nil }}}
	f.setStatus(context.Background(), errors.New("refused"))
	if raised != 1 {
		t.Fatalf("raised %d alerts, want 1", raised)
	}
}
