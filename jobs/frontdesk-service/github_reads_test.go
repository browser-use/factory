package frontdesk

import (
	"context"
	"fmt"
	"testing"
)

// A second read of an unchanged path sends the ETag and takes its answer from the first one.
func TestUnfinishedSkipsRowsThatCannotMove(t *testing.T) {
	s := testStore(t)
	s.update(context.Background(), "a", newTask("a"), nil, "")
	add := func(repo string, n int, state, step string) {
		s.linkPR(context.Background(), "a", repo, n)
		s.savePR(context.Background(), prRow{Repo: repo, Number: n, TaskID: "a", State: state, Step: step})
	}
	add("", 0, "open", "building")
	add("your-org/app", 1, "merged", "testing")
	add("your-org/app", 2, "open", "building")
	add(cloudRepo, 6, "closed", "building")
	add(cloudRepo, 3, "merged", "testing")
	add(factoryRepo, 4, "merged", "testing")
	add(cloudRepo, 5, "merged", "deployed")
	rows, err := s.linkedPRs(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int]bool{}
	for _, r := range rows {
		got[r.Number] = true
	}
	if len(got) != 4 || !got[1] || !got[2] || !got[3] || !got[4] {
		t.Fatalf("got %v", got)
	}
}

// Deliveries between sweep ticks queue nothing yet; the sweep then looks again only at the delivering repo's open pull
// requests headed at the delivered commit and at merged ones still waiting for a deploy: every cloud and software-factory
// one, and elsewhere only those of the delivering repo.
func TestSweepLooksOnlyAtWhatTheDeliveriesName(t *testing.T) {
	s := testStore(t)
	s.update(context.Background(), "a", newTask("a"), nil, "")
	add := func(repo string, n int, head, state string) {
		s.linkPR(context.Background(), "a", repo, n)
		s.savePR(context.Background(), prRow{Repo: repo, Number: n, TaskID: "a", HeadSHA: head, State: state, Step: "building"})
	}
	add(cloudRepo, 1, "s1", "open")
	add(cloudRepo, 2, "s2", "open")
	add(cloudRepo, 3, "s3", "merged")
	add(factoryRepo, 4, "s4", "open")
	add(factoryRepo, 5, "s5", "merged")
	add("your-org/website", 6, "s6", "merged")
	tr := newTracker(s, nil, "", "")
	for range 50 {
		tr.sweepSoon(cloudRepo, "s1")
	}
	tr.sweepSoon(cloudRepo, "unknown")
	if len(tr.pending) != 0 {
		t.Fatalf("pending before the tick: %v", tr.pending)
	}
	tr.sweepDue(context.Background())
	want := map[prKey]bool{{cloudRepo, 1}: true, {cloudRepo, 3}: true, {factoryRepo, 5}: true}
	if fmt.Sprint(tr.pending) != fmt.Sprint(want) {
		t.Fatalf("pending %v, want %v", tr.pending, want)
	}
	tr.pending = map[prKey]bool{}
	tr.sweepSoon(factoryRepo, "") // no commit named: every unfinished pull request of the repo
	tr.sweepSoon("your-org/website", "d1")
	tr.sweepDue(context.Background())
	tr.sweepDue(context.Background()) // nothing new delivered: nothing more to read
	want = map[prKey]bool{{cloudRepo, 3}: true, {factoryRepo, 4}: true, {factoryRepo, 5}: true, {"your-org/website", 6}: true}
	if fmt.Sprint(tr.pending) != fmt.Sprint(want) {
		t.Fatalf("pending %v, want %v", tr.pending, want)
	}
}

// Past the cap one answer makes room: the rest stay confirmable, and the map does not grow.
func TestGHAPI(t *testing.T) {
	for _, c := range []struct{ url, host, want string }{
		{"", "", "https://api.github.com"},
		{"", "github.services.example.com", "https://github.services.example.com/api/v3"},
		{"", "github.com", "https://api.github.com"},
		{"https://example.test/api/v3", "gh-stopgap-api.services.example.com", "https://example.test/api/v3"},
	} {
		t.Setenv("GITHUB_API_URL", c.url)
		t.Setenv("GH_HOST", c.host)
		if got := ghAPI(); got != c.want {
			t.Errorf("GITHUB_API_URL=%q GH_HOST=%q: %q, want %q", c.url, c.host, got, c.want)
		}
	}
}

// Only the stopgap host gets gh's placeholder token; another host keeps gh's own credential, and a set token is kept.
func TestGHEnv(t *testing.T) {
	old := stopgapHost
	stopgapHost = "gh-stopgap-api.services.example.com"
	t.Cleanup(func() { stopgapHost = old })
	for _, c := range []struct{ host, token, want string }{
		{"", "", "[GH_HOST=gh-stopgap-api.services.example.com GH_ENTERPRISE_TOKEN=x]"},
		{"", "real", "[GH_HOST=gh-stopgap-api.services.example.com]"},
		{"github.example.test", "", "[GH_HOST=github.example.test]"},
	} {
		t.Setenv("GH_HOST", c.host)
		t.Setenv("GH_ENTERPRISE_TOKEN", c.token)
		if got := fmt.Sprint(ghEnv()); got != c.want {
			t.Errorf("GH_HOST=%q GH_ENTERPRISE_TOKEN=%q: %s, want %s", c.host, c.token, got, c.want)
		}
	}
}
