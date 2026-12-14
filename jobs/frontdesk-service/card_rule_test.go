package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeCardRuleConfig(t *testing.T, home, text string) {
	t.Helper()
	dir := filepath.Join(home, "factory-notes")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "card-rule.json"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCardRuleStage(t *testing.T) {
	home := t.TempDir()
	if got := cardRuleStage(home); got != "off" {
		t.Fatalf("missing = %q", got)
	}
	for _, row := range []struct {
		text, want string
		counts     bool
	}{
		{`{"stage":"off"}`, "off", false},
		{`{"stage":"count"}`, "count", true},
		{`{"stage":"cards"}`, "cards", true},
		{`{"stage":"strict"}`, "strict", true},
		{`{"stage":"unknown"}`, "off", false},
		{`{"stage":`, "off", false},
	} {
		writeCardRuleConfig(t, home, row.text)
		if got := cardRuleStage(home); got != row.want || cardRuleAtLeast(got, "count") != row.counts {
			t.Errorf("%s: got %q, want %q and count=%t", row.text, got, row.want, row.counts)
		}
	}
	if !cardRuleAtLeast("strict", "cards") || cardRuleAtLeast("count", "cards") || cardRuleAtLeast("bogus", "off") || cardRuleAtLeast("strict", "bogus") {
		t.Fatal("stage ordering accepted an invalid comparison")
	}
}

func TestChatQuestion(t *testing.T) {
	for _, row := range []struct{ text, want string }{
		{"Disconnect it?", "Disconnect it?"},
		{"Which?", "Which?"},
		{"Go on 1 and 2?", "Go on 1 and 2?"},
		{"Try this:\n```sh\necho why?\n```", ""},
		{"A log follows.\n  > …why it failed?", ""},
		{"Which?\n\nI picked the second one.", ""},
		{"Ready.\n \n**Disconnect it?**", "**Disconnect it?**"},
		{"(Go on 1 and 2?)”", "(Go on 1 and 2?)”"},
		{"The value is `why?`", ""},
		{"Should we run ``echo `why` ``?", "Should we run ``echo `why` ``?"},
		{"Should I run `rm -rf build`?", "Should I run `rm -rf build`?"},
		{"Ready?\n```\nIgnore this.\n```", "Ready?"},
		{"Ready?\n````sh\n```\nIgnore this.\n````", "Ready?"},
		{"I could shut it down.\nShould I?", "I could shut it down.\nShould I?"},
		{strings.Repeat("界", 301) + "?", strings.Repeat("界", 300)},
	} {
		if got := chatQuestion(row.text); got != row.want {
			t.Errorf("chatQuestion(%q) = %q, want %q", row.text, got, row.want)
		}
	}
}

func TestCardRuleCardedWindow(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 2, 12, 0, 0, 123456789, time.UTC)
	for _, row := range []struct {
		name, asker, replyTask, cardTask string
		offset                           time.Duration
		want                             bool
	}{
		{"early edge", "admin", "launch", "alias", -15 * time.Minute, true},
		{"before edge", "admin", "launch", "alias", -15*time.Minute - time.Nanosecond, false},
		{"late edge", "admin", "", "alias", 2 * time.Minute, true},
		{"after edge", "admin", "", "alias", 2*time.Minute + time.Nanosecond, false},
		{"card alias", "alice", "launch", "alias", 0, true},
		{"reply alias", "alice", "alias", "launch", 0, true},
		{"different aliases", "alice", "another-alias", "alias", 0, true},
		{"unrelated", "alice", "other", "alias", 0, false},
		{"different task with same asker", "admin", "other", "alias", 0, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			st := testStore(t)
			cardRuleExec(t, st, `INSERT INTO tasks (id, title, updated) VALUES ('launch', 'Launch', '')`)
			cardRuleExec(t, st, `INSERT INTO task_askers VALUES ('launch', ?)`, row.asker)
			cardRuleExec(t, st, `INSERT INTO aliases VALUES ('alias', 'launch'), ('another-alias', 'launch')`)
			item := Item{ID: "reply", Task: row.replyTask, At: at}
			if err := st.recordChatQuestion(ctx, primaryAdminLogin, item, "Which?"); err != nil {
				t.Fatal(err)
			}
			if err := st.recordChatQuestion(ctx, primaryAdminLogin, item, "An edit?"); err != nil {
				t.Fatal(err)
			}
			var text string
			if err := st.db.QueryRowContext(ctx, `SELECT question FROM chat_questions WHERE reply_id = 'reply'`).Scan(&text); err != nil || text != "Which?" {
				t.Fatalf("question = %q, err = %v", text, err)
			}
			s := &server{cfg: config{store: st}}
			check := func(now time.Time, want bool) {
				t.Helper()
				report, err := s.cardRuleReport(ctx, now, time.Hour)
				questions := report.Questions
				if err != nil || questions.Total != 1 || (questions.Carded == 1) != want || len(questions.Recent) != questions.Uncarded {
					t.Fatalf("questions = %+v, want carded %t, err = %v", questions, want, err)
				}
			}
			if row.offset > 0 && row.want {
				check(at.Add(time.Minute), false)
			}
			cardRuleExec(t, st, `INSERT INTO cards (ts, task, kind, posted_at) VALUES ('946684900.000001', ?, 'ask', ?)`, row.cardTask, at.Add(row.offset).Format(timeFormat))
			check(at.Add(3*time.Minute), row.want)
		})
	}
}

