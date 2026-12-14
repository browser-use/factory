package frontdesk

import (
	"context"
)

// The Stats page shows the product or the factory that builds it, one at a time. sidesOf is the one place a pull request
// is sorted: by the files it changes, since the internal dashboard lives in the product repo. A pull request that changes
// both is product, so each one is on exactly one side.
const (
	segmentProduct = "product"
	segmentFactory = "factory"
)

const dashboardDir = "internal-dashboard/"

// factoryRepos are the factory's alone; productRepos ship to customers. The cloud repo is split by its files.
var (
	factoryRepos = configuredRepos("FRONTDESK_FACTORY_REPOS", factoryRepo, observabilityRepo)
	productRepos = configuredRepos("FRONTDESK_PRODUCT_REPOS", infraRepo)
)

func configuredRepos(name string, repos ...string) map[string]bool {
	set := make(map[string]bool)
	for _, repo := range append(repos, configList(name)...) {
		if repo != "" {
			set[repo] = true
		}
	}
	return set
}

// linkedPR is a pull request of a task: its sides once merged and sorted (pr_side), else its area as pr_area holds it
// ("" until read).
type linkedPR struct {
	repo, area               string
	sorted, product, factory bool
}

// segmentOf is a task's side: product when any of its pull requests is product work, factory when they are only the
// factory's, and by its area while it has none in either. A sorted pull request goes by sidesOf, so a task agrees with
// the pull requests the Stats page counts; one not sorted yet (open, or merged since the last sync) by its repo and main
// area.
func segmentOf(area string, prs []linkedPR) string {
	factory := false
	for _, p := range prs {
		switch {
		case p.sorted && p.product:
			return segmentProduct
		case p.sorted:
			factory = factory || p.factory
		case factoryRepos[p.repo], cloudRepo != "" && p.repo == cloudRepo && p.area == "Internal dashboard":
			factory = true
		case productRepos[p.repo], cloudRepo != "" && p.repo == cloudRepo:
			return segmentProduct
		}
	}
	if factory || area == "Factory" || area == "Internal dashboard" || area == "Observability" {
		return segmentFactory
	}
	return segmentProduct
}

// prAreasByTask lists every task's pull requests with their areas.
func (s *store) prAreasByTask(ctx context.Context) (map[string][]linkedPR, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.task_id, p.repo, COALESCE(a.area, ''), s.repo IS NOT NULL,
		COALESCE(s.product, 0), COALESCE(s.factory, 0) FROM prs p
		LEFT JOIN pr_area a ON a.repo = p.repo AND a.number = p.number
		LEFT JOIN pr_side s ON s.repo = p.repo AND s.number = p.number`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]linkedPR{}
	for rows.Next() {
		var id string
		var p linkedPR
		if err := rows.Scan(&id, &p.repo, &p.area, &p.sorted, &p.product, &p.factory); err != nil {
			return nil, err
		}
		out[id] = append(out[id], p)
	}
	return out, rows.Err()
}
