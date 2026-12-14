package issues

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/internal/githubclient"
)

func (s *Store) KeepGitHubFeed(ctx context.Context, gh *githubclient.Client) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		round, cancel := context.WithTimeout(ctx, 4*time.Minute)
		err := s.syncGitHub(round, gh)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "factory GitHub feed sync failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Store) syncGitHub(ctx context.Context, gh *githubclient.Client) error {
	var errs []error
	for repo := range reviewedRepos {
		if err := s.syncPullRequests(ctx, gh, repo); err != nil {
			errs = append(errs, fmt.Errorf("%s pull requests: %w", repo, err))
		}
	}
	if cloudRepo != "" {
		if err := s.syncDeploys(ctx, gh); err != nil {
			errs = append(errs, fmt.Errorf("%s production deploys: %w", cloudRepo, err))
		}
	}
	return errors.Join(errs...)
}

type githubPullRequest struct {
	githubclient.Pull
	Draft bool `json:"draft"`
	User  struct {
		Login string `json:"login"`
	} `json:"user"`
}

const githubPageSize = 100

func (s *Store) syncPullRequests(ctx context.Context, gh *githubclient.Client, repo string) error {
	var newest sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT max(updated_at) FROM pull_request WHERE repo = ?`, repo).Scan(&newest); err != nil {
		return err
	}
	var pulls []githubPullRequest
	for page := 1; ; page++ {
		var batch []githubPullRequest
		path := fmt.Sprintf("/repos/%s/pulls?state=all&sort=updated&direction=desc&per_page=%d&page=%d", repo, githubPageSize, page)
		if err := gh.Get(ctx, path, &batch); err != nil {
			return err
		}
		if newest.Valid {
			before := slices.IndexFunc(batch, func(pr githubPullRequest) bool { return storedTime(pr.UpdatedAt) < newest.String })
			if before >= 0 {
				pulls = append(pulls, batch[:before]...)
				break
			}
		}
		pulls = append(pulls, batch...)
		if len(batch) < githubPageSize {
			break
		}
	}
	if len(pulls) == 0 {
		return nil
	}
	return inTx(ctx, s.writer, func(tx *sql.Tx) error {
		for _, pr := range pulls {
			if err := upsertPullRequest(ctx, tx, repo, pr); err != nil {
				return fmt.Errorf("PR %d: %w", pr.Number, err)
			}
		}
		return nil
	})
}

func upsertPullRequest(ctx context.Context, tx *sql.Tx, repo string, pr githubPullRequest) error {
	state := pr.State
	var mergedAt any
	switch {
	case !pr.MergedAt.IsZero():
		state, mergedAt = "merged", storedTime(pr.MergedAt)
	case pr.Draft && state == "open":
		state = "draft"
	}
	labels := make([]string, 0, len(pr.Labels))
	for _, label := range pr.Labels {
		labels = append(labels, label.Name)
	}
	rawLabels, err := json.Marshal(labels)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO pull_request (repo, pr, title, author, state, url, labels, body, created_at, merged_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (repo, pr) DO UPDATE SET title = excluded.title, author = excluded.author, state = excluded.state,
  url = excluded.url, labels = excluded.labels, body = excluded.body, created_at = excluded.created_at,
  merged_at = excluded.merged_at, updated_at = excluded.updated_at
WHERE excluded.updated_at > pull_request.updated_at`, repo, pr.Number, pr.Title, pr.User.Login, state, pr.URL,
		string(rawLabels), pr.Body, storedTime(pr.CreatedAt), mergedAt, storedTime(pr.UpdatedAt))
	return err
}

type githubTag struct {
	Name   string `json:"name"`
	Commit struct {
		SHA string `json:"sha"`
	} `json:"commit"`
}

func (s *Store) syncDeploys(ctx context.Context, gh *githubclient.Client) error {
	var tags []githubTag
	if err := gh.Get(ctx, fmt.Sprintf("/repos/%s/tags?per_page=%d", cloudRepo, githubPageSize), &tags); err != nil {
		return err
	}
	tags = slices.DeleteFunc(tags, func(tag githubTag) bool { return !strings.HasPrefix(tag.Name, "prod-") })
	slices.SortFunc(tags, func(first, second githubTag) int {
		firstDate, firstRun := releaseTagKey(first.Name)
		secondDate, secondRun := releaseTagKey(second.Name)
		if order := strings.Compare(firstDate, secondDate); order != 0 {
			return order
		}
		return cmp.Compare(firstRun, secondRun)
	})
	var errs []error
	for index := len(tags) - 1; index > 0 && ctx.Err() == nil; index-- {
		if err := s.syncDeploy(ctx, gh, tags[index-1], tags[index]); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", tags[index-1].Name, err))
		}
	}
	return errors.Join(append(errs, ctx.Err())...)
}

func releaseTagKey(name string) (string, int) {
	split := strings.LastIndex(name, "-")
	run, _ := strconv.Atoi(name[split+1:])
	return name[:split], run
}

var releasePRRef = regexp.MustCompile(`\(#(\d+)\)\s*$`)

func (s *Store) syncDeploy(ctx context.Context, gh *githubclient.Client, previous, current githubTag) error {
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM deploy WHERE repo = ? AND tag = ?)`, cloudRepo, current.Name).Scan(&exists); err != nil || exists {
		return err
	}
	sha := current.Commit.SHA
	prs, err := releaseCompare(ctx, gh, previous.Commit.SHA, sha)
	if err != nil {
		return err
	}
	at, err := releaseTime(ctx, gh, current.Name)
	if err != nil {
		return err
	}
	if at.IsZero() {
		return nil
	}
	rawPRs, err := json.Marshal(prs)
	if err != nil {
		return err
	}
	_, err = s.writer.ExecContext(ctx, `INSERT INTO deploy (repo, tag, sha, deployed_at, prs) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (repo, tag) DO NOTHING`, cloudRepo, current.Name, sha, storedTime(at), string(rawPRs))
	return err
}

func releaseCompare(ctx context.Context, gh *githubclient.Client, previous, current string) ([]int64, error) {
	var comparison struct {
		Commits []struct {
			Commit struct {
				Message string `json:"message"`
			} `json:"commit"`
		} `json:"commits"`
	}
	path := fmt.Sprintf("/repos/%s/compare/%s...%s", cloudRepo, previous, current)
	if err := gh.Get(ctx, path, &comparison); err != nil {
		return nil, err
	}
	prs := []int64{}
	for _, commit := range comparison.Commits {
		subject, _, _ := strings.Cut(commit.Commit.Message, "\n")
		if match := releasePRRef.FindStringSubmatch(subject); match != nil {
			if number, err := strconv.ParseInt(match[1], 10, 64); err == nil {
				prs = append(prs, number)
			}
		}
	}
	return prs, nil
}

// releaseTime reads the tagger date because release.yml cuts the annotated prod tag only after a production run deploys.
func releaseTime(ctx context.Context, gh *githubclient.Client, tag string) (time.Time, error) {
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := gh.Get(ctx, fmt.Sprintf("/repos/%s/git/ref/tags/%s", cloudRepo, tag), &ref); err != nil {
		return time.Time{}, err
	}
	var annotated struct {
		Tagger struct {
			Date time.Time `json:"date"`
		} `json:"tagger"`
	}
	if err := gh.Get(ctx, fmt.Sprintf("/repos/%s/git/tags/%s", cloudRepo, ref.Object.SHA), &annotated); err != nil {
		return time.Time{}, err
	}
	return annotated.Tagger.Date, nil
}
