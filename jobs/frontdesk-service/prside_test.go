package frontdesk

import (
	"context"
	"encoding/json"
	"fmt"
	ghclient "github.com/browser-use/factory/jobs/frontdesk-service/internal/githubclient"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	ghplugin "github.com/browser-use/factory/jobs/frontdesk-service/plugins/github"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/usage"
)

func TestSidesOfSortsByFiles(t *testing.T) {
	for _, c := range []struct {
		repo             string
		files            []string
		product, factory bool
	}{
		{cloudRepo, []string{"frontend/a.tsx", "backend/go/b.go"}, true, false},
		{cloudRepo, []string{"internal-dashboard/frontend/a.tsx"}, false, true},
		{cloudRepo, []string{"internal-dashboard/backend/x.go", "backend/go/y.go"}, true, false},
		{cloudRepo, nil, true, false},
		{cloudRepo, []string{"internal-dashboardx/a"}, true, false},
		{factoryRepo, []string{"jobs/x.go"}, false, true},
		{"your-org/observability", nil, false, true},
		{"your-org/infra", []string{"internal-dashboard/x"}, true, false},
		{"your-org/app", nil, true, false},
		{"your-org/elsewhere", nil, false, false},
	} {
		if p, f := githubSides.SidesOf(c.repo, c.files); p != c.product || f != c.factory {
			t.Errorf("sidesOf(%s, %v) = %v, %v; want %v, %v", c.repo, c.files, p, f, c.product, c.factory)
		}
	}
}

func TestSegmentOfPutsObservabilityWithTheFactory(t *testing.T) {
	for _, c := range []struct {
		area string
		prs  []linkedPR
		want string
	}{
		{"", []linkedPR{{repo: "your-org/observability", area: "Observability"}}, segmentFactory},
		{"Observability", nil, segmentFactory},
		{"", []linkedPR{{repo: cloudRepo, area: "Internal dashboard"}}, segmentFactory},
		{"", []linkedPR{{repo: cloudRepo, area: "Internal dashboard"}, {repo: "your-org/infra", area: "Infra"}}, segmentProduct},
		{"", []linkedPR{{repo: cloudRepo}}, segmentProduct},
		// merged and sorted: a mostly-dashboard PR that also changes the product is product work, as the Stats page counts it
		{"", []linkedPR{{repo: cloudRepo, area: "Internal dashboard", sorted: true, product: true, factory: true}}, segmentProduct},
		{"Cloud backend", []linkedPR{{repo: cloudRepo, area: "Cloud backend", sorted: true, factory: true}}, segmentFactory},
		{"Cloud backend", nil, segmentProduct},
		{"Factory", nil, segmentFactory},
	} {
		if got := segmentOf(c.area, c.prs); got != c.want {
			t.Errorf("segmentOf(%q, %v) = %s, want %s", c.area, c.prs, got, c.want)
		}
	}
}

// fakeSearch answers the REST search with the pull requests merged in the query's range, and their files.
func fakeSearch(t *testing.T, prs map[string][]map[string]any) (*github, *[]string) {
	t.Helper()
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		if repo, n, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/v3/repos/"), "/pulls/"); ok {
			for _, p := range prs[repo] {
				if fmt.Sprint(p["number"])+"/files" == n {
					files := []map[string]any{}
					for _, f := range p["files"].([]string) {
						files = append(files, map[string]any{"filename": f})
					}
					page, _ := strconv.Atoi(r.URL.Query().Get("page"))
					page = max(page, 1)
					files = files[min((page-1)*100, len(files)):min(page*100, len(files))]
					_ = json.NewEncoder(w).Encode(files)
					return
				}
			}
			http.NotFound(w, r)
			return
		}
		if r.URL.Path != "/api/v3/search/issues" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		q := r.URL.Query().Get("q")
		queries = append(queries, q)
		repo := strings.TrimPrefix(strings.Fields(q)[0], "repo:")
		rng := strings.Split(strings.TrimPrefix(strings.Fields(q)[3], "merged:"), "..")
		from, _ := time.Parse(time.RFC3339, rng[0])
		to, _ := time.Parse(time.RFC3339, rng[1])
		items := []map[string]any{}
		for _, p := range prs[repo] {
			at, _ := time.Parse(time.RFC3339, p["mergedAt"].(string))
			if !at.Before(from) && !at.After(to) {
				items = append(items, map[string]any{"number": p["number"], "title": p["title"], "html_url": p["url"],
					"pull_request": map[string]any{"merged_at": p["mergedAt"]}})
			}
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		if page < 1 || per < 1 {
			t.Errorf("search %q without page or per_page", r.URL.RawQuery)
			page, per = 1, 100
		}
		if page > 10 {
			w.WriteHeader(http.StatusUnprocessableEntity) // the search lists no more than 1,000
			return
		}
		total := len(items)
		items = items[min((page-1)*per, len(items)):min(page*per, len(items))]
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": total, "items": items})
	}))
	t.Cleanup(srv.Close)
	return newGitHub(srv.URL+"/api/v3", srv.Client()), &queries
}

