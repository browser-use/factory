package issues

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/internal/githubclient"
)

func TestGitHubFeedUpdatesOverview(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	merged := now.Add(-2 * time.Hour)
	deployed := now.Add(-time.Hour)
	tagReads := 0
	server := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/your-org/infra/pulls":
			fmt.Fprint(w, `[]`)
		case "/repos/your-org/cloud/pulls":
			query := r.URL.Query()
			if query.Get("state") != "all" || query.Get("sort") != "updated" || query.Get("direction") != "desc" {
				t.Errorf("pull request query: %s", r.URL.RawQuery)
			}
			fmt.Fprintf(w, `[{"number":42,"state":"closed","created_at":%q,"merged_at":%q,"updated_at":%q}]`,
				merged.Add(-time.Hour).Format(time.RFC3339), merged.Format(time.RFC3339), merged.Format(time.RFC3339))
		case "/repos/your-org/cloud/tags":
			fmt.Fprint(w, `[{"name":"prod-2000-01-01-9","commit":{"sha":"prev"}},{"name":"prod-2000-01-01-10","commit":{"sha":"current"}}]`)
		case "/repos/your-org/cloud/compare/prev...current":
			fmt.Fprintf(w, `{"commits":[{"commit":{"message":"Ship it (#42)\n\nIgnore body (#99)","committer":{"date":%q}}}]}`, merged.Format(time.RFC3339))
		case "/repos/your-org/cloud/git/ref/tags/prod-2000-01-01-10":
			fmt.Fprint(w, `{"object":{"type":"tag","sha":"tag-object"}}`)
		case "/repos/your-org/cloud/git/tags/tag-object":
			tagReads++
			fmt.Fprintf(w, `{"tagger":{"date":%q}}`, deployed.Format(time.RFC3339))
		default:
			t.Errorf("unexpected GitHub request: %s", r.URL)
			http.NotFound(w, r)
		}
	})
	client := githubclient.New(githubclient.Config{BaseURL: "https://github.test", HTTPClient: &http.Client{Transport: githubFeedTransport{server}}})
	db := testDB(t)
	store := New(db, db)
	if err := store.syncGitHub(t.Context(), client); err != nil {
		t.Fatal(err)
	}
	overview, err := buildOverview(t.Context(), store, now, segmentProduct, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if overview.Deploys.N != 1 || overview.Shipped.N != 1 || overview.PRsPerDeploy != 1 {
		t.Fatalf("overview: deploys=%g shipped=%g PRs/deploy=%g; want 1 each", overview.Deploys.N, overview.Shipped.N, overview.PRsPerDeploy)
	}
	var at time.Time
	var rawPRs string
	if err := db.QueryRow(`SELECT deployed_at, prs FROM deploy WHERE repo = ? AND tag = ?`, cloudRepo, "prod-2000-01-01-10").Scan(&at, &rawPRs); err != nil {
		t.Fatal(err)
	}
	var prs []int
	if err := json.Unmarshal([]byte(rawPRs), &prs); err != nil || len(prs) != 1 || prs[0] != 42 || !at.Equal(deployed) {
		t.Fatalf("deploy: at=%v prs=%s; want %v and [42]", at, rawPRs, deployed)
	}
	if err := store.syncGitHub(t.Context(), client); err != nil || tagReads != 1 {
		t.Fatalf("stored tag should not be fetched again: tag reads=%d, err=%v", tagReads, err)
	}
}

func TestGitHubDeploysOnlyReadFirstTagsPage(t *testing.T) {
	tagReads := 0
	server := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tagReads++
		if r.URL.RequestURI() != "/repos/your-org/cloud/tags?per_page=100" || tagReads != 1 {
			t.Errorf("unexpected GitHub request %d: %s", tagReads, r.URL)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Link", `<https://github.test/repos/your-org/cloud/tags?per_page=100&page=2>; rel="next"`)
		tags := make([]githubTag, 100)
		for index := range tags {
			tags[index].Name = fmt.Sprintf("staging-%d", index)
		}
		if err := json.NewEncoder(w).Encode(tags); err != nil {
			t.Error(err)
		}
	})
	client := githubclient.New(githubclient.Config{BaseURL: "https://github.test", HTTPClient: &http.Client{Transport: githubFeedTransport{server}}})
	db := testDB(t)
	if err := New(db, db).syncDeploys(t.Context(), client); err != nil || tagReads != 1 {
		t.Fatalf("tag reads=%d, err=%v; want one request", tagReads, err)
	}
}

