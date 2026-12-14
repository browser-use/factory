package frontdesk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestCardRulePart(t *testing.T) {
	for _, tc := range []struct {
		config string
		want   bool
	}{
		{"", false},
		{`{"stage":`, false},
		{`{"stage":"off"}`, false},
		{`{"stage":"count"}`, false},
		{`{"stage":"cards"}`, true},
		{`{"stage":"cards","off":["chat-answers"]}`, false},
		{`{"stage":"cards","off":["question-lines"]}`, true},
		{`{"stage":"strict","off":[]}`, true},
		{`{"stage":"strict","off":["chat-answers","question-lines"]}`, false},
	} {
		t.Run(tc.config, func(t *testing.T) {
			home := t.TempDir()
			if tc.config != "" {
				writeCardRuleConfig(t, home, tc.config)
			}
			if got := cardRulePart(home, "chat-answers"); got != tc.want {
				t.Errorf("part = %t, want %t", got, tc.want)
			}
		})
	}
}

func ExportCardRuleChatAnswers(t *testing.T, registrations []Registration) {
	const words = "Please use a quieter layout"
	for _, tc := range []struct {
		name, text, want string
		line             string // the words the card line shows; empty is the text, cut to 300 runes
		off, two, ref    bool
		protected        postLine
	}{
		{name: "words", text: words, want: "changes"},
		{name: "long words", text: strings.Repeat("界", 302), want: "changes"},
		{name: "separator and line break", text: "yes · go\nnow", want: "changes", line: "yes – go now"},
		{name: "option", text: "2", want: "approved"},
		{name: "two", text: words, two: true},
		{name: "two even if one option matches", text: "2", two: true},
		{name: "referenced approval", text: "yes", want: "approved", ref: true},
		{name: "part off", text: words, off: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			srv, st, post, say := structuralFixtureWithRegistrations(t, registrations)
			srv.cfg.home = t.TempDir()
			cfg := `{"stage":"cards"}`
			if tc.off {
				cfg = `{"stage":"cards","off":["chat-answers"]}`
			}
			writeCardRuleConfig(t, srv.cfg.home, cfg)
			card := tc.protected
			card.TS, card.Needs, card.Title = "20.1", true, "Pick a layout"
			card.Choices = [][2]string{{"1", "Large"}, {"2", "Quiet"}}
			if tc.ref {
				card.Choices = nil
			}
			post(card, "ask")
			if tc.two {
				post(postLine{TS: "20.2", Title: "Another question"}, "ask")
			}
			if tc.ref {
				say(primaryAdminLogin, "", tc.text, &CardRef{Card: card.TS, Task: "launch"})
			} else {
				say(primaryAdminLogin, "launch", tc.text, nil)
			}
			got := cardAnswer(t, st, card.TS)
			if got.Kind != tc.want || tc.two && cardAnswer(t, st, "20.2").Kind != "" {
				t.Fatalf("answer = %+v, want %q", got, tc.want)
			}
			if tc.want == "approved" && ((!tc.ref && got.Choice != "2") || len(st.ledgerLines(ctx)) != 1) {
				t.Fatalf("option answer = %+v, ledger = %+v", got, st.ledgerLines(ctx))
			}
			if tc.want == "changes" {
				lines := st.inbox(ctx, primaryAdminLogin)
				var messageID string
				for _, line := range lines {
					if line.Sender == primaryAdminLogin && line.Text == tc.text {
						messageID = line.ID
					}
				}
				shown := cmp.Or(tc.line, firstRunes(tc.text, 300))
				if messageID == "" || got.By != messageID || lines[len(lines)-1].Text != "card answered · launch · Pick a layout · in chat: “"+shown+"” · "+cardPage+"20.1" {
					t.Fatalf("answer = %+v, desk inbox = %+v", got, lines)
				}
				raw, err := os.ReadFile(srv.cfg.answers.path("needs.jsonl"))
				var inbox inboxAnswer
				if err != nil || json.Unmarshal(raw, &inbox) != nil || inbox.Kind != "changes" || inbox.Text != tc.text {
					t.Fatalf("worker inbox = %q, err = %v", raw, err)
				}
				report, err := srv.cardRuleReport(ctx, time.Now(), time.Hour)
				if err != nil || report.ChatAnswers != 1 {
					t.Fatalf("report = %+v, err = %v", report, err)
				}
			}
		})
	}
}

