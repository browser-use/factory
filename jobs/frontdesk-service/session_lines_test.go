package frontdesk

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testInboxes(t *testing.T, st *store) *sessionInboxes {
	t.Helper()
	b := newSessionInboxes(st, t.TempDir())
	b.now = func() time.Time { return time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC) }
	return b
}

// inboxTexts is the texts of a session's inbox lines, in order; every line must be a github line.
func inboxTexts(t *testing.T, b *sessionInboxes, session string) []string {
	t.Helper()
	f, err := os.Open(b.files[session])
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var l githubLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil || l.Kind != "github" || l.At == "" {
			t.Fatalf("line %q: %v", sc.Text(), err)
		}
		out = append(out, l.Text)
	}
	return out
}

func TestSessionInboxPaths(t *testing.T) {
	b := newSessionInboxes(nil, "/h")
	// the files the inboxes channel reads (jobs/frontdesk-channel/inboxes/server.ts)
	if b.files[factoryMainSession] != filepath.Join("/h", ".local/state/factory-main/inbox.jsonl") ||
		b.files[dashboardSession] != filepath.Join("/h", ".local/state/approvals/inbox.jsonl") {
		t.Fatal(b.files)
	}
}

func TestOwnPullRequestLines(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	for id, session := range map[string]string{"tabs": "tabs", "main-fix": factoryMainSession, "other": "other"} {
		if err := st.update(ctx, id, func(x *Task) { x.Title, x.Session = id, session }, nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.setArea(ctx, "tabs", dashboardSession, areaHand); err != nil {
		t.Fatal(err)
	}
	b := testInboxes(t, st)
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/your-org/software-factory/pulls/7/comments", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"id":55,"path":"a.go","user":{"login":"codex"}}]`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	tr := &tracker{st: st, gh: newGitHub(srv.URL, srv.Client()), inboxes: b, started: time.Date(2026, 11, 9, 1, 0, 0, 0, time.UTC)}
	at := tr.started.Add(time.Minute)
	open := pull{Number: 7, URL: "https://github.com/your-org/software-factory/pull/7", State: "open"}
	open.Head.SHA = laterSHA
	failed := []refEvent{
		{"opened", TaskEvent{At: at, Text: "PR opened"}},
		{"checks:" + laterSHA + ":failed", TaskEvent{At: at, Text: "Checks failed on #7 (abcdef2)"}},
	}
	for range 2 { // a second look tells nothing new
		mustTell(t, tr, "tabs", prKey{factoryRepo, 7}, open, failed)
	}
	conflicting := open
	conflicting.MergeableState, conflicting.ReviewComments = "dirty", 2
	mustTell(t, tr, "tabs", prKey{factoryRepo, 7}, conflicting, nil)
	merged := pull{Number: 12, State: "closed", Merged: true, MergeableState: "dirty"}
	mustTell(t, tr, "main-fix", prKey{cloudRepo, 12}, merged, []refEvent{
		{"merged", TaskEvent{At: at, Text: "PR merged: Add a comet icon"}},
		{"checks:old:passed", TaskEvent{At: tr.started.Add(-time.Minute), Text: "Checks passed before the start"}},
	})
	labelled := pull{Number: 9, State: "open"}
	labelled.Labels = append(labelled.Labels, struct {
		Name string `json:"name"`
	}{dashboardLabel})
	mustTell(t, tr, "other", prKey{cloudRepo, 9}, labelled, []refEvent{{"checks:x:passed", TaskEvent{At: at, Text: "Checks passed on #9 (x)"}}})
	mustTell(t, tr, "main-fix", prKey{cloudRepo, 11}, labelled, []refEvent{{"checks:z:failed", TaskEvent{At: at, Text: "Checks failed on #11 (z)"}}}) // its task is Factory main's: the label does not move it
	mustTell(t, tr, "other", prKey{cloudRepo, 10}, pull{Number: 10, State: "open"}, []refEvent{{"checks:y:failed", TaskEvent{At: at, Text: "nobody's"}}})

	wantDash := []string{
		"github · software-factory#7 · Checks failed on #7 (abcdef2)",
		"github · software-factory#7 · conflicts with main at abcdef2",
		"github · software-factory#7 · new review comments, the latest by codex on a.go",
		"github · cloud#9 · Checks passed on #9 (x)",
	}
	if got := inboxTexts(t, b, dashboardSession); strings.Join(got, "\n") != strings.Join(wantDash, "\n") {
		t.Errorf("Internal dashboard:\n%s", strings.Join(got, "\n"))
	}
	if got := inboxTexts(t, b, factoryMainSession); strings.Join(got, "\n") != "github · cloud#12 · PR merged: Add a comet icon\ngithub · cloud#11 · Checks failed on #11 (z)" {
		t.Errorf("Factory main:\n%s", strings.Join(got, "\n"))
	}
}

func TestSessionLineRetriedAfterFailedAppend(t *testing.T) {
	ctx := context.Background()
	b := testInboxes(t, testStore(t))
	path := b.files[dashboardSession]
	if err := os.MkdirAll(path, 0o750); err != nil { // the inbox cannot be written
		t.Fatal(err)
	}
	if err := b.tell(ctx, dashboardSession, "e1", githubLine{Text: "one"}); err == nil {
		t.Fatal("a failed append is reported")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := b.tell(ctx, dashboardSession, "e1", githubLine{Text: "one"}); err != nil {
			t.Fatal(err)
		}
	}
	if got := inboxTexts(t, b, dashboardSession); strings.Join(got, "|") != "github · one" {
		t.Fatalf("got %q", got)
	}
}

func mustTell(t *testing.T, tr *tracker, taskID string, k prKey, p pull, events []refEvent) {
	t.Helper()
	if err := tr.tellSession(context.Background(), taskID, k, p, events); err != nil {
		t.Fatal(err)
	}
}

const laterSHA = "abcdef2bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
