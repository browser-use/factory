package alerts

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestImportAlertsFileKeepsEachAlertsLastStateOnce(t *testing.T) {
	dir := t.TempDir()
	db, file := filepath.Join(dir, "tasks.db"), filepath.Join(dir, "alerts.jsonl")
	writeLines(t, file,
		`{"id":"a1","key":"k1","severity":"critical","title":"First","source":"s","raised_at":"2026-11-04T17:15:01+05:30","cleared_at":null}`,
		`{"id":"b2","key":"k2","severity":"critical","title":"Second","source":"s","raised_at":"2026-11-04T18:00:00+05:30","cleared_at":null}`,
		`not json`,
		`{"id":"a1","key":"k1","severity":"critical","title":"First","source":"s","raised_at":"2026-11-04T17:15:01+05:30","cleared_at":"2026-11-04T19:02:03+05:30","closed_reason":"check passed 3 times in a row, 19:02","dismissed_by":"operator"}`,
		`{"id":"c3","title":"no raise time"}`)
	os.WriteFile(file+".lock", nil, 0o600)
	putAlert(t, db, Alert{ID: "b2", Key: "k2", Title: "Second, raised after the switch", RaisedAt: time.Now()})
	n, err := Import(context.Background(), db, file)
	if err != nil || n != 1 {
		t.Fatalf("imported %d, %v", n, err)
	}
	all, err := Latest(context.Background(), db)
	if err != nil || len(all) != 2 {
		t.Fatalf("%v %+v", err, all)
	}
	a1 := all[1]
	if a1.ID != "a1" || a1.ClearedAt == nil || a1.ClearedAt.Format(time.RFC3339) != "2026-11-04T19:02:03+05:30" ||
		a1.RaisedAt.Format(time.RFC3339) != "2026-11-04T17:15:01+05:30" || a1.ClosedReason == "" {
		t.Fatalf("a1 %+v", a1)
	}
	if all[0].Title != "Second, raised after the switch" {
		t.Fatalf("the table's newer state was replaced: %+v", all[0])
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("file left behind: %v", err)
	}
	conn, err := OpenDB(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var by string // a field this program no longer reads is kept as written
	if err := conn.QueryRow("SELECT alert ->> 'dismissed_by' FROM alerts WHERE id = 'a1'").Scan(&by); err != nil || by != "operator" {
		t.Fatalf("dismissed_by %q, %v", by, err)
	}
	if n, err := Import(context.Background(), db, file); err != nil || n != 0 {
		t.Fatalf("second start imported %d, %v", n, err)
	}
}

func TestAlertColumnsReadTheAlert(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	a := raiseAlert(t, path, "k", "Check: x", "Monitor", "c")
	db, err := OpenDB(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var key, source, title, group string
	var cleared *string
	if err := db.QueryRow(`SELECT "key", source, title, alert_group, cleared_at FROM alerts WHERE id = ?`, a.ID).Scan(&key, &source, &title, &group, &cleared); err != nil {
		t.Fatal(err)
	}
	if key != "k" || source != "Monitor" || title != "Check: x" || group != a.ID || cleared != nil {
		t.Fatalf("%q %q %q %q %v", key, source, title, group, cleared)
	}
}

func TestConcurrentRaisesAllLand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	// as on the VM, where tasks.db exists before any raise: making a new file WAL takes an exclusive lock that does not wait
	if _, err := Latest(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			args := []string{"raise", "--key", "k" + string(rune('a'+i)), "--title", "t", "--source", "s", "--cause", "c", "--link", "L=https://example.com", "--review"}
			if err := testPolicy.RunCommand(context.Background(), path, args, io.Discard); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if all, err := Latest(context.Background(), path); err != nil || len(all) != 8 {
		t.Fatalf("%v: %d alerts", err, len(all))
	}
}

func TestReraiseWithChangedDetailsKeepsAlertDismissed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	original := raiseAlert(t, path, "same-key", "Original title", "fixture", "Original cause", "--check", "false")
	if original.ID == "" {
		t.Fatal("initial raise did not persist an alert")
	}
	original.RaisedAt = original.RaisedAt.Add(-time.Hour)
	dismissedAt := original.RaisedAt.Add(time.Minute)
	original.DismissedAt = &dismissedAt
	original.Passes = 2
	original.Log = "Original log"
	putAlert(t, path, original)

	updatedLink := Link{Label: "Updated evidence", URL: "https://example.com/updated"}
	args := []string{"raise", "--key", original.Key, "--title", "Updated title", "--source", original.Source,
		"--cause", "Updated cause", "--link", updatedLink.Label + "=" + updatedLink.URL, "--check", original.Check}
	if err := testPolicy.RunCommand(t.Context(), path, args, io.Discard); err != nil {
		t.Fatal(err)
	}
	all, err := Latest(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].ID != original.ID {
		t.Fatalf("re-raise should update alert %q in place, got %+v", original.ID, all)
	}
	got := all[0]
	if got.DismissedAt == nil || !got.DismissedAt.Equal(dismissedAt) {
		t.Fatalf("dismissed_at = %v, want %v", got.DismissedAt, dismissedAt)
	}
	if got.ClearedAt != nil || !got.RaisedAt.Equal(original.RaisedAt) {
		t.Errorf("cleared_at = %v, raised_at = %v; want no clearance and original raise time %v", got.ClearedAt, got.RaisedAt, original.RaisedAt)
	}
	if got.Title != "Updated title" || got.Cause != "Updated cause" || got.URL != updatedLink.URL || !slices.Equal(got.Links, []Link{updatedLink}) {
		t.Errorf("re-raised details not updated: %+v", got)
	}
	if got.Passes != 0 || got.Log != "" {
		t.Errorf("passes = %d, log = %q; want both reset", got.Passes, got.Log)
	}
}

func TestAlertListShowsOpenAlertsOfAnInvestigation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	a := raiseAlert(t, path, "k1", "Check: one", "s", "first cause")
	raiseAlert(t, path, "k2", "Other thing", "s", "other cause")
	if err := SetInvestigation(context.Background(), path, a.Group, "alert-x", ""); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := testPolicy.RunCommand(context.Background(), path, []string{"list", "--investigation", "alert-x"}, &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "Alert "+a.ID+": Check: one (investigation alert-x)") || !strings.Contains(got, "first cause") || strings.Contains(got, "Other thing") {
		t.Fatalf("%q", got)
	}
	out.Reset()
	if err := testPolicy.RunCommand(context.Background(), path, []string{"list"}, &out); err != nil || !strings.Contains(out.String(), "Other thing") {
		t.Fatalf("%v %q", err, out.String())
	}
}

func writeLines(t *testing.T, path string, lines ...string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

var testPolicy = Policy{ReleaseSource: "Release watcher", HumanSource: "Customer watch"}

// putAlert writes an alert as it stands, as a test's setup.
func putAlert(t *testing.T, path string, a Alert) {
	t.Helper()
	if err := With(context.Background(), path, func(_ []Alert, save func(Alert) error) error { return save(a) }); err != nil {
		t.Fatal(err)
	}
}

func raiseAlert(t *testing.T, path, key, title, source, cause string, extra ...string) Alert {
	t.Helper()
	args := append([]string{"raise", "--key", key, "--title", title, "--source", source, "--cause", cause, "--link", "L=https://example.com"}, extra...)
	if len(extra) == 0 {
		args = append(args, "--review")
	}
	if err := testPolicy.RunCommand(context.Background(), path, args, io.Discard); err != nil {
		t.Fatal(err)
	}
	all, err := Latest(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	var out Alert
	for _, a := range all {
		if a.Key == key {
			out = a
		}
	}
	return out
}
