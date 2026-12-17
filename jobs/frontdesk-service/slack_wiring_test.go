package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	sharedtext "github.com/browser-use/factory/jobs/frontdesk-service/lib/text"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/slack"
)

type slackTestTransport func(*http.Request) (*http.Response, error)

func runSlackPost(args []string, out, errs io.Writer) error {
	return runWiredSlackCommand("slack-post", args, out, errs)
}

func runSlackDelete(args []string, out, errs io.Writer) error {
	return runWiredSlackCommand("slack-delete", args, out, errs)
}

func runWiredSlackCommand(name string, args []string, out, errs io.Writer) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	var diagnostics bytes.Buffer
	run := builtinPlugins(DefaultPlugins(), home, tasksDB(home)).commands()[name]
	if code := run(args, commandOutput(out, io.MultiWriter(errs, &diagnostics))); code != 0 {
		return errors.New(strings.TrimSuffix(diagnostics.String(), "\n"))
	}
	return nil
}

func (transport slackTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func TestSlackRegistrationAndCommandDiagnostics(t *testing.T) {
	descriptor, _ := slack.Plugin(slackConfig, pluginHost{})
	want := factory.Plugin{Name: "plugins/slack", Version: "1", Routes: []string{"GET /slack/{method}", "GET /slack-log"},
		Ticks: []string{"feed"}, Commands: []string{"slack", "slack-post", "slack-delete"}}
	if !reflect.DeepEqual(descriptor, want) {
		t.Fatalf("Slack declaration = %+v; want %+v", descriptor, want)
	}
	plugins := builtinPlugins(DefaultPlugins(), t.TempDir(), "")
	binding := plugins.pluginRegistry[0]
	if binding.descriptor.Name != want.Name || !reflect.DeepEqual(binding.descriptor.Commands, want.Commands) ||
		len(binding.descriptor.Routes) != 0 || len(binding.descriptor.Ticks) != 0 {
		t.Fatalf("Slack builtin CLI registration = %+v", binding.descriptor)
	}
	commands := plugins.commands()
	for _, fixture := range []struct {
		name string
		args []string
		err  string
	}{
		{name: "slack", err: "usage: frontdesk-service slack <method> [key=value ...]\n"},
		{name: "slack", args: []string{"auth.test", "bad"}, err: "expected key=value, got \"bad\"\n"},
		{name: "slack-post", args: []string{"--bogus"}, err: "flag provided but not defined: -bogus\nUsage of slack-post:\n  -broadcast\n    \t\n  -channel string\n    \t\n  -file string\n    \t\n  -text string\n    \t\n  -thread string\n    \t\nusage: frontdesk-service slack-post --channel <channel or user id> (--text \"<text>\" | --file <image or PDF> [--text \"<comment>\"]) [--thread <ts> [--broadcast, not with --file]]\n"},
		{name: "slack-delete", err: "usage: frontdesk-service slack-delete --channel <channel id> --ts <message ts>\n"},
	} {
		var out, diagnostics bytes.Buffer
		if code := commands[fixture.name](fixture.args, commandOutput(&out, &diagnostics)); code != 1 || out.Len() != 0 || diagnostics.String() != fixture.err {
			t.Errorf("%s %q: exit %d, stdout %q, stderr %q; want %q", fixture.name, fixture.args, code, &out, &diagnostics, fixture.err)
		}
	}
}

func interceptSlackWiring(t *testing.T, bot, read http.HandlerFunc) {
	t.Helper()
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	http.DefaultTransport = slackTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		var handler http.HandlerFunc
		switch r.URL.Host {
		case "factory.services.example.com":
			handler = bot
		case "slack-read.services.example.com":
			handler = read
		}
		path, ok := strings.CutPrefix(r.URL.Path, "/api/")
		if handler == nil || r.URL.Scheme != "https" || r.URL.User != nil || !ok {
			t.Errorf("unexpected Slack request: %s %s", r.Method, r.URL)
			return nil, fmt.Errorf("blocked request: %s %s", r.Method, r.URL)
		}
		req := r.Clone(r.Context())
		req.URL.Path = "/" + path
		w := httptest.NewRecorder()
		handler(w, req)
		return w.Result(), nil
	})
}

