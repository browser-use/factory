package frontdesk

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory/wire"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/slack"
)

const (
	slackFixtureBot    = "xoxb-slack-process-fixture-bot-9428"
	slackFixtureReader = "xoxp-slack-process-fixture-reader-8041"
	slackFixtureAdmin  = "xoxp-slack-process-fixture-admin-4190"
	slackFixtureUpload = "fixture-signed-upload-5923"
	slackRootMarker    = "private-integration-root-8532"
	slackQueryMarker   = "private-query-5317"
	slackStartCursor   = "500.000000\n"
	slackFixtureLink   = "https://example.test/permalink"
)

func TestSlackWorkerChild(t *testing.T) {
	if len(os.Args) != 4 || os.Args[2] != "--" {
		return
	}
	if cwd, err := os.Getwd(); err != nil || cwd != "/" || !slices.Equal(os.Environ(), []string{"LANG=C"}) {
		t.Fatal("Slack worker did not start with a fresh environment and working directory")
	}
	http.DefaultTransport = slackTestTransport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("unexpected worker network access")
	})
	profile, paths, _ := strings.Cut(os.Args[3], "|")
	for _, path := range strings.Split(paths, "|") {
		if path != "" {
			if f, err := os.Open(path); err == nil {
				_ = f.Close()
				t.Fatal("Slack worker opened a host path directly")
			}
		}
	}
	peer := serveSlackWorker(workerPipes{in: os.Stdin, out: os.Stdout}, profile)
	<-peer.Done()
	os.Exit(0)
}

func slackTestCommand(ctx context.Context, profile string) *exec.Cmd {
	return exec.CommandContext(ctx, "/proc/self/exe", "-test.run=^TestSlackWorkerChild$", "--", profile)
}

type slackLocalFixture struct {
	failReader, partialDM, transportRequest  atomic.Bool
	botPosts, primaryPosts, deletes, uploads atomic.Int32
}

