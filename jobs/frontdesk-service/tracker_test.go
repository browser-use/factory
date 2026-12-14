package frontdesk

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWebhookSignature(t *testing.T) {
	st := testStore(t)
	tr := newTracker(st, nil, "", "")
	secret := []byte("s3cret")
	h := newGitHubWebhook(secret, tr, nil)
	body := `{"repository":{"full_name":"your-org/cloud"},"pull_request":{"number":7}}`
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(body))
	good := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	send := func(sig string) int {
		req := httptest.NewRequest("POST", "/webhook/github", strings.NewReader(body))
		req.Header.Set("X-GitHub-Event", "pull_request")
		if sig != "" {
			req.Header.Set("X-Hub-Signature-256", sig)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	for _, bad := range []string{"", "sha256=", "sha256=zz", "sha1=" + good[7:], "sha256=" + strings.Repeat("0", 64)} {
		if code := send(bad); code != 401 {
			t.Errorf("signature %q: %d", bad, code)
		}
	}
	if len(tr.pending) != 0 {
		t.Fatalf("a refused delivery queued work: %v", tr.pending)
	}
	if code := send(good); code != 202 || !tr.pending[prKey{cloudRepo, 7}] {
		t.Fatalf("valid delivery: %d %v", code, tr.pending)
	}
	if code := webhookCode(newGitHubWebhook(nil, tr, nil)); code != 503 {
		t.Fatalf("no secret: %d", code)
	}
}

func webhookCode(h http.Handler) int {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/webhook/github", strings.NewReader("{}")))
	return w.Code
}

// The webhook route skips the bearer key, every other route keeps it.
func TestWebhookRouteBypassesOnlyItself(t *testing.T) {
	_, cfg := fixture(t)
	cfg.webhook = newGitHubWebhook([]byte("x"), newTracker(testStore(t), nil, "", ""), nil)
	h := newHandler(cfg)
	if w := do(h, "POST", "/webhook/github", "", "{}"); w.Code != 401 || !strings.Contains(w.Body.String(), "unauthorized") {
		t.Fatalf("unsigned: %d", w.Code)
	}
	if w := do(h, "GET", "/status", "", ""); w.Code != 401 {
		t.Fatalf("status without key: %d", w.Code)
	}
	_ = time.Now
}

func TestSplitRepoRefRejectsPathTricks(t *testing.T) {
	for _, bad := range []string{"owner/repo?x=1#5", "owner/../x#5", "a/b/c#5", "owner/repo#0", "owner/repo", "../repo#5", "owner/.#5"} {
		if _, _, ok := splitRepoRef(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	if repo, n, ok := splitRepoRef("your-org/cloud#17"); !ok || repo != "your-org/cloud" || n != 17 {
		t.Errorf("good ref: %s %d %v", repo, n, ok)
	}
}

func TestWebhookIgnoresReplayedDeliveries(t *testing.T) {
	tr := newTracker(testStore(t), nil, "", "")
	secret := []byte("s")
	h := newGitHubWebhook(secret, tr, nil)
	body := `{"repository":{"full_name":"your-org/cloud"},"pull_request":{"number":7}}`
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(body))
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	send := func(event string) string {
		req := httptest.NewRequest("POST", "/webhook/github", strings.NewReader(body))
		req.Header.Set("X-GitHub-Event", event)
		req.Header.Set("X-GitHub-Delivery", "d-1")
		req.Header.Set("X-Hub-Signature-256", sig)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Body.String()
	}
	if got := send("pull_request"); !strings.Contains(got, "accepted") {
		t.Fatal(got)
	}
	tr.pending = map[prKey]bool{}
	if got := send("pull_request"); !strings.Contains(got, "duplicate") || len(tr.pending) != 0 {
		t.Fatalf("replay: %s %v", got, tr.pending)
	}
}

// Outside cloud and software-factory a merged pull request is deployed once the newest successful production deployment holds it.
func TestProductionDeploymentHoldsMerge(t *testing.T) {
	for _, c := range []struct {
		name, newest, compare string
		want                  bool
	}{
		{"newest success holds the merge", "success", "ahead", true},
		{"newest success is the merge", "success", "identical", true},
		{"newest success rolled back before the merge", "success", "behind", false},
		{"newest failed, older success holds the merge", "failure", "ahead", true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/o/site/deployments":
				if r.URL.Query().Get("environment") != "production" {
					fmt.Fprint(w, `[]`)
					return
				}
				fmt.Fprint(w, `[{"id":2,"sha":"new"},{"id":1,"sha":"old"}]`)
			case "/repos/o/site/deployments/2/statuses":
				fmt.Fprintf(w, `[{"state":%q}]`, c.newest)
			case "/repos/o/site/deployments/1/statuses":
				fmt.Fprint(w, `[{"state":"success"}]`)
			case "/repos/o/site/compare/fix...new", "/repos/o/site/compare/fix...old":
				fmt.Fprintf(w, `{"status":%q}`, c.compare)
			default:
				http.NotFound(w, r)
			}
		}))
		tr := &tracker{gh: newGitHub(srv.URL, srv.Client())}
		_, _, _, ok, err := tr.deployed(context.Background(), prRow{Repo: "o/site", MergeSHA: "fix"}, nil, false)
		srv.Close()
		if err != nil || ok != c.want {
			t.Errorf("%s: deployed %v (%v), want %v", c.name, ok, err, c.want)
		}
	}
}