func TestSlackLogIsAdminsOnly(t *testing.T) {
	agentsCache.mu.Lock()
	oldAgents, oldFinished := agentsCache.agents, agentsCache.finished
	agentsCache.agents = []agent{{SessionID: "sess-1", Name: "report-writer"}}
	agentsCache.finished = time.Now()
	agentsCache.mu.Unlock()
	t.Cleanup(func() {
		agentsCache.mu.Lock()
		agentsCache.agents, agentsCache.finished = oldAgents, oldFinished
		agentsCache.mu.Unlock()
	})
	e := deskFixture(t)
	e.cfg.slackDir = t.TempDir()
	writeLines(t, filepath.Join(e.cfg.slackDir, "inbox.jsonl"),
		`{"at":"2026-11-10T10:00:00+05:30","kind":"slack","channel":"c-acme","channel_id":"C1","ts":"1.0","user":"Customer","user_id":"U1","text":"customer words"}`)
	h := newHandler(e.cfg)
	w := do(h, "GET", "/slack-log?as=admin&limit=100000&offset=-3", bearer, "")
	var got slack.SlackLog
	const logBody = `{"items":[{"dir":"received","at":"2026-11-10T10:00:00+05:30","channel_id":"C1","ts":"1.0","channel":"c-acme","who":"Customer","text":"customer words"}],"total":1,"channels":[{"id":"C1","name":"c-acme","count":1}]}` + "\n"
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" || w.Body.String() != logBody ||
		json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Total != 1 || got.Items[0].Text != "customer words" {
		t.Fatalf("admin: %d %s", w.Code, w.Body)
	}
	writeLines(t, filepath.Join(e.cfg.slackDir, "sent.jsonl"),
		`{"at":"2026-11-10T11:00:00+05:30","action":"post","as":"bot","channel":"C1","ts":"2.0","text":"bot words"}`,
		`{"at":"2026-11-10T12:00:00+05:30","action":"post","as":"admin","channel":"C1","ts":"3.0","text":"admin words","session":"sess-1"}`,
		`{"at":"2026-11-10T13:00:00+05:30","action":"post","as":"admin","via":"report-writer","channel":"C1","ts":"4.0","text":"agent words"}`)
	if w := do(h, "GET", "/slack-log?as=admin&by=bot", bearer, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"total":1`) || !strings.Contains(w.Body.String(), "bot words") {
		t.Fatalf("by=bot: %d %s", w.Code, w.Body)
	}
	for _, want := range []struct{ sender, who, text, session string }{
		{"admin", "Admin", "admin words", "report-writer"},
		{"agent", "Admin via report-writer", "agent words", ""},
	} {
		w := do(h, "GET", "/slack-log?as=admin&by="+want.sender, bearer, "")
		var page slack.SlackLog
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Total != 1 || len(page.Items) != 1 {
			t.Fatalf("by=%s: %d %s", want.sender, w.Code, w.Body)
		}
		if item := page.Items[0]; item.Who != want.who || item.Text != want.text || item.Session != want.session {
			t.Errorf("by=%s: got %+v; want %+v", want.sender, item, want)
		}
	}
	for _, as := range []string{"", "?as=teammate@staff.example.com", "?as=factory-test", "?as=local-codex", "?as=admin&as=x"} {
		if w := do(h, "GET", "/slack-log"+as, bearer, ""); w.Code != 403 || w.Header().Get("Content-Type") != "application/json" ||
			w.Body.String() != "{\"error\":\"the Slack page is Admin's only\"}\n" {
			t.Errorf("%q: %d %s", as, w.Code, w.Body)
		}
	}
}

func TestAdminSlackRefusesWritesWithoutKey(t *testing.T) {
	w := httptest.NewRecorder()
	adminHandler("", nil, nil, nil, nil, nil).ServeHTTP(w, httptest.NewRequest("GET", "/slack/chat.postMessage", nil))
	if w.Code != http.StatusForbidden || w.Header().Get("Content-Type") != "application/json" || w.Body.String() != "{\"error\":\"chat.postMessage: Slack method is not allowed for reads\"}\n" {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}

func TestSlackRegisteredDeskLogBytes(t *testing.T) {
	_, cfg := fixture(t)
	cfg.slackDir = t.TempDir()
	writeLines(t, filepath.Join(cfg.slackDir, "sent.jsonl"),
		`{"at":"2026-11-10T12:00:00+05:30","action":"post","as":"admin","channel":"C1","ts":"3.0","text":"two & <go>","session":"sess-slack-fixture"}`)
	agentsCache.mu.Lock()
	oldAgents, oldFinished := agentsCache.agents, agentsCache.finished
	agentsCache.agents, agentsCache.finished = []agent{{SessionID: "sess-slack-fixture", Name: "report-writer"}}, time.Now()
	agentsCache.mu.Unlock()
	t.Cleanup(func() {
		agentsCache.mu.Lock()
		agentsCache.agents, agentsCache.finished = oldAgents, oldFinished
		agentsCache.mu.Unlock()
	})
	handler := newHandler(cfg)
	const path = "/slack-log?by=admin"
	const body = `{"items":[{"dir":"sent","at":"2026-11-10T12:00:00+05:30","channel_id":"C1","ts":"3.0","channel":"C1","sender":"admin","who":"Admin","session":"report-writer","text":"two & <go>"}],"total":1,"channels":[{"id":"C1","name":"C1","count":1}]}` + "\n"
	if response := do(handler, "GET", path+"&as=admin", bearer, ""); response.Code != 200 ||
		response.Header().Get("Content-Type") != "application/json" || response.Body.String() != body {
		t.Fatalf("desk log: %d %s %s", response.Code, response.Header(), response.Body)
	}
	if response := do(handler, "GET", path+"&as=teammate@staff.example.com", bearer, ""); response.Code != 403 ||
		response.Header().Get("Content-Type") != "application/json" || response.Body.String() != "{\"error\":\"the Slack page is Admin's only\"}\n" {
		t.Fatalf("desk denial: %d %s %s", response.Code, response.Header(), response.Body)
	}
}

func TestSideChatBlockedHosts(t *testing.T) {
	home := t.TempDir()
	if _, err := sideChatCommand(home, nil); err != nil {
		t.Fatal(err)
	}
	hosts, err := os.ReadFile(filepath.Join(home, ".local", "state", "front-desk", "side-chat-hosts"))
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"factory.services.example.com", "admin-direct-slack.services.example.com", "slack-read.services.example.com"} {
		for _, address := range []string{"127.0.0.1", "::1"} {
			if !strings.Contains(string(hosts), address+" "+host+"\n") {
				t.Errorf("hosts lacks %s %s", address, host)
			}
		}
	}
	if !strings.Contains(sideChatRole("teammate@staff.example.com"), "frontdesk-service slack <method>") {
		t.Error("role lacks the Slack read command")
	}
}

func TestSlackReadCommandThroughAdmin(t *testing.T) {
	var hits atomic.Int32
	interceptSlackWiring(t, nil, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != "GET" || r.URL.RequestURI() != "/conversations.history?channel=C1" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		_, _ = io.WriteString(w, `{"ok":true,"messages":[]}`)
	})
	// The CLI reaches the same handler through a Unix socket, without a service key.
	home := t.TempDir()
	socket := filepath.Join(home, ".local", "state", "front-desk", "admin.sock")
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	admin := httptest.NewUnstartedServer(adminHandler("", nil, nil, nil, nil, nil))
	admin.Listener.Close()
	admin.Listener = listener
	admin.Start()
	defer admin.Close()
	var out, diagnostics bytes.Buffer
	run := builtinPlugins(DefaultPlugins(), home, tasksDB(home)).commands()["slack"]
	if code := run([]string{"conversations.history", "channel=C1"}, commandOutput(&out, &diagnostics)); code != 0 ||
		out.String() != "{\"messages\":[],\"ok\":true}\n" || diagnostics.Len() != 0 || hits.Load() != 1 {
		t.Fatalf("exit %d, stdout %q, stderr %q, hits %d", code, &out, &diagnostics, hits.Load())
	}
}

func TestSlackReadCommandUsesHomeSocket(t *testing.T) {
	home := t.TempDir()
	socket := filepath.Join(home, ".local", "state", "front-desk", "admin.sock")
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", socket)
	if err == nil {
		_ = conn.Close()
		t.Fatal("the fixture socket should not exist")
	}
	want := fmt.Sprintf("Get \"http://admin/slack/auth.test?\": %s\n", err)
	var out, diagnostics bytes.Buffer
	run := builtinPlugins(DefaultPlugins(), home, tasksDB(home)).commands()["slack"]
	if code := run([]string{"auth.test"}, commandOutput(&out, &diagnostics)); code != 1 || out.Len() != 0 || diagnostics.String() != want {
		t.Fatalf("exit %d, stdout %q, stderr %q; want %q", code, &out, &diagnostics, want)
	}
}

func TestSlackCommandOutputFailure(t *testing.T) {
	_, runtime := slack.Plugin(slackConfig, pluginHost{})
	var diagnostics bytes.Buffer
	read := func(path string, _ time.Duration, out io.Writer) error {
		if path != "slack/auth.test?" {
			t.Fatalf("unexpected read path %q", path)
		}
		_, err := io.Copy(out, strings.NewReader(`{"ok":true}`+"\n"))
		return err
	}
	code := runtime.Command("slack", []string{"auth.test"}, commandOutput(failingCommandStdout(nil), &diagnostics), read)
	if code != 1 || diagnostics.String() != "fixture output failure\n" {
		t.Fatalf("exit %d, stderr %q; want exit 1 and %q", code, &diagnostics, "fixture output failure\n")
	}
}

// Every factory-bot post reads like a person: short paragraphs and no bold labels, but incident posts keep their links.
func TestSlackPostTextPolicyThroughWiring(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	interceptSlackWiring(t, nil, nil)
	wall := "The sample printer ran out of blue ink. The comet was blank. We loaded a spare cartridge. The proof is ready."
	labelled := "**Restoring the postcard layout**\n**Why:** The comet is missing.\n**Next:** I'll print a sample."
	for _, c := range []struct {
		args    []string
		refusal string
	}{
		{[]string{"--text", wall}, "a paragraph of 4 sentences"},
		{[]string{"--file", "x.png", "--text", wall}, "a paragraph of 4 sentences"},
		{[]string{"--text", labelled}, "bold label or headline"},
	} {
		if err := runSlackPost(append([]string{"--channel", "C1234567"}, c.args...), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), c.refusal) {
			t.Errorf("slack-post %q: got %v, want a refusal naming %q", c.args, err, c.refusal)
		}
	}
	// Fictional rollback and incident notices keep their evidence links.
	for _, text := range []string{
		"We're restoring the earlier postcard layout. The <https://example.com/proof|sample proof> shows that the new layout cropped the comet.\n\n" +
			"The border in <https://example.com/changes/7|change 7> moved the illustration off the page. Three sample cards are affected.\n\n" +
			"The other designs are unchanged. We'll post a <https://example.com/checklist|proofing checklist> before printing the next batch.",
		"<!channel> :red_circle: The Star Atlas practice printer is producing blank maps.\n\n" +
			"The line maps are blank. Color maps still print.\n\n" +
			"The line-map tray appears empty. We'll load a new pack and print one proof. See <https://example.com/drills/7|drill 7> for updates.",
	} {
		if err := sharedtext.AdminShape(text); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestSlackFeedSwitchThroughWiring(t *testing.T) {
	home := t.TempDir()
	switchPath := filepath.Join(home, "factory-switch.json")
	cursor := filepath.Join(home, ".local", "state", "slack", "cursor")
	writeLines(t, cursor, "500.000000")
	writeLines(t, switchPath, `{"state":"off"}`)
	var hits atomic.Int32
	fixture := func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}
	interceptSlackWiring(t, fixture, fixture)
	_, feed := slackFeedPlugin(home, switchPath, nil)
	feed.Tick(context.Background())
	if raw, _ := os.ReadFile(cursor); string(raw) != "500.000000\n" || hits.Load() != 0 {
		t.Fatalf("off: cursor %q, %d requests", raw, hits.Load())
	}
	writeLines(t, switchPath, `{"state":"on"}`)
	feed.Tick(context.Background())
	if raw, _ := os.ReadFile(cursor); string(raw) == "500.000000\n" || hits.Load() == 0 {
		t.Fatalf("on: cursor %q, %d requests", raw, hits.Load())
	}
}

func TestSlackFeedFailureThroughWiring(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".local", "state", "slack")
	cursor := filepath.Join(dir, "cursor")
	lastOK := filepath.Join(dir, "last-ok")
	writeLines(t, cursor, "500.000000")
	writeLines(t, lastOK, "")
	_ = homeStore(t, home)
	interceptSlackWiring(t, nil, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"ok":false,"error":"fixture_failure"}`)
	})
	_, feed := slackFeedPlugin(home, filepath.Join(home, "factory-switch.json"), nil)
	ctx := context.Background()
	openFeedAlerts := func() []Alert {
		all, err := latestAlerts(ctx, tasksDB(home))
		if err != nil {
			t.Fatal(err)
		}
		return openAlerts(all)
	}
	feed.Tick(ctx)
	if raw, _ := os.ReadFile(cursor); string(raw) != "500.000000\n" {
		t.Fatalf("failed look advanced cursor: %q", raw)
	}
	if _, err := os.Stat(lastOK); !os.IsNotExist(err) {
		t.Fatalf("failed look left last-ok: %v", err)
	}
	if open := openFeedAlerts(); len(open) != 0 {
		t.Fatalf("one failed look raised %+v", open)
	}
	for range 4 {
		feed.Tick(ctx)
	}
	open := openFeedAlerts()
	if len(open) != 1 || open[0].Key != "slack-feed:look" {
		t.Fatalf("open alerts = %+v; want one slack-feed:look alert after five failed looks", open)
	}
	alert := open[0]
	if alert.Title != "Slack feed failing" || alert.Source != "Slack feed" ||
		alert.Check != filepath.Join(home, ".local/bin/frontdesk-service")+" alert-check 'fresh' '"+lastOK+"' '300'" ||
		alert.Cause != "search.messages: fixture_failure. The next look, a minute later, starts from the same cursor, so no message is lost." ||
		alert.URL != frontDeskPage || len(alert.Links) != 1 || alert.Links[0].Label != "Front desk" || alert.Links[0].URL != frontDeskPage {
		t.Fatalf("alert = %+v", alert)
	}
}