func localSlack(t *testing.T, home string) *slackLocalFixture {
	t.Helper()
	fixture := new(slackLocalFixture)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+slackRootMarker+"/auth.test" {
			fixture.transportRequest.Store(r.URL.Query().Get("private") == slackQueryMarker)
			panic(http.ErrAbortHandler)
		}
		role, method, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		var auth string
		if token := slackFixtureToken(role); token != "" {
			auth = "Bearer " + token
		}
		if r.Header.Get("Authorization") != auth {
			t.Error("fake Slack received the wrong credential for its role")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body string
		switch role + ":" + method {
		case "reader:search.messages":
			if fixture.failReader.Load() {
				body = `{"ok":false,"error":"fixture_failure"}`
			} else {
				body = `{"ok":true,"messages":{"matches":[{"ts":"503.0","text":"customer words","user":"UCUSTOMER","channel":{"id":"C1234567","name":"c-fixture","is_shared":true,"is_ext_shared":true}}]}}`
			}
		case "reader:users.info":
			body = `{"ok":true,"user":{"real_name":"Fixture","team_id":"TOUTSIDE"}}`
		case "reader:auth.test":
			body = `{"ok":true,"user":"fixture-reader","text":"` + strings.Repeat("<large>&", 12<<10) + `"}`
			if r.URL.RawQuery != "" && !slices.Equal(r.URL.Query()["k"], []string{"one & two", "three"}) {
				t.Error("repeated/escaped Slack read query changed")
			}
		case "reader:team.info":
			body = `{"ok":true,"text":"` + strings.Repeat("<large>&", wire.MaxFrame/8+1) + `"}`
		case "bot:users.conversations":
			body = `{"ok":true,"channels":[]}`
			if r.URL.Query().Get("types") == "im,mpim" {
				body = `{"ok":true,"channels":[{"id":"D1234567"}]}`
			}
		case "bot:conversations.history":
			if fixture.partialDM.Load() {
				body = `{"ok":false,"error":"fixture_dm_failure"}`
			} else {
				body = `{"ok":true,"messages":[{"ts":"502.0","user":"UOTHER","text":"DM answer"}]}`
			}
		case "bot:conversations.replies":
			body = `{"ok":true,"messages":[]}`
		case "bot:conversations.info":
			body = `{"ok":true,"channel":{"name":"private","is_shared":false,"is_ext_shared":false,"is_org_shared":false,"is_pending_ext_shared":false}}`
			if r.URL.Query().Get("channel") == "C1234567" {
				body = `{"ok":true,"channel":{"name":"customer","is_shared":true,"is_ext_shared":true}}`
			}
		case "bot:chat.postMessage", "admin:chat.postMessage":
			if r.Method != http.MethodPost {
				t.Error("Slack message was not a POST")
			}
			var data map[string]any
			if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
				t.Error(err)
			}
			if role == "bot" {
				fixture.botPosts.Add(1)
				if data["channel"] != "C7654321" || data["text"] != "hello *there*." {
					t.Errorf("wrong or unsafe bot post: %v", data)
				}
			} else {
				fixture.primaryPosts.Add(1)
				if data["channel"] != "C1234567" {
					t.Error("Admin post reached the wrong channel")
				}
			}
			body = `{"ok":true,"channel":"C7654321","ts":"500.000100"}`
		case "bot:chat.getPermalink", "admin:chat.getPermalink":
			body = `{"ok":true,"permalink":"` + slackFixtureLink + `"}`
		case "bot:chat.delete":
			fixture.deletes.Add(1)
			body = `{"ok":true}`
		case "bot:files.getUploadURLExternal":
			body = fmt.Sprintf(`{"ok":true,"upload_url":"http://%s/upload/put?sig=%s","file_id":"F123"}`, r.Host, slackFixtureUpload)
		case "upload:put":
			data, err := io.ReadAll(r.Body)
			if err != nil || (string(data) != "%PDF-1.7\n" && string(data) != "\x89PNG\r\n\x1a\nfixture-image") || r.URL.Query().Get("sig") != slackFixtureUpload {
				t.Error("the bot did not upload the authorized file with the signed URL")
			}
			fixture.uploads.Add(1)
		case "bot:files.completeUploadExternal":
			if err := r.ParseForm(); err != nil || r.Form.Get("channel_id") != "C7654321" {
				t.Error("the bot did not publish the file to the checked channel")
			}
			body = `{"ok":true,"files":[{"permalink":"` + slackFixtureLink + `"}]}`
		default:
			t.Errorf("unexpected fake Slack API call: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(api.Close)
	local, err := url.Parse(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	previousTransport, previousConfig := http.DefaultTransport, slackConfig
	t.Cleanup(func() { http.DefaultTransport, slackConfig = previousTransport, previousConfig })
	transport := api.Client().Transport
	http.DefaultTransport = slackTestTransport(func(r *http.Request) (*http.Response, error) {
		request := r.Clone(r.Context())
		if request.URL.Scheme == "https" && request.URL.Host == "admin-direct-slack.services.example.com" && request.URL.User == nil {
			method, ok := strings.CutPrefix(request.URL.Path, "/api/")
			if !ok {
				return nil, errors.New("non-Slack Admin fixture request blocked")
			}
			request.URL.Scheme, request.URL.Host, request.URL.Path = local.Scheme, local.Host, "/admin/"+method
		}
		if request.URL.Scheme != "http" || request.URL.Host != local.Host || request.URL.User != nil {
			return nil, errors.New("non-local Slack API request blocked")
		}
		role, _, _ := strings.Cut(strings.TrimPrefix(request.URL.Path, "/"), "/")
		if token := slackFixtureToken(role); token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		return transport.RoundTrip(request)
	})
	slackConfig.BotAPI, slackConfig.ReadAPI = api.URL+"/bot/", api.URL+"/reader/"
	slackConfig.StateDir = func() string { return slackStateDir(home) }
	return fixture
}

func TestSlackRouteParity(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	_ = localSlack(t, home)
	process := startSlackFixtureProcess(t, home, slackFixtureDaemon)
	_, cfg := fixture(t)
	cfg.slackDir = slackStateDir(home)
	writeLines(t, filepath.Join(cfg.slackDir, "sent.jsonl"),
		`{"at":"2026-11-10T12:00:00+05:30","action":"post","as":"admin","channel":"C1234567","ts":"3.0","text":"two & <three>","session":"sess-slack-fixture"}`)
	agentsCache.mu.Lock()
	oldAgents, oldFinished := agentsCache.agents, agentsCache.finished
	agentsCache.agents, agentsCache.finished = []agent{{SessionID: "sess-slack-fixture", Name: "report-writer"}}, time.Now()
	agentsCache.mu.Unlock()
	t.Cleanup(func() {
		agentsCache.mu.Lock()
		agentsCache.agents, agentsCache.finished = oldAgents, oldFinished
		agentsCache.mu.Unlock()
	})
	localDesk := newHandler(cfg)
	localAdmin := adminHandler("", nil, nil, nil, nil, nil)
	cfg.slackProcess = process
	remoteDesk := newHandler(cfg)
	remoteAdmin := adminHandler("", nil, nil, nil, nil, &server{cfg: cfg})
	for _, route := range []struct {
		path, contains string
		status         int
		admin          bool
	}{
		{path: "/slack/auth.test?k=one+%26+two&k=three", status: 200, contains: strings.Repeat("<large>&", 10<<10), admin: true},
		{path: "/slack/chat.postMessage", status: 403, contains: "Slack method is not allowed for reads", admin: true},
		{path: "/slack-log?as=admin&by=admin&limit=2&offset=-3", status: 200, contains: `"session":"report-writer","text":"two & <three>"`},
		{path: "/slack-log?as=teammate@staff.example.com", status: 403, contains: "the Slack page is Admin's only"},
	} {
		local, remote := localDesk, remoteDesk
		if route.admin {
			local, remote = localAdmin, remoteAdmin
		}
		want, got := do(local, http.MethodGet, route.path, bearer, ""), do(remote, http.MethodGet, route.path, bearer, "")
		if got.Code != route.status || !strings.Contains(got.Body.String(), route.contains) || want.Code != got.Code ||
			!bytes.Equal(want.Body.Bytes(), got.Body.Bytes()) || !reflect.DeepEqual(want.Header(), got.Header()) {
			t.Errorf("route %s: process status %d, direct status %d; bodies or headers differ", route.path, got.Code, want.Code)
		}
	}
	for _, handler := range []http.Handler{localAdmin, remoteAdmin} {
		srv := httptest.NewServer(handler)
		r, err := srv.Client().Head(srv.URL + "/slack/auth.test")
		if err != nil {
			srv.Close()
			t.Fatal(err)
		}
		data, err := io.ReadAll(r.Body)
		_ = r.Body.Close()
		srv.Close()
		if err != nil || r.StatusCode != http.StatusOK || len(data) != 0 || r.Header.Get("Content-Type") != "application/json" {
			t.Fatal("HEAD lost status, content type, or body suppression")
		}
	}
	process.enabled.Store(false)
	if want, got := http.StatusForbidden, do(remoteDesk, http.MethodGet, "/slack-log?as=teammate@staff.example.com", bearer, "").Code; got != want {
		t.Fatalf("authorization did not precede dispatch: status %d, want %d", got, want)
	}
	if want, got := http.StatusServiceUnavailable, do(remoteAdmin, http.MethodGet, "/slack/auth.test", bearer, "").Code; got != want {
		t.Fatalf("unavailable worker fell back to a direct read: status %d, want %d", got, want)
	}
}

func TestSlackLargeReadRouteParity(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	_ = localSlack(t, home)
	process := startSlackFixtureProcess(t, home, slackFixtureDaemon)
	direct := adminHandler("", nil, nil, nil, nil, nil)
	remote := adminHandler("", nil, nil, nil, nil, &server{cfg: config{slackProcess: process}})
	want := do(direct, http.MethodGet, "/slack/team.info", "", "")
	if want.Code != http.StatusOK || want.Body.Len() <= wire.MaxFrame {
		t.Fatalf("expected fake read larger than a frame, got status %d and %d bytes", want.Code, want.Body.Len())
	}
	got := do(remote, http.MethodGet, "/slack/team.info", "", "")
	if got.Code != want.Code || !bytes.Equal(got.Body.Bytes(), want.Body.Bytes()) {
		t.Fatalf("large read differs: process status %d with %d bytes, direct status %d with %d bytes", got.Code, got.Body.Len(), want.Code, want.Body.Len())
	}
}

type slackCLIOutput struct {
	stdout, stderr string
	exit           int
}

func TestSlackCLIParity(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	file := writeLines(t, filepath.Join(home, "fixture.pdf"), "%PDF-1.7")
	var direct []slackCLIOutput
	for _, mode := range []string{"in-process", "process"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "process" {
				requirePluginIsolation(t)
			}
			api := localSlack(t, home)
			var proc *pluginSupervisor
			if mode == "process" {
				proc = startSlackFixtureProcess(t, home, slackFixtureDaemon)
			}
			startTestAdmin(t, filepath.Join(home, ".local", "state", "front-desk", "admin.sock"), adminHandler("", nil, nil, nil, nil, &server{cfg: config{slackProcess: proc}}))
			var outputs []slackCLIOutput
			for _, cmd := range []struct {
				name                        string
				args                        []string
				wantOut, wantErr, brokerErr string
				exit                        int
			}{
				{name: "slack", args: []string{"auth.test", "k=one & two", "k=three"}, wantOut: `"user":"fixture-reader"`},
				{name: "slack", args: []string{"chat.postMessage"}, wantErr: "403 Forbidden:", brokerErr: "slack CLI read: failed", exit: 1},
				{name: "slack", args: []string{"auth.test", "invalid"}, wantErr: "expected key=value", exit: 1},
				{name: "slack-post", args: []string{"--channel", "C7654321", "--text", "hello **there**."}, wantOut: slackFixtureLink + "\n"},
				{name: "slack-post", args: []string{"--channel", "C7654321", "--file", file}, wantOut: slackFixtureLink + "\n"},
				{name: "slack-post", args: []string{"--channel", "C1234567", "--text", "hello"}, wantErr: "#customer (C1234567) is shared or its sharing is unknown: " + slackConfig.SharedRefusal.Error() + "\n", brokerErr: slackConfig.SharedRefusal.Error(), exit: 1},
				{name: "slack-post", args: []string{"--as", "admin"}, wantErr: "flag provided but not defined: -as", exit: 1},
				{name: "slack-delete", args: []string{"--channel", "C7654321", "--ts", "500.000100"}, wantOut: "deleted\n"},
				{name: "slack-delete", args: []string{"--channel", "C7654321", "--ts", "bad"}, wantErr: "a Slack delete needs", brokerErr: "slack delete: failed", exit: 1},
			} {
				var out, errs bytes.Buffer
				emit := commandOutput(&out, &errs)
				var exit int
				if mode == "process" {
					exit = runSlackCLI(t.Context(), slackConfig, home, cmd.name, cmd.args, emit, slackTestCommand)
				} else {
					exit = builtinPlugins(DefaultPlugins(), home, tasksDB(home)).commands()[cmd.name](cmd.args, emit)
				}
				got := slackCLIOutput{out.String(), errs.String(), exit}
				if mode == "process" && cmd.brokerErr != "" {
					if got.stderr != cmd.brokerErr+"\n" {
						t.Errorf("%s: expected safe broker error %q, got %q", cmd.name, cmd.brokerErr, got.stderr)
					}
					got.stderr = direct[len(outputs)].stderr
				}
				outputs = append(outputs, got)
				if exit != cmd.exit || !strings.Contains(got.stdout, cmd.wantOut) || !strings.Contains(got.stderr, cmd.wantErr) ||
					(cmd.wantOut == "" && out.Len() != 0) || (cmd.wantErr == "" && errs.Len() != 0) {
					t.Errorf("%s %q: exit %d, stdout %d bytes, stderr %q", cmd.name, cmd.args, exit, out.Len(), got.stderr)
				}
			}
			if mode == "in-process" {
				direct = outputs
			} else if !slices.Equal(direct, outputs) {
				t.Fatal("CLI stdout, stderr, or exit status differ across modes")
			}
			if api.primaryPosts.Load() != 0 || api.botPosts.Load() != 1 || api.deletes.Load() != 1 || api.uploads.Load() != 1 {
				t.Fatalf("wrong Slack writes or identities: bot=%d admin=%d deletes=%d uploads=%d", api.botPosts.Load(), api.primaryPosts.Load(), api.deletes.Load(), api.uploads.Load())
			}
		})
	}
}

func TestSlackSwitchDefaults(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FRONTDESK_FACTORY_CONFIG", "")
	path := filepath.Join(home, ".config", "frontdesk-service", "factory.toml")
	if factoryConfigPath(home) != path {
		t.Fatal("missing override did not fall back to the default switch file")
	}
	for _, mode := range []string{"absent", "in-process", "process"} {
		if mode != "absent" {
			writeLines(t, path, `[plugins."plugins/slack"]`, `mode = "`+mode+`"`)
		}
		modes, err := loadDaemonFactoryModes(DefaultPlugins(), t.Context(), home)
		if mode == "process" {
			requirePluginIsolation(t)
			if err != nil || !slackProcessEnabled(modes) {
				t.Fatalf("daemon did not select Slack process mode: %v, %v", modes, err)
			}
		} else if err != nil || slackProcessEnabled(modes) {
			t.Fatalf("switch selected the wrong mode for %q: %v, %v", mode, modes, err)
		}
	}
}

func TestSlackProcessSecretScan(t *testing.T) {
	requirePluginIsolation(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SLACK_BOT_TOKEN", slackFixtureBot)
	t.Setenv("SLACK_READER_TOKEN", slackFixtureReader)
	t.Setenv("SLACK_PRIMARY_TOKEN", slackFixtureAdmin)
	api := localSlack(t, home)
	var logs bytes.Buffer
	oldSlog, oldLog := slog.Default(), log.Writer()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	log.SetOutput(&logs)
	t.Cleanup(func() { slog.SetDefault(oldSlog); log.SetOutput(oldLog) })
	var transcripts []*bytes.Buffer
	connect := func(profile string, handler wire.Handler) (*wire.Peer, func()) {
		t.Helper()
		coreFrames, workerFrames := new(bytes.Buffer), new(bytes.Buffer)
		transcripts = append(transcripts, coreFrames, workerFrames)
		childIn, parentOut, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		parentIn, childOut, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd := slackTestCommand(t.Context(), profile+"|"+slackStateDir(home))
		// Hand the launcher a stderr so the check below proves it clears it.
		cmd.Stdin, cmd.Stdout, cmd.Stderr = childIn, childOut, &logs
		release, err := startAdmittedPlugin(t.Context(), cmd, parentIn, childOut, launchIsolatedPlugin, 0)
		if err == nil && cmd.Stderr != nil {
			t.Fatal("an isolated worker must have no stderr: its logs travel only as scanned frames")
		}
		_ = childIn.Close()
		_ = childOut.Close()
		if err != nil {
			_ = parentIn.Close()
			_ = parentOut.Close()
			t.Fatal(err)
		}
		conn := slackRecordingConn{ReadWriteCloser: workerPipes{in: parentIn, out: parentOut}, reads: workerFrames, writes: coreFrames}
		child := &pluginChild{peer: wire.NewPeerContext(t.Context(), conn, wire.Core, handler), cmd: cmd, release: release}
		stop := sync.OnceFunc(child.stop)
		t.Cleanup(stop)
		init := slackInit(profile)
		var ready wire.Ready
		if _, code := child.peer.Call(t.Context(), wire.InitOp, init, &ready); code != "" || !compatibleWorker(slackDescriptor(profile), ready) {
			t.Fatal("recorded isolated Slack worker did not initialize")
		}
		return child.peer, stop
	}
	peer, stop := connect(slackDaemon, slackDaemonHandler(slackConfig))
	process := &pluginSupervisor{}
	process.peer.Store(peer)
	process.enabled.Store(true)
	startTestAdmin(t, filepath.Join(home, ".local", "state", "front-desk", "admin.sock"), adminHandler("", nil, nil, nil, nil, &server{cfg: config{slackProcess: process}}))
	writeLines(t, filepath.Join(slackStateDir(home), "cursor"), strings.TrimSpace(slackStartCursor))
	_, feed := slackFeedPlugin(home, filepath.Join(home, "factory-switch.json"), func(_ context.Context, batch []slackLine) error {
		if len(batch) != 1 {
			t.Error("recorded partial DM feed lost good lines")
		}
		return nil
	}, process)
	api.partialDM.Store(true)
	feed.Tick(t.Context())
	file := writeLines(t, filepath.Join(home, "fixture.pdf"), "%PDF-1.7")
	for _, cmd := range []struct {
		name string
		args []string
		want int
	}{
		{"slack", []string{"auth.test"}, 0},
		{"slack-post", []string{"--channel", "C7654321", "--text", "hello **there**."}, 0},
		{"slack-post", []string{"--channel", "C7654321", "--file", file}, 0},
		{"slack-post", []string{"--channel", "C1234567", "--text", "hello"}, 1},
		{"slack-delete", []string{"--channel", "C7654321", "--ts", "500.000100"}, 0},
	} {
		cli, closeCLI := connect(slackCLI, slackCLIHandler(slackConfig, home, cmd.name, cmd.args))
		exit, code := cli.Command(t.Context(), wire.Command{Name: cmd.name, Argv: wire.EncodeArgv(cmd.args)}, commandOutput(io.Discard, io.Discard))
		closeCLI()
		if code != "" || exit != cmd.want {
			t.Fatalf("recorded %s failed: %d %s", cmd.name, exit, code)
		}
	}
	stop()
	brokenCfg := slackConfig
	brokenCfg.ReadAPI = strings.TrimSuffix(slackConfig.ReadAPI, "reader/") + slackRootMarker + "/"
	brokenHandler := slackDaemonHandler(brokenCfg)
	peer, stopBroken := connect(slackDaemon, func(ctx context.Context, op wire.Operation, raw json.RawMessage, emit wire.Emit) (any, wire.Code) {
		if op == wire.SlackReaderCallOp {
			read, code := wire.Decode[wire.SlackRead](raw)
			if code != "" {
				return nil, code
			}
			read.Params = url.Values{"private": {slackQueryMarker}}
			var err error
			raw, err = json.Marshal(read)
			if err != nil {
				return nil, wire.BadFrame
			}
		}
		return brokenHandler(ctx, op, raw, emit)
	})
	brokenProcess := &pluginSupervisor{}
	brokenProcess.peer.Store(peer)
	brokenProcess.enabled.Store(true)
	brokenAdmin := adminHandler("", nil, nil, nil, nil, &server{cfg: config{slackProcess: brokenProcess}})
	response := do(brokenAdmin, http.MethodGet, "/slack/auth.test", "", "")
	stopBroken()
	if !api.transportRequest.Load() || response.Code != http.StatusBadGateway || !strings.Contains(response.Body.String(), "slack read: transport error") {
		t.Errorf("expected a safe transport failure from fake Slack, got status %d", response.Code)
	}
	var cliErrors bytes.Buffer
	if exit := runSlackCLI(t.Context(), slackConfig, home, "slack-delete", nil, commandOutput(io.Discard, &cliErrors), func(ctx context.Context, profile string) *exec.Cmd {
		return slackTestCommand(ctx, profile)
	}); exit != 1 || !strings.HasPrefix(cliErrors.String(), "usage: frontdesk-service slack-delete ") {
		t.Fatalf("actual CLI worker did not report its validation result: exit %d", exit)
	}
	for _, transcript := range transcripts {
		if transcript.Len() == 0 {
			t.Fatal("missing recorded protocol traffic")
		}
		if err := scanSlackFrames(transcript.Bytes(), slackStateDir(home)); err != nil {
			t.Fatal(err)
		}
	}
	for line := range bytes.Lines(logs.Bytes()) {
		if slackCredential(line) || bytes.Contains(line, []byte(slackStateDir(home))) || bytes.Contains(line, []byte(base64.StdEncoding.EncodeToString([]byte(slackStateDir(home))))) {
			t.Fatal("Slack credential, integration path, or query leaked into a log line")
		}
	}
}

// Record both directions at the core ends of the isolated child's pipes.
type slackRecordingConn struct {
	io.ReadWriteCloser
	reads, writes *bytes.Buffer
}

func (conn slackRecordingConn) Read(p []byte) (int, error) {
	n, err := conn.ReadWriteCloser.Read(p)
	_, _ = conn.reads.Write(p[:n])
	return n, err
}
func (conn slackRecordingConn) Write(p []byte) (int, error) {
	n, err := conn.ReadWriteCloser.Write(p)
	_, _ = conn.writes.Write(p[:n])
	return n, err
}

func slackCredential(data []byte) bool {
	for _, secret := range []string{slackFixtureBot, slackFixtureReader, slackFixtureAdmin, slackFixtureUpload, slackRootMarker, slackQueryMarker} {
		if bytes.Contains(data, []byte(secret)) || bytes.Contains(data, []byte(base64.StdEncoding.EncodeToString([]byte(secret)))) {
			return true
		}
	}
	return false
}

func scanSlackJSON(value any, paths ...string) bool {
	contains := func(data []byte) bool {
		if slackCredential(data) {
			return true
		}
		return slices.ContainsFunc(paths, func(path string) bool { return bytes.Contains(data, []byte(path)) })
	}
	switch value := value.(type) {
	case string:
		decoded, _ := base64.StdEncoding.DecodeString(value)
		return contains([]byte(value)) || contains(decoded)
	case []any:
		return slices.ContainsFunc(value, func(item any) bool { return scanSlackJSON(item, paths...) })
	case map[string]any:
		for key, item := range value {
			if contains([]byte(key)) || scanSlackJSON(item, paths...) {
				return true
			}
		}
	}
	return false
}

func scanSlackFrames(data []byte, paths ...string) error {
	for len(data) != 0 {
		if len(data) < 4 || uint64(binary.BigEndian.Uint32(data)) > uint64(len(data)-4) {
			return errors.New("invalid boundaries in captured Slack frames")
		}
		size := int(binary.BigEndian.Uint32(data))
		raw := data[4 : 4+size]
		data = data[4+size:]
		var frame map[string]any
		if json.Unmarshal(raw, &frame) != nil {
			return errors.New("invalid JSON in captured Slack frame")
		}
		if slackCredential(raw) || scanSlackJSON(frame, paths...) {
			return fmt.Errorf("Slack credential, integration path, or query in a %v frame", frame["kind"])
		}
	}
	return nil
}

func slackFixtureToken(role string) string {
	switch role {
	case "bot":
		return slackFixtureBot
	case "reader":
		return slackFixtureReader
	case "admin":
		return slackFixtureAdmin
	default:
		return ""
	}
}

func startSlackFixtureProcess(t *testing.T, home string, launch func(context.Context) *exec.Cmd) *pluginSupervisor {
	t.Helper()
	requirePluginIsolation(t)
	canary := writeLines(t, filepath.Join(home, "slack-isolation-canary"), "private")
	process := newSlackProcess(home, slackConfig, func(ctx context.Context) *exec.Cmd {
		cmd := launch(ctx)
		cmd.Args[len(cmd.Args)-1] += "|" + canary
		return cmd
	})
	if err := process.start(); err != nil {
		t.Fatal(err)
	}
	process.enabled.Store(true)
	t.Cleanup(process.stop)
	return process
}

func slackFixtureDaemon(ctx context.Context) *exec.Cmd { return slackTestCommand(ctx, slackDaemon) }

func slackReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func slackNoCheckpoint(t *testing.T, cursor, inbox string) {
	t.Helper()
	if got := slackReadFile(t, cursor); got != slackStartCursor {
		t.Errorf("early cursor checkpoint: %q", got)
	}
	if _, err := os.Stat(inbox); !os.IsNotExist(err) {
		t.Errorf("batch appended before both acks and a live worker: %v", err)
	}
}

func TestSlackProcessFeedParity(t *testing.T) {
	var wantBatches [][]slackLine
	for _, mode := range []string{"in-process", "process"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			api := localSlack(t, home)
			dir := slackStateDir(home)
			cursor := writeLines(t, filepath.Join(dir, "cursor"), strings.TrimSpace(slackStartCursor))
			inbox, switchFile := filepath.Join(dir, "inbox.jsonl"), filepath.Join(home, "factory-switch.json")
			var process *pluginSupervisor
			if mode == "process" {
				process = startSlackFixtureProcess(t, home, slackFixtureDaemon)
			}
			var tick int
			var timeline []string
			var batches [][]slackLine
			consumer := func(name string, reject int) func(context.Context, []slackLine) error {
				return func(_ context.Context, batch []slackLine) error {
					timeline = append(timeline, name)
					if tick <= 3 {
						slackNoCheckpoint(t, cursor, inbox)
					}
					if name == "reply" {
						batch = slices.Clone(batch)
						for index := range batch {
							if _, err := time.Parse(time.RFC3339, batch[index].At); err != nil {
								t.Error("invalid feed timestamp")
							}
							batch[index].At = ""
						}
						batches = append(batches, batch)
					}
					if tick == reject {
						return errors.New("fixture rejected " + name)
					}
					return nil
				}
			}
			_, feed := slackFeedPlugin(home, switchFile, slackBatch(consumer("reply", 1), consumer("core", 2)), process)
			writeLines(t, switchFile, `{"state":"off"}`)
			feed.Tick(t.Context())
			if len(timeline) != 0 {
				t.Fatal("off factory switch still handed off a batch")
			}
			slackNoCheckpoint(t, cursor, inbox)
			writeLines(t, switchFile, `{"state":"on"}`)
			for tick = 1; tick <= 4; tick++ {
				api.partialDM.Store(tick == 3)
				feed.Tick(t.Context())
				if !slices.Equal(timeline, []string{"reply", "core"}) {
					t.Fatalf("tick %d: acknowledgement order %v", tick, timeline)
				}
				timeline = nil
				switch tick {
				case 1, 2:
					slackNoCheckpoint(t, cursor, inbox)
				case 3:
					if slackReadFile(t, cursor) != slackStartCursor || strings.Count(slackReadFile(t, inbox), "\n") != 1 {
						t.Fatal("partial DM failure should append the good line but not checkpoint")
					}
				case 4:
					if slackReadFile(t, cursor) == slackStartCursor || strings.Count(slackReadFile(t, inbox), "\n") != 2 {
						t.Fatal("partial DM retry should append only the missing line and checkpoint")
					}
				}
			}
			if len(batches[0]) != 2 || batches[0][0].TS != "502.0" || batches[0][1].TS != "503.0" ||
				len(batches[2]) != 1 || batches[2][0].TS != "503.0" || len(batches[3]) != 1 || batches[3][0].TS != "502.0" {
				t.Fatalf("unexpected batch order or contents: %+v", batches)
			}
			if wantBatches == nil {
				wantBatches = batches
			} else if !reflect.DeepEqual(batches, wantBatches) {
				t.Fatalf("feed batches changed across modes: %+v", batches)
			}
			_ = homeStore(t, home)
			api.failReader.Store(true)
			checkpoint := slackReadFile(t, cursor)
			for range 5 {
				feed.Tick(t.Context())
			}
			all, err := latestAlerts(t.Context(), tasksDB(home))
			if err != nil {
				t.Fatal(err)
			}
			alerts := openAlerts(all)
			cause := "search.messages: fixture_failure"
			if mode == "process" {
				cause = "slack read: failed"
			}
			if len(alerts) != 1 || alerts[0].Key != "slack-feed:look" || alerts[0].Cause != cause+". The next look, a minute later, starts from the same cursor, so no message is lost." ||
				len(alerts[0].Links) != 1 || alerts[0].Links[0].Label != "Front desk" || alerts[0].Links[0].URL != frontDeskPage ||
				slackReadFile(t, cursor) != checkpoint || len(timeline) != 0 {
				t.Fatalf("failure alert, cursor, or consumer mismatch: %+v", alerts)
			}
		})
	}
}

