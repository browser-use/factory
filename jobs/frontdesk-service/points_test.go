package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runPoints(t *testing.T, st *store, now time.Time, args ...string) (string, error) {
	t.Helper()
	known := func(id string) bool { return id == "bob" || id == "bob-rudolf" || id == "admin" }
	var out bytes.Buffer
	err := runPointsCommand(context.Background(), st, known, args, &out, now)
	return out.String(), err
}

func TestPointsRejectsValuesOutsideTheGuide(t *testing.T) {
	st := spendStore(t)
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	for _, p := range []string{"0", "0.25", "5.5", "6", "-1", "1.2", "x", "", "NaN", "Inf"} {
		if _, err := runPoints(t, st, now, "add", "--desk", "bob", "--task", "t-"+p, "--points", p, "--reason", "r"); err == nil {
			t.Errorf("--points %q accepted", p)
		}
	}
	for _, p := range []string{"0.5", "1", "1.5", "2", "3", "4.5", "5"} {
		if _, err := runPoints(t, st, now, "add", "--desk", "bob", "--task", "ok-"+p, "--points", p, "--reason", "r"); err != nil {
			t.Errorf("--points %q: %v", p, err)
		}
	}
	bad := [][]string{
		{"add", "--desk", "nobody", "--task", "a", "--points", "1", "--reason", "r"},                              // unknown desk
		{"add", "--desk", "bob", "--task", "A B", "--points", "1", "--reason", "r"},                               // bad task id
		{"add", "--desk", "bob", "--task", "a", "--points", "1"},                                                  // no reason
		{"add", "--desk", "bob", "--task", "a", "--points", "1", "--reason", "two\nlines"},                        // reason not one line
		{"add", "--desk", "bob", "--task", "a", "--points", "1", "--reason", "\nhello\n"},                         // not even when trimmed
		{"add", "--desk", "bob", "--task", "a", "--points", "1", "--reason", "r", "--at", "2026-11-21T00:00:00Z"}, // future
		{"add", "--desk", "bob", "--task", "a", "--points", "1", "--reason", "r", "extra"},
		{"remove", "--desk", "bob"},
	}
	for _, a := range bad {
		if _, err := runPoints(t, st, now, a...); err == nil {
			t.Errorf("%q accepted", a)
		}
	}
}