// slack-post reads the mark through the real read-only home store, before sending the same link each time.
func TestPreviewMarksReadTheStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if (pluginHost{home: home}).ArtifactsHavePreviews(context.Background(), []string{"0123456789abcdef01234567"}) {
		t.Fatal("a reader without a store")
	}
	st := homeStore(t, home)
	st.blobs = dirBlobs(t.TempDir())
	ctx := context.Background()
	st.update(ctx, "one", func(task *Task) { task.Title = "Example report" }, nil, "")
	if err := st.setAsker(ctx, "one", primaryAdminLogin); err != nil {
		t.Fatal(err)
	}
	id, err := st.addImage(ctx, "one", "Report", "", "fyi", "text/html", time.Now(), strings.NewReader("<p>example</p>"))
	if err != nil {
		t.Fatal(err)
	}
	var bodies []string
	interceptSlackWiring(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/conversations.info":
			_, _ = io.WriteString(w, `{"ok":true,"channel":{"is_shared":false,"is_ext_shared":false,"is_pending_ext_shared":false}}`)
		case "/chat.postMessage":
			raw, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(raw))
			_, _ = io.WriteString(w, `{"ok":true,"channel":"C1234567","ts":"1.2"}`)
		case "/chat.getPermalink":
			_, _ = io.WriteString(w, `{"ok":true,"permalink":"https://example.test/p12"}`)
		default:
			t.Errorf("unexpected post request: %s %s", r.Method, r.URL)
		}
	}, nil)
	factory := frontDeskPage + "/artifacts?a=" + id
	staging := "https://dashboard-staging.example.com/factory/artifacts?a=" + id
	malformed := staging + "&tab=all"
	outside := "https://example.com/factory/artifacts?a=" + id
	var want []string
	for _, marked := range []bool{false, true, false} {
		if marked {
			if _, err := st.setLinkPreview(ctx, id, "Calmer settings"); err != nil {
				t.Fatal(err)
			}
		} else if err := st.clearLinkPreview(ctx, id); err != nil {
			t.Fatal(err)
		}
		for _, example := range []struct {
			text   string
			unfurl bool
		}{
			{"See " + factory, marked},
			{"See <" + factory + "|report>", marked},
			{"See " + staging, false},
			{"See " + factory + " and <" + staging + "|staging copy>", false},
			{"See " + malformed, false},
			{"See " + factory + " and " + outside, false},
		} {
			if err := runSlackPost([]string{"--channel", "C1234567", "--text", example.text}, io.Discard, io.Discard); err != nil {
				t.Fatal(err)
			}
			text, err := json.Marshal(example.text)
			if err != nil {
				t.Fatal(err)
			}
			want = append(want, fmt.Sprintf(`{"channel":"C1234567","text":%s,"unfurl_links":%t,"unfurl_media":%t}`, text, example.unfurl, example.unfurl))
		}
	}
	if len(bodies) != len(want) {
		t.Fatalf("posts: %v", bodies)
	}
	for index, expected := range want {
		if body := bodies[index]; body != expected {
			t.Errorf("post %d: got %s; want %s", index, body, expected)
		}
	}
}