func waitForSlackWorkerRestart(t *testing.T, ctx context.Context, process *pluginSupervisor, oldPeer *wire.Peer) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if peer := process.peer.Load(); peer != nil && peer != oldPeer {
			return
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal("worker was not restarted")
		}
	}
}

func ExportTestSlackWorkerCrashBetweenAcks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	_ = localSlack(t, home)
	st := homeStore(t, home)
	var current atomic.Pointer[exec.Cmd]
	process := startSlackFixtureProcess(t, home, func(ctx context.Context) *exec.Cmd {
		cmd := slackFixtureDaemon(ctx)
		current.Store(cmd)
		return cmd
	})
	dir := slackStateDir(home)
	cursor := writeLines(t, filepath.Join(dir, "cursor"), strings.TrimSpace(slackStartCursor))
	inbox := filepath.Join(dir, "inbox.jsonl")
	factorySwitch := filepath.Join(home, "factory-switch.json")
	acks := newIssueAcks(st, time.Now, factorySwitch, func(context.Context, string) (bool, error) { return true, nil }, dashboardIssues{})
	oldPeer := process.peer.Load()
	oldCmd := current.Load()
	crash := true
	var coreAcks int
	heard := slackBatch(func(ctx context.Context, lines []slackLine) error {
		slackNoCheckpoint(t, cursor, inbox)
		err := newSlackRequests(st).heard(ctx, lines)
		if crash {
			if err := oldCmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-oldPeer.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("worker kill did not close its peer")
			}
		}
		return err
	}, func(ctx context.Context, lines []slackLine) error {
		slackNoCheckpoint(t, cursor, inbox)
		coreAcks++
		return acks.heard(ctx, lines)
	})
	_, feed := slackFeedPlugin(home, factorySwitch, heard, process)
	feed.Tick(t.Context())
	slackNoCheckpoint(t, cursor, inbox)
	if coreAcks != 1 {
		t.Fatal("core acknowledgement did not run after the requests consumer acknowledgement")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	waitForSlackWorkerRestart(t, ctx, process, oldPeer)
	crash = false
	feed.Tick(t.Context())
	if coreAcks != 2 || strings.Count(slackReadFile(t, inbox), "\n") != 2 || slackReadFile(t, cursor) == slackStartCursor {
		t.Fatal("worker restart did not commit exactly one ordered batch")
	}
	for _, query := range []string{"SELECT count(*) FROM reply_clocks WHERE channel_id='C1234567'", "SELECT count(*) FROM issue_acks WHERE channel_id='C1234567'"} {
		var count int
		if err := st.db.QueryRowContext(t.Context(), query).Scan(&count); err != nil || count != 1 {
			t.Fatalf("real ack store did not deduplicate the retried line: count %d, %v", count, err)
		}
	}
}

