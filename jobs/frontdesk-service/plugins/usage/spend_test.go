package usage

import (
	"testing"
	"time"
)

func TestSpendEmpty(t *testing.T) {
	r := fixtureCalendar.SpendOf(nil, 30, time.Now())
	if r.AllFrom != "" || r.Days == nil || r.Tasks == nil || r.Models == nil || r.Services == nil {
		t.Fatalf("empty = %+v", r)
	}
}
