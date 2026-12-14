package frontdesk

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

func (s *store) mergedPRTasks(ctx context.Context) (map[prKey]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT repo, number, task_id FROM prs WHERE state = 'merged'")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[prKey]string{}
	for rows.Next() {
		var k prKey
		var task string
		if err := rows.Scan(&k.repo, &k.n, &task); err != nil {
			return nil, err
		}
		out[k] = task
	}
	return out, rows.Err()
}

// prEvents reads the tracker's staging checks and deploys, by the pull request in their ref.
func (s *store) prEvents(ctx context.Context) (map[factory.PullRequest]factory.PullRequestProgress, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT ref, at, text, url FROM events WHERE ref LIKE 'pr:%:deployed' OR ref LIKE 'pr:%:label:`+stagedLabel+`'`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	progress := map[factory.PullRequest]factory.PullRequestProgress{}
	for rows.Next() {
		var ref, at, text, url string
		if err := rows.Scan(&ref, &at, &text, &url); err != nil {
			return nil, err
		}
		k, what, ok := eventPR(ref)
		if !ok {
			continue
		}
		e := &factory.PullRequestMilestone{At: storedTime("shipped "+ref, at), URL: url}
		key := factory.PullRequest{Repo: k.repo, Number: k.n}
		entry := progress[key]
		entry.PR = key
		if what == "deployed" {
			e.Note = strings.TrimPrefix(text, "Deployed: ")
			entry.Deployment = e
		} else {
			entry.Staging = e
		}
		progress[key] = entry
	}
	return progress, rows.Err()
}

var eventPRRef = regexp.MustCompile(`^pr:([^#]+)#(\d+):(merged|deployed|label:` + stagedLabel + `)$`)

// eventPR reads the pull request and the kind out of a tracker event's ref.
func eventPR(ref string) (prKey, string, bool) {
	m := eventPRRef.FindStringSubmatch(ref)
	if m == nil {
		return prKey{}, "", false
	}
	n, _ := strconv.Atoi(m[2])
	return prKey{m[1], n}, strings.TrimPrefix(m[3], "label:"), true
}

// askers maps each task to the desk that asked for it.
func (s *store) askers(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT task_id, asker FROM task_askers")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var task, asker string
		if err := rows.Scan(&task, &asker); err != nil {
			return nil, err
		}
		out[task] = asker
	}
	return out, rows.Err()
}