func TestPointsScoreATaskOnceAndDoubleOnlyOnPurpose(t *testing.T) {
	st := spendStore(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	out, err := runPoints(t, st, now, "add", "--desk", "bob", "--task", "acme-deal", "--points", "3", "--reason", "big contract signed", "--link", "https://example.com/x")
	if err != nil || !strings.HasPrefix(out, "added pt_") {
		t.Fatalf("add = %q, %v", out, err)
	}
	id := strings.TrimSuffix(strings.Fields(out)[1], ":")
	// the same task again, even with other points, adds nothing
	out, err = runPoints(t, st, now.Add(time.Hour), "add", "--desk", "bob", "--task", "acme-deal", "--points", "5", "--reason", "again")
	if err != nil || !strings.Contains(out, "already scored: "+id) || !strings.Contains(out, "--double "+id) {
		t.Fatalf("second add = %q, %v", out, err)
	}
	// the same task on another desk is its own work
	if out, err := runPoints(t, st, now, "add", "--desk", "bob-rudolf", "--task", "acme-deal", "--points", "1", "--reason", "r"); err != nil || !strings.HasPrefix(out, "added") {
		t.Fatalf("other desk = %q, %v", out, err)
	}
	// doubling takes the entry as it is
	if _, err := runPoints(t, st, now, "add", "--double", id, "--points", "5", "--reason", "customer expanded"); err == nil {
		t.Error("--double with --points accepted")
	}
	if _, err := runPoints(t, st, now, "add", "--double", "pt_000000000000", "--reason", "x"); err == nil {
		t.Error("doubling an unknown entry accepted")
	}
	out, err = runPoints(t, st, now.Add(2*time.Hour), "add", "--double", id, "--reason", "customer expanded to 3 teams")
	if err != nil || !strings.HasPrefix(out, "doubled "+id+": 3 more points") {
		t.Fatalf("double = %q, %v", out, err)
	}
	dbl := strings.TrimSuffix(strings.TrimPrefix(strings.Fields(out)[len(strings.Fields(out))-1], "("), ")")
	// once only, and never a doubling of a doubling
	if out, err := runPoints(t, st, now, "add", "--double", id, "--reason", "again"); err != nil || !strings.HasPrefix(out, "already doubled: "+dbl) {
		t.Errorf("second double = %q, %v", out, err)
	}
	if _, err := runPoints(t, st, now, "add", "--double", dbl, "--reason", "x"); err == nil {
		t.Error("doubling a doubling accepted")
	}
	list, err := st.pointsList(ctx, "bob", now.Add(-time.Hour))
	if err != nil || len(list) != 2 || list[0].Halves != 6 || list[1].Halves != 6 || list[1].Doubles != id || list[0].Link != "https://example.com/x" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	out, err = runPoints(t, st, now, "list", "--desk", "bob")
	if err != nil || strings.Count(out, "\n") != 2 || !strings.Contains(out, "acme-deal (doubles "+id+")") {
		t.Errorf("list = %q, %v", out, err)
	}
	// --at dates earlier work
	if _, err := runPoints(t, st, now, "add", "--desk", "bob", "--task", "old", "--points", "0.5", "--reason", "r", "--at", "2026-11-16T09:00:00-08:00"); err != nil {
		t.Fatal(err)
	}
	got, err := st.scores(ctx, []string{"bob", "bob-rudolf"}, now.AddDate(0, 0, -15))
	if err != nil {
		t.Fatal(err)
	}
	want := []pointsQuarter{{time.Date(2026, 11, 16, 17, 0, 0, 0, time.UTC), 0.5}, {now, 4}, {now.Add(2 * time.Hour), 3}}
	if len(got) != len(want) {
		t.Fatalf("scores = %+v, want %+v", got, want)
	}
	for i := range want {
		if !got[i].At.Equal(want[i].At) || got[i].N != want[i].N {
			t.Errorf("scores[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	// only the window the page shows
	if got, _ := st.scores(ctx, []string{"bob"}, now.Add(-time.Hour)); len(got) != 2 || got[0].N != 3 {
		t.Errorf("window = %+v", got)
	}
	// the best day: 20 Nov has 6 points on bob (3 and its doubling); 16 Nov's 0.5 is less
	best, err := st.bestDay(ctx, []string{"bob"}, -8*60)
	if err != nil || best == nil || best.Day != "2026-11-20" || best.N != 6 {
		t.Errorf("best = %+v, %v", best, err)
	}
	if best, err := st.bestDay(ctx, []string{"nobody"}, 0); best != nil || err != nil {
		t.Errorf("no points: best = %+v, %v", best, err)
	}
}

func TestBestDayCountsInTheViewersZoneAndFollowsNewEntries(t *testing.T) {
	st := spendStore(t)
	ctx := context.Background()
	add := func(task, at string, halves int) {
		t.Helper()
		ts, _ := time.Parse(time.RFC3339, at)
		if _, _, err := st.addPoints(ctx, pointsEntry{ID: newPointsID(), Desk: "bob", Task: task, Halves: halves, Reason: "r", At: ts}); err != nil {
			t.Fatal(err)
		}
	}
	add("a", "2026-11-18T06:00:00Z", 6) // 17 Nov in PT, 18 Nov in UTC and India
	add("b", "2026-11-18T20:00:00Z", 4) // 18 Nov in PT and UTC, 19 Nov 01:30 in India
	add("c", "2026-11-19T10:00:00Z", 4) // 19 Nov everywhere
	for offset, want := range map[int]pointsBest{-8 * 60: {"2026-11-17", 3}, 0: {"2026-11-18", 5}, 330: {"2026-11-19", 4}} {
		if b, err := st.bestDay(ctx, []string{"bob"}, offset); err != nil || b == nil || *b != want {
			t.Errorf("offset %d: best = %+v, %v, want %+v", offset, b, err, want)
		}
	}
	var m bestMemo
	b, _ := m.get(ctx, st, []string{"bob"}, 0)
	add("d", "2026-11-20T10:00:00Z", 12)
	if b2, err := m.get(ctx, st, []string{"bob"}, 0); err != nil || b2 == nil || b2.Day != "2026-11-20" || b2.N != 6 || b.N != 5 || b.Day != "2026-11-18" {
		t.Errorf("after a new entry: %+v (before %+v), %v", b2, b, err)
	}
}

func TestActivityShowsTheScoreOfTheViewersOwnDesks(t *testing.T) {
	st := spendStore(t)
	ctx := context.Background()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "desks.json"), []byte(`[{"id":"bob","name":"Bob","email":"bob@staff.example.com","port":0},
{"id":"bob-rudolf","owner":"bob","loop":"rudolf","name":"Rudolf","email":"bob@staff.example.com","port":0,"removed":true},
{"id":"lena","name":"Lena","email":"lena@staff.example.com","port":0}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	allowed := filepath.Join(dir, "allowed")
	if err := os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Noon UTC yesterday keeps the seeded entries on one UTC day, so the best-day sum holds at any hour.
	at := time.Now().Truncate(24 * time.Hour).Add(-12 * time.Hour)
	for i, e := range []pointsEntry{{Desk: "bob", Task: "a", Halves: 4}, {Desk: "bob-rudolf", Task: "b", Halves: 1}, {Desk: "lena", Task: "c", Halves: 10}, {Desk: "admin", Task: "d", Halves: 3}, {Desk: "gone", Task: "e", Halves: 2}} {
		e.ID, e.Reason, e.At = newPointsID(), "r", at.Add(time.Duration(i)*time.Minute)
		if _, _, err := st.addPoints(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	h := newDeskHandler(t, config{key: "k", login: "admin", allowedIPs: allowed, store: st, desksDir: state})
	for who, n := range map[string]float64{"bob@staff.example.com": 2.5, "lena@staff.example.com": 5, "admin": 1.5, "kim@staff.example.com": 0,
		// a login whose name matches a desk of another email sees none of its points
		"bob@other.com": 0, "bob-rudolf@staff.example.com": 0, "Lena@example.com": 0,
		// nor one whose desk isn't registered: "gone" has points but no record
		"gone@staff.example.com": 0} {
		w := do(h, "GET", "/live/activity?as="+who, "Bearer k", "")
		var a activity
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &a) != nil {
			t.Fatalf("%s = %d: %s", who, w.Code, w.Body)
		}
		sum := 0.0
		for _, p := range a.Points {
			sum += p.N
		}
		if sum != n || a.Points == nil {
			t.Errorf("%s: points %v (%v), want %v", who, sum, a.Points, n)
		}
		if (n == 0) != (a.Best == nil) || (a.Best != nil && a.Best.N != n) {
			t.Errorf("%s: best %+v, want %v", who, a.Best, n)
		}
	}
}

func BenchmarkScoresWindow(b *testing.B) {
	st, err := openStore(DefaultPlugins(), context.Background(), filepath.Join(b.TempDir(), "tasks.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer st.close()
	ctx := context.Background()
	start := time.Now().Add(-20000 * 26 * time.Minute)
	for i := range 20000 { // about a year at 50 entries a day
		e := pointsEntry{ID: newPointsID(), Desk: "bob", Task: fmt.Sprintf("t%d", i), Halves: 2, Reason: "r", At: start.Add(time.Duration(i) * 26 * time.Minute)}
		if _, _, err := st.addPoints(ctx, e); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for range b.N {
		if _, err := st.scores(ctx, []string{"bob", "bob-rudolf"}, time.Now().Add(-pointsWindow)); err != nil {
			b.Fatal(err)
		}
	}
}
