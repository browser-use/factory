package frontdesk

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// issueWait is what an open Factory issue waits on, for the Issue flow section of Stats (task stats-issue-flow).
type issueWait struct {
	On     string `json:"on"`               // you, teammate, wait, release, pr, worker or nobody
	Task   string `json:"task,omitempty"`   // the task it was read from: a running one, else the last one on the issue
	Detail string `json:"detail,omitempty"` // the card's title, the declared wait, the PR (owner/repo#n) or the task's status line
}

// waitOn ranks what an issue can wait on; the first that holds wins.
var waitOn = []string{"you", "teammate", "wait", "release", "pr", "worker", "nobody"}

// issueWaitsOf is what each linked issue waits on, from every task on it: an open card on a running task (on Admin's desk
// or a teammate's), a declared wait, a merged PR not yet live, an open PR, a running task with neither; nobody when its
// tasks are closed and none of their PRs is open or waits for production.
func issueWaitsOf(links []issueLink, prs []prRow, cards map[string]Approval, askers map[string]string, declared func(task string) string) map[string]issueWait {
	byTask := map[string][]prRow{}
	for _, p := range prs {
		byTask[p.TaskID] = append(byTask[p.TaskID], p)
	}
	rank := func(w issueWait) int { return slices.Index(waitOn, w.On) }
	out := map[string]issueWait{}
	chosen := map[string]issueLink{}
	for _, l := range links {
		var w issueWait
		pr := func(p prRow) string { return p.Repo + "#" + strconv.Itoa(p.Number) }
		running := l.closed == ""
		c, carded := cards[l.task]
		wait := ""
		if running && !carded {
			wait = declared(l.task)
		}
		switch asker := askers[l.task]; {
		case running && carded && (asker == "" || asker == "admin"):
			w = issueWait{On: "you", Task: l.task, Detail: trimTo(firstLine(cmp.Or(c.Title, c.Text)), 200)}
		case running && carded:
			w = issueWait{On: "teammate", Task: l.task, Detail: asker + ": " + trimTo(firstLine(cmp.Or(c.Title, c.Text)), 200)}
		case running && wait != "":
			w = issueWait{On: "wait", Task: l.task, Detail: trimTo(wait, 200)}
		default:
			w = issueWait{On: "nobody", Task: l.task, Detail: l.statusLine}
			for _, p := range l.issuePRs(byTask[l.task]) {
				switch {
				case p.State == "merged" && p.Step != "deployed" && rank(w) > rank(issueWait{On: "release"}):
					w = issueWait{On: "release", Task: l.task, Detail: pr(p)}
				case p.State == "open" && rank(w) > rank(issueWait{On: "pr"}):
					w = issueWait{On: "pr", Task: l.task, Detail: pr(p)}
				}
			}
			if running && w.On == "nobody" {
				w = issueWait{On: "worker", Task: l.task, Detail: l.statusLine}
			}
		}
		// among equals a running task wins, then the one closed last, so the line shown is the latest attempt's
		old, ok := out[l.issue]
		prev := chosen[l.issue]
		if !ok || rank(w) < rank(old) || rank(w) == rank(old) && (running && prev.closed != "" ||
			!running && prev.closed != "" && l.closedAt.After(prev.closedAt)) {
			out[l.issue], chosen[l.issue] = w, l
		}
	}
	return out
}

// liveIssueWaits is GET /live/issue-waits: what each Factory issue a task works on waits on, keyed m:<n> or f:<n>.
func (s *server) liveIssueWaits(w http.ResponseWriter, r *http.Request) {
	if who, ok := viewer(r); !ok || who != primaryAdminLogin {
		fail(w, 403, "issue waits are visible only to Admin")
		return
	}
	st := s.cfg.store
	if st == nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	ctx := context.WithoutCancel(r.Context())
	links, err := st.issueLinks(ctx)
	var prs []prRow
	if err == nil {
		prs, err = st.linkedPRs(ctx, false)
	}
	var askers map[string]string
	if err == nil {
		askers, err = st.askers(ctx)
	}
	if err != nil {
		fail(w, 503, "issue waits unavailable")
		return
	}
	declared := func(task string) string {
		if st.waitUntil(ctx, task).After(time.Now()) {
			return st.waitWhat(ctx, task)
		}
		return ""
	}
	respond(w, 200, issueWaitsOf(links, prs, st.openCardsByTask(ctx), askers, declared))
}
