package frontdesk

import (
	"context"
	"strings"
	"testing"
	"time"
)

// The internal dashboard drops a row whose health it does not know, so a live worker with a card open must give needs_person.
func TestWorkerWithOpenCardNeedsPerson(t *testing.T) {
	s, now := deriveStore(t)
	ctx := context.Background()
	s.cards = func() (map[string]bool, error) { return map[string]bool{"a": true}, nil }
	if err := s.syncThreads(ctx, liveW); err != nil {
		t.Fatal(err)
	}
	check := func(health, needs string) {
		t.Helper()
		rows, err := s.sessionRows(ctx, nil, nil, *now)
		if err != nil || len(rows) != 1 || rows[0].Health != health || rows[0].Needs != needs {
			t.Fatalf("rows %+v, %v; want one row with health %s, needs %q", rows, err, health, needs)
		}
	}
	check("working", "")
	if err := s.writeCard(ctx, "1.1", cardWrite{Action: "posted", Task: "a", Kind: "todo", Post: `{"ts":"1.1","task":"a","todo":true}`}, *now); err != nil {
		t.Fatal(err)
	}
	check("needs_person", "card open: A")
	if err := s.writeCard(ctx, "1.1", cardWrite{Action: "answered", Answer: "done"}, *now); err != nil {
		t.Fatal(err)
	}
	check("working", "")
}

// A permanent session that is not running is broken, but an on-demand one is stopped on purpose while none of its tasks is stopped.
func TestStoppedOnDemandSessionIsNotBroken(t *testing.T) {
	s, now := deriveStore(t)
	if err := s.update(context.Background(), "b", func(t *Task) { newTask("B")(t); t.Session = "Frontend" }, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.update(context.Background(), "c", func(t *Task) { newTask("C")(t); t.Session = "Skills" }, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.setWait(context.Background(), "c", now.Add(time.Hour), "a teammate's answer"); err != nil {
		t.Fatal(err)
	}
	s.liveMu.Lock()
	s.facts.seen["Frontend"] = now.Add(-goneAfter) // a session given a task counts as seen: here it stopped since
	s.facts.seen["Skills"] = now.Add(-goneAfter)
	s.factsGeneration++
	s.liveMu.Unlock()
	permanent := map[string]bool{"PWA": true, "Alerts": true, "Frontend": true, "Skills": true}
	rows, err := s.sessionRows(context.Background(), permanent, map[string]bool{"PWA": true, "Frontend": true, "Skills": true}, *now)
	if err != nil {
		t.Fatal(err)
	}
	health := map[string]string{}
	for _, r := range rows {
		health[r.Area] = r.Health + ": " + r.Item
	}
	// nobody works on the stopped task of Frontend, but the task of Skills waits on a person
	if !strings.HasPrefix(health["PWA"], "idle: Stopped while idle") || !strings.HasPrefix(health["Alerts"], "broken: Not running") ||
		health["Frontend"] != "broken: Stopped: B" || !strings.HasPrefix(health["Skills"], "idle: Stopped while idle") || !strings.Contains(health["Skills"], "(timer:") {
		t.Fatalf("rows %v", health)
	}
}

// A worker nudged about a wait on a person with no card, still uncarded a pass later, shows broken until it posts the card.
