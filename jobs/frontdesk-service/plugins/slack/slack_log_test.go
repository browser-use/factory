package slack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readSent(t *testing.T, home string) []Sent {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(home, ".local", "state", "slack", "sent.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var out []Sent
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var l Sent
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		out = append(out, l)
	}
	return out
}

func TestSlackSendsAreRecorded(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "sess-1")
	srv := httptest.NewServer(fakeSlackPlaces(testPlaces, testUsers, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat.postMessage":
			w.Write([]byte(`{"ok":true,"channel":"C1234567","ts":"1.2"}`))
		case "/chat.getPermalink":
			w.Write([]byte(`{"ok":true,"permalink":"https://x.slack.com/archives/C1234567/p12"}`))
		case "/chat.delete":
			w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()
	if _, err := testConfig.Post(context.Background(), srv.URL+"/", "bot", "C1234567", "hello", "1.1", false); err != nil {
		t.Fatal(err)
	}
	if err := testConfig.Delete(context.Background(), srv.URL+"/", "C1234567", "1.2"); err != nil {
		t.Fatal(err)
	}
	got := readSent(t, home)
	if len(got) != 2 {
		t.Fatalf("lines %v", got)
	}
	p, d := got[0], got[1]
	if p.Action != "post" || p.As != "bot" || p.Channel != "C1234567" || p.TS != "1.2" || p.Thread != "1.1" || p.Text != "hello" ||
		p.Link != "https://x.slack.com/archives/C1234567/p12" || p.Session != "sess-1" || p.At == "" {
		t.Fatalf("post %+v", p)
	}
	if d.Action != "delete" || d.Channel != "C1234567" || d.TS != "1.2" || d.Text != "" {
		t.Fatalf("delete %+v", d)
	}

	// a refused post records nothing
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"ok":false,"error":"not_in_channel"}`))
	}))
	defer refused.Close()
	if _, err := testConfig.Post(context.Background(), refused.URL+"/", "bot", "C1234567", "x", "", false); err == nil {
		t.Fatal("posted")
	}
	if len(readSent(t, home)) != 2 {
		t.Fatal("a refused post was recorded")
	}
}

func TestSlackLogMergesFiltersAndPages(t *testing.T) {
	dir := t.TempDir()
	writeLines(t, filepath.Join(dir, "inbox.jsonl"),
		`{"at":"2000-01-10T10:00:00+05:30","kind":"slack","channel":"project-one","channel_id":"C1","ts":"1.0","user":"Alex","user_id":"U1","text":"Is the moon print ready?","link":"https://s/1"}`,
		`not json`,
		`{"at":"2000-01-10T12:00:00+05:30","kind":"slack","channel":"project-two","channel_id":"C2","ts":"2.0","thread_ts":"1.5","user":"Sam","user_id":"U2","text":"The sample is blank","link":"https://s/2"}`)
	writeLines(t, filepath.Join(dir, "sent.jsonl"),
		`{"at":"2000-01-10T11:00:00+05:30","action":"post","as":"bot","channel":"C1","ts":"1.1","thread_ts":"1.0","text":"The reprint is ready","link":"https://s/3","session":"sess-1"}`,
		`{"at":"2000-01-10T13:00:00+05:30","action":"post","as":"example-sender","channel":"U9","ts":"3.0","text":"Your postcard is ready"}`,
		`{"at":"2000-01-10T14:00:00+05:30","action":"delete","as":"bot","channel":"C1","ts":"1.1"}`)
	names := map[string]string{"sess-1": "Alerts"}

	all := testLog(dir, "", "", "", "", 0, 50, names)
	var order []string
	for _, it := range all.Items {
		order = append(order, it.Dir+":"+it.Channel+":"+it.Who)
	}
	want := "sent:project-one:Factory bot sent:U9:Example Sender received:project-two:Sam sent:project-one:Factory bot received:project-one:Alex"
	if all.Total != 5 || strings.Join(order, " ") != want {
		t.Fatalf("%d %v", all.Total, order)
	}
	if all.Items[0].Action != "delete" || all.Items[0].Text != "Deleted a message" || all.Items[3].Session != "Alerts" || !all.Items[3].Thread || !all.Items[2].Thread {
		t.Fatalf("items %+v", all.Items)
	}
	if len(all.Channels) != 3 || all.Channels[0] != (SlackChannel{ID: "C1", Name: "project-one", Count: 3}) {
		t.Fatalf("channels %+v", all.Channels)
	}
	for _, c := range []struct {
		dir, channel, q string
		total           int
	}{
		{"sent", "", "", 3}, {"received", "", "", 2}, {"", "C1", "", 3}, {"received", "C1", "", 1},
		{"", "", "PRINT", 2}, {"", "", "alerts", 1}, {"", "", "sam", 1}, {"", "", "nothing like this", 0},
	} {
		if got := testLog(dir, c.dir, "", c.channel, c.q, 0, 50, names); got.Total != c.total || len(got.Items) != c.total {
			t.Errorf("%+v: %d %d", c, got.Total, len(got.Items))
		}
	}
	if got := testLog(dir, "", "", "", "", 2, 2, names); got.Total != 5 || len(got.Items) != 2 || got.Items[0].Who != "Sam" {
		t.Fatalf("offset 2: %+v", got)
	}
	if got := testLog(dir, "", "", "", "", 5, 50, names); got.Total != 5 || len(got.Items) != 0 {
		t.Fatalf("past the end: %+v", got)
	}
	// one message logged twice shows once; its delete still shows
	dup := t.TempDir()
	writeLines(t, filepath.Join(dup, "sent.jsonl"),
		`{"at":"2000-01-10T10:00:00+05:30","action":"post","as":"bot","channel":"C1","ts":"5.0","text":"once"}`,
		`{"at":"2000-01-10T10:00:01+05:30","action":"post","as":"bot","channel":"C1","ts":"5.0","text":"once"}`,
		`{"at":"2000-01-10T10:05:00+05:30","action":"delete","as":"bot","channel":"C1","ts":"5.0"}`)
	if got := testLog(dup, "", "", "", "", 0, 50, nil); got.Total != 2 {
		t.Fatalf("dup: %+v", got.Items)
	}
	// in the same second, Slack's ts orders them
	tie := t.TempDir()
	writeLines(t, filepath.Join(tie, "inbox.jsonl"),
		`{"at":"2000-01-10T10:00:00+05:30","kind":"slack","channel":"p","channel_id":"C1","ts":"947478600.000100","user":"A","user_id":"U1","text":"first"}`)
	writeLines(t, filepath.Join(tie, "sent.jsonl"),
		`{"at":"2000-01-10T10:00:00.900+05:30","action":"post","as":"bot","channel":"C1","ts":"947478600.000900","text":"second"}`,
		``,
		`{"at":"2000-01-10T10:00:00.950+05:30","action":"post","as":"bot","channel":"C1","ts":"947478600.000950","text":"third"}`)
	if got := testLog(tie, "", "", "", "", 0, 50, nil); got.Total != 3 || got.Items[0].Text != "third" || got.Items[1].Text != "second" || got.Items[2].Text != "first" {
		t.Fatalf("tie: %+v", got.Items)
	}
	// nothing recorded yet: an empty page, not an error
	if got := testLog(t.TempDir(), "", "", "", "", 0, 50, nil); got.Total != 0 || got.Items == nil || got.Channels == nil {
		t.Fatalf("empty: %+v", got)
	}
}

func testLog(dir, which, sender, channel, q string, offset, limit int, sessions map[string]string) SlackLog {
	cfg := testConfig
	cfg.Host = testStateHost{dir: dir}
	return cfg.Log(context.Background(), dir, which, sender, channel, q, offset, limit, sessions)
}
