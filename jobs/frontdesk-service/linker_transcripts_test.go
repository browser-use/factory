package frontdesk

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

// A pull request found again in a transcript is looked at only while it can still change: after every restart the
// transcripts are read from the start, and re-reading every finished pull request a worker ever opened cost about 1,100
// GitHub reads per restart.
func TestLinkerLooksAgainOnlyAtUnfinishedPullRequests(t *testing.T) {
	s := testStore(t)
	s.update(context.Background(), "a", func(tk *Task) { newTask("a")(tk); tk.Session = "s1" }, nil, "")
	save := func(repo string, n int, state, step string) {
		s.linkPR(context.Background(), "a", repo, n)
		s.savePR(context.Background(), prRow{Repo: repo, Number: n, TaskID: "a", State: state, Step: step})
	}
	save(factoryRepo, 1, "merged", "deployed")
	save(cloudRepo, 2, "closed", "building")
	save("your-org/infra", 3, "merged", "testing")
	save(cloudRepo, 4, "merged", "testing")
	save(factoryRepo, 5, "open", "building")
	tr := newTracker(s, nil, "", "")
	home := t.TempDir()
	writeGitHubFixture(t, filepath.Join(home, "factory-live", "jobs", "watchdog", "watchdog"), "SESSIONS=\"permanent|tool\"\n", 0o600)
	for _, key := range []prKey{{factoryRepo, 1}, {cloudRepo, 2}, {"your-org/infra", 3}, {cloudRepo, 4}, {factoryRepo, 5}, {factoryRepo, 6}} {
		path := filepath.Join(home, ".claude", "projects", fmt.Sprintf("projection-%d", key.n), "s1.jsonl")
		writeGitHubFixture(t, path, workerPRTranscript("github.com", key.repo, key.n), 0o600)
	}
	followPRLinks(context.Background(), newLinker(s, tr, home), []agent{{Name: "s1", SessionID: "s1"}})
	want := map[prKey]bool{{cloudRepo, 4}: true, {factoryRepo, 5}: true, {factoryRepo, 6}: true}
	if fmt.Sprint(tr.pending) != fmt.Sprint(want) {
		t.Fatalf("looked again at %v, want %v", tr.pending, want)
	}
}
