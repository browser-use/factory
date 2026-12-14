package frontdesk

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func cardGuidanceFixture(t *testing.T) (*asker, *store, *bytes.Buffer) {
	t.Helper()
	st := testStore(t)
	s := newServer(config{login: primaryAdminLogin, store: st})
	a, out, _ := askWithServer(t, s)
	return a, st, out
}

func TestAskAcceptsCardWording(t *testing.T) {
	a, _, _ := cardGuidanceFixture(t)
	const title = "Reconnect the secret store?"
	const note = "Workers can read the secret store again once the service restarts.\n\nPlan: #12."
	const longReason = "It lets visitors export a sample drawing without changing the original artwork or the captions stored with it."
	picture := pngFile(t, t.TempDir(), "plan.png")
	page := filepath.Join(t.TempDir(), "plan.html")
	if err := os.WriteFile(page, []byte(stampPage("<!doctype html><main><p>"+strings.Repeat("word ", 31)+"</p></main>")), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, title, note, reason string
		flags, files              []string
	}{
		{"long sentence", title, strings.Repeat("word ", 26) + "ends.\n\nPlan: #12.", "It is ready", nil, nil},
		{"long paragraph", title, strings.Repeat("One two three four five six seven eight. ", 4) + "\n\nPlan: #12.", "It is ready", nil, nil},
		{"internal title", "Reconnect the bu-test secret store?", note, "It is ready", nil, nil},
		{"internal lead", title, "Workers can read the secret store on bu-test after it restarts.\n\nPlan: #12.", "It is ready", nil, nil},
		{"code title", "Reconnect the secret store after #123?", note, "It is ready", nil, nil},
		{"code lead", title, "Workers can read the secret store again once #123 lands.\n\nPlan: #12.", "It is ready", nil, nil},
		{"long option label", title, note, "It is ready", []string{"--choices", "1: Keep the secret store online for workers | Go ahead", "2: Wait | Stay offline"}, []string{picture}},
		{"long trade-off", title, note, "It is ready", []string{"--choices", "1: Go | " + strings.Repeat("word ", 26) + "ends.", "2: Wait | Stay offline"}, []string{picture}},
		{"one word title", "Reconnect", note, "It is ready", nil, nil},
		{"empty title", "", note, "It is ready", nil, nil},
		{"many word title", "Can we go in to see if it is up or not yet?", note, "It is ready", nil, nil},
		{"long title", "Reconnect the extraordinary extraordinarily extraordinarily secret store?", note, "It is ready", nil, nil},
		{"short reason", title, note, "Ready", nil, nil},
		{"long reason", title, note, longReason, nil, nil},
		{"two sentence reason", title, note, "Ready now. Safe too.", nil, nil},
		{"empty reason", title, note, "", nil, nil},
		{"long card note", title, strings.Repeat("Workers can read the secret store again once the service restarts.\n\n", 6) + "Plan: #12.", "It is ready", nil, nil},
		{"generic title", "Choose an option", note, "It is ready", nil, nil},
		{"little context", title, "Back online.\n\nSee #12.", "It is ready", nil, nil},
		{"no evidence", title, "Workers can read the secret store again once the service restarts.", "It is ready", nil, nil},
		{"no visual", title, note, "It is ready", []string{"--choices", "1: Go | Restart now", "2: Wait | Stay offline"}, nil},
		{"long attached paragraph", title, note, "It is ready", nil, []string{page}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"--keep", "--why", "message", "--title", tc.title, "--recommend", "1", tc.reason}, tc.flags...)
			args = append(args, "t1", tc.note)
			if err := a.ask(append(args, tc.files...)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAskCardDefaults(t *testing.T) {
	a, st, out := cardGuidanceFixture(t)
	for _, tc := range []struct {
		name, title, recommendation, category string
		flags                                 []string
		passkey                               bool
	}{
		{name: "decision title", flags: []string{"--why", "message", "--recommend", "1", "It is ready"}, recommendation: "1", category: "message"},
		{name: "todo title", flags: []string{"--todo"}},
		{name: "default recommendation", flags: []string{"--title", "Check the secret store", "--why", "security"}, title: "Check the secret store", recommendation: "1", category: "security", passkey: true},
		{name: "default category", flags: []string{"--title", "Check the secret store", "--recommend", "1", "It is ready"}, title: "Check the secret store", recommendation: "1", category: "taste"},
		{name: "default choice", flags: []string{"--choices", "1: Go | Restart now", "2: Wait | Stay offline"}, recommendation: "1", category: "taste"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out.Reset()
			firstLine := strings.Repeat("é", 69) + "!?"
			note := firstLine + "\n\nWorkers can read the secret store again after it restarts. See #12."
			args := append([]string{"--keep"}, tc.flags...)
			if err := a.ask(append(args, "t1", note)); err != nil {
				t.Fatal(err)
			}
			post, ok, err := st.cardPost(t.Context(), strings.TrimSpace(out.String()))
			if err != nil || !ok {
				t.Fatalf("read posted card: found %t, %v", ok, err)
			}
			wantTitle := tc.title
			if wantTitle == "" {
				wantTitle = strings.Repeat("é", 69) + "!"
			}
			if post.Title != wantTitle || post.Recommend != tc.recommendation || post.Decides != tc.category || post.Passkey != tc.passkey {
				t.Fatalf("wrong card defaults: %+v", post)
			}
			if tc.recommendation != "" && !slices.Contains(tc.flags, "--recommend") {
				if post.Why != "" || strings.Contains(post.Note, "Recommended:") {
					t.Fatalf("unexpected recommendation reason: %+v", post)
				}
				if len(post.Images) != 1 {
					t.Fatalf("expected the drawn page, got %v", post.Images)
				}
				page, err := st.blobs.get(imageKey(post.Images[0]))
				if err != nil || !strings.Contains(string(page), `<li class="rec"><span class="n">1</span>`) || strings.Contains(string(page), `<span class="why">`) {
					t.Errorf("expected option 1 recommended without a reason on the page; read error: %v", err)
				}
			}
		})
	}
}

func TestCardPageAcceptsWording(t *testing.T) {
	for _, tc := range []struct {
		name string
		spec cardSpec
	}{
		{"option label", cardSpec{Options: [][2]string{{"Let all the workers read it again", "Now"}}, Rec: 1, Why: "It is ready"}},
		{"long trade-off", cardSpec{Options: [][2]string{{"Go", strings.Repeat("word ", 26) + "ends."}}, Rec: 1, Why: "It is ready"}},
		{"reason", cardSpec{Options: [][2]string{{"Go", "Now"}}, Rec: 1, Why: "Ready now. Safe too."}},
		{"no reason", cardSpec{Options: [][2]string{{"Go", "Now"}}, Rec: 1}},
		{"internal lead", cardSpec{Lead: "Use bu-test."}},
		{"paragraph", cardSpec{Lead: strings.Repeat("One two three four five six seven eight. ", 4)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.spec.Title = "Check the secret store"
			page, err := tc.spec.page("../..", t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if !madeByHelper(page) {
				t.Fatal("missing helper stamp")
			}
		})
	}
}

func TestAskAutomaticallyReplacesOpenCards(t *testing.T) {
	a, st, out := cardGuidanceFixture(t)
	ctx := context.Background()
	args := []string{"--title", "Reconnect the secret store?", "--why", "message", "--recommend", "1", "It is ready", "t1", "Workers can read the secret store again once it restarts.\n\nPlan: #12."}
	post := func(flags ...string) string {
		t.Helper()
		out.Reset()
		if err := a.ask(append(flags, args...)); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out.String())
	}
	first := post()
	second := post("--keep")
	if open := openApprovals(ctx, st); len(open) != 2 {
		t.Fatalf("--keep did not leave both cards open: %+v", open)
	}
	latest := post()
	for _, old := range []string{first, second} {
		if kind, by, err := st.cardClosure(ctx, old); err != nil || kind != "replaced" || by != latest {
			t.Errorf("card %s closed as %q by %q, err %v", old, kind, by, err)
		}
	}
	if got, ok, err := st.cardPost(ctx, latest); err != nil || !ok || got.Changes != "replaced by a newer card" {
		t.Fatalf("replacement changes = %q, found %t, err %v", got.Changes, ok, err)
	}
}
