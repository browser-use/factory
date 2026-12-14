package frontdesk

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A page build of one desk that takes long never holds up another desk's page; a second read of the same page waits
// for the build and takes its result.
func TestPageCacheBuildsOtherDesksAlongside(t *testing.T) {
	var c pageCache
	release := make(chan struct{})
	started := make(chan struct{})
	builds := 0
	var mu sync.Mutex
	slow := func() ([]byte, bool, error) {
		mu.Lock()
		builds++
		mu.Unlock()
		close(started)
		<-release
		return []byte("a"), false, nil
	}
	marks := func() string { return "m" }
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); c.get("a/20", "m", time.Now(), marks, slow) }()
	<-started
	shared := make(chan []byte, 1)
	go func() { // the same page: waits for the build, then shares it
		defer wg.Done()
		raw, _, _ := c.get("a/20", "m", time.Now(), marks, func() ([]byte, bool, error) { t.Error("built twice"); return nil, false, nil })
		shared <- raw
	}()
	done := make(chan []byte)
	go func() {
		raw, _, _ := c.get("b/20", "m", time.Now(), marks, func() ([]byte, bool, error) { return []byte("b"), false, nil })
		done <- raw
	}()
	select {
	case raw := <-done:
		if string(raw) != "b" {
			t.Errorf("other desk's page %q", raw)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("another desk's page waited for a slow build")
	}
	select {
	case raw := <-shared:
		t.Fatalf("a read of the page being built returned %q before the build ended", raw)
	case <-time.After(200 * time.Millisecond): // still waiting on the build
	}
	close(release)
	if raw := <-shared; string(raw) != "a" {
		t.Errorf("shared page %q", raw)
	}
	wg.Wait()
	if builds != 1 {
		t.Errorf("%d builds of one page", builds)
	}
}

// One desk's parse lock leaves the others free; the same desk's waits.
func TestDeskLocksAreOnePerDesk(t *testing.T) {
	var d deskLocks
	unlock := d.lock("admin")
	got := make(chan string, 2)
	go func() { defer d.lock("bob")(); got <- "bob" }()
	go func() { defer d.lock("admin")(); got <- "admin" }()
	select {
	case who := <-got:
		if who != "bob" {
			t.Fatalf("%s got its lock while admin's was held", who)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("bob waited for admin's lock")
	}
	select {
	case who := <-got:
		t.Fatalf("%s got admin's lock while it was held", who)
	case <-time.After(100 * time.Millisecond):
	}
	unlock()
	if who := <-got; who != "admin" {
		t.Fatalf("got %s", who)
	}
}

// Reads of several desks at once (now built alongside each other) each get their own desk's chat; run with -race.
func TestConcurrentReadsOfDesks(t *testing.T) {
	e := deskFixture(t)
	projects := e.cfg.projectsDir
	writeLines(t, filepath.Join(projects, "p", "a.jsonl"), jl(t, map[string]any{"type": "agent-name", "agentName": "Front desk – lena.w"}),
		user(t, "u1", 0, "human", "lena's request"), say(t, "a1", 2, "Lena's reply."))
	writeLines(t, filepath.Join(projects, "p", "b.jsonl"), jl(t, map[string]any{"type": "agent-name", "agentName": "Front desk – moe"}),
		user(t, "u2", 0, "human", "moe's request"), say(t, "a2", 2, "Moe's reply."))
	writeLines(t, filepath.Join(projects, "p", "c.jsonl"), jl(t, map[string]any{"type": "agent-name", "agentName": "Front desk"}),
		user(t, "u3", 0, "human", "admin's request"), say(t, "a3", 2, "Admin's reply."))
	e.post(lena, "", "x")
	e.post(moe, "", "y")
	cases := []struct{ as, desk, want string }{
		{lena, "", "Lena's reply."}, {moe, "", "Moe's reply."}, {"admin", "", "Admin's reply."}, {"admin", "lena.w", "Lena's reply."},
	}
	var wg sync.WaitGroup
	for range 5 {
		for _, c := range cases {
			wg.Add(1)
			go func() {
				defer wg.Done()
				conv, code := e.conversation(c.as, c.desk)
				var all strings.Builder
				for _, it := range conv.Items {
					all.WriteString(it.Text + "|")
				}
				if code != 200 || strings.Count(all.String(), "reply") != 1 || !strings.Contains(all.String(), c.want) {
					t.Errorf("%s/%s: %d %s", c.as, c.desk, code, all.String())
				}
			}()
		}
	}
	wg.Wait()
}

// A page whose build succeeded is kept even when it is empty.
func TestPageCacheKeepsAnEmptyPage(t *testing.T) {
	var c pageCache
	builds := 0
	build := func() ([]byte, bool, error) { builds++; return nil, false, nil }
	marks := func() string { return "m" }
	for range 2 {
		c.get("a/20", "m", time.Now(), marks, build)
	}
	if builds != 1 {
		t.Errorf("%d builds of an unchanged empty page", builds)
	}
}
