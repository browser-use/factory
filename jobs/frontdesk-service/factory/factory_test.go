package factory

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func roundTrip[Value any](t *testing.T, original Value) {
	t.Helper()
	encoded, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Value
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, original) {
		t.Fatalf("round trip: got %#v, want %#v", decoded, original)
	}
}

func TestDataRoundTrips(t *testing.T) {
	roundTrip(t, Plugin{Name: "bu/securitywatch", Version: "1", Routes: []string{"POST /security-watch/{env}"}, Ticks: []string{"staging", "production"}})
	roundTrip(t, Plugin{Name: "bu/testsignin", Version: "1", Commands: []string{"bot-signin"}})
	roundTrip(t, CommandOutput{Stdout: []byte{0, 255, '\n'}, Stderr: []byte("error\n")})
	roundTrip(t, []string{"production", "with spaces", ""})
	roundTrip(t, map[string]string{"session": "Display Name"})
	roundTrip(t, map[string]bool{"session": true})
	roundTrip(t, []Machine{{Name: "worker", Comment: "task: description", Host: "worker.example", Permanent: true}, {Name: "local"}})
	roundTrip(t, false)
	roundTrip(t, 1)
	roundTrip(t, FixedZone{Name: "IST", OffsetSeconds: 19800})
	roundTrip(t, Alert{Title: "One", Cause: "Two", Link: "Three=https://example.com"})
	roundTrip(t, OpenAlert{ID: "one", Key: "two", Source: "three", Title: "Alert", HasResult: true})
	roundTrip(t, CheckedAlert{Key: "one", Title: "three", Cause: "four", Links: []string{"Five=https://example.com", "Six=https://example.org"}, CheckArgs: []string{"check", "argument"}, LogFile: "details.log"})
	now := time.Date(2026, 1, 2, 3, 4, 5, 678, time.UTC)
	roundTrip(t, AlertState{Key: "one", RaisedAt: now, Open: true, InvestigationWithFinding: "case-1"})
	roundTrip(t, AlertState{Key: "two", RaisedAt: now, ClearedAt: &now, Finding: "Not a regression: x", Cause: "a 3 in 15 min"})
	link := AlertLink{Label: "Details", URL: "https://example.com"}
	roundTrip(t, link)
	roundTrip(t, InvestigationAlert{Key: "key", Title: "title", Cause: "cause", Links: []AlertLink{link}, CheckArgs: []string{"test", "key"}, Task: "case-1", BriefPath: "/tmp/brief.md"})
	for _, outcome := range []AlertDisposition{AlertAccepted, AlertSuppressed, InvestigationEnded} {
		roundTrip(t, outcome)
	}
	roundTrip(t, BackgroundSession{Name: "test", Prompt: "Investigate the failure"})
	roundTrip(t, SessionStart{Held: true})
	roundTrip(t, TaskHistory{})
	roundTrip(t, TaskHistory{Found: true, Task: "one", Session: "worker", Closed: true, MergedPRs: 2, OpenIssues: 1, IssuesVersion: 123, FinishedAt: &now, Holds: []TaskHold{
		{Kind: HoldOpenPRs, Count: 1}, {Kind: HoldDeclaredWait, Until: "2026-12-05T12:00:00.100+00:00"},
		{Kind: HoldOpenIssue, Text: "unreviewed change"}, {Kind: HoldLaterStage, Stage: "testing"},
	}})
	roundTrip(t, TaskSummary{ID: "one", Session: "worker", Area: "infra", Closed: true, UpdatedAt: now})
	roundTrip(t, TaskSummary{ID: "two", Running: true, WaitingForReply: true})
	roundTrip(t, TaskSummary{ID: "three", Blocked: true})
	roundTrip(t, map[string]OpenTaskCard{"one": {ID: "card", Title: "Needs a decision", Note: "Details"}})
	roundTrip(t, WorkerSession{ID: "one", Name: "worker", Kind: "agent", Status: "running", State: "active", Cwd: "/work", SessionID: "two", PID: 3, StartedAt: 4})
	roundTrip(t, InboundMessage{ID: "one", From: "sender", ReplyTo: "previous", Body: "hello 🌍\n", CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 678, time.UTC)})
	roundTrip(t, InboxMessage{Recipient: "owner", ID: "one", At: time.Date(2026, 1, 2, 3, 4, 5, 678, time.UTC), Sender: "sender", Text: "hello\n", ReplyAgent: "agent", ReplyTo: "previous"})
	roundTrip(t, ChannelMessage{Channel: "room", ChannelID: "C1", ID: "one", ThreadID: "parent", User: "user", UserID: "U1", Text: "hello\n", Link: "https://example.com", Shared: new(false)})
	roundTrip(t, ChannelMessage{Shared: new(true)})
	roundTrip(t, ChannelMessage{})
	roundTrip(t, CardPost{Task: "task", Feature: "feature", Title: "Title", Note: "Note", Quote: "Quoted text", Reason: "message",
		Recommendation: "1", Rationale: "Rationale", NeedsAnswer: true, Keep: true})
	roundTrip(t, CardPost{Feature: "feature", Note: "notice", Critical: true})
	roundTrip(t, CardResult{TS: "123.456", Diagnostics: []byte("diagnostic\n")})
	roundTrip(t, ApprovalQuery{Feature: "feature", Card: "123.456"})
	roundTrip(t, ApprovalQuery{Feature: "feature", ID: "approval-1"})
	roundTrip(t, ApprovalQuery{ID: "standing-1", ExactScope: &ApprovalScope{Kind: "policy", Standing: true, Annotations: []string{"note"}, Actors: []string{"operator"}}})
	roundTrip(t, ApprovalMatch{ID: "approval-1", Found: true})
	roundTrip(t, ApprovalMatch{ID: "approval-1", Found: true, Actor: "operator", Card: "123.456", Choice: "1", Standing: true})
	roundTrip(t, ApprovalEvidence{ID: "approval-1", Actor: "operator", Card: "123.456", Kind: "policy", Feature: "feature",
		ScopedStanding: true, Available: true, ExpiresAt: new(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		Conditions: map[string]json.RawMessage{"target": json.RawMessage(`"example"`)}})
	roundTrip(t, ApprovalEvidence{})
	roundTrip(t, PullRequest{Repo: "org/repo", Number: 12})
	roundTrip(t, PullRequestTask{PR: PullRequest{Repo: "org/repo", Number: 12}, Task: "task"})
	roundTrip(t, PullRequestProgress{PR: PullRequest{Repo: "org/repo", Number: 12}, Staging: &PullRequestMilestone{At: now, Note: "staged", URL: "https://example.test/stage"}, Deployment: &PullRequestMilestone{At: now.Add(time.Hour)}})
	roundTrip(t, PullRequestSnapshot{PR: PullRequest{Repo: "org/repo", Number: 12}, Title: "Merge", URL: "https://example.test/12", MergedAt: time.Unix(100, 0).UTC(), Groups: []string{"service"}})
	roundTrip(t, CardChoice{ID: "1", Label: "Proceed"})
	roundTrip(t, Card{Recommend: "1", Choices: []CardChoice{{ID: "1", Label: "Proceed"}}, ApproveLabel: "Approve", Quote: "Exact text\n"})
	roundTrip(t, ThreadMessage{Recipient: "person", User: "U1", Destination: "C2", Text: "message\n", At: time.Date(2026, 1, 2, 3, 4, 5, 678, time.UTC)})
}

func TestFactoryImportsOnlyStandardLibrary(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), filepath.Join(runtime.GOROOT(), "bin", "go"), "list", "-deps", "-f", "{{.Standard}} {{.ImportPath}}", ".")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, output)
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	for _, line := range lines[:len(lines)-1] {
		if !strings.HasPrefix(line, "true ") {
			t.Errorf("not standard library: %s", line)
		}
	}
}
