package frontdesk

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakePlugin stands in for the channel plugin: it records what it accepts and answers with status.
type fakePlugin struct {
	mu     sync.Mutex
	status int
	refuse string // an id answered 400, as the plugin answers an id it does not accept
	got    []map[string]string
	auth   []string
}

func (p *fakePlugin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.status != http.StatusOK {
		w.WriteHeader(p.status)
		return
	}
	var m map[string]string
	json.NewDecoder(r.Body).Decode(&m)
	if m["id"] == p.refuse {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	p.got = append(p.got, m)
	p.auth = append(p.auth, r.Header.Get("Authorization"))
}

func (p *fakePlugin) ids() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var ids []string
	for _, m := range p.got {
		ids = append(ids, m["id"])
	}
	return strings.Join(ids, ",")
}

func channelFixture(t *testing.T) (*deliverer, *fakePlugin, config) {
	t.Helper()
	h, cfg := fixture(t)
	_ = h
	p := &fakePlugin{status: http.StatusOK}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	d := newDeliverer(cfg.store, primaryAdminLogin, filepath.Join(cfg.desksDir, "delivered.jsonl.ok"), srv.URL, "chan-key")
	return d, p, cfg
}

func TestDeliversEachLineOnceInOrderWithTheServicesKey(t *testing.T) {
	d, p, cfg := channelFixture(t)
	writeMessages(t, cfg.store, primaryAdminLogin,
		`{"id":"m1","at":"2026-11-04T10:00:00+05:30","sender":"admin","text":"one"}`,
		`{"id":"m2","at":"2026-11-04T10:00:01+05:30","sender":"mate@staff.example.com","text":"two"}`)
	d.flush(context.Background())
	d.flush(context.Background())
	if got := p.ids(); got != "m1,m2" {
		t.Fatalf("delivered %q", got)
	}
	if p.got[1]["sender"] != "mate@staff.example.com" || p.got[1]["text"] != "two" || p.auth[0] != "Bearer chan-key" {
		t.Errorf("payload %+v auth %q", p.got[1], p.auth[0])
	}
}

// A line the channel refuses as malformed must not hold back the ones behind it: it is skipped, recorded and alerted.
func TestARefusedLineIsSkippedAndAlertedSoTheRestArrive(t *testing.T) {
	d, p, cfg := channelFixture(t)
	d.alerts = filepath.Join(t.TempDir(), "tasks.db")
	p.refuse = "bad"
	writeMessages(t, cfg.store, primaryAdminLogin,
		`{"id":"bad","at":"2026-11-04T10:00:00+05:30","sender":"admin","text":"one"}`,
		`{"id":"m2","at":"2026-11-04T10:00:01+05:30","sender":"admin","text":"two"}`)
	d.flush(context.Background())
	d.flush(context.Background())
	if got, queued := p.ids(), len(undeliveredOf(t, cfg.store, primaryAdminLogin)); got != "m2" || queued != 0 {
		t.Fatalf("delivered %q, %d still queued: want m2 past the refused line, which is marked done", got, queued)
	}
	alerts, _ := latestAlerts(context.Background(), d.alerts)
	if len(alerts) != 1 || alerts[0].Key != "frontdesk:refused:bad" || alerts[0].ClearedAt != nil {
		t.Fatalf("alerts %+v", alerts)
	}
}

// A message waiting longer than queueAlertAge opens the delivery alert, and delivering it marks what its check reads.
func TestAnOldQueueAlertsUntilItDrains(t *testing.T) {
	d, p, cfg := channelFixture(t)
	d.alerts = filepath.Join(t.TempDir(), "tasks.db")
	p.status = http.StatusServiceUnavailable
	old := time.Now().Add(-queueAlertAge - time.Second).Format(time.RFC3339)
	writeMessages(t, cfg.store, primaryAdminLogin, `{"id":"m1","at":"`+old+`","sender":"admin","text":"one"}`)
	d.failing = time.Now().Add(-queueAlertAge - time.Second) // deliveries failing that long already
	d.flush(context.Background())
	if a, _ := latestAlerts(context.Background(), d.alerts); len(a) != 1 || a[0].Key != "frontdesk:delivery-stuck:admin" || a[0].ClearedAt != nil {
		t.Fatalf("after a stuck pass: %+v", a)
	}
	p.mu.Lock()
	p.status = http.StatusOK
	p.mu.Unlock()
	d.flush(context.Background())
	if _, err := os.Stat(d.okPath); err != nil { // what the alert's check reads
		t.Fatal(err)
	}
	if a, _ := latestAlerts(context.Background(), d.alerts); len(a) != 1 || a[0].ClearedAt != nil || a[0].Check == "" || p.ids() != "m1" {
		t.Fatalf("after delivery: %+v, delivered %q", a, p.ids())
	}
}

