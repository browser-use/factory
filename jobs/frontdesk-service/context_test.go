package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain keeps every test away from OpenAI: ask and the flips find nothing related unless a test says otherwise.
func TestMain(m *testing.M) {
	if pluginLaunchArgs() && os.Args[1] == pluginWorkerCommand {
		MainComposition(OpenComposition())
		os.Exit(0)
	}
	relatedContext = func([]Registration, string, string, string) string { return contextNothing }
	githubOrg = "your-org"
	cloudRepo, factoryRepo = "your-org/cloud", "your-org/software-factory"
	infraRepo, observabilityRepo = "your-org/infra", "your-org/observability"
	issueStartRepos = []string{cloudRepo, infraRepo, observabilityRepo}
	factoryRepos = map[string]bool{factoryRepo: true, observabilityRepo: true}
	productRepos = map[string]bool{infraRepo: true, "your-org/app": true}
	githubSides.CloudRepo, githubSides.FactoryRepos, githubSides.ProductRepos = cloudRepo, factoryRepos, productRepos
	os.Exit(m.Run())
}

// A fictional Slack request about star-shaped labels for an imaginary sticker album.
const teammateLine = `{"at":"2000-01-28T02:10:03+05:30","kind":"slack","channel":"design-review","channel_id":"CFIXTUREART","ts":"949005603.000101","user":"Alice Example","user_id":"UFIXTUREALICE","aimed":true,"text":"<@UFIXTUREADMIN> please keep the glow-in-the-dark stickers readable when we enable Star Labels","link":"https://chat.example.com/archives/CFIXTUREART/p949005603000101"}`

// contextStream is the route's answer as a stream: a done part, then the completed response unless it fails first.
func contextStream(answer string, completes bool) string {
	done, _ := json.Marshal(map[string]any{"type": "response.output_text.done", "text": answer})
	completed, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"output": []any{
		map[string]any{"type": "reasoning", "content": []any{}},
		map[string]any{"type": "message", "content": []any{map[string]string{"type": "output_text", "text": answer}}},
	}}})
	s := "event: response.created\ndata: {\"type\":\"response.created\"}\n\nevent: response.output_text.done\ndata: " + string(done) + "\n\n"
	if !completes {
		return s + "event: response.failed\ndata: {\"type\":\"response.failed\"}\n\n"
	}
	return s + "event: response.completed\ndata:" + string(completed) + "\n\n"
}

type contextFakes struct {
	src   contextSource
	input string // what the model was given
	body  map[string]any
}

