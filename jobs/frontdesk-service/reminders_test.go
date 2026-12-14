package frontdesk

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// A person's choice sets how often an open card of theirs is notified again; never sends only the first notification.
func TestCardRemindersFollowTheChoice(t *testing.T) {
	for _, c := range []struct {
		every  string
		pushes map[time.Duration]int // pushes in all, the first included, at each time after the post
	}{
		{"", map[time.Duration]int{59 * time.Minute: 1, 61 * time.Minute: 2, 3 * time.Hour: 3}},
		{"hour", map[time.Duration]int{59 * time.Minute: 1, 61 * time.Minute: 2, 3 * time.Hour: 3}},
		{"4h", map[time.Duration]int{time.Hour: 1, 3 * time.Hour: 1, 4*time.Hour + time.Minute: 2, 7 * time.Hour: 2, 8*time.Hour + 2*time.Minute: 3}},
		{"day", map[time.Duration]int{4 * time.Hour: 1, 23 * time.Hour: 1, 24*time.Hour + time.Minute: 2, 47 * time.Hour: 2}},
		{"never", map[time.Duration]int{time.Hour: 1, 5 * time.Hour: 1, 25 * time.Hour: 1, 30 * 24 * time.Hour: 1}},
	} {
		t.Run(c.every, func(t *testing.T) {
			s, f := notifyFixture(t)
			h := s.handler()
			if c.every != "" {
				if w := pushCall(h, "POST", "/settings/card-reminders", `{"sender":"admin","every":"`+c.every+`"}`); w.Code != 200 {
					t.Fatalf("set: %d %s", w.Code, w.Body)
				}
			}
			posted := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
			now := posted
			s.notes.now = func() time.Time { return now }
			if w := adminNotify(s, `{"title":"Approve the plan","url":"/factory?card=1762.5","severity":"needs","tag":"1762.5","task":"plan"}`); w.Code != 200 {
				t.Fatalf("notify: %d %s", w.Code, w.Body)
			}
			card := Approval{ID: "1762.5", At: posted}
			steps := []time.Duration{}
			for after := range c.pushes {
				steps = append(steps, after)
			}
			slices.Sort(steps)
			for _, after := range steps {
				now = posted.Add(after)
				if err := s.notes.again(context.Background(), card); err != nil {
					t.Fatal(err)
				}
				if got := len(pushedTo(f)); got != c.pushes[after] {
					t.Fatalf("after %v: %d pushes, want %d", after, got, c.pushes[after])
				}
			}
		})
	}
}

// The setting reads back as saved, is each person's own, and takes only the four choices.
func TestCardReminderSetting(t *testing.T) {
	s, _ := notifyFixture(t)
	h := s.handler()
	read := func(who string) string {
		w := pushCall(h, "GET", "/settings/card-reminders?as="+who, "")
		var got struct{ Every string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("read %s: %d %s", who, w.Code, w.Body)
		}
		return got.Every
	}
	if got := read("admin"); got != "hour" {
		t.Fatalf("default %q", got)
	}
	if w := pushCall(h, "POST", "/settings/card-reminders", `{"sender":"admin","every":"never"}`); w.Code != 200 {
		t.Fatalf("set: %d %s", w.Code, w.Body)
	}
	if got := read("admin"); got != "never" {
		t.Fatalf("saved %q", got)
	}
	if got := read("lena.w@staff.example.com"); got != "hour" {
		t.Fatalf("a teammate got %q", got)
	}
	for _, bad := range []string{`{"sender":"admin","every":"weekly"}`, `{"sender":"","every":"never"}`, `{"every":"never"}`} {
		if w := pushCall(h, "POST", "/settings/card-reminders", bad); w.Code != 400 || !strings.Contains(w.Body.String(), "must") {
			t.Fatalf("%s: %d %s", bad, w.Code, w.Body)
		}
	}
}

// A critical card on a teammate\x27s task reaches everyone who can see it, and reminds as the task\x27s owner chose.
func TestASharedCriticalCardRemindsAsItsOwnerChose(t *testing.T) {
	s, f := notifyFixture(t)
	const lena = "lena.w@staff.example.com"
	s.notes.ownerOf = func(string) string { return lena }
	s.notes.canSee = func(string, string) bool { return true }
	h := s.handler()
	set := func(who, every string) {
		if w := pushCall(h, "POST", "/settings/card-reminders", `{"sender":"`+who+`","every":"`+every+`"}`); w.Code != 200 {
			t.Fatalf("set: %d %s", w.Code, w.Body)
		}
	}
	set(lena, "never")
	posted := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	now := posted
	s.notes.now = func() time.Time { return now }
	adminNotify(s, `{"title":"Production is down","url":"/factory?card=1762.5","severity":"critical","tag":"1762.5","task":"lena-task"}`)
	if got := len(pushedTo(f)); got != 2 {
		t.Fatalf("first notification reached %d devices", got)
	}
	card := Approval{ID: "1762.5", At: posted}
	now = posted.Add(61 * time.Minute)
	if err := s.notes.again(context.Background(), card); err != nil || len(pushedTo(f)) != 2 {
		t.Fatalf("reminded although its owner chose never: %v", err)
	}
	set(lena, "hour")
	set("admin", "never")
	if err := s.notes.again(context.Background(), card); err != nil || len(pushedTo(f)) != 4 {
		t.Fatalf("not reminded hourly as its owner chose: %v", err)
	}
}
