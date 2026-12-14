package issues

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	customerLine = regexp.MustCompile(`(?m)^Customers:[ \t]*(.+)$`)
	// "Acme (reported, support ticket #7)" or "Globex (affected, missing map legend)"
	customerItem = regexp.MustCompile(`([^,(]+?)\s*\((reported|affected)\b[,\s]*([^)]*)\)`)
	// Customers entries that mean every customer rather than one
	allCustomers = regexp.MustCompile(`(?i)^(all|all customers|everyone)$`)
)

type deploy struct {
	repo string
	at   time.Time
	prs  []int64
}

// Tile is one headline number for the window, the one before it, and a weekly trend.
type Tile struct {
	N     float64   `json:"n"`
	Prev  float64   `json:"prev"`
	Spark []float64 `json:"spark"`
}

// FixWeek counts customer fixes that went live in one week and how long the timed ones took.
type FixWeek struct {
	Week         string   `json:"week"`
	Reported     int      `json:"reported"`
	Found        int      `json:"found"`
	MedianHours  *float64 `json:"median_hours"`
	SlowestHours *float64 `json:"slowest_hours"`
}

// TopCustomer counts the live fixes over the weekly trend that named one customer.
type TopCustomer struct {
	Name     string `json:"name"`
	Fixes    int    `json:"fixes"`
	Reported int    `json:"reported"`
}

// Customer is one entry of a PR's Customers line.
type Customer struct {
	Name   string
	Source string
}

// Overview is the Stats page for one segment, the product or the factory, over the last Days (a week) against the week before.
type Overview struct {
	Segment string `json:"segment"`
	// Sorted reports whether the builder used the recorded pull request sides.
	Sorted       bool    `json:"sorted"`
	Days         int     `json:"days"`
	Deploys      Tile    `json:"deploys"`
	PRsPerDeploy float64 `json:"prs_per_deploy"`
	Shipped      Tile    `json:"shipped"`
	// Parts counts the shipped pull requests by where they changed code: a repo, or the internal dashboard within cloud.
	Parts map[string]int `json:"parts"`
	// Customer counts the shipped pull requests labelled impact:customer; the rest are the side's other work.
	Customer     int           `json:"customer"`
	Weeks        []FixWeek     `json:"weeks"`
	TopCustomers []TopCustomer `json:"top_customers"`
}

type shipped struct {
	repo, body string
	pr         int64
	labels     []string
	created    *time.Time
	merged     time.Time
	live       *time.Time
}

func (p shipped) has(l string) bool { return slices.Contains(p.labels, l) }

// liveWithoutRelease: only cloud ships by release; infra applies and the internal dashboard and the factory deploy on merge.
func (p shipped) liveWithoutRelease() bool {
	if p.repo != cloudRepo {
		return true
	}
	areas := 0
	for _, l := range p.labels {
		if strings.HasPrefix(l, "area:") {
			areas++
			if l != "area:internal-dashboard" {
				return false
			}
		}
	}
	return areas > 0
}

// customers parses a PR's Customers line; the line itself identifies the issue the PR fixes.
func customers(body string) (string, []Customer) {
	m := customerLine.FindStringSubmatch(body)
	if m == nil {
		return "", nil
	}
	var out []Customer
	for _, c := range customerItem.FindAllStringSubmatch(m[1], -1) {
		out = append(out, Customer{Name: strings.TrimSpace(c[1]), Source: c[2]})
	}
	return strings.TrimSpace(m[1]), out
}

const weeks = 12

// topCustomers is how many customers the overview ranks by fixes.
const topCustomers = 8

// window is the overview's period: the last week.
const window = 7

const (
	segmentProduct = "product"
	segmentFactory = "factory"
)

// reviewedRepos are polled for pull requests; the factory's other repos come from the Front desk service.
var (
	cloudRepo     = os.Getenv("FRONTDESK_CLOUD_REPO")
	reviewedRepos = configuredReviewedRepos(cloudRepo, os.Getenv("FRONTDESK_INFRA_REPO"))
)

func configuredReviewedRepos(repos ...string) map[string]bool {
	set := make(map[string]bool)
	for _, repo := range repos {
		if repo != "" {
			set[repo] = true
		}
	}
	return set
}

// prSide is one merged pull request as the Front desk service sorts it onto one side, by the files it changed (its
// sidesOf): one that changed both is product.
type prSide struct {
	Repo     string
	PR       int64
	MergedAt time.Time
	Product  bool
	Factory  bool
}

type prKey struct {
	repo string
	pr   int64
}