// contextFixture is a home with Alice's message, an old and an unrelated Slack line, an open issue, the open Star Labels card and a
// delegation, and fakes for Infisical and OpenAI; answer is what the fake model replies.
func contextFixture(t *testing.T, answer string, status int) *contextFakes {
	t.Helper()
	home := t.TempDir()
	slack := filepath.Join(home, ".local", "state", "slack")
	os.MkdirAll(slack, 0o700)
	lines := []string{
		teammateLine,
		`{"at":"2000-01-03T10:00:00+05:30","kind":"slack","ts":"946874800.000103","channel":"design-review","user":"Old","aimed":true,"text":"three weeks old: star labels looked fine","link":"https://x/old"}`,
		`{"at":"2000-01-27T10:00:00+05:30","kind":"slack","ts":"948947400.000104","channel":"random","user":"Someone","aimed":"false","text":"lunch is at noon","link":"https://x/lunch"}`,
		`{"at":"2000-01-27T11:00:00+05:30","kind":"slack","ts":"948951000.000105","channel":"sticker-club","user":"Customer","aimed":"false","text":"are star labels on the sticker sheet?","link":"https://example.com/stickers"}`,
		`{"at":"2000-01-27T12:00:00+05:30","kind":"slack","ts":"948954600.000106","channel":"eng","user":"Dev","aimed":"false","text":"check the star labels tonight","link":"https://example.com/labels"}`,
		`{"at":"2000-01-27T12:30:00+05:30","kind":"slack","ts":"948956400.000107","channel":"eng","user":"Dev","aimed":"false","text":"the starfish mural is green","link":"https://example.com/labelspeline"}`,
		`{"at":"2000-01-28T09:00:00+05:30","kind":"slack","ts":"947000000.000108","channel":"design-review","user":"Late","aimed":true,"text":"read late by a paused feed","link":"https://x/late"}`,
		`{"at":"2000-01-28T08:00:00Z","kind":"tick","text":"Hourly check"}`,
	}
	os.WriteFile(filepath.Join(slack, "inbox.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	t.Setenv("FRONTDESK_ISSUES_ENABLED", "1")
	st, err := openHomeStore(DefaultPlugins(), context.Background(), home)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.writer.ExecContext(t.Context(), `INSERT INTO issue (id, title, summary, severity, created_by, created_at) VALUES
		(42, 'Alice: check glow-in-the-dark stickers with Star Labels', 'preview a sample sheet', 'high', 'fixture', '2000-01-28T00:00:00Z'),
		(100, 'an old issue', '', 'low', 'fixture', '1999-12-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	st.close()

	// the admin socket, with the open Star Labels card
	dir, _ := os.MkdirTemp("", "ctx")
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	cards := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"ts":"949042800.000102","task":"star-labels","kind":"ask","title":"Enable star labels on sticker sheets?","at":"2000-01-28T07:00:00Z"}]`))
	})}
	go cards.Serve(ln)
	t.Cleanup(func() { cards.Close() })

	f := &contextFakes{}
	openai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&f.body)
		if in, ok := f.body["input"].([]any); ok && len(in) == 1 {
			f.input, _ = in[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
		}
		if status != 200 {
			http.Error(w, "down", status)
			return
		}
		w.Write([]byte(contextStream(answer, true)))
	}))
	t.Cleanup(openai.Close)
	now, _ := time.Parse(time.RFC3339, "2000-01-28T13:50:00+05:30")
	f.src = contextSource{home: home, socket: sock, llm: openai.URL,
		timeout: 5 * time.Second, now: func() time.Time { return now }, client: &http.Client{}}
	return f
}

// Before answering about Star Labels, the model reads Alice's message, the issue filed from it, the card and the delegation, and
// nothing older than 14 days or unrelated; its answer is what the card shows.
func TestContextFindsAlicesMessageForStarLabels(t *testing.T) {
	answer := "Alice asked Admin to check that glow-in-the-dark stickers stay readable https://chat.example.com/archives/CFIXTUREART/p949005603000101"
	f := contextFixture(t, answer, 200)
	got := f.src.related("star-labels: Enable star labels on sticker sheets?", "star-labels")
	if got != answer {
		t.Fatalf("related = %q", got)
	}
	for _, want := range []string{"Topic: star-labels: Enable star labels", "(task star-labels)", "keep the glow-in-the-dark stickers readable",
		"https://chat.example.com/archives/CFIXTUREART/p949005603000101", "issue m:42", "https://factory.example.com/factory?card=949042800.000102",
		"are star labels on the sticker sheet?"} {
		if !strings.Contains(f.input, want) {
			t.Errorf("the model was not given %q:\n%s", want, f.input)
		}
	}
	for _, not := range []string{"three weeks old", "lunch is at noon", "an old issue", "Hourly check", "read late by a paused feed", "a cancelled ask", "delegation to  (", "starfish mural is green"} {
		if strings.Contains(f.input, not) {
			t.Errorf("the model was given %q", not)
		}
	}
	if f.body["model"] != "gpt-6.1-terra" || f.body["tools"] != nil || f.body["stream"] != true || f.body["reasoning"].(map[string]any)["effort"] != "medium" {
		t.Errorf("request %v", f.body)
	}
	var out bytes.Buffer
	relatedContext = func(_ []Registration, _, topic, task string) string { return f.src.related(topic, task) }
	defer func() { relatedContext = func([]Registration, string, string, string) string { return contextNothing } }()
	if err := runContextCommand(DefaultPlugins(), f.src.home, []string{"star-labels", "--task", "star-labels"}, &out); err != nil || strings.TrimSpace(out.String()) != answer {
		t.Fatalf("context command: %q %v", out.String(), err)
	}
}