func pr(n int, at string, files ...string) map[string]any {
	return map[string]any{"number": n, "title": "PR", "url": "https://github.com/x/pull/1", "mergedAt": at, "files": files}
}

func TestSyncSidesBackfillsThenReadsOnlyNewMerges(t *testing.T) {
	st := testStore(t)
	now := time.Date(2026, 11, 8, 10, 0, 0, 0, time.UTC)
	gh, queries := fakeSearch(t, map[string][]map[string]any{
		cloudRepo: {
			pr(1, "2026-11-01T10:00:00Z", "frontend/a.tsx"),
			pr(2, "2026-11-02T10:00:00Z", "internal-dashboard/a.tsx"),
			pr(3, "2026-11-02T11:00:00Z", "internal-dashboard/a.tsx", "backend/b.go"),
			pr(4, "2026-11-02T12:00:00Z", "backend/c.go"),
			pr(5, "2026-08-01T12:00:00Z", "backend/old.go"), // before the backfill
		},
		factoryRepo: {pr(9, "2026-11-07T10:00:00Z", "jobs/x.go")},
	})
	host := pluginHost{store: st, githubFilesClient: gh, githubFilesRepos: githubSidebarRepos()}
	githubSides.Sync(context.Background(), gh, host, now)
	got, err := st.prSides(context.Background(), now.AddDate(0, 0, -30))
	if err != nil {
		t.Fatal(err)
	}
	sides := map[int][2]bool{}
	for _, p := range got {
		sides[p.PR] = [2]bool{p.Product, p.Factory}
	}
	want := map[int][2]bool{1: {true, false}, 2: {false, true}, 3: {true, false}, 4: {true, false}, 9: {false, true}}
	if len(sides) != len(want) {
		t.Fatalf("sides = %v", sides)
	}
	for n, w := range want {
		if sides[n] != w {
			t.Errorf("PR %d = %v, want %v", n, sides[n], w)
		}
	}
	// a second pass starts two days before the first ended, not at the backfill, in every repo including one with no merges
	*queries = nil
	githubSides.Sync(context.Background(), gh, host, now.Add(10*time.Minute))
	var cloud []string
	for _, q := range *queries {
		if strings.HasPrefix(q, "repo:"+cloudRepo+" ") {
			cloud = append(cloud, q)
		}
	}
	if len(*queries) != len(githubSides.Repos()) || len(cloud) != 1 || !strings.HasSuffix(cloud[0], "merged:2026-11-06T10:00:00Z..2026-11-08T10:10:00Z") {
		t.Errorf("second pass reads = %q", *queries)
	}
	if len(*queries) == 0 {
		t.Fatal("second pass read nothing")
	}
}

