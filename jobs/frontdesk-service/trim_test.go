package frontdesk

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The comparison log keeps 14 days: older lines go, newer ones and any without a time stay, in order.
func TestTrimLogKeepsTheLastDays(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch-compare.jsonl")
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, ist)
	old := `{"at":"2026-11-10T12:00:00+05:30","key":"a"}` + "\n" + `{"at":"2026-11-15T12:00:00+05:30","key":"a2"}` + "\n"
	kept := `{"at":"2026-11-20T12:00:00+05:30","key":"b"}` + "\n" + `{"key":"no time"}` + "\n" + `{"at":"2026-11-30T11:00:00+05:30","key":"c"}` + "\n"
	if err := os.WriteFile(path, []byte(old+kept), 0o600); err != nil {
		t.Fatal(err)
	}
	trimLog(path, watchKeep, now)
	if got, _ := os.ReadFile(path); string(got) != kept {
		t.Fatalf("got %q", got)
	}
	// only a line a day past the window starts a trim
	young := `{"at":"2026-11-16T00:00:00+05:30","key":"d"}` + "\n" + kept
	if err := os.WriteFile(path, []byte(young), 0o600); err != nil {
		t.Fatal(err)
	}
	trimLog(path, watchKeep, now)
	if got, _ := os.ReadFile(path); string(got) != young {
		t.Fatalf("trimmed early: %q", got)
	}
	trimLog(filepath.Join(t.TempDir(), "missing"), watchKeep, now) // nothing to do, and no file made
}