func readSides(ctx context.Context, s *Store, since time.Time) ([]prSide, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT repo, number, merged_at, product, factory FROM pr_side
WHERE merged_at >= ? ORDER BY merged_at, repo, number`, since.UTC().Truncate(24*time.Hour).Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []prSide
	for rows.Next() {
		var side prSide
		var merged string
		if err := rows.Scan(&side.Repo, &side.PR, &merged, &side.Product, &side.Factory); err != nil {
			return nil, err
		}
		if side.MergedAt, err = time.Parse(time.RFC3339, merged); err != nil {
			return nil, err
		}
		out = append(out, side)
	}
	return out, rows.Err()
}

func (s *Store) overview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	segment := cmp.Or(q.Get("segment"), segmentProduct)
	if segment != segmentProduct && segment != segmentFactory {
		replyError(w, 422, "segment must be product or factory")
		return
	}
	o, err := s.stats.get(r.Context(), s, segment)
	if err != nil {
		slog.ErrorContext(r.Context(), "factory overview failed", "error", err)
		replyError(w, 503, "Review store unavailable")
		return
	}
	replyJSON(w, 200, o)
}

const (
	// overviewCheck is how often each instance looks for new reviews or deploys.
	overviewCheck = 15 * time.Second
	// overviewMaxAge rebuilds without a new pull request or deploy too: the Front desk service sorts pull requests into sides,
	// and the week moves on.
	overviewMaxAge = 5 * time.Minute
	// overviewRebuild bounds one check and rebuild, so building is never held for longer.
	overviewRebuild = time.Minute
)

// overviews keeps both sides of the Stats page built, so the page opens at once. Each instance builds them when it
// starts (KeepOverviews), then again when pull requests or deploys change, or once they are overviewMaxAge old. A failed rebuild keeps the
// last good one; a read before the first build builds them itself.
type overviews struct {
	building sync.Mutex // one build at a time

	mu    sync.Mutex
	built map[string]*Overview // by segment
	mark  [sha256.Size]byte    // the reviews and deploys they were built from; zero retries the side lookup
	at    time.Time
}

func (o *overviews) read(segment string) (*Overview, [sha256.Size]byte, time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.built[segment], o.mark, o.at
}

func (o *overviews) get(ctx context.Context, s *Store, segment string) (*Overview, error) {
	if v, _, _ := o.read(segment); v != nil {
		return v, nil
	}
	o.building.Lock()
	defer o.building.Unlock()
	if v, _, _ := o.read(segment); v != nil {
		return v, nil
	}
	ctx, cancel := context.WithTimeout(ctx, overviewRebuild)
	defer cancel()
	if err := o.rebuild(ctx, s); err != nil {
		return nil, err
	}
	v, _, _ := o.read(segment)
	return v, nil
}

// KeepOverviews builds the Stats overviews now and keeps them current until ctx ends.
func (s *Store) KeepOverviews(ctx context.Context) {
	t := time.NewTicker(overviewCheck)
	defer t.Stop()
	for {
		s.stats.check(ctx, s)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// check rebuilds both sides when they are out of date; overviewRebuild bounds it, so a stalled database cannot stop the
// loop or hold building for long.
func (o *overviews) check(ctx context.Context, s *Store) {
	ctx, cancel := context.WithTimeout(ctx, overviewRebuild)
	defer cancel()
	mark, err := reviewMark(ctx, s)
	if _, built, at := o.read(segmentProduct); err == nil && mark == built && time.Since(at) < overviewMaxAge {
		return
	}
	// a read is building them already: the next check looks again
	if !o.building.TryLock() {
		return
	}
	err = o.rebuild(ctx, s)
	o.building.Unlock()
	if err != nil {
		slog.WarnContext(ctx, "factory overview rebuild failed", "error", err)
	}
}

// reviewMark hashes each pull request's update time and each deploy's receive time, including out-of-order inserts.
func reviewMark(ctx context.Context, s *Store) ([sha256.Size]byte, error) {
	var mark string
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT group_concat(repo || ' ' || pr || ' ' || updated_at, ',' ORDER BY repo, pr) FROM pull_request), '')
	|| '|' || COALESCE((SELECT group_concat(repo || ' ' || tag || ' ' || received_at, ',' ORDER BY repo, tag) FROM deploy), '')`).Scan(&mark)
	return sha256.Sum256([]byte(mark)), err
}