func TestLivePRSides(t *testing.T) {
	st := testStore(t)
	if err := st.savePRSides(context.Background(), cloudRepo, time.Now(), []PRSide{
		{Repo: cloudRepo, PR: 1, Title: "a", URL: "u", MergedAt: "2026-11-01T10:00:00Z", Product: true},
		{Repo: factoryRepo, PR: 2, Title: "b", URL: "u", MergedAt: "2026-10-01T10:00:00Z", Factory: true},
	}); err != nil {
		t.Fatal(err)
	}
	h := newHandler(config{key: "k", login: "admin", allowedIPs: allowAll(t), store: st})
	if w := do(h, "GET", "/live/pr-sides", "Bearer k", ""); w.Code != 400 {
		t.Fatalf("no since = %d", w.Code)
	}
	w := do(h, "GET", "/live/pr-sides?since=2026-10-15", "Bearer k", "")
	var out struct{ PRs []PRSide }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 || len(out.PRs) != 1 || out.PRs[0].PR != 1 || !out.PRs[0].Product {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestSpendBySegment(t *testing.T) {
	st := spendStore(t)
	ctx := context.Background()
	st.update(ctx, "dash", newTask("Dashboard"), nil, "")
	st.linkPR(ctx, "dash", factoryRepo, 7)
	st.update(ctx, "api", newTask("API"), nil, "")
	if err := st.setArea(ctx, "api", "Cloud backend", areaHand); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Format(usageTimeForm)
	spendRow(t, st, at, "worker", "dash", "claude-opus-5-5", 1_000_000)
	spendRow(t, st, at, "worker", "api", "claude-opus-5-5", 2_000_000)
	spendRow(t, st, at, "Monitor", "", "claude-opus-5-5", 3_000_000)
	h := newHandler(config{key: "k", login: "admin", allowedIPs: allowAll(t), store: st})
	for seg, want := range map[string]float64{"": 24, "product": 8, "factory": 16} {
		w := do(h, "GET", "/live/spend?as=admin&days=7&segment="+url.QueryEscape(seg), "Bearer k", "")
		var r usage.SpendReport
		if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || !near(r.Week, want) {
			t.Errorf("segment %q: %d week %v, want %v", seg, w.Code, r.Week, want)
		}
	}
	if w := do(h, "GET", "/live/spend?as=admin&segment=both", "Bearer k", ""); w.Code != 400 {
		t.Errorf("segment=both = %d", w.Code)
	}
}

// allowAll is an allowlist holding the address do() sends from.
func allowAll(t *testing.T) string {
	t.Helper()
	p := t.TempDir() + "/allowed"
	writeLines(t, p, "203.0.113.7")
	return p
}

// A window with more merges than one page reads the next page, and only that.
func TestMergedPRsReadsEveryPage(t *testing.T) {
	var merged []map[string]any
	for n := 1; n <= 101; n++ {
		merged = append(merged, pr(n, "2026-11-01T10:00:00Z"))
	}
	gh, queries := fakeSearch(t, map[string][]map[string]any{factoryRepo: merged})
	prs, err := githubSides.MergedPRs(context.Background(), gh, pluginHost{githubFilesClient: gh, githubFilesRepos: githubSidebarRepos()}, factoryRepo, time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 1, 11, 0, 0, 0, time.UTC))
	if err != nil || len(prs) != 101 || prs[100].PR.Number != 101 || len(*queries) != 2 {
		t.Fatalf("%d prs, %d reads, %v", len(prs), len(*queries), err)
	}
}

// A window the search lists only in part fails, so its cursor stays: more merges than it lists, or an incomplete answer.
func TestMergedPRsRefusesWhatTheSearchListsInPart(t *testing.T) {
	var merged []map[string]any
	for n := 1; n <= 1001; n++ {
		merged = append(merged, pr(n, "2026-11-01T10:00:00Z"))
	}
	gh, queries := fakeSearch(t, map[string][]map[string]any{factoryRepo: merged, cloudRepo: merged[:1000]})
	from, to := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 1, 11, 0, 0, 0, time.UTC)
	if prs, err := githubSides.MergedPRs(context.Background(), gh, pluginHost{githubFilesClient: gh, githubFilesRepos: githubSidebarRepos()}, factoryRepo, from, to); err == nil || prs != nil || len(*queries) != 1 {
		t.Fatalf("1001 merges: %d prs, %v, %d searches", len(prs), err, len(*queries))
	}
	incomplete := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 2, "incomplete_results": true,
			"items": []map[string]any{{"number": 1, "title": "t", "html_url": "u", "pull_request": map[string]any{"merged_at": "2026-11-01T10:00:00Z"}}}})
	}))
	defer incomplete.Close()
	if prs, err := githubSides.MergedPRs(context.Background(), newGitHub(incomplete.URL+"/api/v3", incomplete.Client()), pluginHost{}, factoryRepo, from, to); err == nil || prs != nil {
		t.Fatalf("incomplete: %d prs, %v", len(prs), err)
	}
}