func TestSlackSendsAreRecordedThroughWiring(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "sess-1")
	const channel = "C1234567"
	const permalink = "https://your-org.slack.com/archives/C1234567/p12"
	interceptSlackWiring(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/conversations.info":
			if r.URL.Query().Get("channel") == "C7654321" {
				_, _ = io.WriteString(w, `{"ok":true,"channel":{"is_shared":true,"is_ext_shared":false,"is_pending_ext_shared":false}}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"channel":{"is_shared":false,"is_ext_shared":false,"is_pending_ext_shared":false}}`)
		case "/chat.postMessage":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode sent post: %v", err)
			}
			if body["channel"] == "C9876543" {
				_, _ = io.WriteString(w, `{"ok":false,"error":"not_in_channel"}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"channel":"C1234567","ts":"1.2"}`)
		case "/chat.getPermalink":
			_, _ = fmt.Fprintf(w, `{"ok":true,"permalink":%q}`, permalink)
		case "/chat.delete":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != http.MethodPost || body["channel"] != channel {
				t.Errorf("delete request: %s %v (%v)", r.Method, body, err)
			}
			switch body["ts"] {
			case "1.2":
				_, _ = io.WriteString(w, `{"ok":true}`)
			case "9.9":
				_, _ = io.WriteString(w, `{"ok":false,"error":"cant_delete_message"}`)
			default:
				t.Errorf("unexpected delete timestamp: %q", body["ts"])
			}
		default:
			t.Errorf("unexpected send request: %s %s", r.Method, r.URL)
		}
	}, nil)

	link, err := botPost(context.Background(), channel, "hello", "1.1", false)
	if err != nil || link != permalink {
		t.Fatalf("bot post: %q, %v", link, err)
	}
	var out bytes.Buffer
	if err := runSlackDelete([]string{"--channel", channel, "--ts", "1.2"}, &out, io.Discard); err != nil || out.String() != "deleted\n" {
		t.Errorf("delete with valid timestamp: %q, %v", out.String(), err)
	}
	if err := runSlackDelete([]string{"--channel", channel, "--ts", "9.9"}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "cant_delete_message") {
		t.Errorf("delete refusal: %v", err)
	}
	for _, ts := range []string{"invalid", ""} {
		if err := runSlackDelete([]string{"--channel", channel, "--ts", ts}, io.Discard, io.Discard); err == nil {
			t.Errorf("deleted with invalid timestamp %q", ts)
		}
	}
	if err := runSlackDelete([]string{"--channel", "#design-review", "--ts", "1.2"}, io.Discard, io.Discard); err == nil {
		t.Error("deleted with a channel name instead of an ID")
	}
	if _, err := botPost(context.Background(), "C9876543", "hello", "", false); err == nil || !strings.Contains(err.Error(), "not_in_channel") {
		t.Errorf("Slack post refusal: %v", err)
	}
	_, err = botPost(context.Background(), "C7654321", "hello", "", false)
	const sharedRefusal = "the factory bot does not post in shared channels"
	if err == nil || err.Error() != "# (C7654321) is shared or its sharing is unknown: "+sharedRefusal {
		t.Errorf("shared channel refusal: %v", err)
	}
	path := filepath.Join(home, ".local", "state", "slack", "sent.jsonl")
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("read sent records: %v", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	for _, want := range []slack.Sent{
		{Action: "post", As: "bot", Channel: channel, TS: "1.2", Thread: "1.1", Text: "hello", Link: permalink, Session: "sess-1"},
		{Action: "delete", As: "bot", Channel: channel, TS: "1.2", Session: "sess-1"},
	} {
		var got slack.Sent
		if err := decoder.Decode(&got); err != nil {
			t.Fatalf("read %s record: %v", want.Action, err)
		}
		if _, err := time.Parse(time.RFC3339Nano, got.At); err != nil {
			t.Errorf("%s record time: %v", want.Action, err)
		}
		want.At = got.At
		if got != want {
			t.Errorf("sent record: got %+v; want %+v", got, want)
		}
	}
	if err := decoder.Decode(new(slack.Sent)); err != io.EOF {
		t.Fatalf("refused sends must not be recorded: wanted EOF, got %v", err)
	}
}

