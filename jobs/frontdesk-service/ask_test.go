package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// askFixture is an asker posting to a live admin socket, with task t1 registered.
func askFixture(t *testing.T) (*asker, *server, *fakePushService, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	s, f := notifyFixture(t)
	a, out, errOut := askWithServer(t, s)
	return a, s, f, out, errOut
}

func askWithServer(t *testing.T, s *server) (*asker, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	useAdminKey(t)
	st := s.cfg.store
	st.blobs = dirBlobs(t.TempDir())
	st.update(context.Background(), "t1", func(t *Task) { t.Title = "Plan" }, nil, "")
	sock := filepath.Join(t.TempDir(), "admin.sock")
	startTestAdmin(t, sock, adminHandler(adminTestKey, st, nil, s.notes, nil, s))
	dir := t.TempDir()
	var out, errOut bytes.Buffer
	return &asker{state: filepath.Join(dir, "approvals"), socket: sock, switchPath: filepath.Join(dir, "factory-switch.json"), root: "../..", out: &out, errOut: &errOut}, &out, &errOut
}

func TestAskWhyRefusals(t *testing.T) {
	a := asker{}
	for _, flags := range [][]string{
		{"--why", "routine"}, {"--why", "taste", "--why", "message"}, {"--why", ""},
		{"--fyi", "--why", "routine"}, {"--todo", "--why", "routine"}, {"--critical", "--why", "routine"},
	} {
		if err := a.ask(append(flags, "t1", "An update.")); err == nil || err.Error() != askWhyError {
			t.Errorf("%v: %v", flags, err)
		}
	}
}

