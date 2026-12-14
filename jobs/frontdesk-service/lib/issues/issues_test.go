package issues

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// Pages follow the severity order, and total and counts cover every match, even past the last page.
func TestListIssuesPages(t *testing.T) {
	db := testDB(t)
	for index, severity := range Severities {
		execSQL(t, db, `INSERT INTO issue(title, severity, created_by) VALUES ('t' || ?1, ?2, 'a@b.c')`, index+1, severity)
	}
	mux := http.NewServeMux()
	New(db, db).MountAdmin(mux)
	for _, c := range []struct {
		query  string
		titles []string
		total  float64
	}{
		{"limit=2", []string{"t1", "t2"}, 5},
		{"limit=2&offset=2", []string{"t3", "t4"}, 5},
		{"limit=2&offset=4", []string{"t5"}, 5},
		{"limit=2&offset=9", nil, 5},
		{"limit=2&severity=high,low", []string{"t2", "t4"}, 2},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/admin/issues?"+c.query, nil))
		var out struct {
			Issues []struct {
				Title string `json:"title"`
			} `json:"issues"`
			Total  float64        `json:"total"`
			Counts map[string]int `json:"counts"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code != 200 || err != nil {
			t.Fatalf("%s: %d %s", c.query, w.Code, w.Body.String())
		}
		var titles []string
		for _, i := range out.Issues {
			titles = append(titles, i.Title)
		}
		if !slices.Equal(titles, c.titles) || out.Total != c.total || out.Counts["open"] != int(c.total) {
			t.Fatalf("%s: titles %v total %v counts %v", c.query, titles, out.Total, out.Counts)
		}
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/admin/issues?offset=-1", nil))
	if w.Code != 422 {
		t.Fatalf("negative offset: %d", w.Code)
	}
}

// A type is set on create or through its own route, on a manual issue and a review finding alike; null clears it, the
// list filters by it (none is no type) and anything else is a 422 that leaves the stored type as it was.
func TestIssueType(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	seedFinding(t, db)
	mux := http.NewServeMux()
	New(db, db).MountAdmin(mux)
	staff := context.WithValue(ctx, actorKey{}, "a@staff.example.com")
	call := func(method, path, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(staff))
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	code, made := call("POST", "/admin/issues", `{"title":"m","severity":"low","type":"Bug"}`)
	if code != 201 || made["type"] != "bug" {
		t.Fatalf("create: %d %v", code, made)
	}
	m := "/admin/issues/" + made["id"].(string)
	if code, _ := call("POST", "/admin/issues", `{"title":"m","severity":"low","type":"chore"}`); code != 422 {
		t.Fatalf("create with an unknown type: %d", code)
	}
	if code, _ := call("PUT", "/admin/issues/"+strings.TrimPrefix(made["id"].(string), "m:"), `{"title":"m","severity":"low","type":"bug"}`); code != 422 {
		t.Fatalf("full edit carrying a type: %d", code)
	}
	for _, c := range []struct {
		path, body string
		code       int
		want       any
	}{
		{"/admin/issues/f:9/type", `{"type":"Investigation"}`, 200, "investigation"},
		{"/admin/issues/f:9/type", `{"type":"chore"}`, 422, nil},
		{"/admin/issues/f:9/type", `{"type":""}`, 422, nil},
		{"/admin/issues/f:9/type", `{}`, 422, nil},
		{"/admin/issues/f:9/type", `{"type":7}`, 422, nil},
		{m + "/type", `{"type":null}`, 200, nil},
		{m + "/type", `{"type":"feature"}`, 200, "feature"},
		{"/admin/issues/f:404/type", `{"type":"bug"}`, 404, nil},
	} {
		code, out := call("PUT", c.path, c.body)
		if code != c.code || code == 200 && out["type"] != c.want {
			t.Fatalf("%s %s: %d %v", c.path, c.body, code, out)
		}
	}
	list := func(q string) (int, []string) {
		code, out := call("GET", "/admin/issues?status=all&"+q, "")
		var ids []string
		for _, i := range out["issues"].([]any) {
			ids = append(ids, i.(map[string]any)["id"].(string)+"="+typeName(i.(map[string]any)["type"]))
		}
		slices.Sort(ids)
		return code, ids
	}
	_, all := list("")
	if want := []string{"f:9=investigation", made["id"].(string) + "=feature"}; !slices.Equal(all, want) {
		t.Fatalf("all = %v, want %v", all, want)
	}
	if _, got := list("type=Feature"); !slices.Equal(got, []string{made["id"].(string) + "=feature"}) {
		t.Fatalf("type=feature: %v", got)
	}
	call("PUT", "/admin/issues/f:9/type", `{"type":null}`)
	if _, got := list("type=none"); !slices.Equal(got, []string{"f:9=-"}) {
		t.Fatalf("type=none: %v", got)
	}
	if code, _ := call("GET", "/admin/issues?type=chore", ""); code != 422 {
		t.Fatalf("unknown type filter: %d", code)
	}
	// a newer review of the PR drops the untouched finding, but a typed one stays listed
	call("PUT", "/admin/issues/f:9/type", `{"type":"bug"}`)
	execSQL(t, db, `INSERT INTO review (id, source, repo, pr, sha, lanes, failed_lanes, pr_state, finished_at)
VALUES ('r2', 'live', 'your-org/cloud', 1, 'sha2', '["security"]', '[]', 'open', '2099-01-01T00:00:00.000000000Z')`)
	if _, got := list("type=bug"); !slices.Equal(got, []string{"f:9=bug"}) {
		t.Fatalf("typed finding of an earlier review: %v", got)
	}
}

// typeName shows a listed type, - for none.
func typeName(v any) string {
	if v == nil {
		return "-"
	}
	return v.(string)
}