func TestSlackThreadTimestampThroughWiring(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const thread = "946684800.000003"
	var posts []map[string]any
	interceptSlackWiring(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/conversations.info":
			_, _ = io.WriteString(w, `{"ok":true,"channel":{"is_shared":false,"is_ext_shared":false,"is_pending_ext_shared":false}}`)
		case "/chat.postMessage":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode post: %v", err)
			}
			posts = append(posts, body)
			_, _ = io.WriteString(w, `{"ok":true,"channel":"C1234567","ts":"1.2"}`)
		case "/chat.getPermalink":
			_, _ = io.WriteString(w, `{"ok":true,"permalink":"https://example.test/p12"}`)
		default:
			t.Errorf("unexpected post request: %s %s", r.Method, r.URL)
		}
	}, nil)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	run := builtinPlugins(DefaultPlugins(), home, tasksDB(home)).commands()["slack-post"]
	for _, broadcast := range []bool{true, false} {
		args := []string{"--channel", "C1234567", "--text", "hello", "--thread", thread}
		if broadcast {
			args = append(args, "--broadcast")
		}
		var out, diagnostics bytes.Buffer
		if code := run(args, commandOutput(&out, &diagnostics)); code != 0 || out.String() != "https://example.test/p12\n" || diagnostics.Len() != 0 {
			t.Errorf("broadcast %t: exit %d, stdout %q, stderr %q", broadcast, code, &out, &diagnostics)
		}
	}
	if err := runSlackPost([]string{"--channel", "C1234567", "--text", "hello", "--thread", "invalid"}, io.Discard, io.Discard); err == nil {
		t.Error("posted with an invalid thread timestamp")
	}
	if len(posts) != 2 || posts[0]["thread_ts"] != thread || posts[1]["thread_ts"] != thread || posts[0]["reply_broadcast"] != true {
		t.Fatalf("wanted one broadcast and one ordinary reply to %s, got %v", thread, posts)
	}
	if _, exists := posts[1]["reply_broadcast"]; exists {
		t.Errorf("ordinary reply includes reply_broadcast: %v", posts[1])
	}
}

