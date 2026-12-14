package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeMessages saves lines, each an InboxLine as JSON, to a desk's inbox exactly as given, as a test's fixture.
func writeMessages(t *testing.T, st *store, desk string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		var m InboxLine
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatal(err)
		}
		if _, err := st.writer.Exec("INSERT INTO messages (desk, id, line) VALUES (?, ?, ?)", desk, m.ID, l); err != nil {
			t.Fatal(err)
		}
	}
}

func undeliveredOf(t *testing.T, st *store, desk string) []InboxLine {
	t.Helper()
	lines, err := st.undelivered(context.Background(), desk)
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

// Opening the store copies every desk's inbox once, each line exactly as written, with what its delivered and resolved
// files said; a line with no id stays out, as the old reader skipped it.
func TestImportMessages(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, ".local", "state", "front-desk")
	write := func(rel string, lines ...string) {
		p := filepath.Join(state, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m1 := `{"id":"msg_1","at":"2026-11-04T10:00:00+05:30","sender":"admin","text":"one <b>"}`
	m2 := `{"ref":{"card":"1.1"},"id":"msg_2","at":"2026-11-04T10:00:01+05:30","sender":"admin","text":"two","files":[{"path":"/x","name":"x","type":"text/plain","size":1}]}`
	write("inbox.jsonl", m1, `{"at":"2026-11-04T10:00:00+05:30","text":"no id"}`, "{torn", m2)
	write("delivered.jsonl", `{"id":"msg_1"}`, `{"id":"msg_2","skipped":"refused"}`)
	write("resolved.jsonl", `{"id": "msg_1"}`)
	l1 := `{"id":"msg_l1","at":"2026-11-05T10:00:00+05:30","sender":"lena.w@staff.example.com","text":"hi"}`
	write("desks/lena.w/inbox.jsonl", l1)
	st := homeStore(t, home)
	rows, err := st.messagesWhere(context.Background(), "1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("%d rows: %+v", len(rows), rows)
	}
	var raw []string
	if err := func() error {
		r, err := st.db.Query("SELECT line FROM messages ORDER BY n")
		if err != nil {
			return err
		}
		defer r.Close()
		for r.Next() {
			var s string
			if err := r.Scan(&s); err != nil {
				return err
			}
			raw = append(raw, s)
		}
		return r.Err()
	}(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(raw, "\n"), m1) || !strings.Contains(strings.Join(raw, "\n"), m2) || !strings.Contains(strings.Join(raw, "\n"), l1) {
		t.Fatalf("lines changed: %q", raw)
	}
	byID := map[string]storedMessage{}
	for _, m := range rows {
		byID[m.ID] = m
	}
	if m := byID["msg_1"]; m.Desk != primaryAdminLogin || !m.Delivered || !m.Resolved || m.Text != "one <b>" {
		t.Errorf("msg_1 %+v", m)
	}
	if m := byID["msg_2"]; !m.Delivered || m.Resolved || m.Ref == nil || len(m.Files) != 1 {
		t.Errorf("msg_2 %+v", m)
	}
	if m := byID["msg_l1"]; m.Desk != "lena.w" || m.Delivered || m.Resolved {
		t.Errorf("msg_l1 %+v", m)
	}
	// a second open copies nothing more, even from a file that changed
	write("inbox.jsonl", m1, m2, `{"id":"msg_3","at":"2026-11-04T10:00:02+05:30","sender":"admin","text":"late"}`)
	if again, err := homeStore(t, home).messagesWhere(context.Background(), "1"); err != nil || len(again) != 3 {
		t.Fatalf("%d messages after a second open: %v", len(again), err)
	}
}

// The commands: messages lists the newest lines with their state, and resolve marks one; an unknown id is an error.
func TestMessagesCommand(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	writeMessages(t, st, primaryAdminLogin, `{"id":"msg_1","at":"2026-11-04T10:00:00+05:30","sender":"admin","text":"one"}`,
		`{"id":"msg_2","at":"2026-11-04T10:00:01+05:30","sender":"admin","text":"two"}`)
	writeMessages(t, st, "lena.w", `{"id":"msg_3","at":"2026-11-04T10:00:02+05:30","sender":"lena.w@staff.example.com","text":"three"}`)
	run := func(cmd string, args ...string) (string, error) {
		var out bytes.Buffer
		err := runMessagesCommand(ctx, st, cmd, args, &out)
		return out.String(), err
	}
	if err := func() error { _, err := run("resolve", "msg_2"); return err }(); err != nil {
		t.Fatal(err)
	}
	if _, err := run("resolve", "msg_9"); err == nil {
		t.Fatal("resolved a message that does not exist")
	}
	out, err := run("messages", "-desk", primaryAdminLogin, "-last", "1")
	if err != nil || strings.Count(out, "\n") != 1 || !strings.Contains(out, `"id":"msg_2"`) || !strings.Contains(out, `"resolved":true`) || !strings.Contains(out, `"desk":"admin"`) {
		t.Fatalf("messages -last 1: %s %v", out, err)
	}
	if out, err := run("messages"); err != nil || strings.Count(out, "\n") != 3 {
		t.Fatalf("messages: %s %v", out, err)
	}
	if out, err := run("messages", "-id", "msg_3"); err != nil || !strings.Contains(out, `"desk":"lena.w"`) {
		t.Fatalf("messages -id: %s %v", out, err)
	}
	if _, err := run("messages", "-id", "msg_9"); err == nil {
		t.Fatal("found a message that does not exist")
	}
	if ids := st.resolvedIDs(ctx, primaryAdminLogin); !ids["msg_2"] || len(ids) != 1 {
		t.Fatalf("resolved %v", ids)
	}
}

// A message saved twice under one id is one message, as the channel delivered an id once.
func TestAddMessageKeepsAnIDOnce(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	for range 2 {
		if err := st.addMessage(ctx, primaryAdminLogin, InboxLine{ID: fixedID("x"), Sender: "login-doctor", Text: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(st.inbox(ctx, primaryAdminLogin)); n != 1 {
		t.Fatalf("%d messages", n)
	}
}
