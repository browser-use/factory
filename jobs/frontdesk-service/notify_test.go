package frontdesk

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// notifyFixture is a server with a store, and a device each for Admin and a teammate.
func notifyFixture(t *testing.T) (*server, *fakePushService) {
	t.Helper()
	dir := t.TempDir()
	allowed := filepath.Join(dir, "allowed")
	os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600)
	p, err := newPusher(filepath.Join(dir, "vapid.json"), filepath.Join(dir, "push-subscriptions.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.allowed = func(string) bool { return true }
	st, _ := deriveStore(t)
	s := newServer(config{key: "k", login: "admin", allowedIPs: allowed, push: p, store: st})
	f := newFakePushService(t)
	h := s.handler()
	pushCall(h, "POST", "/push/subscriptions", subscribeBody(t, "admin", f.URL+"/admin"))
	pushCall(h, "POST", "/push/subscriptions", subscribeBody(t, "lena.w@staff.example.com", f.URL+"/lena"))
	return s, f
}

func adminNotify(s *server, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	notifyHandler(s.notes, s.cfg.store)(w, httptest.NewRequest("POST", "/notify", strings.NewReader(body)))
	return w
}

// A card for Admin is kept once, listed once, and pushed once, only to his devices.
func TestNotifyReachesTheListAndAdminsDevicesOnce(t *testing.T) {
	s, f := notifyFixture(t)
	w := adminNotify(s, `{"title":"Sign in to AWS","url":"/factory?card=1762.5","severity":"needs","tag":"1762.5","task":"aws-login"}`)
	if w.Code != 200 {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if got := pushedTo(f); !slices.Equal(got, []string{"/admin"}) {
		t.Fatalf("pushed to %v", got)
	}
	list, err := s.notes.recent(context.Background(), "admin")
	if err != nil || len(list) != 1 || list[0].Title != "Sign in to AWS" || list[0].Task != "aws-login" || list[0].URL != "/factory?card=1762.5" {
		t.Fatalf("listed %+v, %v", list, err)
	}
	if other, _ := s.notes.recent(context.Background(), "lena.w@staff.example.com"); len(other) != 0 {
		t.Fatalf("a teammate sees %+v", other)
	}
}

// Info is never pushed nor listed for Admin (primaryAdminHears); live comes only from a task's deploy, so /notify refuses it.
func TestInfoIsNeverPushedAndLiveIsRefused(t *testing.T) {
	s, f := notifyFixture(t)
	if w := adminNotify(s, `{"title":"HTML artifacts on cards","task":"html-artifacts","severity":"live"}`); w.Code != 400 {
		t.Fatalf("live: got %d %s", w.Code, w.Body)
	}
	for _, kind := range []string{"info"} {
		if w := adminNotify(s, `{"title":"HTML artifacts on cards","task":"html-artifacts","severity":"`+kind+`"}`); w.Code != 200 {
			t.Fatalf("got %d %s", w.Code, w.Body)
		}
	}
	if got := pushedTo(f); len(got) != 0 {
		t.Fatalf("pushed to %v", got)
	}
	if list, _ := s.notes.recent(context.Background(), "admin"); len(list) != 0 {
		t.Fatalf("listed %+v", list)
	}
}

// By default an open card's notification comes again, the same card and kind, only once its last one is an hour old.
func TestAnOpenCardIsNotifiedAgainHourly(t *testing.T) {
	s, f := notifyFixture(t)
	now := time.Date(2026, 11, 6, 10, 0, 0, 0, time.UTC)
	s.notes.now = func() time.Time { return now }
	adminNotify(s, `{"title":"Sign in to AWS","url":"/factory?card=1762.5","severity":"critical","tag":"1762.5","task":"aws-login"}`)
	posted := now
	card := Approval{ID: "1762.5", At: posted}
	for _, step := range []struct {
		after  time.Duration
		pushes int
	}{{59 * time.Minute, 1}, {61 * time.Minute, 2}, {90 * time.Minute, 2}, {122 * time.Minute, 3}} {
		now = posted.Add(step.after)
		if err := s.notes.again(context.Background(), card); err != nil {
			t.Fatal(err)
		}
		if got := pushedTo(f); len(got) != step.pushes {
			t.Fatalf("after %v: %d pushes, want %d", step.after, len(got), step.pushes)
		}
	}
	list, _ := s.notes.recent(context.Background(), "admin")
	if len(list) != 1 || list[0].Title != "Sign in to AWS" || list[0].Severity != "critical" || list[0].URL != "/factory?card=1762.5" || list[0].Body != "Waiting 2h 2m" {
		t.Fatalf("listed %+v", list)
	}
	// a card whose first notification never got kept is still sent, from its post
	lost := Approval{ID: "9.9", Title: "Approve the plan", Feature: "plan", At: posted.Add(90 * time.Minute)}
	if err := s.notes.again(context.Background(), lost); err != nil || len(pushedTo(f)) != 3 {
		t.Fatalf("sent before its hour: %v", err)
	}
	now = posted.Add(151 * time.Minute)
	if err := s.notes.again(context.Background(), lost); err != nil || len(pushedTo(f)) != 4 {
		t.Fatalf("a card with no notification was not sent: %v", err)
	}
	list, _ = s.notes.recent(context.Background(), "admin")
	if list[0].Title != "Approve the plan" || list[0].Severity != "needs" || list[0].URL != "/factory?card=9.9" || list[0].Body != "Waiting 1h 1m" {
		t.Fatalf("listed %+v", list[0])
	}
}

// A card that replaces one posted minutes before is listed but not pushed, since its person had no time to act on the first;
// one that replaces a card open longer is pushed as usual.
func TestAQuickReplacementIsListedNotPushed(t *testing.T) {
	s, f := notifyFixture(t)
	ctx := context.Background()
	st := s.cfg.store
	at := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	post := func(ts string, when time.Time) {
		t.Helper()
		body := `{"ts":"` + ts + `","feature":"q","task":"q","title":"Ship it?","note":"n","at":1}`
		if err := writeCardRow(ctx, st.writer, ts, cardWrite{Action: "posted", Task: "q", Title: "Ship it?", Kind: "ask", Post: body}, when); err != nil {
			t.Fatal(err)
		}
	}
	replace := func(old, by string, when time.Time) {
		t.Helper()
		if err := writeCardRow(ctx, st.writer, old, cardWrite{Action: "answered", Answer: "replaced", By: by}, when); err != nil {
			t.Fatal(err)
		}
	}
	notifyCard := func(ts string) {
		t.Helper()
		r := httptest.NewRequest("POST", "/cards/"+ts+"/notify", nil)
		r.SetPathValue("ts", ts)
		w := httptest.NewRecorder()
		cardNotifyHandler(st, s.notes)(w, r)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", ts, w.Code, w.Body)
		}
	}
	post("1.1", at)
	notifyCard("1.1")
	post("2.2", at.Add(3*time.Minute))
	replace("1.1", "2.2", at.Add(3*time.Minute))
	notifyCard("2.2")
	if got := pushedTo(f); len(got) != 1 {
		t.Fatalf("a quick replacement was pushed: %v", got)
	}
	if list, _ := s.notes.recent(ctx, "admin"); len(list) != 1 || list[0].URL != "/factory?card=2.2" {
		t.Fatalf("listed %+v", list)
	}
	post("3.3", at.Add(time.Hour))
	replace("2.2", "3.3", at.Add(time.Hour))
	notifyCard("3.3")
	if got := pushedTo(f); len(got) != 2 {
		t.Fatalf("a replacement of an hour-old card was not pushed: %v", got)
	}
	// a chain of quick replacements counts from its first card: past 10 minutes the next one pushes again
	post("5.5", at.Add(2*time.Hour))
	post("6.6", at.Add(2*time.Hour+6*time.Minute))
	replace("5.5", "6.6", at.Add(2*time.Hour+6*time.Minute))
	notifyCard("6.6")
	if got := pushedTo(f); len(got) != 2 {
		t.Fatalf("a replacement 6 minutes into its chain was pushed: %v", got)
	}
	post("7.7", at.Add(2*time.Hour+12*time.Minute))
	replace("6.6", "7.7", at.Add(2*time.Hour+12*time.Minute))
	notifyCard("7.7")
	if got := pushedTo(f); len(got) != 3 {
		t.Fatalf("a chain of quick replacements: %d pushes, want 3: %v", len(got), got)
	}
	// a card in the chain whose post time is unknown counts as old
	post("10.1", at.Add(4*time.Hour))
	if _, err := st.writer.ExecContext(ctx, "UPDATE cards SET posted_at = '' WHERE ts = '10.1'"); err != nil {
		t.Fatal(err)
	}
	post("10.2", at.Add(4*time.Hour+time.Minute))
	replace("10.1", "10.2", at.Add(4*time.Hour+time.Minute))
	notifyCard("10.2")
	if got := pushedTo(f); len(got) != 4 {
		t.Fatalf("a replacement of a card with no post time was not pushed: %v", got)
	}
	// with reminders off nothing would push it later, so a quick replacement is pushed at once
	if w := pushCall(s.handler(), "POST", "/settings/card-reminders", `{"sender":"admin","every":"never"}`); w.Code != 200 {
		t.Fatalf("reminders: %d %s", w.Code, w.Body)
	}
	post("8.8", at.Add(3*time.Hour))
	post("9.9", at.Add(3*time.Hour+time.Minute))
	replace("8.8", "9.9", at.Add(3*time.Hour+time.Minute))
	notifyCard("9.9")
	if got := pushedTo(f); len(got) != 5 {
		t.Fatalf("a quick replacement with reminders off was not pushed: %v", got)
	}
}

// A card handed over to a teammate reminds that teammate, never the admin who handed it over.
func TestAHandedOverCardRemindsItsTeammate(t *testing.T) {
	s, _ := notifyFixture(t)
	now := time.Date(2026, 11, 6, 10, 0, 0, 0, time.UTC)
	s.notes.now = func() time.Time { return now }
	card := Approval{ID: "8.8", Title: "Pick a colour", Feature: "colour", At: now, SharedWith: []string{"dana@staff.example.com"}}
	now = now.Add(61 * time.Minute)
	if err := s.notes.again(context.Background(), card); err != nil {
		t.Fatal(err)
	}
	var login string
	if err := s.cfg.store.db.QueryRow("SELECT login FROM notifications WHERE url = ? ORDER BY id DESC LIMIT 1", "/factory?card=8.8").Scan(&login); err != nil {
		t.Fatal(err)
	}
	if login != "dana@staff.example.com" {
		t.Fatalf("the reminder went to %q, want the teammate", login)
	}
}