func TestSlackFeedMessagesThroughWiring(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".local", "state", "slack")
	writeLines(t, filepath.Join(dir, "cursor"), "1000.000000")
	writeLines(t, filepath.Join(dir, "sent.jsonl"), `{"action":"post","as":"bot","channel":"D1234567","ts":"501.0","session":"abcdef01-session"}`)
	writeLines(t, filepath.Join(home, ".claude", "jobs", "abcdef01", "state.json"), `{"name":"report-writer"}`)
	interceptSlackWiring(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users.conversations":
			if r.URL.Query().Get("types") == "im,mpim" {
				_, _ = io.WriteString(w, `{"ok":true,"channels":[{"id":"D1234567"}]}`)
			} else {
				_, _ = io.WriteString(w, `{"ok":true,"channels":[]}`)
			}
		case "/conversations.history":
			_, _ = io.WriteString(w, `{"ok":true,"messages":[
				{"ts":"501.0","user":"UFIXTUREBOT","text":"bot's own question"},
				{"ts":"504.0","user":"UOTHER","bot_id":"BFIXTUREBOT","text":"also the bot's own message"},
				{"ts":"502.0","user":"UUNKNOWN","bot_id":"BFIXTUREBOT","text":"also the factory bot"},
				{"ts":"503.0","user":"UOTHER","text":"my answer","thread_ts":"501.0"}]}`)
		default:
			t.Errorf("unexpected bot feed request: %s %s", r.Method, r.URL)
		}
	}, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search.messages":
			_, _ = io.WriteString(w, `{"ok":true,"messages":{"matches":[
				{"ts":"500.4","user":"UFIXTUREADMIN","text":"reader's own message","channel":{"id":"CFIXTUREART","name":"design-review"}},
				{"ts":"500.3","user":"UOTHER","text":"<@UFIXTUREADMIN> please read","channel":{"id":"COTHER","name":"general"}},
				{"ts":"500.2","user":"UOTHER","text":"an issue update","channel":{"id":"CFIXTUREISSUES","name":"issues"}},
				{"ts":"500.1","user":"UOTHER","text":"a cloud update","channel":{"id":"CFIXTUREART","name":"design-review"}}]}}`)
		case "/users.info":
			_, _ = io.WriteString(w, `{"ok":true,"user":{"real_name":"A Teammate"}}`)
		default:
			t.Errorf("unexpected reader feed request: %s %s", r.Method, r.URL)
		}
	})
	var heard []slackLine
	_, feed := slackFeedPlugin(home, filepath.Join(home, "factory-switch.json"), func(_ context.Context, lines []slackLine) error {
		heard = append(heard, lines...)
		return nil
	})
	feed.Tick(context.Background())
	var timestamps []string
	for _, line := range heard {
		timestamps = append(timestamps, line.TS)
		if !strings.HasSuffix(line.At, "+05:30") {
			t.Errorf("feed timestamp is not in IST: %q", line.At)
		}
	}
	if want := []string{"500.1", "500.2", "500.3", "503.0"}; !reflect.DeepEqual(timestamps, want) {
		t.Fatalf("heard timestamps %v, want %v", timestamps, want)
	}
	if !heard[2].Aimed {
		t.Errorf("reader mention was not aimed: %+v", heard[2])
	}
	if dm := heard[3]; !dm.Bot || dm.AskedBy != "report-writer" || dm.Link != "https://your-org.slack.com/archives/D1234567/p5030?thread_ts=501.0&cid=D1234567" {
		t.Errorf("bot DM reply: %+v", dm)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "inbox.jsonl"))
	if err != nil || !strings.Contains(string(raw), `"asked_by":"report-writer"`) {
		t.Fatalf("inbox: %q, %v", raw, err)
	}
}