// A model that fails, or answers late, gives "context unavailable" and never an error.
func TestContextUnavailable(t *testing.T) {
	if got := contextFixture(t, "", 500).src.related("star", ""); got != contextUnavailable {
		t.Fatalf("on a 500: %q", got)
	}
	f0 := contextFixture(t, "a partial answer", 200)
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(contextStream("a partial answer", false)))
	}))
	t.Cleanup(failing.Close)
	f0.src.llm = failing.URL
	if got := f0.src.related("star", ""); got != contextUnavailable {
		t.Fatalf("a stream that fails after a done part: %q", got)
	}
	f := contextFixture(t, "x", 200)
	f.src.timeout = time.Nanosecond
	if got := f.src.related("star", ""); got != contextUnavailable {
		t.Fatalf("past the deadline: %q", got)
	}
	f = contextFixture(t, "x", 200)
	f.src.llm = "http://127.0.0.1:1"
	if got := f.src.related("star", ""); got != contextUnavailable {
		t.Fatalf("without the route: %q", got)
	}
}

// A card shows what is related under Related; an FYI does not ask, and nothing related adds nothing.
func TestAskCardShowsRelated(t *testing.T) {
	a, s, _, out, errOut := askFixture(t)
	var asked []string
	relatedContext = func(_ []Registration, _, topic, task string) string {
		asked = append(asked, topic+" | "+task)
		if task == "t1" {
			return "Alice asked for a sample sheet https://example.com/alice"
		}
		return contextNothing
	}
	defer func() { relatedContext = func([]Registration, string, string, string) string { return contextNothing } }()
	post := func(args ...string) {
		t.Helper()
		out.Reset()
		if err := a.ask(args); err != nil {
			t.Fatalf("ask %v: %v (%s)", args, err, errOut.String())
		}
	}
	post("--why", "one-way", "--title", "Enable star labels", "--recommend", "1", "it passed every check", "--task", "t1", "t1", "New sticker sheets will use stars instead of circles. Existing sheets stay unchanged.\n\nExample PR #7.")
	post("--fyi", "--task", "t1", "t1", "Finished")
	open := openApprovals(context.Background(), s.cfg.store)
	if len(open) != 1 || !strings.Contains(open[0].Text, "\nRelated:\nAlice asked for a sample sheet https://example.com/alice") {
		t.Fatalf("card %+v", open)
	}
	if len(asked) != 1 || asked[0] != "t1: Enable star labels | t1" {
		t.Fatalf("asked %q", asked)
	}
	if got := relatedLine(DefaultPlugins(), "", "other", "t2"); got != "" {
		t.Fatalf("nothing related shows %q", got)
	}
}

// A short topic name matches whole words only, and a source that could not be read never lets "nothing related" pass as all
// clear.
func TestContextShortTopicAndUnreadSources(t *testing.T) {
	f := contextFixture(t, contextNothing, 200)
	t.Setenv("FRONTDESK_ISSUES_ENABLED", "0")
	if got := f.src.related("star", ""); got != contextNothing+" (not read: issues)" {
		t.Fatalf("with the issues unread: %q", got)
	}
	if !strings.Contains(f.input, "check the star labels tonight") || strings.Contains(f.input, "starfish mural is green") {
		t.Fatalf("topic star was given:\n%s", f.input)
	}
}

// The deadline bounds the whole lookup: a stalled admin socket does not hold a card past it.
func TestContextDeadlineBoundsTheSocket(t *testing.T) {
	f := contextFixture(t, "x", 200)
	dir, _ := os.MkdirTemp("", "ctx")
	t.Cleanup(func() { os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "s.sock"))
	if err != nil {
		t.Fatal(err)
	}
	stall := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(2 * time.Second) })}
	go stall.Serve(ln)
	t.Cleanup(func() { stall.Close() })
	f.src.socket, f.src.timeout = filepath.Join(dir, "s.sock"), 200*time.Millisecond
	start := time.Now()
	if got := f.src.related("star", ""); got != contextUnavailable || time.Since(start) > time.Second {
		t.Fatalf("%q after %s", got, time.Since(start))
	}
}