func TestCardRuleChatAnswerRechecksOpenCards(t *testing.T) {
	for _, change := range []string{"new card", "chosen card closed"} {
		t.Run(change, func(t *testing.T) {
			ctx := context.Background()
			srv, st, post, _ := structuralFixture(t)
			post(postLine{TS: "20.1"}, "ask")
			open, err := st.openPosts(ctx, "launch")
			if err != nil || len(open) != 1 {
				t.Fatalf("initial open cards = %v, err = %v", open, err)
			}
			if change == "new card" {
				post(postLine{TS: "20.2"}, "ask")
			} else if err := st.writeCard(ctx, "20.1", cardWrite{Action: "answered", Answer: "cancelled"}, time.Now()); err != nil {
				t.Fatal(err)
			}
			_, err = srv.cfg.answers.answerPost(ctx, "changes", open[0].TS, "Use a quieter layout", "", primaryAdminLogin, nil, "chat-message", "launch")
			var refused *answerError
			if !errors.As(err, &refused) || refused.msg != "the task no longer has just this card open" || cardAnswer(t, st, "20.1").By == "chat-message" || cardAnswer(t, st, "20.2").Kind != "" {
				t.Fatalf("changed open cards did not prevent the chat answer: %v", err)
			}
			if _, err := os.Stat(srv.cfg.answers.path("needs.jsonl")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("refused answer wrote a worker line: %v", err)
			}
		})
	}
}

func TestCardRuleChatAnswerResolvesThreadAlias(t *testing.T) {
	for _, tc := range []struct {
		name, task, lineTask, text, want string
		off                              bool
	}{
		{name: "alias thread on", task: "launch-alias", lineTask: "launch-alias", text: "Use a quieter layout", want: "changes"},
		{name: "alias thread off", task: "launch-alias", lineTask: "launch-alias", text: "2", off: true},
		{name: "alias ownership on", task: "launch", lineTask: "launch-alias", text: "2", want: "approved"},
		{name: "alias ownership off", task: "launch", lineTask: "launch-alias", text: "2", off: true},
		{name: "exact ownership off", task: "launch", lineTask: "launch", text: "2", want: "approved", off: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, st, post, _ := structuralFixture(t)
			srv.cfg.home = t.TempDir()
			cfg := `{"stage":"cards"}`
			if tc.off {
				cfg = `{"stage":"cards","off":["chat-answers"]}`
			}
			writeCardRuleConfig(t, srv.cfg.home, cfg)
			cardRuleExec(t, st, `INSERT INTO aliases VALUES ('launch-alias', 'launch')`)
			post(postLine{TS: "20.1", Needs: true, Choices: [][2]string{{"1", "Large"}, {"2", "Quiet"}}}, "ask")
			now := time.Now()
			item := Item{ID: newID(), At: now, Sender: primaryAdminLogin, Task: tc.task, Text: tc.text}
			if _, err := srv.typedAnswer(context.Background(), primaryAdminLogin, item, InboxLine{At: now, Task: tc.lineTask}); err != nil {
				t.Fatal(err)
			}
			if got := cardAnswer(t, st, "20.1"); got.Kind != tc.want {
				t.Fatalf("answer = %+v, want %q", got, tc.want)
			}
		})
	}
}