func TestSlackRegisteredFeedWaitsForBothConsumers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		home := t.TempDir()
		dir := filepath.Join(home, ".local", "state", "slack")
		cursor, inbox := filepath.Join(dir, "cursor"), filepath.Join(dir, "inbox.jsonl")
		const startCursor = "946684800.000000\n"
		writeLines(t, cursor, strings.TrimSuffix(startCursor, "\n"))
		readFile := func(path string) string {
			t.Helper()
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Error(err)
			}
			return string(raw)
		}
		var requests []string
		interceptSlackWiring(t, func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, "bot:"+r.URL.Path+":"+r.URL.Query().Get("types"))
			_, _ = io.WriteString(w, `{"ok":true,"channels":[]}`)
		}, func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, "read:"+r.URL.Path)
			_, _ = io.WriteString(w, `{"ok":true,"messages":{"matches":[{"ts":"946684850.1","text":"two & <go>","username":"fixture","channel":{"id":"CFIXTUREART","name":"design-review"}}]}}`)
		})
		lineAt := func() string {
			return `{"at":"` + time.Now().In(time.FixedZone("fixture", 19800)).Format(time.RFC3339) +
				`","kind":"slack","channel":"design-review","channel_id":"CFIXTUREART","ts":"946684850.1","user":"fixture","user_id":"","aimed":false,"text":"two \u0026 \u003cgo\u003e","link":""}`
		}
		var order []string
		var tick int
		consumer := func(name string, failAt int) func(context.Context, []slackLine) error {
			return func(_ context.Context, lines []slackLine) error {
				order = append(order, name)
				batch, err := json.Marshal(lines)
				if err != nil || string(batch) != "["+lineAt()+"]" {
					t.Errorf("%s batch = %s (%v)", name, batch, err)
				}
				if _, err := os.Stat(inbox); !os.IsNotExist(err) || readFile(cursor) != startCursor {
					t.Errorf("%s saw an early checkpoint: inbox stat %v", name, err)
				}
				if tick == failAt {
					return errors.New(name + " refused fixture batch")
				}
				return nil
			}
		}
		registry, _ := slackFeedPlugin(home, filepath.Join(home, "factory-switch.json"), slackBatch(consumer("reply", 1), consumer("core", 2)))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			registry.loops()[0](ctx)
		}()
		synctest.Wait()
		if len(order) != 0 || len(requests) != 0 {
			t.Fatal("feed looked immediately on start")
		}
		for tick = 1; tick <= 3; tick++ {
			time.Sleep(time.Minute)
			synctest.Wait()
			wantOrder := []string{"reply", "core"}
			wantRequests := []string{"read:/search.messages", "bot:/users.conversations:public_channel,private_channel", "bot:/users.conversations:im,mpim"}
			if !reflect.DeepEqual(order, wantOrder) || !reflect.DeepEqual(requests, wantRequests) {
				t.Fatalf("tick %d: consumers %v, requests %v", tick, order, requests)
			}
			order, requests = nil, nil
			if tick < 3 {
				if _, err := os.Stat(inbox); !os.IsNotExist(err) || readFile(cursor) != startCursor {
					t.Fatalf("tick %d: checkpoint after a rejected batch, inbox stat %v", tick, err)
				}
			} else if got, want := readFile(inbox), lineAt()+"\n"; got != want || readFile(cursor) != "946684980.000000" {
				t.Fatalf("checkpoint: inbox %q, want %q; cursor %q", got, want, readFile(cursor))
			}
		}
		cancel()
		<-done
	})
}

// failingCommandStdout is a stdout whose every write fails, as an unwritable stdout does.
type failingCommandStdout []byte

func (failingCommandStdout) Write([]byte) (int, error) {
	return 0, errors.New("fixture output failure")
}