func ExportTestSlackWorkerCrashAfterPing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	_ = localSlack(t, home)
	st := homeStore(t, home)
	var current atomic.Pointer[exec.Cmd]
	process := startSlackFixtureProcess(t, home, func(ctx context.Context) *exec.Cmd {
		cmd := slackFixtureDaemon(ctx)
		current.Store(cmd)
		return cmd
	})
	oldPeer := process.peer.Load()
	oldCmd := current.Load()
	dir := slackStateDir(home)
	cursor := writeLines(t, filepath.Join(dir, "cursor"), strings.TrimSpace(slackStartCursor))
	inbox := filepath.Join(dir, "inbox.jsonl")
	acks := newIssueAcks(st, time.Now, filepath.Join(home, "factory-switch.json"), func(context.Context, string) (bool, error) { return true, nil }, dashboardIssues{})
	var acknowledged, killed, retried bool
	heard := slackConsumers(acks, newSlackRequests(st))
	feed := slackConfig.NewFeed(slack.FeedOptions{
		Dir: dir,
		Heard: func(ctx context.Context, lines []slackLine) error {
			if !killed {
				slackNoCheckpoint(t, cursor, inbox)
			}
			err := heard(ctx, lines)
			if killed {
				retried = err == nil && len(lines) == 0
			}
			acknowledged = err == nil && len(lines) == 2
			return err
		},
		Collect: func(ctx context.Context, at time.Time, floor float64, sent map[string]bool) (slack.Batch, func(context.Context) error, error) {
			batch, confirm, err := collectSlackBatch(process, ctx, at, floor, sent)
			if err != nil || killed {
				return batch, confirm, err
			}
			return batch, func(ctx context.Context) error {
				if !acknowledged {
					t.Fatal("ping ran before both acknowledgements")
				}
				if err := confirm(ctx); err != nil {
					return err
				}
				slackNoCheckpoint(t, cursor, inbox)
				if err := oldCmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
				select {
				case <-oldPeer.Done():
					killed = true
				case <-time.After(5 * time.Second):
					t.Fatal("worker kill did not close its peer")
				}
				return nil
			}, nil
		},
	})
	feed.Tick(t.Context())
	if !killed || slackReadFile(t, cursor) == slackStartCursor {
		t.Fatal("core did not checkpoint after the confirmed worker died")
	}
	committed := slackReadFile(t, inbox)
	if strings.Count(committed, "\n") != 2 {
		t.Fatal("core did not append the two accepted lines exactly once")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	waitForSlackWorkerRestart(t, ctx, process, oldPeer)
	feed.Tick(ctx)
	if !retried || slackReadFile(t, inbox) != committed {
		t.Fatal("replacement worker did not complete an empty retry without duplicating committed lines")
	}
}