func TestCardRuleRemindsAboutUncardedQuestionsOnce(t *testing.T) {
	const question = "Which pricing layout\nshould we use?"
	const text = `Your reply a-reply asked admin "Which pricing layout\nshould we use?" with no card. Post it now with frontdesk-service ask (skill front-desk, Cards and answers).`
	for _, tc := range []struct {
		name string
		age  time.Duration
		card time.Duration
		want int
	}{
		{name: "uncarded", want: 1},
		{name: "chat answers off", want: 1},
		{name: "no task", want: 1},
		{name: "person after", want: 1},
		{name: "card before question", card: -15 * time.Minute},
		{name: "card on another task with same asker", card: -time.Minute, want: 1},
		{name: "card too far before question", card: -15*time.Minute - time.Second, want: 1},
		{name: "card at pass time", card: 5 * time.Minute},
		{name: "future card", card: 5*time.Minute + time.Second, want: 1},
		{name: "off"},
		{name: "before switch-on"},
		{name: "too early", age: 5*time.Minute - time.Second},
		{name: "too old", age: time.Hour + time.Second},
		{name: "oldest fresh", age: time.Hour, want: 1},
		{name: "loop desk"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			srv, st, _, _ := structuralFixture(t)
			srv.cfg.home = t.TempDir()
			cfg, desk, task := `{"stage":"cards"}`, primaryAdminLogin, "launch"
			if tc.name == "off" {
				cfg = `{"stage":"cards","off":["chat-question-cards"]}`
			}
			if tc.name == "chat answers off" {
				cfg = `{"stage":"cards","off":["chat-answers"]}`
			}
			if tc.name == "no task" {
				task = ""
			}
			if tc.name == "card on another task with same asker" {
				task = "other"
				cardRuleExec(t, st, `INSERT INTO tasks (id, title, updated) VALUES ('other', 'Other', '')`)
				cardRuleExec(t, st, `INSERT OR REPLACE INTO task_askers VALUES ('launch', ?1), ('other', ?1)`, desk)
			}
			if tc.name == "loop desk" {
				desk = "admin-loop"
				srv.desks.records = []deskRecord{{ID: desk, Owner: primaryAdminLogin, Loop: "checks"}}
			}
			writeCardRuleConfig(t, srv.cfg.home, cfg)
			now := time.Now().UTC().Truncate(time.Second)
			at := now.Add(-cmp.Or(tc.age, 5*time.Minute))
			switchedOn := now.Add(-2 * time.Hour)
			if tc.name == "before switch-on" {
				switchedOn = at.Add(time.Second)
			}
			if err := os.Chtimes(filepath.Join(srv.cfg.home, cardRuleConfigPath), switchedOn, switchedOn); err != nil {
				t.Fatal(err)
			}
			if tc.name == "person after" {
				if err := st.addMessage(ctx, desk, InboxLine{ID: newID(), At: at.Add(time.Second), Sender: primaryAdminLogin, Text: "Let's move on to something else"}); err != nil {
					t.Fatal(err)
				}
			}
			if err := st.recordChatQuestion(ctx, desk, Item{ID: "a-reply", Task: task, At: at}, question); err != nil {
				t.Fatal(err)
			}
			if tc.card != 0 {
				cardRuleExec(t, st, `INSERT INTO cards (ts, task, kind, posted_at) VALUES ('21.1', 'launch', 'ask', ?)`, at.Add(tc.card).Format(timeFormat))
			}
			restarted := &server{cfg: srv.cfg, desks: srv.desks}
			for _, pass := range []*server{restarted, restarted, srv} {
				if err := pass.remindChatQuestions(ctx, now); err != nil {
					t.Fatal(err)
				}
			}
			report, err := srv.cardRuleReport(ctx, now, 2*time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			lines := st.inbox(ctx, desk)
			if tc.name == "person after" {
				lines = lines[1:]
			}
			if report.QuestionLines != tc.want || len(lines) != tc.want ||
				tc.want == 1 && (lines[0].ID != fixedID("chat-question-a-reply") || lines[0].Text != text) {
				t.Fatalf("report = %+v, desk inbox = %+v", report, lines)
			}
			var cards int
			if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM cards WHERE ts != '21.1'`).Scan(&cards); err != nil || cards != 0 {
				t.Fatalf("unexpected cards = %d, err = %v", cards, err)
			}
		})
	}
}

func TestCardRuleChatQuestionsHaveOwnBackgroundLoop(t *testing.T) {
	srv, _, _, _ := structuralFixture(t)
	registered := srv.backgroundLoops()
	for _, loop := range []string{"followDeskChat", "followChatQuestions"} {
		if !slices.ContainsFunc(registered, func(run func(context.Context)) bool {
			name := runtime.FuncForPC(reflect.ValueOf(run).Pointer()).Name()
			return strings.HasSuffix(name, ".(*server)."+loop+"-fm")
		}) {
			t.Fatalf("%s missing from background loops", loop)
		}
	}
}

func TestChatQuestionLoopRunsImmediatelyThenEveryMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		srv, st, _, _ := structuralFixture(t)
		srv.cfg.home = t.TempDir()
		writeCardRuleConfig(t, srv.cfg.home, `{"stage":"cards"}`)
		now := time.Now()
		switchedOn := now.Add(-time.Hour)
		if err := os.Chtimes(filepath.Join(srv.cfg.home, cardRuleConfigPath), switchedOn, switchedOn); err != nil {
			t.Fatal(err)
		}
		for _, item := range []Item{
			{ID: "ready", At: now.Add(-chatQuestionDelay)},
			{ID: "next", At: now.Add(-chatQuestionDelay + time.Second)},
		} {
			if err := st.recordChatQuestion(ctx, primaryAdminLogin, item, "Which layout?"); err != nil {
				t.Fatal(err)
			}
		}
		go srv.followChatQuestions(ctx)
		synctest.Wait()
		if lines := st.inbox(ctx, primaryAdminLogin); len(lines) != 1 || lines[0].ID != fixedID("chat-question-ready") {
			t.Fatalf("startup inbox = %+v", lines)
		}
		time.Sleep(time.Minute - time.Second)
		synctest.Wait()
		if lines := st.inbox(ctx, primaryAdminLogin); len(lines) != 1 {
			t.Fatalf("inbox before minute tick = %+v", lines)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if lines := st.inbox(ctx, primaryAdminLogin); len(lines) != 2 || lines[1].ID != fixedID("chat-question-next") {
			t.Fatalf("inbox after minute tick = %+v", lines)
		}
	})
}

func TestWaitKeepsSlackDMLink(t *testing.T) {
	srv, st, _, _ := structuralFixture(t)
	srv.cfg.home = t.TempDir()
	handler := adminHandler("", st, nil, nil, nil, srv)
	link := "https://your-org.slack.com/archives/DFIXTURECHAT/p1000000010000001"
	secret := "ghp_" + strings.Repeat("a", 36)
	response := httptest.NewRecorder()
	body := `{"until":"15:00","what":"Next CI check (build link ` + link + `) token ` + secret + `"}`
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/tasks/launch/wait", strings.NewReader(body)))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body)
	}
	var what string
	if err := st.db.QueryRow(`SELECT what FROM task_waits WHERE task_id = ?`, "launch").Scan(&what); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(what, link) || strings.Contains(what, secret) {
		t.Fatalf("what = %q, want the link kept and the token redacted", what)
	}
	for _, sneak := range []string{
		"https://" + strings.Repeat("t", 32) + ".slack.com/archives/D1/p1000000010000001", // a token as the workspace
		link + strings.Repeat("x", 16),                                  // a token run on from the link
		strings.Repeat("word ", 34) + link,                              // a link the 200-byte trim cuts
		"https://xoxb-abcdefgh.slack.com/archives/D1/p1000000010000001", // a credential pattern as the workspace
		"Bearer https://foo.slack.com/archives/D1/p1000000010000001",    // a bearer token's value
		"Bearer\thttps://foo.slack.com/archives/D1/p1000000010000001",
		"https://slacklink.slack.com/archives/D1/p2000000020000002 Bearer https://foo.slack.com/archives/D1/p1000000010000001",
		"x Bearer \n https://foo.slack.com/archives/D1/p1000000010000001",
		"xoxb-abchttps://foo.slack.com/archives/D1/p1000000010000001", // run on from a credential before it
	} {
		if got := redactWait(trimTo(redactWait(sneak), 200)); strings.Contains(got, "tttttttttttttttttttttttttttttttt") || strings.Contains(got, "xxxxxxxxxxxxxxxx") || strings.Contains(got, "/p1000") || strings.Contains(got, "xoxb-") || strings.Contains(got, "foo.slack.com/archives") {
			t.Errorf("redactWait(%q) = %q", sneak, got)
		}
	}
}

func TestWaitRejectsExtraArgument(t *testing.T) {
	var out strings.Builder
	err := runWaitCommand("", []string{"task", "--until", "15:00", "--what", "x", "extra", "--on", "admin"}, &out)
	if err == nil || err.Error() != `wait: unexpected argument "extra"` {
		t.Fatalf("wait with extra argument: got %v, want an unexpected argument error", err)
	}
}

func TestWaitRejectsPersonOrCard(t *testing.T) {
	const want = "a wait on a person is a card: frontdesk-service ask"
	for _, flags := range [][]string{{"--on", "admin"}, {"--on=admin"}, {"--card", "1.1"}, {"--card=1.1"}} {
		var out strings.Builder
		err := runWaitCommand("", append([]string{"launch", "--until", "15:00", "--what", "CI"}, flags...), &out)
		if err == nil || err.Error() != want {
			t.Errorf("wait %v: got %v, want %q", flags, err, want)
		}
	}
	srv, st, _, _ := structuralFixture(t)
	handler := adminHandler("", st, nil, nil, nil, srv)
	for _, field := range []string{`"on":"admin"`, `"card":"1.1"`} {
		response := httptest.NewRecorder()
		body := `{"until":"15:00","what":"CI",` + field + `}`
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/tasks/launch/wait", strings.NewReader(body)))
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), want) {
			t.Errorf("wait %s: got %d %s, want 400 %q", field, response.Code, response.Body, want)
		}
	}
	if until := st.waitUntil(t.Context(), "launch"); !until.IsZero() {
		t.Fatalf("rejected wait was recorded: %s", until)
	}
}
