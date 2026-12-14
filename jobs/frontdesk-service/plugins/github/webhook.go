package github

import (
	"cmp"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"sync"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

var repoName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*/[A-Za-z0-9_-][A-Za-z0-9_.-]*$`)

const badPayload = "{\"error\":\"bad payload\"}\n"

// Webhook is GitHub's delivery endpoint. It is not behind the bearer key (GitHub cannot send one); the signature over the
// body, made with the shared secret, is its only check. A delivery only names what to look at again, so it is answered at once.
type Webhook struct {
	cfg  WebhookConfig
	host factory.Host

	mu       sync.Mutex
	last     []string // the most recent delivery ids, oldest first
	received map[string]bool
}

const rememberedDeliveries = 2000

// seen records a delivery id and reports whether it was already recorded.
func (h *Webhook) seen(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.received[id] {
		return true
	}
	if h.received == nil {
		h.received = map[string]bool{}
	}
	h.received[id] = true
	h.last = append(h.last, id)
	if len(h.last) > rememberedDeliveries {
		delete(h.received, h.last[0])
		h.last = h.last[1:]
	}
	return false
}

// ServeHTTP handles a body authenticated by the core ingress.
func (h *Webhook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		webhookResponse(w, 400, badPayload)
		return
	}
	var ev struct {
		Repository struct {
			Name string `json:"full_name"`
		} `json:"repository"`
		Action      string `json:"action"`
		Ref         string `json:"ref"`
		Number      int    `json:"number"`
		SHA         string `json:"sha"` // a status
		WorkflowRun struct {
			HeadSHA string `json:"head_sha"`
		} `json:"workflow_run"`
		Deployment struct {
			SHA string `json:"sha"`
		} `json:"deployment"`
		PullRequest struct {
			Number int  `json:"number"`
			Merged bool `json:"merged"`
			Base   struct {
				Ref string `json:"ref"`
			} `json:"base"`
		} `json:"pull_request"`
		CheckRun struct {
			PRs []struct{ Number int } `json:"pull_requests"`
		} `json:"check_run"`
		CheckSuite struct {
			PRs []struct{ Number int } `json:"pull_requests"`
		} `json:"check_suite"`
	}
	if json.Unmarshal(body, &ev) != nil {
		webhookResponse(w, 400, badPayload)
		return
	}
	repo := ev.Repository.Name
	if !repoName.MatchString(repo) {
		webhookResponse(w, 400, badPayload)
		return
	}
	// GitHub redelivers and an attacker replays: a delivery seen before is accepted and ignored
	if id := r.Header.Get("X-GitHub-Delivery"); id != "" && h.seen(id) {
		webhookResponse(w, 202, "{\"status\":\"duplicate\"}\n")
		return
	}
	event := r.Header.Get("X-GitHub-Event")
	// a merged pull request or a push to main means the shared checkout is behind; a missed delivery is caught by the watchdog
	if repo == h.cfg.FactoryRepo && h.host != nil &&
		((event == "pull_request" && ev.Action == "closed" && ev.PullRequest.Merged && ev.PullRequest.Base.Ref == "main") ||
			(event == "push" && ev.Ref == "refs/heads/main")) {
		_ = h.host.GitHubRefreshCheckout(r.Context())
	}
	switch event {
	case "pull_request", "pull_request_review":
		if n := ev.PullRequest.Number; repo != "" && n > 0 {
			h.host.EnqueuePullRequest(factory.PullRequest{Repo: repo, Number: n})
		}
	case "check_run", "check_suite":
		prs := ev.CheckRun.PRs
		if len(prs) == 0 {
			prs = ev.CheckSuite.PRs
		}
		for _, p := range prs {
			h.host.EnqueuePullRequest(factory.PullRequest{Repo: repo, Number: p.Number})
		}
	case "workflow_run", "status", "deployment_status":
		// a deploy or a commit status names a commit, not the pull request it finishes
		h.host.SchedulePullRequestSweep(repo, cmp.Or(ev.SHA, ev.WorkflowRun.HeadSHA, ev.Deployment.SHA))
	}
	webhookResponse(w, 202, "{\"status\":\"accepted\"}\n")
}

func webhookResponse(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, body)
}

type WebhookConfig struct {
	FactoryRepo string
}

func NewWebhook(cfg WebhookConfig, host factory.Host) *Webhook {
	return &Webhook{cfg: cfg, host: host}
}
