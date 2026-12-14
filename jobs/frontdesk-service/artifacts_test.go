package frontdesk

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The page lists every posted file to every member, newest first, with its card title and answer, its tabs and paging.
func TestArtifactsListEveryFileWithItsCard(t *testing.T) {
	e := deskFixture(t)
	s := testStore(t)
	s.blobs = dirBlobs(t.TempDir())
	e.cfg.store = s
	h := newHandler(e.cfg)
	ctx := context.Background()
	s.update(ctx, "t1", func(t *Task) { t.Title = "Phone bar" }, nil, "")
	s.update(ctx, "t2", func(t *Task) { t.Title = "Customer fixes" }, nil, "")
	at := time.Now().Add(-time.Hour)
	add := func(task, label, kind, typ string, n int) string {
		id, err := s.addImage(ctx, task, label, "", kind, typ, at.Add(time.Duration(n)*time.Minute), strings.NewReader("x"))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	page := add("t1", "Variants", "approval", "text/html", 1)
	shot := add("t1", "Mobile", "fyi", "image/png", 2)
	pdf := add("t2", "Fixed", "fyi", "application/pdf", 3)
	report := add("t2", "Report", "fyi", "text/html", 4)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(`{"ts":"1.1","feature":"t1","task":"t1","title":"Pick a phone bar","at":1793840000,"images":["`+page+`"],"choices":[["1","A"],["2","B"]]}
`), 0o600)
	syncCardFiles(t, s, dir)
	type reply struct {
		Total  int            `json:"total"`
		Counts map[string]int `json:"counts"`
		Items  []Artifact     `json:"items"`
	}
	get := func(path string, code int) reply {
		t.Helper()
		w := do(h, "GET", path, bearer, "")
		if w.Code != code {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		var r reply
		json.Unmarshal(w.Body.Bytes(), &r)
		return r
	}
	ids := func(r reply) string {
		var out []string
		for _, a := range r.Items {
			out = append(out, a.ID)
		}
		return strings.Join(out, ",")
	}
	all := get("/artifacts?as="+moe, 200)
	if ids(all) != strings.Join([]string{report, pdf, shot, page}, ",") || all.Total != 4 {
		t.Fatalf("a teammate sees every file, newest first: %+v", all)
	}
	if want := map[string]int{"all": 4, "approvals": 1, "explainers": 1, "mockups": 1, "pdfs": 1, "media": 1}; !equalCounts(all.Counts, want) {
		t.Errorf("counts = %v", all.Counts)
	}
	if a := all.Items[3]; a.Title != "Pick a phone bar" || a.Card != "1.1" || a.State != "open" || a.TaskTitle != "Phone bar" {
		t.Errorf("approval = %+v", a)
	}
	if a := all.Items[2]; a.Title != "Phone bar: Mobile" || a.State != "" || a.Card != "" {
		t.Errorf("fyi image = %+v", a)
	}
	s.recordCard(ctx, "1.1", cardWrite{Action: "answered", Answer: "approved", By: "test"}, time.Now())
	if r := get("/artifacts?as=admin&tab=mockups", 200); ids(r) != page || r.Items[0].State != "approved" {
		t.Errorf("mock-ups after the answer: %+v", r)
	}
	if r := get("/artifacts?as=admin&q=CUSTOMER", 200); ids(r) != report+","+pdf || r.Counts["all"] != 2 || r.Counts["approvals"] != 0 {
		t.Errorf("search by task title: %+v", r)
	}
	if r := get("/artifacts?as=admin&offset=1&limit=2", 200); ids(r) != pdf+","+shot || r.Total != 4 {
		t.Errorf("paging: %+v", r)
	}
	if w := do(h, "GET", "/artifacts?as=admin&q=nothing-matches", bearer, ""); !strings.Contains(w.Body.String(), `"counts":{"all":0,"approvals":0,"explainers":0,"media":0,"mockups":0,"pdfs":0}`) {
		t.Errorf("an empty search still counts every tab: %s", w.Body)
	}
	if r := get("/artifacts?as=admin&offset=9223372036854775807", 200); len(r.Items) != 0 || r.Total != 4 {
		t.Errorf("an offset past the end: %+v", r)
	}
	get("/artifacts", 400)
	get("/artifacts?as=admin&tab=nope", 400)
	get("/artifacts?as=admin&limit=500", 400)
}

func equalCounts(a, b map[string]int) bool {
	for _, k := range artifactTabs {
		if a[k] != b[k] {
			return false
		}
	}
	return true
}

// One artifact holds a card and every card that replaced it, or a file re-posted under the same name; a shared link
// (any of its files) opens the whole artifact.
func TestArtifactsGroupVersions(t *testing.T) {
	e := deskFixture(t)
	s := testStore(t)
	s.blobs = dirBlobs(t.TempDir())
	e.cfg.store = s
	h := newHandler(e.cfg)
	ctx := context.Background()
	s.update(ctx, "t1", func(t *Task) { t.Title = "Live view" }, nil, "")
	at := time.Now().Add(-time.Hour)
	add := func(label, kind, typ string, n int) string {
		id, err := s.addImage(ctx, "t1", label, "", kind, typ, at.Add(time.Duration(n)*time.Minute), strings.NewReader("x"))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	v1 := add("Proposal", "approval", "text/html", 1)
	v2page := add("Proposal", "approval", "text/html", 2)
	v2shot := add("Desktop", "approval", "image/png", 6) // later than other artifacts' files, still the same card
	fix := add("Fix", "fyi", "text/html", 3)
	fix2 := add("Fix2", "fyi", "text/html", 4)
	other := add("Report", "fyi", "text/html", 5)
	loopA := add("Loop", "approval", "text/html", 7)
	loopB := add("Loop again", "approval", "text/html", 8)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(`{"ts":"1.1","feature":"t1","task":"t1","title":"Pick how it follows","at":1793840000,"images":["`+v1+`"]}
{"ts":"1.2","feature":"t1","task":"t1","title":"Follow the tab, wider","changes":"one video, wider","at":1793840100,"images":["`+v2page+`","`+v2shot+`"]}
{"ts":"2.1","feature":"t1","task":"t1","title":"Loop","at":1793840200,"images":["`+loopA+`"]}
{"ts":"2.2","feature":"t1","task":"t1","title":"Loop","at":1793840300,"images":["`+loopB+`"]}
`), 0o600)
	syncCardFiles(t, s, dir)
	s.recordCard(ctx, "1.1", cardWrite{Action: "answered", Answer: "replaced", By: "1.2"}, time.Now())
	// records that point at each other still make one artifact
	s.recordCard(ctx, "2.1", cardWrite{Action: "answered", Answer: "replaced", By: "2.2"}, time.Now())
	s.recordCard(ctx, "2.2", cardWrite{Action: "answered", Answer: "replaced", By: "2.1"}, time.Now())
	w := do(h, "GET", "/artifacts?as="+moe, bearer, "")
	var r struct {
		Total  int            `json:"total"`
		Counts map[string]int `json:"counts"`
		Items  []Artifact     `json:"items"`
	}
	json.Unmarshal(w.Body.Bytes(), &r)
	if r.Total != 4 || r.Counts["all"] != 4 || len(r.Items) != 4 {
		t.Fatalf("four artifacts: %s", w.Body)
	}
	if a := r.Items[0]; len(a.Versions) != 2 || a.Versions[0].Files[0].ID != loopB && a.Versions[0].Files[0].ID != loopA {
		t.Errorf("a loop of replacements = %+v", a)
	}
	if a := r.Items[2]; a.ID != other || len(a.Versions) != 1 || a.Versions[0].N != 1 {
		t.Errorf("a lone file = %+v", a)
	}
	if a := r.Items[3]; a.ID != fix2 || len(a.Versions) != 2 || a.Versions[1].Files[0].ID != fix || a.Versions[0].N != 2 {
		t.Errorf("Fix and Fix2 = %+v", a)
	}
	card := r.Items[1]
	if card.ID != v2page || card.Title != "Follow the tab, wider" || card.State != "open" || len(card.Versions) != 2 {
		t.Fatalf("the card chain = %+v", card)
	}
	if v := card.Versions[0]; v.N != 2 || v.Card != "1.2" || v.Changes != "one video, wider" || len(v.Files) != 2 || v.Files[0].ID != v2page || v.Files[1].ID != v2shot {
		t.Errorf("newest version = %+v", v)
	}
	if v := card.Versions[1]; v.N != 1 || v.Card != "1.1" || v.State != "replaced" || v.Files[0].ID != v1 {
		t.Errorf("first version = %+v", v)
	}
	// a search that only an older version matches still finds the artifact, with every version
	w = do(h, "GET", "/artifacts?as=admin&q=pick+how", bearer, "")
	json.Unmarshal(w.Body.Bytes(), &r)
	if len(r.Items) != 1 || r.Items[0].ID != v2page || len(r.Items[0].Versions) != 2 {
		t.Errorf("search: %s", w.Body)
	}
	var one struct {
		Item Artifact `json:"item"`
	}
	w = do(h, "GET", "/artifacts/"+v1+"?as=admin", bearer, "")
	json.Unmarshal(w.Body.Bytes(), &one)
	if w.Code != 200 || one.Item.ID != v2page || len(one.Item.Versions) != 2 {
		t.Errorf("a link to the first version opens the artifact: %d %s", w.Code, w.Body)
	}
	if w := do(h, "GET", "/artifacts/nope?as=admin", bearer, ""); w.Code != 404 {
		t.Errorf("unknown file: %d", w.Code)
	}
	if w := do(h, "GET", "/artifacts/"+v1, bearer, ""); w.Code != 400 {
		t.Errorf("no viewer: %d", w.Code)
	}
}
