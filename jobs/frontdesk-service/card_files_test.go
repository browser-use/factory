package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// syncCardFiles records the cards a test wrote as lines in dir (posts.jsonl, and answered, picked and backlogged .jsonl), as
// ask and the answers record them: the cards table is the only record of a card.
func syncCardFiles(t *testing.T, st *store, dir string) {
	t.Helper()
	ctx := context.Background()
	answers := map[string]answerLine{}
	for _, f := range []struct{ name, kind string }{{"answered.jsonl", ""}, {"backlogged.jsonl", "backlogged"}, {"picked.jsonl", "approved"}} {
		for _, l := range jsonLines[answerLine](filepath.Join(dir, f.name)) {
			if f.kind != "" {
				l.Kind = f.kind
			}
			if cur, ok := answers[l.TS]; !ok || (l.Kind != "replaced" && (cur.Kind == "replaced" || l.At < cur.At)) {
				answers[l.TS] = l
			}
		}
	}
	for _, p := range jsonLines[postLine](filepath.Join(dir, "posts.jsonl")) {
		if p.TS == "" || !slackTS.MatchString(p.TS) {
			continue
		}
		body, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.recordCard(ctx, p.TS, cardWrite{Action: "posted", Task: p.taskName(), Title: p.Title, Post: string(body)}, time.Unix(int64(p.At), 0)); err != nil {
			t.Fatal(err)
		}
		if a, ok := answers[p.TS]; ok {
			kind := a.Kind
			if kind == "" {
				kind = "answered"
			}
			at := time.Now()
			if a.At > 0 {
				at = time.Unix(0, int64(a.At*1e9))
			}
			if err := st.recordCard(ctx, p.TS, cardWrite{Action: "answered", Answer: kind, By: "test"}, at); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// Readers use the records: a bad body hides only itself; a card answered in its
// record is closed whatever the files say; the admin route lists a name's open decision cards and every card with its answer.
func TestReadersUseTheCardRecords(t *testing.T) {
	s := testStore(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(`{"ts":"1.1","feature":"a","task":"a","needs":true,"note":"first","at":1793840000,"images":[]}
{"ts":"2.2","feature":"a","task":"a","todo":true,"needs":true,"title":"Do it","note":"second","at":1793840001,"images":[]}
{"ts":"3.3","feature":"b","task":"b","needs":true,"note":"third","at":1793840002,"images":[]}
`), 0o600)
	s.writer.Exec("INSERT INTO cards (ts, task, kind, posted_at) VALUES ('1.1', 'a', 'ask', '2026-11-05T08:00:00.000000000Z')") // from before bodies
	syncCardFiles(t, s, dir)
	s.writer.Exec("INSERT INTO cards (ts, task, kind, posted_at, post) VALUES ('4.4', 'c', 'ask', '2026-11-05T08:00:00.000000000Z', 'not json')")
	s.recordCard(context.Background(), "3.3", cardWrite{Action: "answered", Answer: "approved", By: "test"}, time.Now())
	ids := func(list []Approval) string {
		var out []string
		for _, a := range list {
			out = append(out, a.ID)
		}
		return strings.Join(out, ",")
	}
	if got := ids(openApprovals(context.Background(), s)); got != "2.2,1.1" {
		t.Fatalf("open: %s", got)
	}
	if p, ok, err := s.cardPost(context.Background(), "1.1"); err != nil || !ok || p.Note != "first" {
		t.Fatalf("post: %+v %v %v", p, ok, err)
	}
	if got, err := s.openCardsOf(context.Background(), "a"); err != nil || len(got) != 1 || got[0] != "1.1" {
		t.Fatalf("a to-do is not replaced by a newer post: %v %v", got, err)
	}
	if err := s.update(context.Background(), "a", newTask("A"), nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.writer.ExecContext(context.Background(), "INSERT INTO aliases (alias, task_id) VALUES ('old-a', 'a')"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.openCardsOf(context.Background(), "old-a"); err != nil || len(got) != 1 || got[0] != "1.1" {
		t.Fatalf("an alias misses its task's card: %v %v", got, err)
	}
	s.openCardList = func() []Approval { return openApprovals(context.Background(), s) }
	h := adminHandler(adminTestKey, s, nil, nil, nil, nil)
	get := func(path string) string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	if got := get("/cards?task=a"); !strings.Contains(got, `"1.1"`) || strings.Contains(got, `"2.2"`) {
		t.Fatalf("by name: %s", got)
	}
	if got := get("/cards?all=1"); !strings.Contains(got, `"text":"third"`) || !strings.Contains(got, `"answer":"approved"`) {
		t.Fatalf("all: %s", got)
	}
	if got := get("/cards"); strings.Contains(got, "third") || !strings.Contains(got, `"2.2"`) {
		t.Fatalf("open: %s", got)
	}
}

// With the service down nothing is posted and the asker hears so.
func TestAskPostsNothingWithoutItsRecord(t *testing.T) {
	old := cardRetry
	cardRetry = time.Millisecond
	defer func() { cardRetry = old }()
	dir := t.TempDir()
	var out, errOut bytes.Buffer
	a := &asker{state: filepath.Join(dir, "approvals"), socket: filepath.Join(dir, "none.sock"), switchPath: filepath.Join(dir, "factory-switch.json"), root: "../..", out: &out, errOut: &errOut}
	if err := a.ask([]string{"--todo", "--title", "Check the browser zoom", "--task", "t1", "t1", "Set zoom to 100%"}); err == nil || !strings.Contains(err.Error(), "not posted") {
		t.Fatalf("ask with no service: %v", err)
	}
	if _, err := os.Stat(filepath.Join(a.state, "posts.jsonl")); err == nil || out.Len() != 0 {
		t.Fatalf("a card was written: %q", out.String())
	}
}