// rebuild works out both sides from one read of the sides, for a caller that holds o.building.
func (o *overviews) rebuild(ctx context.Context, s *Store) error {
	mark, err := reviewMark(ctx, s)
	if err != nil {
		return err
	}
	now := time.Now()
	sides, err := readSides(ctx, s, now.AddDate(0, 0, -lookBack))
	sorted := err == nil
	if !sorted {
		if last, _, _ := o.read(segmentProduct); last != nil {
			return err
		}
		slog.WarnContext(ctx, "factory overview sides unavailable", "error", err)
		sides, mark = nil, [sha256.Size]byte{}
	}
	built := map[string]*Overview{}
	for _, segment := range []string{segmentProduct, segmentFactory} {
		if built[segment], err = buildOverview(ctx, s, now, segment, sides, sorted); err != nil {
			return err
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.built, o.mark, o.at = built, mark, now
	return nil
}

// lookBack covers the previous week, the 12-week trend, and PRs that shipped long after merging.
const lookBack = 180

// buildOverview works out one segment. Unsorted, every reviewed pull request counts as product and the factory has none.
func buildOverview(ctx context.Context, s *Store, now time.Time, segment string, sides []prSide, sorted bool) (*Overview, error) {
	since := now.AddDate(0, 0, -lookBack)
	prRows, err := s.db.QueryContext(ctx, `SELECT repo, pr, labels, body, created_at, merged_at FROM pull_request
WHERE merged_at > ? AND author NOT GLOB 'dependabot*' ORDER BY repo, pr`, storedTime(since))
	if err != nil {
		return nil, err
	}
	defer func() { _ = prRows.Close() }()
	var prs []shipped
	for prRows.Next() {
		var p shipped
		var rawLabels string
		if err := prRows.Scan(&p.repo, &p.pr, &rawLabels, &p.body, &p.created, &p.merged); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(rawLabels), &p.labels); err != nil {
			return nil, err
		}
		prs = append(prs, p)
	}
	if err := prRows.Err(); err != nil {
		return nil, err
	}
	side := sortBy(sides, sorted)
	prs = inSegment(prs, segment, sides, side)
	type key = prKey
	liveAt := map[key]time.Time{}
	var deploys []deploy
	// every deploy, so a PR's first one is found even when it is older than the window
	deployRows, err := s.db.QueryContext(ctx, `SELECT repo, deployed_at, prs FROM deploy ORDER BY deployed_at`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = deployRows.Close() }()
	for deployRows.Next() {
		var d deploy
		var rawPRs string
		if err := deployRows.Scan(&d.repo, &d.at, &rawPRs); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(rawPRs), &d.prs); err != nil {
			return nil, err
		}
		for _, n := range d.prs {
			if _, ok := liveAt[key{d.repo, n}]; !ok {
				liveAt[key{d.repo, n}] = d.at
			}
		}
		deploys = append(deploys, d)
	}
	if err := deployRows.Err(); err != nil {
		return nil, err
	}

	span := window * 24 * time.Hour
	cur := func(t time.Time) bool { return t.After(now.Add(-span)) && !t.After(now) }
	prev := func(t time.Time) bool { return t.After(now.Add(-2*span)) && !t.After(now.Add(-span)) }
	week := func(t time.Time) int { // 0 = oldest of the trend, -1 = outside it
		i := weeks - 1 - int(now.Sub(t)/(7*24*time.Hour))
		if t.After(now) || i < 0 {
			return -1
		}
		return i
	}
	o := &Overview{Segment: segment, Sorted: sorted, Days: window, Parts: map[string]int{}, Weeks: make([]FixWeek, weeks)}
	for _, t := range []*Tile{&o.Deploys, &o.Shipped} {
		t.Spark = make([]float64, weeks)
	}
	for i := range o.Weeks {
		o.Weeks[i].Week = now.AddDate(0, 0, -7*(weeks-i)).UTC().Format(time.DateOnly)
	}
	weekHours := make([][]float64, weeks)
	type issueKey struct{ repo, line string }
	type issue struct {
		named []Customer
		prs   []*shipped
	}
	issues := map[issueKey]*issue{}
	var order []issueKey
	byCustomer := map[string]*TopCustomer{}
	for i := range prs {
		p := &prs[i]
		// the factory's side of a pull request (dashboard code, factory repos) is live when it merges
		if segment == segmentFactory || p.liveWithoutRelease() {
			p.live = &p.merged
		} else if t, ok := liveAt[key{p.repo, p.pr}]; ok {
			p.live = &t
		}
		if p.has("impact:customer") {
			line, named := customers(p.body)
			k := issueKey{p.repo, line}
			if line == "" {
				k.line = fmt.Sprintf("#%d", p.pr)
			}
			if issues[k] == nil {
				issues[k] = &issue{named: named}
				order = append(order, k)
			}
			issues[k].prs = append(issues[k].prs, p)
		}
		if p.live == nil {
			continue
		}
		t := *p.live
		if cur(t) {
			o.Shipped.N++
			o.Parts[partOf(p.repo, segment)]++
			if p.has("impact:customer") {
				o.Customer++
			}
		} else if prev(t) {
			o.Shipped.Prev++
		}
		if i := week(t); i >= 0 {
			o.Shipped.Spark[i]++
		}
	}
	for _, k := range order {
		is := issues[k]
		var created *time.Time
		var live time.Time
		allLive, knownStart := true, true
		for _, p := range is.prs {
			if p.created == nil {
				knownStart = false
			} else if created == nil || p.created.Before(*created) {
				created = p.created
			}
			if p.live == nil {
				allLive = false
			} else if p.live.After(live) {
				live = *p.live
			}
		}
		// an issue is fixed once its last PR is live
		if !allLive {
			continue
		}
		var hs []float64
		// one PR without an opened time leaves the issue's start unknown
		if knownStart && created != nil {
			hs = []float64{live.Sub(*created).Hours()}
		}
		// without a Customers line the source is unknown, so the fix counts in neither reported nor found
		reported := slices.ContainsFunc(is.named, func(c Customer) bool { return c.Source == "reported" })
		found := !reported && len(is.named) > 0
		if i := week(live); i >= 0 {
			weekHours[i] = append(weekHours[i], hs...)
			if reported {
				o.Weeks[i].Reported++
			} else if found {
				o.Weeks[i].Found++
			}
			// a Customers line may repeat a name; the fix counts once for it, as reported if any entry says so
			reportedBy := map[string]bool{}
			for _, c := range is.named {
				if allCustomers.MatchString(c.Name) {
					continue
				}
				k := strings.ToLower(c.Name)
				reportedBy[k] = reportedBy[k] || c.Source == "reported"
				if byCustomer[k] == nil {
					byCustomer[k] = &TopCustomer{Name: c.Name}
				}
			}
			for k, rep := range reportedBy {
				byCustomer[k].Fixes++
				if rep {
					byCustomer[k].Reported++
				}
			}
		}
	}
	for i, h := range weekHours {
		if len(h) > 0 {
			m, slow := median(h), slices.Max(h)
			o.Weeks[i].MedianHours, o.Weeks[i].SlowestHours = &m, &slow
		}
	}
	o.TopCustomers = []TopCustomer{}
	for _, t := range byCustomer {
		o.TopCustomers = append(o.TopCustomers, *t)
	}
	sort.Slice(o.TopCustomers, func(i, j int) bool {
		a, b := o.TopCustomers[i], o.TopCustomers[j]
		if a.Fixes != b.Fixes {
			return a.Fixes > b.Fixes
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	o.TopCustomers = o.TopCustomers[:min(topCustomers, len(o.TopCustomers))]
	// the factory deploys on merge: production releases are the product's
	shippedByDeploys := 0
	for _, d := range deploys {
		t := d.at
		if d.repo != cloudRepo || segment != segmentProduct {
			continue
		}
		if cur(t) {
			o.Deploys.N++
			for _, n := range d.prs {
				if side(key{d.repo, n}, segmentProduct) { // a dashboard-only pull request in a release went live before it
					shippedByDeploys++
				}
			}
		} else if prev(t) {
			o.Deploys.Prev++
		}
		if j := week(t); j >= 0 {
			o.Deploys.Spark[j]++
		}
	}
	if o.Deploys.N > 0 {
		o.PRsPerDeploy = float64(shippedByDeploys) / o.Deploys.N
	}
	return o, nil
}

// sortBy says whether a pull request is on a segment's side. Unsorted, every one is product. A pull request the Front desk
// service has not sorted yet counts as product, as it sorts a cloud pull request whose files it has not read.
func sortBy(sides []prSide, sorted bool) func(k prKey, segment string) bool {
	bySide := make(map[prKey]prSide, len(sides))
	for _, sd := range sides {
		bySide[prKey{sd.Repo, sd.PR}] = sd
	}
	return func(k prKey, segment string) bool {
		sd, ok := bySide[k]
		switch {
		case !sorted || !ok:
			return segment == segmentProduct
		case segment == segmentProduct:
			return sd.Product
		default:
			return sd.Factory
		}
	}
}

// inSegment keeps the reviewed pull requests on the segment's side and, for the factory, adds its own repos' merges, which
// go live on merge.
func inSegment(prs []shipped, segment string, sides []prSide, side func(prKey, string) bool) []shipped {
	var out []shipped
	for _, p := range prs {
		if side(prKey{p.repo, p.pr}, segment) {
			out = append(out, p)
		}
	}
	if segment == segmentFactory {
		for _, sd := range sides {
			if sd.Factory && !reviewedRepos[sd.Repo] {
				out = append(out, shipped{repo: sd.Repo, pr: sd.PR, merged: sd.MergedAt})
			}
		}
	}
	return out
}

// partOf names where a shipped pull request changed code: its repo, or the internal dashboard for the factory's cloud ones.
func partOf(repo, segment string) string {
	if repo == cloudRepo && segment == segmentFactory {
		return "internal-dashboard"
	}
	if _, name, ok := strings.Cut(repo, "/"); ok {
		return name
	}
	return repo
}
