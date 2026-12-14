package issues

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

var fixtureExport = map[string]string{
	"issue":               `{"id":7,"title":"Manual","summary":"summary","abuse":null,"severity":"low","area":"factory","category":null,"repo":null,"pr":null,"file":null,"line":null,"notes":null,"created_by":"staff@example.com","created_at":"2026-11-01T00:00:00+00:00","updated_at":"2026-11-02T00:00:00+00:00","type":"feature"}`,
	"review":              `{"id":"r1","source":"live","repo":"o/r","pr":17,"sha":"abc","base_sha":null,"status":"done","risk":null,"eval_case":null,"variant":null,"queued_at":null,"started_at":null,"finished_at":"2026-11-01T05:30:00.123456+05:30","model":null,"effort":null,"lanes":["security"],"failed_lanes":[],"check_run_id":9007199254740993,"error":null,"pr_title":"PR","pr_author":"n","pr_state":"draft","pr_url":"https://github.com/o/r/pull/17","received_at":"2026-11-01T00:00:01Z","updated_at":"2026-11-01T00:00:01Z","pr_labels":["area:infra"],"pr_body":"Fixes f:9","pr_created_at":null,"pr_merged_at":null}`,
	"review_lane":         `{"id":11,"review_id":"r1","lane":"security","variant":null,"partial":false,"dropped_low_confidence":0,"model":null,"effort":null,"prompt_hash":null,"rules_hash":null,"started_at":null,"finished_at":null,"finder_ms":12,"checkers_ms":1,"summary":null}`,
	"review_finding":      `{"id":9,"lane_run_id":11,"position":0,"severity":"medium","category":"bug","file":"a b.go","line":13,"title":"Finding","scenario":"scenario","evidence":null,"rule":null,"finder_confidence":0.9,"checker_score":4,"verdict":"kept","reason":null,"kept":true,"inline_comment_id":null,"fingerprint":"\\x0001","abuse":"abuse","severity_override":"high","type":"bug"}`,
	"issue_state":         `{"id":1,"finding_id":null,"issue_id":7,"status":"done","ref":"https://github.com/o/r/pull/18","note":null,"set_by":"staff@example.com","set_at":"2026-11-02T00:00:00Z"}`,
	"issue_state_history": `{"id":1,"finding_id":null,"issue_id":7,"status":"done","at":"2026-11-02T00:00:00Z","set_by":"staff@example.com","source":"audit"}`,
	"review_outcome":      `{"id":1,"finding_id":9,"review_id":null,"label":"will-fix","ref":null,"source":"staff@example.com","at":"2026-11-01T00:00:02Z","note":"note","superseded_at":null,"by_staff":true,"issue_id":null}`,
	"deploy":              `{"repo":"o/r","tag":"prod-1","sha":"abc","deployed_at":"2026-11-03T05:30:00+05:30","prs":[17,18],"received_at":"2026-11-03T01:00:00Z"}`,
}

const fixtureIssueList = `{
  "issues":[
    {"id":"f:9","source":"review","title":"Finding","summary":"scenario","abuse":"abuse","severity":"high","reported_severity":"medium","lane":"security","category":"bug","area":null,"repo":"o/r","pr":17,"pr_title":"PR","pr_url":"https://github.com/o/r/pull/17","file":"a b.go","line":13,"file_url":"https://github.com/o/r/blob/abc/a%20b.go#L13","review_id":"r1","finding_id":9,"notes":null,"type":"bug","status":"open","state":"todo","state_ref":null,"state_note":null,"state_by":null,"state_at":null,"linked_pr":null,"outcome":{"label":"will-fix","ref":null,"note":"note","by":"staff@example.com","at":"2026-11-01T00:00:02Z"},"closing_pr":null,"opened_at":"2026-11-01T00:00:00.123456Z","closed_at":null,"by":"staff@example.com","created_by":null},
    {"id":"m:7","source":"manual","title":"Manual","summary":"summary","abuse":null,"severity":"low","lane":null,"category":null,"area":"factory","repo":null,"pr":null,"pr_title":null,"pr_url":null,"file":null,"line":null,"file_url":null,"review_id":null,"finding_id":null,"notes":null,"type":"feature","status":"closed","state":"done","state_ref":"https://github.com/o/r/pull/18","state_note":null,"state_by":"staff@example.com","state_at":"2026-11-02T00:00:00Z","linked_pr":null,"outcome":null,"closing_pr":"https://github.com/o/r/pull/18","opened_at":"2026-11-01T00:00:00Z","closed_at":"2026-11-02T00:00:00Z","by":null,"created_by":"staff@example.com"}
  ],
  "total":2,"counts":{"open":1,"closed":1,"backlog":0,"todo":1,"in_progress":0,"in_review":0,"done":1,"canceled":0,"duplicate":0}
}`

