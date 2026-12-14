package github

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

const (
	// SideBackfill covers the dashboard overview's 180 days (its 12-week trend and pull requests released long after
	// merging) for a repo seen for the first time.
	SideBackfill = 182 * 24 * time.Hour
	// SideOverlap reads again the days before the last read ended, for merges GitHub's search lists late.
	SideOverlap = 2 * 24 * time.Hour
	sideEvery   = 10 * time.Minute
	// sideWindow keeps one search under GitHub's 1,000-result cap; a busy repo can merge hundreds in a week.
	sideWindow = 3 * 24 * time.Hour
)

const (
	ProductGroup = "product"
	FactoryGroup = "factory"
)

type SidesConfig struct {
	CloudRepo                  string
	FactoryRepos, ProductRepos map[string]bool
	DashboardDir               string
}

// sideRepos are the repos the Stats page counts.
func (cfg SidesConfig) Repos() []string {
	var repos []string
	if cfg.CloudRepo != "" {
		repos = append(repos, cfg.CloudRepo)
	}
	for r := range cfg.FactoryRepos {
		repos = append(repos, r)
	}
	for r := range cfg.ProductRepos {
		repos = append(repos, r)
	}
	slices.Sort(repos)
	return repos
}

// SidesOf sorts a pull request of a listed repo onto one side; a split-repo PR with no files read is product, as most of that
// repo is.
func (cfg SidesConfig) SidesOf(repo string, files []string) (product, factory bool) {
	switch {
	case cfg.FactoryRepos[repo]:
		return false, true
	case cfg.ProductRepos[repo]:
		return true, false
	case cfg.CloudRepo == "" || repo != cfg.CloudRepo:
		return false, false
	}
	product = len(files) == 0 || slices.ContainsFunc(files, func(f string) bool { return !strings.HasPrefix(f, cfg.DashboardDir) })
	return product, !product
}

// mergedPRs lists a repo's pull requests merged from one time to another, sorted by their files, through the REST search
// that every GitHub route serves (the stopgap serves GraphQL on another host). Only a split repo's pull requests read their
// files; GitHub lists no more than 300. A window the search lists only in part (more than 1,000 merges, or an incomplete
// answer) fails, so its cursor stays and it is read again.
func (cfg SidesConfig) MergedPRs(ctx context.Context, _ any, host factory.Host, repo string, from, to time.Time) ([]factory.PullRequestSnapshot, error) {
	var out []factory.PullRequestSnapshot
	for page := 1; page <= 10; page++ {
		results, more, err := host.GitHubMergedPullRequests(ctx, repo, from, to, page)
		if err != nil {
			return nil, err
		}
		for _, n := range results {
			var files []string
			if repo == cfg.CloudRepo {
				if files, _, err = host.GitHubPullRequestFiles(ctx, repo, n.Number); err != nil {
					return nil, err
				}
			}
			product, internal := cfg.SidesOf(repo, files)
			snapshot := factory.PullRequestSnapshot{PR: factory.PullRequest{Repo: repo, Number: n.Number}, Title: n.Title, URL: n.URL, MergedAt: n.MergedAt}
			if product {
				snapshot.Groups = append(snapshot.Groups, ProductGroup)
			}
			if internal {
				snapshot.Groups = append(snapshot.Groups, FactoryGroup)
			}
			out = append(out, snapshot)
		}
		if !more {
			return out, nil
		}
	}
	return nil, fmt.Errorf("GitHub merged pull request search exceeds limit")
}

// syncSides reads each repo's merges since it was last read, a window at a time; a failed repo is tried again next time.
func (cfg SidesConfig) Sync(ctx context.Context, gh any, host factory.Host, now time.Time) {
	for _, repo := range cfg.Repos() {
		through, err := host.PullRequestSnapshotCursor(ctx, repo, now.Add(-SideBackfill+SideOverlap))
		from := through.Add(-SideOverlap)
		for err == nil && from.Before(now) {
			to := from.Add(sideWindow)
			if to.After(now) {
				to = now
			}
			var prs []factory.PullRequestSnapshot
			if prs, err = cfg.MergedPRs(ctx, gh, host, repo, from, to); err == nil {
				err = host.SavePullRequestSnapshots(context.WithoutCancel(ctx), repo, to, prs)
			}
			from = to
		}
		if err != nil && ctx.Err() == nil {
			slog.Error(fmt.Sprintf("pr sides for %s: %v", repo, err))
		}
	}
}

func (cfg SidesConfig) Follow(ctx context.Context, gh any, host factory.Host) {
	tick := time.NewTicker(sideEvery)
	defer tick.Stop()
	for {
		cfg.Sync(ctx, gh, host, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