func TestCardRuleChatSync(t *testing.T) {
	ctx := context.Background()
	s, st, _, say := structuralFixture(t)
	s.cfg.home = t.TempDir()
	now := time.Now()
	add := func(text string, at time.Time) string {
		t.Helper()
		id, err := st.addSay(ctx, primaryAdminLogin, "[task: launch]\n"+text, at)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	sync := func(want int) {
		t.Helper()
		if err := s.syncDeskChat(ctx, primaryAdminLogin); err != nil {
			t.Fatal(err)
		}
		var count int
		if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_questions`).Scan(&count); err != nil || count != want {
			t.Fatalf("questions = %d, want %d, err = %v", count, want, err)
		}
	}
	old := add("Which?", now)
	add("An old question?", now)
	sync(0)
	writeCardRuleConfig(t, s.cfg.home, `{"stage":"count"}`)
	s.typedSince = now.Add(time.Second)
	if err := st.tidyItem(ctx, primaryAdminLogin, "launch", old, new("Edited question?"), now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	add("Go on 1 and 2?", now.Add(3*time.Second))
	hidden := add("Hidden question?", now.Add(3*time.Second))
	if err := st.tidyItem(ctx, primaryAdminLogin, "launch", hidden, nil, now.Add(4*time.Second)); err != nil {
		t.Fatal(err)
	}
	say(primaryAdminLogin, "launch", "Question from a person?", nil)
	say(askLineSender, "launch", "Question from a service?", nil)
	sync(3) // the replies from before typedSince count too: a restart must not drop the day's questions
	cardRuleExec(t, st, `DELETE FROM chat_questions`)
	sync(0)
	writeCardRuleConfig(t, s.cfg.home, `{"stage":"off"}`)
	add("Do not count?", now.Add(5*time.Second))
	sync(0)
}

func cardRuleExec(t *testing.T, st *store, query string, args ...any) {
	t.Helper()
	if _, err := st.writer.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func TestCardRuleReport(t *testing.T) {
	st := testStore(t)
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	for _, task := range []string{"answered", "with-card", "expired", "closed", "machine"} {
		cardRuleExec(t, st, `INSERT INTO tasks (id, title, updated) VALUES (?1, ?1, '')`, task)
	}
	cardRuleExec(t, st, `INSERT INTO task_askers VALUES ('answered', 'admin'), ('with-card', 'alice')`)
	cardRuleExec(t, st, `INSERT INTO aliases VALUES ('with-card-alias', 'with-card')`)
	cardRuleExec(t, st, `INSERT INTO cards (ts, task, kind, posted_at, answered_at, post) VALUES
		('946684900.000001', 'answered', 'ask', ?3, ?2, ''),
		('946684900.000002', 'with-card-alias', 'ask', ?1, '', ''),
		('946684900.000003', 'other', 'ask', ?1, '', '{"desk":"lena"}'),
		('946684900.000004', 'other', 'ask', ?2, '', ''),
		('946684900.000005', 'other', 'ask', ?2, ?2, '')`, now.Add(-8*24*time.Hour).Format(timeFormat), now.Format(timeFormat), now.Add(-time.Hour).Format(timeFormat))
	cardRuleExec(t, st, `INSERT INTO card_chat (card, at, sender, text) VALUES ('946684900.000003', ?, '', 'New activity')`, now.Add(-time.Hour).Format(timeFormat))
	cardRuleExec(t, st, `INSERT INTO chat_questions (reply_id, desk, task, at, question) VALUES
		('old', 'admin', '', '2026-12-01T11:59:59.000000000Z', 'Old?'),
		('boundary', 'admin', '', '2026-12-01T12:00:00.000000000Z', 'Which?'),
		('carded', 'admin', '', '2026-12-02T11:00:00.000000000Z', 'Carded?'),
		('latest', 'alice', 'with-card', '2026-12-02T11:30:00.000000000Z', 'Go on 1 and 2?')`)
	s := &server{cfg: config{store: st, home: t.TempDir()}}
	report, err := s.cardRuleReport(context.Background(), now, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
		"stage":"off","since":"2026-12-01T12:00:00Z",
		"questions":{"total":3,"carded":1,"uncarded":2,"by_desk":{"admin":{"total":2,"uncarded":1},"alice":{"total":1,"uncarded":1}},"recent":[
			{"desk":"alice","task":"with-card","at":"2026-12-02T11:30:00.000000000Z","question":"Go on 1 and 2?","carded":false},
			{"desk":"admin","task":"","at":"2026-12-01T12:00:00.000000000Z","question":"Which?","carded":false}]},
		"open_cards":{"by_desk":{"admin":1,"alice":1,"lena":1},"idle_7d":1},
		"question_lines":0,"chat_answers":0}`
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(want)); err != nil || !bytes.Equal(got, compact.Bytes()) {
		t.Fatalf("report = %s\nwant   = %s\nerr = %v", got, compact.Bytes(), err)
	}
	for index := range 21 {
		cardRuleExec(t, st, `INSERT INTO chat_questions (reply_id, desk, task, at, question) VALUES (?, 'admin', '', ?, ?)`,
			fmt.Sprint(index), now.Add(-time.Duration(index)*time.Second).Format(timeFormat), fmt.Sprintf("Question %d?", index))
	}
	report, err = s.cardRuleReport(context.Background(), now, time.Hour)
	if err != nil || report.Questions.Total != 23 || len(report.Questions.Recent) != 20 || report.Questions.Recent[19].Question != "Question 19?" {
		t.Fatalf("question window and cap: %+v, %v", report.Questions, err)
	}
}

func TestCardRuleHTTPAndCLI(t *testing.T) {
	st := testStore(t)
	home := t.TempDir()
	writeCardRuleConfig(t, home, `{"stage":"count"}`)
	allowed := filepath.Join(home, "allowed")
	if err := os.WriteFile(allowed, []byte("203.0.113.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newServer(config{store: st, home: home, key: "k", login: primaryAdminLogin, allowedIPs: allowed})
	for _, row := range []struct {
		query, key string
		status     int
	}{
		{"?as=admin", "", 401},
		{"", "Bearer k", 403},
		{"?as=alice@staff.example.com", "Bearer k", 403},
		{"?as=admin&hours=0", "Bearer k", 400},
		{"?as=admin", "Bearer k", 200},
	} {
		w := do(s.wrapRoutes(s.routes()), "GET", "/live/card-rule"+row.query, row.key, "")
		if w.Code != row.status {
			t.Errorf("%s: status %d, want %d: %s", row.query, w.Code, row.status, w.Body)
		}
	}
	dir, err := os.MkdirTemp("", "cr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "a.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: adminHandler("k", st, nil, nil, nil, s)}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	var out bytes.Buffer
	before := time.Now().Add(-2 * time.Hour)
	if err := runCardRuleCommand(socket, []string{"-hours", "2"}, &out); err != nil {
		t.Fatal(err)
	}
	var report cardRuleReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Stage != "count" || report.Since.Before(before) || report.Since.After(time.Now().Add(-2*time.Hour)) || report.Questions.Recent == nil || report.OpenCards.ByDesk == nil {
		t.Fatalf("CLI = %s; err = %v", out.String(), err)
	}
}