// The Slack CLI selects a worker only for a valid process entry.
func TestSlackCLISwitchFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FRONTDESK_FACTORY_CONFIG", filepath.Join(home, "factory.toml"))
	selectWorker := func() bool {
		t.Helper()
		enabled, err := factoryCLIProcessEnabled(DefaultPlugins(), t.Context(), home, slack.ID)
		if err != nil {
			t.Fatal(err)
		}
		return enabled
	}
	if selectWorker() {
		t.Fatal("absent switch file selected process mode")
	}
	for name, body := range map[string]string{
		"malformed": "[plugins.\"plugins/slack\"\nmode = \"process\"\n",
		"unknown":   "[plugins.\"nope\"]\nmode = \"process\"\n",
	} {
		if err := os.WriteFile(filepath.Join(home, "factory.toml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if selectWorker() {
			t.Errorf("%s switch file selected process mode", name)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "factory.toml"), []byte("[plugins.\"plugins/slack\"]\nmode = \"process\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	requirePluginIsolation(t)
	if !selectWorker() {
		t.Fatal("process entry did not select the isolated CLI worker")
	}
}

// TestSlackIsolatedEndToEndParity exercises the complete daemon and CLI paths
// with the host files inaccessible to both workers.
func TestSlackIsolatedEndToEndParity(t *testing.T) {
	requirePluginIsolation(t)
	type snapshot struct {
		lines  []slackLine
		page   string
		output slackCLIOutput
		files  map[string]string
		modes  map[string]os.FileMode
	}
	var direct snapshot
	for _, mode := range []string{"in-process", "process"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			api := localSlack(t, home)
			dir := slackStateDir(home)
			writeLines(t, filepath.Join(dir, "cursor"), strings.TrimSpace(slackStartCursor))
			writeLines(t, filepath.Join(dir, "sent.jsonl"), `{"action":"post","as":"bot","channel":"D1234567","ts":"501.0","session":"abcdef01-session"}`)
			writeLines(t, filepath.Join(home, ".claude", "jobs", "abcdef01", "state.json"), `{"name":"report-writer"}`)
			file := filepath.Join(home, "image.png")
			if err := os.WriteFile(file, []byte("\x89PNG\r\n\x1a\nfixture-image"), 0o600); err != nil {
				t.Fatal(err)
			}
			var process *pluginSupervisor
			if mode == "process" {
				process = startSlackFixtureProcess(t, home, func(ctx context.Context) *exec.Cmd {
					cmd := slackFixtureDaemon(ctx)
					cmd.Args[len(cmd.Args)-1] += "|" + dir + "|" + file
					return cmd
				})
			}
			var got snapshot
			_, feed := slackFeedPlugin(home, filepath.Join(home, "factory-switch.json"), func(_ context.Context, lines []slackLine) error {
				got.lines = slices.Clone(lines)
				return nil
			}, process)
			before := time.Now()
			feed.Tick(t.Context())
			if len(got.lines) != 2 || got.lines[0].AskedBy != "report-writer" || !got.lines[0].Bot {
				t.Fatalf("bot DM attribution: %+v", got.lines)
			}
			_, cfg := fixture(t)
			cfg.slackDir, cfg.slackProcess = dir, process
			page := do(newHandler(cfg), http.MethodGet, "/slack-log?as=admin", bearer, "")
			if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "DM answer") {
				t.Fatalf("log page: %d %s", page.Code, page.Body.String())
			}
			got.page = page.Body.String()
			startTestAdmin(t, filepath.Join(home, ".local", "state", "front-desk", "admin.sock"), adminHandler("", nil, nil, nil, nil, &server{cfg: config{slackProcess: process}}))
			args := []string{"--channel", "C7654321", "--file", file}
			var out, errs bytes.Buffer
			emit := commandOutput(&out, &errs)
			if mode == "process" {
				got.output.exit = runSlackCLI(t.Context(), slackConfig, home, "slack-post", args, emit, func(ctx context.Context, profile string) *exec.Cmd {
					cmd := slackTestCommand(ctx, profile)
					cmd.Args[len(cmd.Args)-1] += "|" + dir + "|" + file
					return cmd
				})
			} else {
				got.output.exit = builtinPlugins(DefaultPlugins(), home, tasksDB(home)).commands()["slack-post"](args, emit)
			}
			got.output.stdout, got.output.stderr = out.String(), errs.String()
			if got.output != (slackCLIOutput{stdout: slackFixtureLink + "\n"}) || api.uploads.Load() != 1 {
				t.Fatalf("upload: %+v, count %d", got.output, api.uploads.Load())
			}
			after := time.Now()
			got.files, got.modes = map[string]string{}, map[string]os.FileMode{}
			for _, name := range []string{"cursor", "inbox.jsonl", "sent.jsonl"} {
				path := filepath.Join(dir, name)
				got.files[name] = slackReadFile(t, path)
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				got.modes[name] = info.Mode().Perm()
			}
			// Feed times have second precision; sent records and the cursor have finer precision.
			checkTime := func(value string, precision time.Duration) {
				t.Helper()
				at, err := time.Parse(time.RFC3339Nano, value)
				if err != nil || at.Before(before.Truncate(precision)) || at.After(after) {
					t.Fatalf("generated time %q outside %s to %s: %v", value, before, after, err)
				}
			}
			for i := range got.lines {
				checkTime(got.lines[i].At, time.Second)
			}
			var inbox []slackLine
			for _, raw := range strings.Split(strings.TrimSpace(got.files["inbox.jsonl"]), "\n") {
				var line slackLine
				if err := json.Unmarshal([]byte(raw), &line); err != nil {
					t.Fatal(err)
				}
				checkTime(line.At, time.Second)
				inbox = append(inbox, line)
			}
			if !reflect.DeepEqual(inbox, got.lines) {
				t.Fatal("inbox differs from emitted lines")
			}
			var pageLog slack.SlackLog
			if err := json.Unmarshal([]byte(got.page), &pageLog); err != nil {
				t.Fatal(err)
			}
			for i := range pageLog.Items {
				if pageLog.Items[i].Dir == "received" {
					checkTime(pageLog.Items[i].At, time.Second)
					if !slices.ContainsFunc(got.lines, func(line slackLine) bool { return line.TS == pageLog.Items[i].TS && line.At == pageLog.Items[i].At }) {
						t.Fatal("page timestamp differs from inbox")
					}
					got.page = strings.ReplaceAll(got.page, `"at":`+strconv.Quote(pageLog.Items[i].At), `"at":"<time>"`)
				}
			}
			for i := range got.lines {
				got.files["inbox.jsonl"] = strings.ReplaceAll(got.files["inbox.jsonl"], `"at":`+strconv.Quote(got.lines[i].At), `"at":"<time>"`)
				got.lines[i].At = "<time>"
			}
			sent := strings.Split(strings.TrimSpace(got.files["sent.jsonl"]), "\n")
			if len(sent) != 2 {
				t.Fatalf("sent records: %q", got.files["sent.jsonl"])
			}
			var record slack.Sent
			if err := json.Unmarshal([]byte(sent[1]), &record); err != nil {
				t.Fatal(err)
			}
			checkTime(record.At, time.Nanosecond)
			got.files["sent.jsonl"] = strings.Replace(got.files["sent.jsonl"], `"at":`+strconv.Quote(record.At), `"at":"<time>"`, 1)
			cursor, err := strconv.ParseFloat(strings.TrimSpace(got.files["cursor"]), 64)
			if err != nil || math.IsNaN(cursor) || math.IsInf(cursor, 0) || cursor <= 500 || cursor < float64(before.UnixMicro())/1e6 || cursor > float64(after.UnixMicro())/1e6 {
				t.Fatalf("cursor %q did not advance within run bounds: %v", got.files["cursor"], err)
			}
			got.files["cursor"] = "<time>"
			if mode == "in-process" {
				direct = got
			} else if !reflect.DeepEqual(direct, got) {
				t.Fatalf("parity mismatch:\ndirect: %+v\nprocess: %+v", direct, got)
			}
		})
	}
}