// A desk the watchdog leaves stopped is expected to hold its lines, so an old queue there opens no alert.
func TestAnIdleDeskQueueDoesNotAlert(t *testing.T) {
	d, p, cfg := channelFixture(t)
	d.alerts = filepath.Join(t.TempDir(), "tasks.db")
	d.idle = func() bool { return true }
	p.status = http.StatusServiceUnavailable
	old := time.Now().Add(-queueAlertAge - time.Second).Format(time.RFC3339)
	writeMessages(t, cfg.store, primaryAdminLogin, `{"id":"m1","at":"`+old+`","sender":"factory-cards","text":"card answered"}`)
	d.flush(context.Background())
	if a, _ := latestAlerts(context.Background(), d.alerts); len(a) != 0 {
		t.Fatalf("an idle desk alerted: %+v", a)
	}
}

// An alert opened while the desk was active closes once it goes idle, though the line still waits.
func TestADeskGoingIdleClosesItsAlert(t *testing.T) {
	d, p, cfg := channelFixture(t)
	d.alerts = filepath.Join(t.TempDir(), "tasks.db")
	idle := false
	d.idle = func() bool { return idle }
	p.status = http.StatusServiceUnavailable
	old := time.Now().Add(-queueAlertAge - time.Second).Format(time.RFC3339)
	writeMessages(t, cfg.store, primaryAdminLogin, `{"id":"m1","at":"`+old+`","sender":"factory-cards","text":"card answered"}`)
	d.failing = time.Now().Add(-queueAlertAge - time.Second)
	d.flush(context.Background())
	if a, _ := latestAlerts(context.Background(), d.alerts); len(a) != 1 || !d.stuck {
		t.Fatalf("an active desk did not alert: %+v", a)
	}
	idle = true
	d.flush(context.Background())
	if _, err := os.Stat(d.okPath); err != nil || d.stuck { // what the alert's check reads
		t.Fatalf("after going idle: stuck=%v %v", d.stuck, err)
	}
}

// A desk woken from idle, or a service restart, gives the session its start-up time before old lines open the alert.
func TestAWokenDeskWaitsBeforeAlerting(t *testing.T) {
	d, p, cfg := channelFixture(t)
	d.alerts = filepath.Join(t.TempDir(), "tasks.db")
	idle := true
	d.idle = func() bool { return idle }
	p.status = http.StatusServiceUnavailable
	d.flush(context.Background()) // idle with an empty queue
	old := time.Now().Add(-time.Hour).Format(time.RFC3339)
	writeMessages(t, cfg.store, primaryAdminLogin, `{"id":"m1","at":"`+old+`","sender":"factory-cards","text":"card answered"}`)
	d.flush(context.Background())
	idle = false
	d.flush(context.Background())
	if a, _ := latestAlerts(context.Background(), d.alerts); len(a) != 0 || d.stuck {
		t.Fatalf("a desk starting up alerted: %+v", a)
	}
	d.failing = time.Now().Add(-queueAlertAge - time.Second)
	d.flush(context.Background())
	if a, _ := latestAlerts(context.Background(), d.alerts); len(a) != 1 || !d.stuck {
		t.Fatalf("a woken desk still down did not alert: %+v", a)
	}
}

// A drained queue forgets its failures, so a line that arrives just as the desk wakes gets the start-up time too.
func TestADrainedQueueForgetsItsFailures(t *testing.T) {
	d, p, cfg := channelFixture(t)
	d.alerts = filepath.Join(t.TempDir(), "tasks.db")
	idle := true
	d.idle = func() bool { return idle }
	p.status = http.StatusServiceUnavailable
	d.failing = time.Now().Add(-time.Hour) // left by an earlier failure, say a line the channel refused
	d.flush(context.Background())          // idle, nothing waiting
	old := time.Now().Add(-time.Hour).Format(time.RFC3339)
	writeMessages(t, cfg.store, primaryAdminLogin, `{"id":"m1","at":"`+old+`","sender":"factory-cards","text":"card answered"}`)
	idle = false
	d.flush(context.Background())
	if a, _ := latestAlerts(context.Background(), d.alerts); len(a) != 0 || d.stuck {
		t.Fatalf("a desk starting up alerted: %+v", a)
	}
}

// idle follows the watchdog's rule: removed, or no message for deskIdleAfter, whatever its schedule.
func TestDeskIdleMatchesTheWatchdog(t *testing.T) {
	now := time.Now()
	d := &desks{records: []deskRecord{
		{ID: "recent", LastMessage: now.Add(-time.Minute)},
		{ID: "old", LastMessage: now.Add(-deskIdleAfter - time.Minute)},
		{ID: "scheduled", LastMessage: now.Add(-deskIdleAfter - time.Minute), Schedule: &deskSchedule{Enabled: true}},
		{ID: "paused", LastMessage: now.Add(-deskIdleAfter - time.Minute), Schedule: &deskSchedule{}},
		{ID: "removed", LastMessage: now, Removed: true},
		{ID: "edge", LastMessage: now.Add(-deskIdleAfter).Truncate(time.Second).Add(900 * time.Millisecond)},
	}}
	for id, want := range map[string]bool{"recent": false, "old": true, "scheduled": true, "paused": true, "removed": true, "edge": true, "unknown": false} {
		if got := d.idle(id, now); got != want {
			t.Errorf("idle(%s) = %v, want %v", id, got, want)
		}
	}
}