func exportServer(t *testing.T, lastFooter string) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer fake-export-token" || r.Header.Get("Accept") != "application/x-ndjson" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		table, ok := strings.CutPrefix(r.URL.Path, "/admin/factory/export/")
		if !ok || fixtureExport[table] == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprintln(w, fixtureExport[table])
		footer := "{\"count\":1}\n"
		if table == "deploy" {
			footer = lastFooter
		}
		_, _ = io.WriteString(w, footer)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestImportRoundTrip(t *testing.T) {
	db := testDB(t)
	s := New(db, db)
	server := exportServer(t, "{\"count\":1}\n")
	for _, dryRun := range []bool{true, false} {
		counts, err := s.Import(t.Context(), server.Client(), server.URL, "fake-export-token", false, dryRun)
		if err != nil || len(counts) != 8 {
			t.Fatalf("dry-run=%v: %v %v", dryRun, counts, err)
		}
		for _, count := range counts {
			if count.Read != 1 || dryRun && count.Written != 0 || !dryRun && count.Written != 1 {
				t.Fatalf("dry-run=%v: %+v", dryRun, count)
			}
		}
	}
	handler := admin(s)
	listed := callRoute(t, handler, "GET", "/admin/issues?status=all", "", 200)
	var expected, actual any
	if err := json.Unmarshal([]byte(fixtureIssueList), &expected); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(listed.Body.Bytes(), &actual); err != nil || !reflect.DeepEqual(actual, expected) {
		t.Fatalf("issue list differs from export fixture: %v\n%s", err, listed.Body.String())
	}
	var checkID int64
	if err := db.QueryRow(`SELECT check_run_id FROM review`).Scan(&checkID); err != nil || checkID != 9007199254740993 {
		t.Fatalf("check_run_id %d: %v", checkID, err)
	}
	if _, err := s.Import(t.Context(), server.Client(), server.URL, "fake-export-token", false, false); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("non-empty import: %v", err)
	}
	created := decodeJSON[Issue](t, callRoute(t, handler, "POST", "/admin/issues", `{"title":"new","severity":"info"}`, 201))
	if created.ID != "m:8" {
		t.Fatalf("imported identity collided: %s", created.ID)
	}
	execSQL(t, db, `UPDATE deploy SET prs = '[]'`)
	if _, err := s.Import(t.Context(), server.Client(), server.URL, "fake-export-token", true, false); err != nil {
		t.Fatalf("replace import: %v", err)
	}
	if replaced := callRoute(t, handler, "GET", "/admin/issues?status=all", "", 200); replaced.Body.String() != listed.Body.String() {
		t.Fatalf("replace did not restore fixture: %s", replaced.Body.String())
	}
	var prs, stamp string
	if err := db.QueryRow(`SELECT prs, CAST(deployed_at AS TEXT) FROM deploy`).Scan(&prs, &stamp); err != nil || prs != "[17,18]" || stamp != "2026-11-03T00:00:00.000000000Z" {
		t.Fatalf("deploy: %s %s %v", prs, stamp, err)
	}
}

func TestImportRefusesIncompleteExport(t *testing.T) {
	for _, tc := range []struct{ name, footer, want string }{
		{"mismatch", "{\"count\":2}\n", "count mismatch"},
		{"missing", "", "missing count footer"},
		{"trailing", "{\"count\":1}\n{}\n", "unexpected data after count footer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testDB(t)
			s := New(db, db)
			handler := admin(s)
			callRoute(t, handler, "POST", "/admin/issues", `{"title":"existing","severity":"low"}`, 201)
			execSQL(t, db, `INSERT INTO deploy (repo, tag, sha, deployed_at, prs) VALUES ('o/r', 'existing', 'abc', '2026-11-01T00:00:00Z', '[]')`)
			server := exportServer(t, tc.footer)
			counts, err := s.Import(t.Context(), server.Client(), server.URL, "fake-export-token", true, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) || len(counts) != 8 {
				t.Fatalf("%v %v", counts, err)
			}
			for _, count := range counts {
				if count.Written != 0 {
					t.Fatalf("partial import: %+v", count)
				}
			}
			list := decodeJSON[IssueList](t, callRoute(t, handler, "GET", "/admin/issues?status=all", "", 200))
			if list.Total != 1 || list.Issues[0].Title != "existing" {
				t.Fatalf("rollback failed: %+v", list)
			}
			var tag string
			if err := db.QueryRow(`SELECT tag FROM deploy`).Scan(&tag); err != nil || tag != "existing" {
				t.Fatalf("deploy rollback: %s %v", tag, err)
			}
		})
	}
}
