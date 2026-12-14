package issues

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

func init() {
	cloudRepo = "your-org/cloud"
	reviewedRepos = configuredReviewedRepos(cloudRepo, "your-org/infra")
}

// One week of pull requests split both ways: each side counts its own, a pull request that changes both is product, and
// the factory's go live when they merge.
func TestBuildOverviewBySegment(t *testing.T) {
	db := testDB(t)
	ctx := t.Context()
	now := time.Date(2000, 1, 27, 10, 0, 0, 0, time.UTC)
	merged := now.Add(-48 * time.Hour)
	for _, p := range []struct {
		repo   string
		pr     int
		labels []string
	}{
		{cloudRepo, 1, []string{"area:frontend", "impact:customer"}},           // product
		{cloudRepo, 2, []string{"area:internal-dashboard", "impact:internal"}}, // dashboard only
		{cloudRepo, 3, []string{"area:frontend", "area:internal-dashboard"}},   // both
		{cloudRepo, 4, nil},                       // dashboard files, no labels
		{cloudRepo, 5, []string{"area:unmapped"}}, // not sorted yet
		{"your-org/infra", 6, nil},                // product, live on merge
	} {
		labels, _ := json.Marshal(append([]string{}, p.labels...))
		execSQL(t, db, `INSERT INTO pull_request (repo, pr, title, author, state, url, labels, body, created_at, merged_at, updated_at)
			VALUES (?1, ?2, '', '', 'merged', '', ?3, '', ?4, ?4, ?4)`, p.repo, p.pr, string(labels), storedTime(merged))
	}
	execSQL(t, db, `UPDATE pull_request SET body = 'Customers: Acme (reported, support ticket #7)', created_at = ? WHERE repo = ? AND pr = 1`, storedTime(now.Add(-72*time.Hour)), cloudRepo)
	// a release after the merges holds only 1 and 5: the others wait for the next one on the product side
	execSQL(t, db, `INSERT INTO deploy (repo, tag, sha, deployed_at, prs) VALUES ('your-org/cloud', 'v1', 'abc', ?, '[1,5]')`, storedTime(now.Add(-24*time.Hour)))
	sides := []prSide{
		{Repo: cloudRepo, PR: 1, Product: true},
		{Repo: cloudRepo, PR: 2, Factory: true},
		{Repo: cloudRepo, PR: 3, Product: true},
		{Repo: cloudRepo, PR: 4, Factory: true},
		{Repo: "your-org/infra", PR: 6, Product: true},
		{Repo: "your-org/software-factory", PR: 9, MergedAt: merged, Factory: true},
		// a product side outside the polled repos stays out of both segments
		{Repo: "your-org/app", PR: 8, MergedAt: merged, Product: true},
	}
	s := New(db, db)
	product, err := buildOverview(ctx, s, now, segmentProduct, sides, true)
	if err != nil {
		t.Fatal(err)
	}
	if product.Shipped.N != 3 || product.Parts["cloud"] != 2 || product.Parts["infra"] != 1 || product.Deploys.N != 1 || product.PRsPerDeploy != 2 || product.Customer != 1 {
		t.Errorf("product = shipped %v parts %v deploys %v per %v customer %d", product.Shipped.N, product.Parts, product.Deploys.N, product.PRsPerDeploy, product.Customer)
	}
	factory, err := buildOverview(ctx, s, now, segmentFactory, sides, true)
	if err != nil {
		t.Fatal(err)
	}
	if factory.Shipped.N != 3 || factory.Parts["internal-dashboard"] != 2 || factory.Parts["software-factory"] != 1 || factory.Deploys.N != 0 {
		t.Errorf("factory = shipped %v parts %v deploys %v", factory.Shipped.N, factory.Parts, factory.Deploys.N)
	}
	for _, out := range []*Overview{product, factory} {
		body, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		assertDashboardJSON(t, "overview_"+out.Segment, append(body, '\n'))
	}
	// unsorted: the product is every reviewed pull request, as before the split, and the factory has none
	all, err := buildOverview(ctx, s, now, segmentProduct, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	none, err := buildOverview(ctx, s, now, segmentFactory, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if all.Shipped.N != 4 || all.PRsPerDeploy != 2 || none.Shipped.N != 0 {
		t.Errorf("unsorted: product %v (%v per deploy), factory %v", all.Shipped.N, all.PRsPerDeploy, none.Shipped.N)
	}
}

// The goldens were captured from dashboard-go at a0930487e with the same fixtures on PostgreSQL.
func assertDashboardJSON(t *testing.T, name string, body []byte) {
	t.Helper()
	want, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != string(want) {
		t.Fatalf("want %s\ngot  %s", want, body)
	}
}

func TestOverviewCache(t *testing.T) {
	db := testDB(t)
	s := New(db, db)
	ctx := t.Context()
	now := time.Now().UTC()
	execSQL(t, db, `CREATE TABLE pr_side (repo TEXT, number INTEGER, merged_at TEXT, product INTEGER, factory INTEGER)`)
	execSQL(t, db, `INSERT INTO pr_side VALUES ('your-org/software-factory', 9, ?, 0, 1)`, now.Add(-time.Hour).Format(time.RFC3339))
	first, err := s.stats.get(ctx, s, segmentFactory)
	if err != nil || first.Shipped.N != 1 || !first.Sorted {
		t.Fatalf("cold read: %+v %v", first, err)
	}
	const addDeploy = `INSERT INTO deploy (repo, tag, sha, deployed_at, prs) VALUES ('your-org/cloud', 'prod-today', 'abc', ?, '[]')`
	execSQL(t, db, addDeploy, storedTime(now))
	s.stats.check(ctx, s)
	product, mark, built := s.stats.read(segmentProduct)
	if product.Deploys.N != 1 {
		t.Fatalf("deploy did not trigger rebuild: %+v", product)
	}
	s.stats.check(ctx, s)
	if got, _, at := s.stats.read(segmentProduct); got != product || at != built {
		t.Fatal("unchanged data rebuilt")
	}
	execSQL(t, db, `UPDATE deploy SET received_at = ?`, storedTime(now.Add(time.Hour)))
	s.stats.check(ctx, s)
	if got, newMark, _ := s.stats.read(segmentProduct); got == product || newMark == mark {
		t.Fatal("repeat receipt did not trigger a rebuild")
	}
	execSQL(t, db, `INSERT INTO pull_request (repo, pr, title, author, state, url, labels, body, created_at, updated_at)
		VALUES (?, 1, '', '', 'open', '', '[]', '', ?2, ?2)`, cloudRepo, storedTime(now))
	_, mark, _ = s.stats.read(segmentProduct)
	s.stats.check(ctx, s)
	if _, newMark, _ := s.stats.read(segmentProduct); newMark == mark {
		t.Fatal("a new pull request did not trigger a rebuild")
	}
	execSQL(t, db, `DELETE FROM pr_side`)
	s.stats.at = now.Add(-overviewMaxAge)
	s.stats.check(ctx, s)
	last, _, _ := s.stats.read(segmentFactory)
	if last.Shipped.N != 0 {
		t.Fatal("expired overview missed a side change")
	}
	execSQL(t, db, `UPDATE deploy SET received_at = ?; DROP TABLE pr_side`, storedTime(now.Add(2*time.Hour)))
	s.stats.check(ctx, s)
	if got, err := s.stats.get(ctx, s, segmentFactory); got != last || err != nil {
		t.Fatalf("failed refresh replaced the last good result: %+v %v", got, err)
	}
	cold := New(db, db)
	if got, err := cold.stats.get(ctx, cold, segmentProduct); err != nil || got.Sorted || got.Deploys.N != 1 {
		t.Fatalf("cold read without sides: %+v %v", got, err)
	}
}