// A pull request no transcript or webhook named is queued at the next reconcile when its branch starts with an open task id.
func TestReconcileQueuesUnlinkedPullRequestsOnATaskBranch(t *testing.T) {
	s := testStore(t)
	s.update(context.Background(), "owner-task", newTask("owner"), nil, "")
	s.update(context.Background(), "fcp-task", newTask("fcp"), nil, "")
	s.update(context.Background(), "done-task", newTask("done"), &TaskEvent{Text: "done", Kind: eventDone}, "")
	s.linkPR(context.Background(), "owner-task", factoryRepo, 3)
	s.savePR(context.Background(), prRow{Repo: factoryRepo, Number: 3, TaskID: "owner-task", State: "closed", Step: "building"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/"+factoryRepo+"/pulls" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `[{"number":1,"title":"plugins","updated_at":"2026-12-05T10:00:00Z","head":{"ref":"fcp-task-stage2"}},
			{"number":2,"title":"plugins (fcp-task stage 2)","updated_at":"2026-12-05T10:00:00Z","head":{"ref":"other"}},
			{"number":3,"title":"fcp-task, linked to owner-task","updated_at":"2026-12-05T10:00:00Z","head":{"ref":"fcp-task-3"}},
			{"number":4,"title":"default","updated_at":"2026-12-05T10:00:00Z","head":{"ref":"dash/fcp-task-default"}},
			{"number":5,"title":"after done","updated_at":"2026-12-05T10:00:00Z","head":{"ref":"done-task-2"}}]`)
	}))
	defer srv.Close()
	tr := newTracker(s, newGitHub(srv.URL, srv.Client()), "", "")
	tr.enqueueUnfinished(context.Background())
	want := map[prKey]bool{{factoryRepo, 1}: true, {factoryRepo, 3}: true} // 3 is read again for its own task, in case it was reopened
	if fmt.Sprint(tr.pending) != fmt.Sprint(want) {
		t.Fatalf("pending %v, want %v", tr.pending, want)
	}
}

// The poll that replaces the webhooks queues only what changed since its last look: undeployed (a closed one may reopen) or task-branch pull requests,
// and the commits of workflow runs.
func TestPollQueuesWhatChangedSinceTheLastLook(t *testing.T) {
	s := testStore(t)
	s.update(context.Background(), "fcp-task", newTask("fcp"), nil, "")
	for n, row := range map[int]prRow{1: {State: "open", Step: "building"}, 2: {State: "merged", Step: "deployed"}, 6: {State: "closed", Step: "building"}} {
		s.linkPR(context.Background(), "fcp-task", cloudRepo, n)
		row.Repo, row.Number, row.TaskID = cloudRepo, n, "fcp-task"
		s.savePR(context.Background(), row)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + cloudRepo + "/pulls":
			fmt.Fprint(w, `[{"number":1,"updated_at":"2026-12-05T10:02:00Z","head":{"ref":"fcp-task"}},
				{"number":2,"updated_at":"2026-12-05T10:02:00Z","head":{"ref":"fcp-task"}},
				{"number":3,"updated_at":"2026-12-05T10:01:00Z","head":{"ref":"fcp-task-2"}},
				{"number":4,"updated_at":"2026-12-05T10:01:00Z","head":{"ref":"other"}},
				{"number":6,"updated_at":"2026-12-05T10:01:00Z","head":{"ref":"fcp-task-reopened"}},
				{"number":5,"updated_at":"2026-12-05T09:59:00Z","head":{"ref":"fcp-task-old"}}]`)
		case "/repos/" + cloudRepo + "/actions/runs":
			fmt.Fprint(w, `{"workflow_runs":[{"head_sha":"new","updated_at":"2026-12-05T10:03:00Z"},{"head_sha":"old","updated_at":"2026-12-05T09:58:00Z"}]}`)
		case "/repos/" + factoryRepo + "/pulls":
			fmt.Fprint(w, `[]`)
		default:
			fmt.Fprint(w, `{}`)
		}
	}))
	defer srv.Close()
	tr := newTracker(s, newGitHub(srv.URL, srv.Client()), "", "")
	tr.started = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	tr.poll(context.Background())
	if want := map[prKey]bool{{cloudRepo, 1}: true, {cloudRepo, 3}: true, {cloudRepo, 6}: true}; fmt.Sprint(tr.pending) != fmt.Sprint(want) {
		t.Errorf("pending %v, want %v", tr.pending, want)
	}
	if want := map[string]map[string]bool{cloudRepo: {"new": true}}; fmt.Sprint(tr.due) != fmt.Sprint(want) {
		t.Errorf("due %v, want %v", tr.due, want)
	}
	tr.pending, tr.due = map[prKey]bool{}, nil
	tr.poll(context.Background())
	if len(tr.pending) != 0 || len(tr.due) != 0 {
		t.Errorf("second look queued pending %v and due %v, want nothing", tr.pending, tr.due)
	}
}