// Searches go no faster than the client search gap (timed at the server, so with some slack), so a backfill stays under
// the shared search limit.
func TestSearchesKeepTheirGap(t *testing.T) {
	var at []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		at = append(at, time.Now())
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
	}))
	defer srv.Close()
	gh := ghclient.New(ghclient.Config{BaseURL: srv.URL + "/api/v3", HTTPClient: srv.Client(), SearchGap: 100 * time.Millisecond})
	from := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	for i := range 3 {
		if _, err := githubSides.MergedPRs(context.Background(), gh, pluginHost{githubFilesClient: gh, githubFilesRepos: githubSidebarRepos()}, factoryRepo, from, from.Add(time.Duration(i+1)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if len(at) != 3 || at[1].Sub(at[0]) < 90*time.Millisecond || at[2].Sub(at[1]) < 90*time.Millisecond {
		t.Fatalf("searches at %v", at)
	}
}

// Ten full pages are every merge of a window of exactly 1,000.
func TestMergedPRsReadsTenPagesAtMost(t *testing.T) {
	var merged []map[string]any
	for n := 1; n <= 1000; n++ {
		merged = append(merged, pr(n, "2026-11-01T10:00:00Z"))
	}
	gh, queries := fakeSearch(t, map[string][]map[string]any{factoryRepo: merged})
	prs, err := githubSides.MergedPRs(context.Background(), gh, pluginHost{githubFilesClient: gh, githubFilesRepos: githubSidebarRepos()}, factoryRepo, time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 1, 11, 0, 0, 0, time.UTC))
	if err != nil || len(prs) != 1000 || len(*queries) != 10 {
		t.Fatalf("%d prs, %d searches, %v", len(prs), len(*queries), err)
	}
}

// A cloud pull request is sorted by every file GitHub lists, past GraphQL's first 100.
func TestMergedPRsSortsCloudByAllItsFiles(t *testing.T) {
	files := []string{}
	for i := 0; i < 100; i++ {
		files = append(files, "internal-dashboard/x.go")
	}
	gh, _ := fakeSearch(t, map[string][]map[string]any{
		cloudRepo:   {pr(7, "2026-11-01T10:00:00Z", append(files, "backend/y.go")...)},
		factoryRepo: {pr(8, "2026-11-01T10:00:00Z")},
	})
	from, to := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 1, 11, 0, 0, 0, time.UTC)
	prs, err := githubSides.MergedPRs(context.Background(), gh, pluginHost{githubFilesClient: gh, githubFilesRepos: githubSidebarRepos()}, cloudRepo, from, to)
	if err != nil || len(prs) != 1 || !slices.Equal(prs[0].Groups, []string{ghplugin.ProductGroup}) {
		t.Fatalf("prs = %+v %v", prs, err)
	}
	// a repo sorted by its name reads no files (the fixture has none to give)
	if prs, err = githubSides.MergedPRs(context.Background(), gh, pluginHost{githubFilesClient: gh, githubFilesRepos: githubSidebarRepos()}, factoryRepo, from, to); err != nil || len(prs) != 1 || !slices.Equal(prs[0].Groups, []string{ghplugin.FactoryGroup}) {
		t.Fatalf("factory prs = %+v %v", prs, err)
	}
}

func TestAFailedFirstReadKeepsTheBackfillStart(t *testing.T) {
	st := testStore(t)
	now := time.Date(2026, 11, 8, 10, 0, 0, 0, time.UTC)
	host := pluginHost{store: st}
	initial := now.Add(-ghplugin.SideBackfill + ghplugin.SideOverlap)
	first, err := host.PullRequestSnapshotCursor(context.Background(), cloudRepo, initial)
	if err != nil {
		t.Fatal(err)
	}
	// nothing was read, and the next pass comes ten minutes later
	again, err := host.PullRequestSnapshotCursor(context.Background(), cloudRepo, initial.Add(10*time.Minute))
	if err != nil || !again.Equal(first) || !first.Equal(initial) {
		t.Fatalf("first %v, again %v (%v)", first, again, err)
	}
}

func TestMergedPRsPageFileRequestOrder(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		failFile, failSearch bool
	}{
		{name: "success"}, {name: "file failure", failFile: true}, {name: "second search failure", failSearch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/search/issues" {
					page := r.URL.Query().Get("page")
					requests = append(requests, "search "+page)
					if page == "2" && tc.failSearch {
						http.Error(w, "failed", http.StatusInternalServerError)
						return
					}
					start, end := 1, 101
					if page == "2" {
						start, end = 101, 103
					}
					items := make([]any, 0, end-start)
					for n := start; n < end; n++ {
						items = append(items, map[string]any{"number": n, "pull_request": map[string]any{"merged_at": "2026-11-01T10:00:00Z"}})
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 102, "items": items})
					return
				}
				requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
				if tc.failFile && strings.Contains(r.URL.Path, "/pulls/2/files") {
					http.Error(w, "failed", http.StatusInternalServerError)
					return
				}
				_, _ = w.Write([]byte(`[{"filename":"app.go"}]`))
			}))
			defer srv.Close()
			gh := newGitHub(srv.URL, srv.Client())
			from := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
			prs, err := githubSides.MergedPRs(context.Background(), gh, pluginHost{githubFilesClient: gh, githubFilesRepos: githubSidebarRepos()}, cloudRepo, from, from.Add(2*time.Hour))
			want := []string{"search 1"}
			end := 100
			if tc.failFile {
				end = 2
			}
			for n := 1; n <= end; n++ {
				want = append(want, fmt.Sprintf("/repos/%s/pulls/%d/files?per_page=100&page=1", cloudRepo, n))
			}
			if !tc.failFile {
				want = append(want, "search 2")
			}
			if !tc.failFile && !tc.failSearch {
				for n := 101; n <= 102; n++ {
					want = append(want, fmt.Sprintf("/repos/%s/pulls/%d/files?per_page=100&page=1", cloudRepo, n))
				}
			}
			if !slices.Equal(requests, want) {
				t.Fatalf("requests:\n got %v\nwant %v", requests, want)
			}
			if tc.failFile || tc.failSearch {
				if err == nil || prs != nil {
					t.Fatalf("failure: %d %v", len(prs), err)
				}
			} else if err != nil || len(prs) != 102 {
				t.Fatalf("success: %d %v", len(prs), err)
			}
		})
	}
}