func TestGitHubDeployTimeIsTagDateAfterFailedTagRead(t *testing.T) {
	failTagRead := true
	server := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.RequestURI() {
		case "/repos/your-org/cloud/tags?per_page=100":
			fmt.Fprint(w, `[{"name":"prod-2000-01-01-10","commit":{"sha":"current"}},{"name":"prod-2000-01-01-9","commit":{"sha":"prev"}}]`)
		case "/repos/your-org/cloud/compare/prev...current":
			fmt.Fprint(w, `{"commits":[{"commit":{"message":"Ship it (#42)","committer":{"date":"2000-01-01T11:00:00Z"}}}]}`)
		case "/repos/your-org/cloud/git/ref/tags/prod-2000-01-01-10":
			fmt.Fprint(w, `{"object":{"type":"tag","sha":"tag-object"}}`)
		case "/repos/your-org/cloud/git/tags/tag-object":
			if failTagRead {
				http.Error(w, "temporary failure", http.StatusBadGateway)
				return
			}
			fmt.Fprint(w, `{"tagger":{"date":"2000-01-01T13:00:00Z"}}`)
		default:
			t.Errorf("unexpected GitHub request: %s", r.URL)
			http.NotFound(w, r)
		}
	})
	client := githubclient.New(githubclient.Config{BaseURL: "https://github.test", HTTPClient: &http.Client{Transport: githubFeedTransport{server}}})
	db := testDB(t)
	store := New(db, db)
	if err := store.syncDeploys(t.Context(), client); err == nil {
		t.Fatal("expected tag read to fail")
	}
	var total int
	if err := db.QueryRow(`SELECT count(*) FROM deploy`).Scan(&total); err != nil || total != 0 {
		t.Fatalf("failed tag read: deploys=%d, err=%v; want no deploys", total, err)
	}
	failTagRead = false
	if err := store.syncDeploys(t.Context(), client); err != nil {
		t.Fatal(err)
	}
	var at time.Time
	if err := db.QueryRow(`SELECT deployed_at FROM deploy WHERE repo = ? AND tag = ?`, cloudRepo, "prod-2000-01-01-10").Scan(&at); err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2000, time.January, 1, 13, 0, 0, 0, time.UTC); !at.Equal(want) {
		t.Fatalf("deploy time = %v; want the prod tag's tagger date %v", at, want)
	}
}

func TestGitHubPullRequestFirstSyncBackfillsFullHistory(t *testing.T) {
	old := time.Now().UTC().AddDate(0, 0, -400).Truncate(time.Second)
	const oldMergedPR = githubPageSize + 1
	const oldOpenPR = githubPageSize + 2
	server := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("state") != "all" || query.Get("sort") != "updated" || query.Get("direction") != "desc" || query.Get("per_page") != strconv.Itoa(githubPageSize) {
			t.Errorf("unexpected pull request query: %s", r.URL.RawQuery)
		}
		switch query.Get("page") {
		case "1":
			pulls := make([]githubPullRequest, githubPageSize)
			for index := range pulls {
				pulls[index].Number = index + 1
				pulls[index].State = "open"
				pulls[index].CreatedAt = old.AddDate(0, 0, 1)
				pulls[index].UpdatedAt = pulls[index].CreatedAt
			}
			if err := json.NewEncoder(w).Encode(pulls); err != nil {
				t.Error(err)
			}
		case "2":
			fmt.Fprintf(w, `[
				{"number":%d,"state":"closed","labels":[{"name":"area:frontend"}],"created_at":%q,"merged_at":%q,"updated_at":%q},
				{"number":%d,"state":"open","created_at":%q,"updated_at":%q}
			]`, oldMergedPR, old.Add(-time.Hour).Format(time.RFC3339), old.Format(time.RFC3339), old.Format(time.RFC3339),
				oldOpenPR, old.Format(time.RFC3339), old.Format(time.RFC3339))
		default:
			t.Errorf("unexpected pull request query: %s", r.URL.RawQuery)
			http.NotFound(w, r)
		}
	})
	client := githubclient.New(githubclient.Config{BaseURL: "https://github.test", HTTPClient: &http.Client{Transport: githubFeedTransport{server}}})
	db := testDB(t)
	if err := New(db, db).syncPullRequests(t.Context(), client, cloudRepo); err != nil {
		t.Fatal(err)
	}
	var state, labels string
	if err := db.QueryRow(`SELECT state, labels FROM pull_request WHERE repo = ? AND pr = ?`, cloudRepo, oldMergedPR).Scan(&state, &labels); err != nil {
		t.Fatalf("old merged PR missing after first sync: %v", err)
	}
	if state != "merged" || labels != `["area:frontend"]` {
		t.Fatalf("old merged PR: state=%q labels=%s", state, labels)
	}
	if err := db.QueryRow(`SELECT state FROM pull_request WHERE repo = ? AND pr = ?`, cloudRepo, oldOpenPR).Scan(&state); err != nil {
		t.Fatalf("old open PR missing after first sync: %v", err)
	}
	if state != "open" {
		t.Fatalf("old open PR: state=%q", state)
	}
}

