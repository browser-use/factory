package frontdesk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type slackPostRecord struct{ channel, text, thread string }

// teammateFixture is a service with Admin's desk, a teammate with a wall (bob) and its further desk, a teammate without
// one (dana), and a test desk; post records what the factory bot posts.
func teammateFixture(t *testing.T) (*server, *[]slackPostRecord, func(ts, task, desk, title string, at time.Time)) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "desks.json"), []byte(`[
{"id":"bob","email":"bob@staff.example.com","port":0},
{"id":"bob-loop","email":"bob@staff.example.com","owner":"bob","loop":"Loop","port":0},
{"id":"dana","email":"dana@staff.example.com","port":0},
{"id":"factory-test","email":"factory-test@staff.example.com","port":0}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	st := testStore(t)
	var posted []slackPostRecord
	n := 0
	say := slackSay{
		post: func(_ context.Context, channel, text, thread string) (slackMessage, error) {
			posted = append(posted, slackPostRecord{channel, text, thread})
			n++
			if strings.HasPrefix(channel, "U") {
				channel = "D" + channel[1:] // a DM's conversation
			}
			ts := fmt.Sprintf("%d.0", n)
			return slackMessage{Channel: channel, TS: ts, Link: "https://your-org.slack.com/archives/" + channel + "/p" + strings.ReplaceAll(ts, ".", "")}, nil
		},
		user: func(_ context.Context, email string) (string, error) {
			return "U" + strings.ToUpper(strings.Split(email, "@")[0]), nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := newServer(config{ctx: ctx, key: "k", login: "admin", store: st, approvalsDir: dir, desksDir: dir, answers: &answers{dir: dir, st: st}, slack: say})
	t.Cleanup(func() {
		cancel()
		s.desks.wg.Wait()
	})
	card := func(ts, task, desk, title string, at time.Time) {
		ctx := context.Background()
		if !strings.HasPrefix(task, "desk-") { // a desk's own ask names its desk, not a task's asker
			st.update(ctx, task, newTask(task), nil, "")
			if err := st.setAsker(ctx, task, desk); err != nil {
				t.Fatal(err)
			}
		}
		p := postLine{TS: ts, Feature: task, Task: task, Title: title, Note: "Note of " + title, At: float64(at.Unix())}
		if strings.HasPrefix(task, "desk-") {
			p.Desk = desk
		}
		body, _ := json.Marshal(p)
		if err := st.recordCard(ctx, ts, cardWrite{Action: "posted", Task: p.taskName(), Kind: "ask", Title: title, Post: string(body)}, at); err != nil {
			t.Fatal(err)
		}
	}
	return s, &posted, card
}

// The first run tags each teammate once in today's thread and gives each card still open from the last five days its own reply; Admin, test desks and answered or older cards get nothing. Later runs tell only
// new cards, in the same thread, and a new day starts a new thread.
func TestTeammateThread(t *testing.T) {
	s, posted, card := teammateFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 27, 15, 0, 0, 0, ist)
	card("10.1", "old", "dana", "Six days old", now.Add(-6*24*time.Hour))
	card("10.2", "earlier", "dana", "From two days ago", now.Add(-48*time.Hour))
	card("10.3", "today", "dana", "From this morning", now.Add(-5*time.Hour))
	card("10.4", "desk-ask", "dana", "A desk ask [x](https://evil.example) <@U1>", now.Add(-time.Hour))
	card("10.5", "answered", "dana", "Answered", now.Add(-time.Hour))
	if err := s.cfg.store.recordCard(ctx, "10.5", cardWrite{Action: "answered", Answer: "approved", By: "test"}, now); err != nil {
		t.Fatal(err)
	}
	card("11.1", "loopwork", "bob-loop", "On Bob's loop desk", now.Add(-2*time.Hour))
	card("12.1", "mine", "admin", "Admin's own", now.Add(-time.Hour))

	s.tellTeammatesOnce(ctx, now)
	byChannel := map[string][]slackPostRecord{}
	for _, p := range *posted {
		byChannel[p.channel] = append(byChannel[p.channel], p)
	}
	dana := append(byChannel["UDANA"], byChannel["DDANA"]...)
	if len(byChannel) != 3 || len(dana) != 4 {
		t.Fatalf("posts: %+v", *posted)
	}
	if dana[0].text != "<@UDANA> "+teammateThreadTop || dana[0].thread != "" {
		t.Errorf("dana's first message: %+v", dana[0])
	}
	for _, p := range dana[1:] {
		if p.channel != "DDANA" || p.thread == "" {
			t.Errorf("a reply outside the thread: %+v", p)
		}
	}
	if got := dana[1].text; got != "“From two days ago” is waiting on you: "+cardPage+"10.2" {
		t.Errorf("the earlier cards: %q", got)
	}
	if got := dana[2].text; got != "“From this morning” is waiting on you: "+cardPage+"10.3" {
		t.Errorf("today's first card: %q", got)
	}
	if got := dana[3].text; strings.ContainsAny(got, "<>[]") || !strings.HasSuffix(got, cardPage+"10.4") {
		t.Errorf("a title forms a link or mention: %q", got)
	}
	bob := byChannel["CFIXTUREBOB"]
	if len(bob) != 2 || bob[0].text != "<@UBOB> "+teammateThreadTop || bob[1].text != "“On Bob's loop desk” is waiting on you: "+cardPage+"11.1" || bob[1].thread == "" {
		t.Errorf("bob's wall: %+v", bob)
	}
	for _, p := range *posted {
		for _, never := range []string{"10.1", "10.5", "12.1", "13.1"} {
			if strings.Contains(p.text, cardPage+never) {
				t.Errorf("card %s was told: %+v", never, p)
			}
		}
	}

	// nothing new: nothing posted
	*posted = nil
	s.tellTeammatesOnce(ctx, now.Add(time.Minute))
	if len(*posted) != 0 {
		t.Fatalf("told again: %+v", *posted)
	}

	// a new card the same day is one reply in the same thread
	card("10.6", "later", "dana", "From the afternoon", now.Add(time.Hour))
	s.tellTeammatesOnce(ctx, now.Add(time.Hour+time.Minute))
	if len(*posted) != 1 || (*posted)[0].channel != "DDANA" || (*posted)[0].thread != dana[1].thread {
		t.Fatalf("a later card: %+v (thread %s)", *posted, dana[1].thread)
	}

	// the next day starts a new thread
	*posted = nil
	tomorrow := now.Add(24 * time.Hour)
	card("10.7", "next", "dana", "Tomorrow's", tomorrow)
	s.tellTeammatesOnce(ctx, tomorrow.Add(time.Minute))
	if len(*posted) != 2 || (*posted)[0].text != "<@UDANA> "+teammateThreadTop || (*posted)[1].text != "“Tomorrow's” is waiting on you: "+cardPage+"10.7" || (*posted)[1].thread == dana[1].thread {
		t.Fatalf("the next day: %+v", *posted)
	}
}

// A card shared with a teammate comes to their thread too.
func TestTeammateThreadSharedCard(t *testing.T) {
	s, posted, card := teammateFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 27, 15, 0, 0, 0, ist)
	card("20.1", "adminwork", "admin", "Shared with Dana", now.Add(-time.Hour))
	if err := s.cfg.store.handOver(ctx, "20.1", primaryAdminLogin, "dana@staff.example.com"); err != nil {
		t.Fatal(err)
	}
	s.tellTeammatesOnce(ctx, now)
	if len(*posted) != 2 || (*posted)[0].channel != "UDANA" || (*posted)[1].text != "“Shared with Dana” is waiting on you: "+cardPage+"20.1" {
		t.Fatalf("posts: %+v", *posted)
	}
}

// A first message that fails is not posted again that day, and its cards are not lost: they come the next day.
func TestTeammateThreadFailedTop(t *testing.T) {
	s, posted, card := teammateFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 27, 15, 0, 0, 0, ist)
	card("30.1", "work", "dana", "A card", now.Add(-time.Hour))
	post := s.cfg.slack.post
	tries := 0
	s.cfg.slack.post = func(context.Context, string, string, string) (slackMessage, error) {
		tries++
		return slackMessage{}, errors.New("timeout")
	}
	s.tellTeammatesOnce(ctx, now)
	s.tellTeammatesOnce(ctx, now.Add(time.Minute))
	if tries != 1 {
		t.Fatalf("the first message was tried %d times", tries)
	}
	s.cfg.slack.post = post
	s.tellTeammatesOnce(ctx, now.Add(12*time.Hour))
	if len(*posted) != 2 || (*posted)[1].text != "“A card” is waiting on you: "+cardPage+"30.1" {
		t.Fatalf("the next day: %+v", *posted)
	}
}

// A delegation sent while the card loop is starting the day's thread waits for it and goes in the thread.
func TestTeammateThreadDelegationWaitsForStart(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 27, 15, 0, 0, 0, ist)
	started, release := make(chan struct{}), make(chan struct{})
	var threads []string
	var mu sync.Mutex
	say := slackSay{post: func(_ context.Context, channel, text, thread string) (slackMessage, error) {
		if thread == "" && strings.HasSuffix(text, teammateThreadTop) {
			close(started)
			<-release
			return slackMessage{Channel: channel, TS: "9.1"}, nil
		}
		mu.Lock()
		threads = append(threads, thread)
		mu.Unlock()
		return slackMessage{Channel: channel, TS: "9.2", Link: "https://x"}, nil
	}}
	done := make(chan error)
	go func() {
		_, _, err := st.todaysThread(ctx, say, "carol", now, func() (string, string, error) { return "U1", "U1", nil })
		done <- err
	}()
	<-started
	sent := make(chan error)
	go func() {
		_, err := st.threadPost(ctx, say, "Carol", "U1", "CFIXTUREDESIGN", "a delegation", now)
		sent <- err
	}()
	// without the lock the delegation posts at once, on its own; give it the time to
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	early := len(threads)
	mu.Unlock()
	if early != 0 {
		t.Fatalf("the delegation did not wait for the thread: %q", threads)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-sent; err != nil || len(threads) != 1 || threads[0] != "9.1" {
		t.Fatalf("the delegation went to thread %q: %v", threads, err)
	}
}

// A teammate's card handed over to someone else leaves that teammate's thread: it is the new teammate's now.
func TestTeammateThreadSkipsACardHandedAway(t *testing.T) {
	s, posted, card := teammateFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 27, 15, 0, 0, 0, ist)
	card("21.1", "danawork", "dana", "Handed to Bob", now.Add(-time.Hour))
	if err := s.cfg.store.handOver(ctx, "21.1", primaryAdminLogin, secondaryAdminFixture); err != nil {
		t.Fatal(err)
	}
	s.tellTeammatesOnce(ctx, now)
	for _, p := range *posted {
		if p.channel == "UDANA" {
			t.Fatalf("the old desk owner was told: %+v", *posted)
		}
	}
}
