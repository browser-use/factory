package frontdesk

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func (s *server) answerableBy(ctx context.Context, who, task string) bool {
	asker, err := s.cfg.store.askerOfStrict(ctx, task)
	return err == nil && s.answerable(who, asker)
}

// The admin list is exactly Admin and Bob; nothing that only looks like either, and no test or service sender, is one.
func TestAdminsAreAdminAndBobOnly(t *testing.T) {
	for _, who := range []string{primaryAdminLogin, secondaryAdminFixture} {
		if !isAdmin(who) {
			t.Errorf("%s is not an admin", who)
		}
	}
	for _, who := range []string{"", "bob", "Bob@staff.example.com", "bob@staff.example.com.evil.test", "bob@mail.example.net",
		"x-bob@staff.example.com", "bob-test@staff.example.com", "admin-test@staff.example.com", "factory-test@staff.example.com",
		"factory-check@staff.example.com", "local-codex", "login-doctor", "admin@staff.example.com", lena, moe} {
		if isAdmin(who) {
			t.Errorf("%q is an admin", who)
		}
	}
}

// Bob reads, writes to and lists every desk like Admin; another teammate and the test senders still reach only their own.
func TestAdminReachesEveryDesk(t *testing.T) {
	e := deskFixture(t)
	if w := e.post(lena, "", "hello"); w.Code != 202 {
		t.Fatal(w.Code, w.Body)
	}
	for _, c := range []struct {
		who        string
		post, read int
		admin      bool
	}{
		{primaryAdminLogin, 202, 200, true},
		{secondaryAdminFixture, 202, 200, true},
		{moe, 403, 403, false},
		{"bob-test@staff.example.com", 403, 403, false},
		{"factory-test@staff.example.com", 403, 403, false},
		{"factory-check@staff.example.com", 403, 403, false},
	} {
		if w := e.post(c.who, "lena.w", "from "+c.who); w.Code != c.post {
			t.Errorf("%s posts to lena.w = %d, want %d", c.who, w.Code, c.post)
		}
		if _, code := e.conversation(c.who, "lena.w"); code != c.read {
			t.Errorf("%s reads lena.w = %d, want %d", c.who, code, c.read)
		}
		viewer, list := e.desks(c.who)
		if viewer != nil && viewer["admin"] != c.admin {
			t.Errorf("%s admin = %v", c.who, viewer["admin"])
		}
		seesLena := false
		for _, d := range list {
			seesLena = seesLena || d.ID == "lena.w"
		}
		if seesLena != c.admin {
			t.Errorf("%s lists lena.w = %v", c.who, seesLena)
		}
	}
	tasks := []Task{{ID: "a", Asker: "lena.w"}, {ID: "b", Asker: "bob-test"}}
	if got := e.srv.desks.visibleTo(secondaryAdminFixture, tasks); len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
		t.Errorf("visible to Bob: %+v", got)
	}
	if got := e.srv.desks.visibleTo(moe, tasks); len(got) != 0 {
		t.Errorf("visible to moe: %+v", got)
	}
	if !e.srv.desks.mayRead(secondaryAdminFixture, "lena.w") || e.srv.desks.mayRead(moe, "lena.w") || e.srv.desks.mayRead("bob-test@staff.example.com", "lena.w") {
		t.Error("mayRead widened or narrowed")
	}
	if err := e.cfg.store.update(context.Background(), "lenas", func(t *Task) { t.Title = "Lena's" }, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.cfg.store.setAsker(context.Background(), "lenas", "lena.w"); err != nil {
		t.Fatal(err)
	}
	if !e.srv.answerableBy(context.Background(), secondaryAdminFixture, "lenas") || e.srv.answerableBy(context.Background(), moe, "lenas") {
		t.Error("answerableBy: Bob must answer every card, moe none of Lena's")
	}
}

// What is Admin's own stays his: Bob is refused his Slack page, AI usage, notes and account sign-ins.
func TestAdminsOwnStaysHis(t *testing.T) {
	e := deskFixture(t)
	as := "?as=" + url.QueryEscape(secondaryAdminFixture)
	for _, path := range []string{"/slack-log" + as + "&limit=10&offset=0", "/ai-usage" + as, "/crosstalk/agents" + as, "/crosstalk/agents/a/transcript" + as, "/notes/file" + as + "&path=a.md", "/account-logins/abcdefabcdefabcdefabcdef" + as} {
		if w := e.call("GET", path, ""); w.Code != 403 {
			t.Errorf("GET %s as Bob = %d", path, w.Code)
		}
	}
	if w := e.call("POST", "/account-logins", `{"sender":"`+secondaryAdminFixture+`","provider":"codex"}`); w.Code != 403 {
		t.Errorf("Bob starts an account sign-in = %d", w.Code)
	}
}

// Bob answers a card of another desk's task, and his message on another desk is an approval there, like Admin's;
// another teammate and a test sender stay refused on both.
func TestAdminAnswersAndApprovesOnAnyDesk(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(`{"ts":"2.2","feature":"signin","task":"signin","needs":true,"note":"Approve the plan","at":1793850000}
`), 0o600)
	st := testStore(t)
	st.update(ctx, "signin", newTask("Sign in"), nil, "")
	if err := st.setAsker(ctx, "signin", "lena.w"); err != nil {
		t.Fatal(err)
	}
	syncCardFiles(t, st, dir)
	ans := &answers{dir: dir, st: st}
	for _, who := range []string{moe, "bob-test@staff.example.com", "factory-test@staff.example.com"} {
		if _, err := ans.answer(ctx, "approve", "2.2", "", "", who); err == nil {
			t.Errorf("%s answered Lena's card", who)
		}
	}
	if _, err := ans.answer(ctx, "approve", "2.2", "", "", secondaryAdminFixture); err != nil {
		t.Errorf("Bob answers Lena's card: %v", err)
	}
	e := deskFixture(t)
	if w := e.post(lena, "", "hello"); w.Code != 202 {
		t.Fatal(w.Code, w.Body)
	}
	for i, c := range []struct {
		who string
		ok  bool
	}{{secondaryAdminFixture, true}, {primaryAdminLogin, true}, {lena, true}, {moe, false}, {"bob-test@staff.example.com", false}, {"factory-check@staff.example.com", false}} {
		id := "msg_admin_" + itoa(i)
		if err := e.cfg.store.addMessage(ctx, "lena.w", InboxLine{ID: id, Sender: c.who, Text: "yes", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if _, err := approvingMessage(ctx, e.cfg.store, id); (err == nil) != c.ok {
			t.Errorf("approval from %s on lena.w: %v", c.who, err)
		}
	}
}