func TestGitHubPullRequestPagination(t *testing.T) {
	db := testDB(t)
	store := New(db, db)
	ctx := t.Context()
	cutoff := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	const seed = `INSERT INTO pull_request (repo, pr, title, author, state, url, labels, body, created_at, updated_at)
VALUES (?, 1, 'Current title', '', 'open', '', '[]', '', ?2, ?2)`
	execSQL(t, db, seed, cloudRepo, storedTime(cutoff))
	failPage := true
	server := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writePull := func(pr int, updated time.Time) {
			fmt.Fprintf(w, `{"number":%d,"title":"New title","user":{"login":"author"},"state":"open","draft":true,"html_url":"https://github.test/pr","labels":[{"name":"area:frontend"}],"body":"Fixes m:1.","created_at":%q,"updated_at":%q}`,
				pr, cutoff.Add(-time.Hour).Format(time.RFC3339), updated.Format(time.RFC3339))
		}
		query := r.URL.Query()
		if query.Get("state") != "all" || query.Get("per_page") != strconv.Itoa(githubPageSize) {
			t.Errorf("pagination query: %s", r.URL.RawQuery)
		}
		switch query.Get("page") {
		case "1":
			fmt.Fprint(w, "[")
			for index := 0; index < githubPageSize; index++ {
				if index > 0 {
					fmt.Fprint(w, ",")
				}
				writePull(index+2, cutoff.Add(time.Minute))
			}
			fmt.Fprint(w, "]")
		case "2":
			if failPage {
				http.Error(w, "temporary failure", http.StatusBadGateway)
				return
			}
			fmt.Fprint(w, "[")
			writePull(1, cutoff)
			fmt.Fprint(w, ",")
			writePull(githubPageSize+2, cutoff)
			fmt.Fprint(w, ",")
			writePull(999, cutoff.Add(-time.Second))
			fmt.Fprint(w, "]")
		default:
			t.Errorf("unexpected page: %s", r.URL)
			http.NotFound(w, r)
		}
	})
	client := githubclient.New(githubclient.Config{BaseURL: "https://github.test", HTTPClient: &http.Client{Transport: githubFeedTransport{server}}})
	if err := store.syncPullRequests(ctx, client, cloudRepo); err == nil {
		t.Fatal("expected second page to fail")
	}
	var total int
	if err := db.QueryRow(`SELECT count(*) FROM pull_request`).Scan(&total); err != nil || total != 1 {
		t.Fatalf("failed paging advanced the cutoff: PRs=%d, err=%v", total, err)
	}
	failPage = false
	if err := store.syncPullRequests(ctx, client, cloudRepo); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM pull_request`).Scan(&total); err != nil || total != githubPageSize+2 {
		t.Fatalf("paging through the cutoff: PRs=%d, err=%v", total, err)
	}
	var currentTitle string
	if err := db.QueryRow(`SELECT title FROM pull_request WHERE repo = ? AND pr = 1`, cloudRepo).Scan(&currentTitle); err != nil {
		t.Fatal(err)
	}
	if currentTitle != "Current title" {
		t.Fatalf("equal-timestamp snapshot overwrote stored title: got %q", currentTitle)
	}
	var title, author, state, url, labels, body string
	if err := db.QueryRow(`SELECT title, author, state, url, labels, body FROM pull_request WHERE repo = ? AND pr = ?`, cloudRepo, githubPageSize+2).
		Scan(&title, &author, &state, &url, &labels, &body); err != nil {
		t.Fatal(err)
	}
	if title != "New title" || author != "author" || state != "draft" || url != "https://github.test/pr" || labels != `["area:frontend"]` || body != "Fixes m:1." {
		t.Fatalf("PR at cutoff: title=%q author=%q state=%q url=%q labels=%s body=%q", title, author, state, url, labels, body)
	}
}

type githubFeedTransport struct{ http.Handler }

func (transport githubFeedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	transport.ServeHTTP(w, r)
	return w.Result(), nil
}
