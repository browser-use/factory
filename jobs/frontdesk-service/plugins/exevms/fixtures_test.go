package exevms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

const (
	localHost      = "local-vm"
	sweepHostVM    = "sweep-vm"
	pinnedTestPath = "backend/sandboxes/pi-worker/.pi-source"
)

var permanentVMs = map[string]bool{"cleanup-vm": true, "build-vm": true, "review-vm": true, localHost: true, sweepHostVM: true}

type testTasks struct {
	factory.Host
	tasks []Task
	facts map[string]Facts
	pr    map[int]string
}

func taskFixtures(t *testing.T) *testTasks {
	t.Helper()
	return &testTasks{facts: map[string]Facts{}, pr: map[int]string{}}
}

func (s *testTasks) add(task Task) {
	s.tasks = append(s.tasks, task)
	s.facts[task.ID] = Facts{Found: true, Task: task.ID, Session: task.Session, Closed: task.Closed, Holds: []factory.TaskHold{{Kind: factory.HoldNotFinished}}}
}

func (s *testTasks) wait(id string) {
	facts := s.facts[id]
	facts.Holds = append(facts.Holds, factory.TaskHold{Kind: factory.HoldDeclaredWait, Until: time.Now().Add(time.Hour).Format(time.RFC3339)})
	s.facts[id] = facts
}

func deployedTask(t *testing.T, s *testTasks, id string, holds ...string) {
	t.Helper()
	closed := slices.Equal(holds, []string{"closed"})
	var blockers []factory.TaskHold
	if !closed {
		for _, text := range holds {
			blockers = append(blockers, factory.TaskHold{Kind: factory.HoldLaterEvent, Text: text})
		}
	}
	s.add(Task{ID: id, Closed: closed})
	at := time.Now().Add(-2*time.Hour + time.Minute)
	s.facts[id] = Facts{Found: true, Task: id, Closed: closed, MergedPRs: 1, FinishedAt: &at, Holds: blockers}
}

func testConfig() Config {
	return Config{
		LocalVM: localHost, SweepVM: sweepHostVM, BuildVM: "build-vm", PermanentVMs: permanentVMs,
		DiskVMs: []string{sweepHostVM, "review-vm", "media-vm", localHost}, MainSession: "Coordinator", DeskPrefix: "Front desk",
		ProtectedPluginPathParts: []string{"maintainer", "example-org", "worker", "example.test"}, PinnedSourcePath: pinnedTestPath,
	}
}

func (s *testTasks) TaskHistory(_ context.Context, id string, _ time.Time) (Facts, error) {
	if facts, ok := s.facts[id]; ok {
		return facts, nil
	}
	return Facts{}, nil
}

func (s *testTasks) ListTasks(context.Context) ([]Task, error) { return s.tasks, nil }

func (s *testTasks) TaskForPR(_ context.Context, _ string, number int) (string, string, error) {
	return s.pr[number], "", nil
}

var vmScanScript = testConfig().vmScanScript()

type alertRecorder struct{ path string }

func (a alertRecorder) raise(_ context.Context, alert factory.CheckedAlert) error {
	args := []string{"raise", "--key", alert.Key, "--source", "Maintenance", "--log", alert.LogFile,
		"--title", alert.Title, "--cause", alert.Cause, "--check", strings.Join(alert.CheckArgs, " ")}
	return os.WriteFile(a.path, []byte(strings.Join(args, " ")), 0o600)
}

var errUnprocessable = errors.New("unprocessable")

func testGitHub(srv *httptest.Server) func(context.Context, string, any) error {
	return func(ctx context.Context, path string, out any) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+path, nil)
		if err != nil {
			return err
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode == http.StatusUnprocessableEntity {
			return errUnprocessable
		}
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("GitHub: %s", res.Status)
		}
		return json.NewDecoder(res.Body).Decode(out)
	}
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}