func TestAskWhyExemptionsAndValidCategory(t *testing.T) {
	a, _, _ := cardGuidanceFixture(t)
	base := []string{"--keep", "--title", "Choose the dashboard layout", "--recommend", "1", "It reads more clearly", "t1", "Use the simpler layout on the task page.\n\nPlan: #12."}
	for _, args := range [][]string{
		append([]string{"--why", "one-way"}, base...),
		append([]string{"--critical"}, base...),
		{"--fyi", "t1", "For reference, the old card said 'send it yourself'."},
		{"--todo", "--title", "Check the dashboard zoom", "t1", "Check the dashboard at 100% zoom."},
	} {
		if err := a.ask(args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// A card goes from ask through the service to Admin's phone and the Inbox, a newer version replaces it, and his answer closes it.
func TestAskPostsReplacesAndIsAnswered(t *testing.T) {
	a, s, f, out, errOut := askFixture(t)
	st := s.cfg.store
	dir := filepath.Dir(a.state)
	page := pngFile(t, dir, "plan.png")
	post := func(args ...string) string {
		t.Helper()
		out.Reset()
		if err := a.ask(args); err != nil {
			t.Fatalf("ask %v: %v (%s)", args, err, errOut.String())
		}
		return strings.TrimSpace(out.String())
	}
	first := post("--why", "taste", "--title", "Approve the new pricing plan", "--recommend", "1", "it is the plan we agreed", "--task", "t1", "t1", "Every customer moves to the new pricing plan on Monday.", page)
	again := []string{"--why", "taste", "--title", "Approve the new pricing plan", "--recommend", "1", "it is the plan we agreed", "--task", "t1", "t1", "Every customer moves to the shorter pricing plan on Monday.", page}
	kept := post(append([]string{"--keep"}, again...)...)
	second := post(append([]string{"--replaces", kept, "--changes", "shorter"}, again...)...)
	// the replacement comes seconds after the cards it replaces, so it is listed without a push of its own
	if got := pushedTo(f); !slices.Equal(got, slices.Repeat([]string{"/admin"}, 2)) {
		t.Fatalf("pushed to %v", got)
	}
	// reports neither push to Admin nor appear in his bell (primaryAdminHears)
	post("--fyi", "--task", "t1", "t1", "Finished: all fixed")
	post("--fyi", "t1", "For the record")
	if got := pushedTo(f); !slices.Equal(got, slices.Repeat([]string{"/admin"}, 2)) {
		t.Fatalf("pushed to %v", got)
	}
	if list, _ := s.notes.recent(context.Background(), "admin"); len(list) != 1 || list[0].URL != cardLink+second {
		t.Fatalf("listed %+v", list)
	}
	open := openApprovals(context.Background(), st)
	if len(open) != 1 || open[0].ID != second || open[0].Kind != "approval" || len(open[0].Images) != 1 || open[0].Title != "Approve the new pricing plan" {
		t.Fatalf("open cards %+v", open)
	}
	var replaced string
	if err := st.db.QueryRow("SELECT answer FROM cards WHERE ts = ?", first).Scan(&replaced); err != nil || replaced != "replaced" {
		t.Fatalf("the first version was not replaced: %q %v", replaced, err)
	}
	if _, err := os.Stat(filepath.Join(a.state, "posts.jsonl")); err == nil {
		t.Fatal("posts.jsonl was written: the card record is the only record")
	}
	ans := &answers{dir: a.state, st: st}
	if _, err := ans.answer(context.Background(), "approve", second, "", "", primaryAdminLogin); err != nil {
		t.Fatal(err)
	}
	if open := openApprovals(context.Background(), st); len(open) != 0 {
		t.Fatalf("still open after the answer: %+v", open)
	}
	var answered int
	st.db.QueryRow("SELECT COUNT(*) FROM cards WHERE answered_at != '' AND ts IN (?, ?)", first, second).Scan(&answered)
	if answered != 2 {
		t.Fatalf("%d card records answered", answered)
	}
	// ask refuses anything but --critical while the factory is off
	script := filepath.Join(dir, "script.html")
	os.WriteFile(script, []byte(`<p>x</p><img src="https://example.com/a.png">`), 0o600)
	os.WriteFile(a.switchPath, []byte(`{"state":"off"}`), 0o600)
	for _, args := range [][]string{
		{"t1", "Approve?", page},
		{"--title", "Approve the new pricing plan", "t1", "Approve?", script},
		{"--todo", "--title", "Check browser zoom", "t1", "Set zoom to 100%"},
	} {
		if err := a.ask(args); err == nil {
			t.Errorf("ask %v was posted", args)
		}
	}
	post("--critical", "--fyi", "t1", "Production is down")
	if got := pushedTo(f); !slices.Equal(got, slices.Repeat([]string{"/admin"}, 3)) {
		t.Fatalf("a critical report was not pushed: %v", got)
	}
}

func TestAskLiveFYI(t *testing.T) {
	for _, test := range []struct {
		severity string
		flags    []string
	}{
		{"live", []string{"--fyi", "--live", "--task", "t1"}},
		{"critical", []string{"--fyi", "--live", "--critical", "--task", "t1"}},
	} {
		t.Run(test.severity, func(t *testing.T) {
			dir := t.TempDir()
			a := &asker{socket: filepath.Join(dir, "admin.sock"), switchPath: filepath.Join(dir, "switch.json"), out: &bytes.Buffer{}, errOut: &bytes.Buffer{}}
			startTestAdmin(t, a.socket, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var report struct {
					Report   bool   `json:"report"`
					Severity string `json:"severity"`
					Task     string `json:"task"`
				}
				if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
					t.Errorf("decode report: %v", err)
				}
				if r.URL.Path != "/notify" || !report.Report || report.Severity != test.severity || report.Task != "t1" {
					t.Errorf("%s got %+v, want %s report for t1", r.URL.Path, report, test.severity)
				}
			}))
			if err := a.ask(append(test.flags, "dashboard", "Production checked")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAskStepUpFlags(t *testing.T) {
	const good = "repo-ssh@factory-host"
	for _, tc := range []struct {
		name, link string
		flags      []string
	}{
		{"good", good, nil},
		{"empty", "", nil},
		{"legacy URL", "https://exe.dev/a/123", nil},
		{"missing VM", "repo-ssh", nil},
		{"missing integration", "@cloud-watch", nil},
		{"extra separator", "repo-ssh@cloud-watch@other", nil},
		{"fully qualified VM", "repo-ssh@cloud-watch.example.com", nil},
		{"uppercase", "Repo-ssh@cloud-watch", nil},
		{"ssh option", "repo-ssh@-option", nil},
		{"too long", strings.Repeat("a", 64) + "@cloud-watch", nil},
		{"duplicate", good, []string{"--step-up", good}},
		{"choices", good, []string{"--choices", "1: A | First", "2: B | Second"}},
		{"passkey", good, []string{"--passkey"}},
		{"fyi", good, []string{"--fyi"}},
		{"production", good, []string{"--production-sha", strings.Repeat("a", 40)}},
		{"gdpr", good, []string{"--gdpr-erase", "12345678-1234-1234-1234-123456789abc"}},
		{"stages", good, []string{"--stages", "gemini-25-pin:us:10,50,everyone"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"--todo", "--step-up", tc.link}, tc.flags...)
			parsed, err := parseAsk(append(args, "step-up", "Approve the request"))
			if tc.name == "good" && err != nil || tc.name != "good" && err == nil {
				t.Fatalf("parseAsk: %v", err)
			}
			if tc.name == "good" && (parsed.stepUp == nil || *parsed.stepUp != (stepUpSource{Integration: "repo-ssh", VM: stepUpHost})) {
				t.Fatalf("step-up source: %+v", parsed.stepUp)
			}
		})
	}
	if _, err := parseAsk([]string{"--step-up", good, "step-up", "Approve the request"}); err == nil {
		t.Fatal("accepted --step-up without --todo")
	}
}

func TestAskTodoAndChoices(t *testing.T) {
	a, s, _, out, _ := askFixture(t)
	ctx, st := context.Background(), s.cfg.store
	todo := []string{"--todo", "--title", "Check browser zoom", "t1", "Set zoom to 100%."}
	if err := a.ask(todo); err != nil {
		t.Fatal(err)
	}
	first := strings.TrimSpace(out.String())
	ans := &answers{dir: a.state, st: st}
	for _, kind := range []string{"approve", "investigate"} {
		if _, err := ans.answer(ctx, kind, first, "", "", primaryAdminLogin); err == nil {
			t.Fatalf("the to-do accepted %s", kind)
		}
	}
	// a to-do with choices is a decision, which opens beside a to-do
	out.Reset()
	withChoices := []string{"--todo", "--why", "taste", "--title", "Choose the browser zoom", "--choices", "1: Normal | Fits more", "2: Larger | Easier to read", "--recommend", "2", "It is easier to read", "t1", "Change the browser zoom used for the dashboard check.\n\nPlan: #12.", pngFile(t, t.TempDir(), "zoom.png")}
	if err := a.ask(withChoices); err != nil {
		t.Fatal(err)
	}
	second := strings.TrimSpace(out.String())
	if open := openApprovals(ctx, st); len(open) != 2 || !slices.ContainsFunc(open, func(c Approval) bool { return c.ID == second && c.Kind == "approval" && c.Recommend == "2" }) {
		t.Fatalf("open cards: %+v", open)
	}
	if _, err := ans.answer(ctx, "done", second, "", "", primaryAdminLogin); err == nil {
		t.Fatal("Done took the place of a choice")
	}
	if _, err := ans.answer(ctx, "choose", second, "", "2", primaryAdminLogin); err != nil {
		t.Fatal(err)
	}
	if _, err := ans.answer(ctx, "done", first, "", "", primaryAdminLogin); err != nil {
		t.Fatal(err)
	}
}

func TestAskPageCards(t *testing.T) {
	store, _ := deriveStore(t)
	s := newServer(config{login: primaryAdminLogin, store: store})
	a, out, errOut := askWithServer(t, s)
	ctx := context.Background()
	st := s.cfg.store
	page := filepath.Join(t.TempDir(), "Proposal.html")
	if err := os.WriteFile(page, []byte(stampPage(`<!doctype html><h1>Pricing proposal</h1><svg viewBox="0 0 10 10"><rect width="5" height="5"/></svg>`)), 0o600); err != nil {
		t.Fatal(err)
	}
	post := func(args ...string) string {
		t.Helper()
		out.Reset()
		if err := a.ask(args); err != nil {
			t.Fatalf("ask %v: %v (%s)", args, err, errOut.String())
		}
		return strings.TrimSpace(out.String())
	}
	decision := []string{"--why", "taste", "--title", "Choose the new pricing plan", "--choices", "1: Keep pricing | Costs stay level", "2: Lower pricing | More customers can join", "--recommend", "2", "more customers can join", "t1", "The new pricing plan takes effect for every customer on Monday."}
	choice := post(append(decision, page)...)
	if open := openApprovals(ctx, st); len(open) != 1 || open[0].ID != choice || !open[0].Explainer || len(open[0].Images) != 1 || open[0].Images[0].Label != "Proposal" || open[0].Recommend != "2" {
		t.Fatalf("open cards = %+v", open)
	}
	if p, ok, err := st.cardPost(ctx, choice); err != nil || !ok || len(p.Images) != 1 || !p.Explainer {
		t.Fatalf("recorded choice card = %+v, %t, %v", p, ok, err)
	}
	ans := &answers{dir: a.state, st: st}
	if _, err := ans.answer(ctx, "choose", choice, "", "2", primaryAdminLogin); err != nil {
		t.Fatal(err)
	}
	yesNo := post("--why", "taste", "--title", "Approve the pricing rollout", "--recommend", "1", "it is ready to roll out", "t1", "The approved pricing plan takes effect for every customer on Monday.", page)
	if _, err := ans.answer(ctx, "approve", yesNo, "", "", primaryAdminLogin); err != nil {
		t.Fatal(err)
	}
	ledger, err := st.ledgerRead(ctx)
	if err != nil || len(ledger) != 2 {
		t.Fatalf("ledger = %+v, %v", ledger, err)
	}
	for _, want := range []struct{ card, quote, choice string }{{choice, "Build 2", "2"}, {yesNo, "Approve", ""}} {
		index := slices.IndexFunc(ledger, func(entry map[string]any) bool { return entry["slack_ts"] == want.card })
		if index < 0 || ledger[index]["quote"] != want.quote {
			t.Fatalf("missing %q for %s in %+v", want.quote, want.card, ledger)
		}
		scope, _ := ledger[index]["scope"].(map[string]any)
		if picked, _ := scope["choice"].(string); scope["kind"] != "feature" || picked != want.choice {
			t.Fatalf("scope for %s = %+v", want.card, scope)
		}
	}
}

func TestAskRejectsInvalidDecisionPages(t *testing.T) {
	dir := t.TempDir()
	a := &asker{switchPath: filepath.Join(dir, "factory-switch.json")}
	page := filepath.Join(dir, "Proposal.html")
	remote := filepath.Join(dir, "Remote.html")
	for path, body := range map[string]string{page: `<h1>Pricing proposal</h1>`, remote: `<img src="https://example.com/plan.png">`} {
		if err := os.WriteFile(path, []byte(stampPage(body)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	decision := []string{"--why", "taste", "--title", "Approve the pricing rollout", "--recommend", "1", "it is ready to roll out", "t1", "The approved pricing plan takes effect for every customer on Monday."}
	for _, invalid := range []struct {
		files   []string
		message string
	}{
		{[]string{page, page}, "at most one HTML page"},
		{[]string{page, filepath.Join(dir, "other.pdf")}, "only --fyi carries a PDF"},
		{[]string{remote}, "must be self-contained"},
	} {
		if err := a.ask(append(slices.Clone(decision), invalid.files...)); err == nil || !strings.Contains(err.Error(), invalid.message) {
			t.Fatalf("ask with %v: %v", invalid.files, err)
		}
	}
	if err := a.ask(append(append([]string{"--quote", "Exact words to send"}, decision...), page)); err == nil || !strings.Contains(err.Error(), "post it without a page") {
		t.Fatalf("ask with --quote and a page: %v", err)
	}
}

// Choices are numbered 1, 2, 3... in order, so the card page's number keys press them; letters are refused.
func TestChoicesAreNumbers(t *testing.T) {
	if c, lines, err := parseChoices([]string{"1: Menu | one more item", "2: Tab|stays open"}); err != nil || c[1] != (choice{"2", "Tab"}) || lines[1] != "stays open" {
		t.Fatalf("numbers: %v %v %v", c, lines, err)
	}
	for _, bad := range [][]string{{"A: Menu | x", "B: Tab | y"}, {"1: Menu | x", "1: Tab | y"}, {"2: Menu | x", "1: Tab | y"}, {"0: Menu | x", "1: Tab | y"}, {"1: Menu | x", "3: Tab | y"}, {"1: Menu", "2: Tab | y"}, {"1: | x", "2: Tab | y"}} {
		if _, _, err := parseChoices(bad); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
}

// A bad choice number is refused with the choices, never taken as the feature.
func TestChoicesRefuseTenAndLetters(t *testing.T) {
	nine := []string{"--choices", "1: a", "2: b", "3: c", "4: d", "5: e", "6: f", "7: g", "8: h", "9: i"}
	for _, extra := range []string{"10: j", "A: j"} {
		f, err := parseAsk(append(slices.Clone(nine), extra, "feature", "note", "page.html"))
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := parseChoices(f.choiceArgs); err == nil || f.feature != "feature" {
			t.Errorf("%q: feature %q, err %v", extra, f.feature, err)
		}
	}
}
