package outbox

import (
	"testing"
	"time"
)

// A post the service stopped in the middle of is reported once, after two minutes, and never retried.
func TestUnsettledPosts(t *testing.T) {
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	lines := [][]byte{
		[]byte(`{"sending":"a","at":"` + at(time.Hour) + `"}`), []byte(`{"sent":"a"}`),
		[]byte(`{"sending":"b","at":"` + at(time.Hour) + `"}`), []byte(`{"failed":"b"}`),
		[]byte(`{"sending":"c","at":"` + at(time.Hour) + `"}`),
		[]byte(`{"sending":"d","at":"` + at(time.Minute) + `"}`),
		[]byte(`{"id":"e","text":"draft"}`),
	}
	if got := Unsettled(lines, now); len(got) != 1 || got[0] != "c" {
		t.Fatalf("%v", got)
	}
}
