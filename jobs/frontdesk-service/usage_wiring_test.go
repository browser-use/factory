package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/usage"
)

func reply(session, id, model string, in, read, write, out int) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":"2026-11-06T03:25:04.941Z","sessionId":%q,"session_id":%q,"message":{"id":%q,"model":%q,"usage":{"input_tokens":%d,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d,"output_tokens":%d}}}`+"\n",
		session, session, id, model, in, read, write, out)
}

func named(session, name string) string {
	return fmt.Sprintf(`{"type":"agent-name","agentName":%q,"sessionId":%q}`+"\n", name, session)
}

type usageTrackerFixture struct {
	*usage.Tracker
	st   *store
	cfg  usage.TrackerPaths
	host pluginHost
}

func (u *usageTrackerFixture) tracker() *usage.Tracker {
	return usage.NewTracker(u.cfg, u.st.usageLedger(), u.host, u.st.markTranscriptsRead)
}

type usageInventory struct {
	factory.Host
	machines []factory.Machine
}

func (inventory usageInventory) ListMachines(context.Context) ([]factory.Machine, error) {
	return inventory.machines, nil
}

func usageFixture(t *testing.T) (*usageTrackerFixture, string) {
	t.Helper()
	st, err := openStore(DefaultPlugins(), context.Background(), filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.close() })
	dir := t.TempDir()
	watchdog := filepath.Join(dir, "factory-live", "jobs", "watchdog", "watchdog")
	if err := os.MkdirAll(filepath.Dir(watchdog), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(watchdog, []byte("SESSIONS=\"Front desk|a\nMonitor|b\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := usagePaths(dir)
	if want := filepath.Join(dir, ".claude", "projects"); cfg.Projects != want {
		t.Fatalf("projects path = %q, want %q", cfg.Projects, want)
	}
	u := &usageTrackerFixture{st: st, cfg: cfg, host: pluginHost{store: st, home: dir}}
	u.Tracker = u.tracker()
	if err := u.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	return u, cfg.Projects
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func totals(t *testing.T, st *store, by string) map[string]usage.Total {
	t.Helper()
	got, err := st.usageTotals(context.Background(), url.Values{"by": {by}})
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]usage.Total{}
	for _, x := range got {
		m[x.Keys[by]] = x
	}
	return m
}

func (s *store) usageTotals(ctx context.Context, q url.Values) ([]usage.Total, error) {
	return s.usageLedger().Totals(ctx, q)
}

func TestUsageCountsEachReplyOnceAcrossChunksForksAndReloads(t *testing.T) {
	u, projects := usageFixture(t)
	source := filepath.Join(projects, "p", "s1.jsonl")
	writeFile(t, source, named("s1", "Monitor")+
		reply("s1", "m1", "opus", 1, 10, 100, 1000)+
		reply("s1", "m1", "opus", 1, 10, 100, 1000)+ // a streamed reply repeats its id
		reply("s1", "x", "<synthetic>", 0, 0, 0, 0))
	// a fork starts with a copy of its source's reply, its session_id naming the source
	fork := fmt.Sprintf(`{"type":"assistant","timestamp":"2026-11-06T03:25:04.941Z","sessionId":"s2","session_id":"s1","message":{"id":"m1","model":"opus","usage":{"input_tokens":1,"cache_read_input_tokens":10,"cache_creation_input_tokens":100,"output_tokens":1000}}}`) + "\n"
	writeFile(t, filepath.Join(projects, "o", "s2.jsonl"), named("s2", "Side chat – x – 1")+fork+reply("s2", "m2", "sonnet", 2, 0, 0, 2))
	ctx := context.Background()
	for range 2 {
		if err := u.ReadFiles(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// and a tracker starting over from nothing on disk but the uids adds nothing either
	if _, err := u.st.writer.Exec(`DELETE FROM llm_usage_positions`); err != nil {
		t.Fatal(err)
	}
	u.Load(context.Background())
	if err := u.ReadFiles(ctx); err != nil {
		t.Fatal(err)
	}
	m := totals(t, u.st, "service")
	if got := m["Monitor"]; got.Calls != 1 || got.Input != 1 || got.CacheRead != 10 || got.CacheWrite != 100 || got.Output != 1000 || got.Total != 1111 {
		t.Fatalf("Monitor: %+v", got)
	}
	if got := m["side-chat"]; got.Calls != 1 || got.Total != 4 {
		t.Fatalf("side chat: %+v", got)
	}
	if len(m) != 2 {
		t.Fatalf("services: %+v", m)
	}
}

func TestUsageResumesAtItsPositionAndWaitsForAWholeLine(t *testing.T) {
	u, projects := usageFixture(t)
	path := filepath.Join(projects, "p", "s1.jsonl")
	whole := reply("s1", "m1", "opus", 1, 0, 0, 1)
	next := reply("s1", "m2", "opus", 1, 0, 0, 1)
	writeFile(t, path, whole+next[:20])
	ctx := context.Background()
	if err := u.ReadFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if got := totals(t, u.st, "model")["opus"].Calls; got != 1 {
		t.Fatalf("calls %d before the line ended", got)
	}
	appendFile(t, path, next[20:])
	// a restart reads the saved position
	restarted := u.tracker()
	restarted.Load(context.Background())
	var position int64
	if err := u.st.db.QueryRow(`SELECT position FROM llm_usage_positions WHERE source = ?`, path).Scan(&position); err != nil || position != int64(len(whole)) {
		t.Fatalf("position %d: %v", position, err)
	}
	if err := restarted.ReadFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if got := totals(t, u.st, "model")["opus"].Calls; got != 2 {
		t.Fatalf("calls %d", got)
	}
}

func TestUsageNamesServiceAndTask(t *testing.T) {
	u, projects := usageFixture(t)
	if _, err := u.st.writer.Exec(`INSERT INTO tasks (id, title, session, updated) VALUES ('fix-x', 't', 'fix-x-sess', '2026-11-06T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(projects, "p", "a.jsonl"), named("a", "fix-x-sess")+reply("a", "m1", "opus", 1, 0, 0, 1))
	writeFile(t, filepath.Join(projects, "p", "b.jsonl"), named("b", "fix-x-sess-2")+reply("b", "m2", "opus", 1, 0, 0, 1))
	writeFile(t, filepath.Join(projects, "p", "c.jsonl"), reply("c", "m3", "opus", 1, 0, 0, 1)+named("c", "Front desk – sam"))
	writeFile(t, filepath.Join(projects, "p", "d.jsonl"), reply("d", "m4", "opus", 1, 0, 0, 1))
	writeFile(t, filepath.Join(projects, "p", "e.jsonl"), named("e", "later")+reply("e", "m5", "opus", 1, 0, 0, 1))
	writeFile(t, filepath.Join(projects, "p", "monitor.jsonl"), named("monitor", "Monitor")+reply("monitor", "m7", "opus", 1, 0, 0, 1))
	// a sub-agent's lines carry the id of the session that started it, and count for it
	writeFile(t, filepath.Join(projects, "p", "a", "subagents", "agent-1.jsonl"), reply("a", "m6", "sonnet", 1, 0, 0, 1))
	if err := u.ReadFiles(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := totals(t, u.st, "task")["fix-x"].Calls; got != 3 {
		t.Fatalf("calls of the task and its resumed session and sub-agent: %d", got)
	}
	services := totals(t, u.st, "service")
	if got := services["Monitor"].Calls; got != 1 {
		t.Fatalf("watchdog service Monitor calls = %d, want 1", got)
	}
	if services["Front desk – sam"].Calls != 1 || services["unnamed"].Calls != 1 || services["worker"].Calls != 4 {
		t.Fatalf("services: %+v", services)
	}
	// a task recorded after its session's first calls still gets them
	if _, err := u.st.writer.Exec(`INSERT INTO tasks (id, title, session, updated) VALUES ('later', 't', 'later', '2026-11-06T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	names, _ := u.st.usageTaskNames(context.Background())
	if err := u.st.usageLedger().Relink(context.Background(), names); err != nil {
		t.Fatal(err)
	}
	if got := totals(t, u.st, "task")["later"].Calls; got != 1 {
		t.Fatalf("relinked: %d", got)
	}
}

func TestClaudeRunRecordsPerModelOnce(t *testing.T) {
	u, _ := usageFixture(t)
	previous := llmCallsPath
	t.Cleanup(func() { llmCallsPath = previous })
	state := t.TempDir()
	setUsagePath(state)
	u.cfg = usagePaths(u.host.home)
	u.Tracker = u.tracker()
	if err := u.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	var run claudeRun
	raw := `{"session_id":"abc","is_error":false,"result":"OK","modelUsage":{"claude-haiku-5-5":{"inputTokens":2,"outputTokens":4,"cacheReadInputTokens":36560,"cacheCreationInputTokens":8594}}}`
	if err := json.Unmarshal([]byte(raw), &run); err != nil {
		t.Fatal(err)
	}
	run.Record(filepath.Join(state, "llm-calls.jsonl"), "haiku-about")
	for range 2 {
		if err := u.ReadFiles(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	got := totals(t, u.st, "service")["haiku-about"]
	if got.Calls != 1 || got.Input != 2 || got.Output != 4 || got.CacheRead != 36560 || got.CacheWrite != 8594 {
		t.Fatalf("%+v", got)
	}
	if totals(t, u.st, "model")["claude-haiku-5-5"].Calls != 1 {
		t.Fatal("model not kept")
	}
}

func TestUsageRegistrationAndWatermark(t *testing.T) {
	want := factory.Plugin{Name: "plugins/usage", Version: "1", Commands: []string{"tokens"}, Ticks: []string{"transcripts"},
		Routes: []string{"GET /tokens", "GET /live/spend", "GET /ai-usage", "POST /ai-usage/order", "POST /ai-usage/remove"}}
	if got := usage.Plugin(); !reflect.DeepEqual(got, want) {
		t.Fatalf("manifest: %+v, want %+v", got, want)
	}
	u, _ := usageFixture(t)
	if builtinPlugins(DefaultPlugins(), u.host.home, tasksDB(u.host.home)).commands()["tokens"] == nil {
		t.Fatal("tokens missing from builtin commands")
	}
	loops := usageBackground(u.st, u.host.home).loops()
	if len(loops) != 1 {
		t.Fatalf("background loops: %d", len(loops))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	before := time.Now().UnixMilli()
	loops[0](ctx)
	if at := u.st.transcriptsRead.Load(); at < before || at > time.Now().UnixMilli() {
		t.Fatalf("transcript watermark = %d, started at %d", at, before)
	}
}

func TestUsageHostInventoryStreamsLocalAndRemote(t *testing.T) {
	oldLocal, oldInventory, oldPermanent := localHost, inventorySSH, permanentVMs
	t.Cleanup(func() { localHost, inventorySSH, permanentVMs = oldLocal, oldInventory, oldPermanent })
	localHost, inventorySSH = "factory-host", "vm-inventory"
	permanentVMs = map[string]bool{localHost: true, "review-worker-agents": true}
	u, _ := usageFixture(t)
	home := u.host.home
	t.Setenv("HOME", home)
	t.Setenv("PATH", filepath.Join(home, "bin")+":/usr/bin:/bin")
	t.Setenv("FIXTURE_LOCAL_MACHINE", localHost)
	remoteLog := `{"timestamp":"2026-11-02T13:50:40.000Z","type":"turn_context","payload":{"turn_id":"tu","model":"gpt-6.1-terra"}}
{"timestamp":"2026-11-02T13:50:42.000Z","type":"token_usage_record","payload":{"thread_id":"th","turn_id":"tu","response_id":"remote","usage":{"input_tokens":7,"output_tokens":3}}}
`
	writeFile(t, filepath.Join(home, "remote.jsonl"), remoteLog)
	writeFile(t, filepath.Join(home, ".codex", "sessions", "local.jsonl"), strings.ReplaceAll(remoteLog, `"remote"`, `"local"`))
	ssh := filepath.Join(home, "bin", "ssh")
	writeFile(t, ssh, `#!/bin/sh
if [ "$1" = vm-inventory ] && [ "$2" = 'ls --json' ]; then
  printf '{"vms":[{"vm_name":"review-worker-agents","comment":"permanent"},{"vm_name":"%s","comment":"local"}]}' "$FIXTURE_LOCAL_MACHINE"
elif [ "$7" = 'review-worker-agents`+exeVMHostSuffix+`' ] && [ "$8" = 'bash -s' ]; then
  cat >/dev/null
  cat "$HOME/remote.jsonl"
else
  exit 7
fi
`)
	if err := os.Chmod(ssh, 0o700); err != nil {
		t.Fatal(err)
	}
	machines, err := u.host.ListMachines(t.Context())
	want := []factory.Machine{{Name: "review-worker-agents", Comment: "permanent", Host: "review-worker-agents" + exeVMHostSuffix, Permanent: true},
		{Name: localHost, Comment: "local", Permanent: true}}
	if err != nil || !reflect.DeepEqual(machines, want) {
		t.Fatalf("inventory: %+v, %v; want %+v", machines, err, want)
	}
	if err := u.ReadCodex(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := totals(t, u.st, "service")
	if got["codex-review-worker-agents"].Total != 10 || got["codex-review"].Total != 10 || len(got) != 2 {
		t.Fatalf("stream totals: %+v", got)
	}
}

func TestUsageRouterConfiguration(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".local", "bin", "account-router")
	writeFile(t, path, "#!/bin/sh\n[ \"$1\" = key ] || exit 2\nprintf 'fixture-key\\n'\n")
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	source, admin, alternate := usageRouter(home)
	if source.URL != "http://127.0.0.1:2456/admin/usage" || admin.base != "http://127.0.0.1:2456" || alternate.base != "http://127.0.0.1:2455" {
		t.Fatalf("router addresses: %q %q %q", source.URL, admin.base, alternate.base)
	}
	for _, key := range []func(context.Context) (string, error){source.Key, admin.key, alternate.key} {
		if got, err := key(t.Context()); got != "fixture-key" || err != nil {
			t.Fatalf("configured router key: %q, %v", got, err)
		}
	}
}

func TestUsageRenameCounterFollowsTransaction(t *testing.T) {
	st := spendStore(t)
	ledger := st.usageLedger()
	if ledger.DB != st.db || ledger.Writer != st.writer {
		t.Fatal("accounting must reuse the service's read and write pools")
	}
	ctx := t.Context()
	rows := []usage.Row{{UID: "first", At: "2026-11-06T00:00:00.000Z", SessionID: "session", Session: "old", Output: 4}}
	if err := ledger.Save(ctx, rows, "", 0, "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.writer.Exec(`CREATE TRIGGER reject_position BEFORE INSERT ON llm_usage_positions
		WHEN NEW.position = 2 BEGIN SELECT RAISE(ABORT, 'fixture'); END`); err != nil {
		t.Fatal(err)
	}
	rename := &usage.Row{SessionID: "session", Session: "new", Service: "worker"}
	if err := ledger.Save(ctx, nil, "transcript", 2, rename.Session, rename); err == nil {
		t.Fatal("position write did not fail")
	}
	if got := totals(t, st, "session")["old"].Output; got != 4 || st.usageRenames.Load() != 0 {
		t.Fatalf("failed transaction: old total=%d, renames=%d", got, st.usageRenames.Load())
	}
	if err := ledger.Save(ctx, nil, "transcript", 3, rename.Session, rename); err != nil {
		t.Fatal(err)
	}
	if got := totals(t, st, "session")["new"].Output; got != 4 || st.usageRenames.Load() != 1 {
		t.Fatalf("committed transaction: new total=%d, renames=%d", got, st.usageRenames.Load())
	}
}

func TestCodexUsageFromAVM(t *testing.T) {
	u, _ := usageFixture(t)
	if _, err := u.st.writer.Exec(`INSERT INTO tasks (id, title, updated) VALUES ('t1', 't', '2026-11-06T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var (
		mu      sync.Mutex
		scripts []string
	)
	streamVM := func(_ context.Context, vm, script string, line func([]byte) error) error {
		mu.Lock()
		scripts = append(scripts, script)
		mu.Unlock()
		for _, l := range []string{
			`{"timestamp":"2026-11-02T13:50:40.000Z","ordinal":3,"type":"turn_context","payload":{"turn_id":"tu","model":"gpt-6.1-terra"}}`,
			`{"timestamp":"2026-11-02T13:50:42.000Z","ordinal":21,"type":"token_usage_record","payload":{"thread_id":"th","turn_id":"tu","response_id":"resp_1","usage":{"input_tokens":15118,"cached_input_tokens":9088,"cache_write_input_tokens":0,"output_tokens":90}}}`,
		} {
			if err := line([]byte(l)); err != nil {
				return err
			}
		}
		return nil
	}
	inventory := usageInventory{Host: u.host, machines: []factory.Machine{
		{Name: "some-vm", Comment: "t1: a comment", Host: "some-vm.example.com"},
		{Name: "review-worker-agents", Host: "review-worker-agents.example.com", Permanent: true},
		{Name: localHost, Permanent: true},
	}}
	u.Tracker = usage.NewStreamingTracker(u.cfg, u.st.usageLedger(), inventory, u.st.markTranscriptsRead, streamVM)
	for range 2 {
		if err := u.ReadCodex(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(scripts) != 6 {
		t.Fatalf("%d reads", len(scripts))
	}
	got := totals(t, u.st, "model")["gpt-6.1-terra"]
	if got.Calls != 1 || got.Input != 15118-9088 || got.CacheRead != 9088 || got.Output != 90 {
		t.Fatalf("%+v", got)
	}
	if want := "t1"; totals(t, u.st, "task")[want].Calls != 1 {
		t.Fatalf("task: %+v", totals(t, u.st, "task"))
	}
	// the second read of a VM asks only for logs changed since the first
	if s := scripts[3]; !strings.Contains(s, "-mmin -15") || strings.Contains(scripts[0], "-mmin") {
		t.Fatalf("scripts:\n%s\n%s", scripts[0], s)
	}
}

func TestUsageSortsByCostAndShowsUnpricedApart(t *testing.T) {
	u, projects := usageFixture(t)
	writeFile(t, filepath.Join(projects, "p", "a.jsonl"), named("a", "Monitor")+ // most tokens, all cache reads: $0.20
		reply("a", "m1", "claude-opus-5-5", 0, 1_000_000, 0, 0))
	writeFile(t, filepath.Join(projects, "p", "b.jsonl"), named("b", "Front desk")+ // far fewer tokens: $2.00, and 9 tokens unpriced
		reply("b", "m2", "claude-opus-5-5", 0, 0, 0, 100_000)+reply("b", "m3", "new-model", 1, 2, 3, 3))
	writeFile(t, filepath.Join(projects, "p", "c.jsonl"), named("c", "other")+reply("c", "m4", "new-model", 5, 0, 0, 5))
	if err := u.ReadFiles(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := u.st.usageTotals(context.Background(), url.Values{"by": {"service"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Keys["service"] != "Front desk" || got[1].Keys["service"] != "Monitor" || got[2].Keys["service"] != "worker" {
		t.Fatalf("order: %+v", got)
	}
	if got[0].CostUSD != 2 || got[0].UnpricedTokens != 9 || got[0].Total != 100_009 || got[1].CostUSD != 0.2 || got[2].UnpricedTokens != 10 {
		t.Fatalf("%+v", got)
	}
	var out bytes.Buffer
	print := func(rows []usage.Total) error {
		return usageConfig().RunTokens([]string{"-top", "1"}, &out, time.Now(), func(_ string, dst io.Writer) error {
			return json.NewEncoder(dst).Encode(rows)
		})
	}
	if err := print(got); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"cost_usd", "2.00", "TOTAL (all 3 lines)", "2.20", "estimate at list prices", "Unpriced: 19 tokens"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in:\n%s", want, &out)
		}
	}
	out.Reset()
	if err := print(got[2:]); err != nil {
		t.Fatal(err)
	}
	if f := strings.Fields(strings.Split(out.String(), "\n")[1]); f[0] != "worker" || f[1] != "unpriced" {
		t.Errorf("a wholly unpriced line showed a cost:\n%s", &out)
	}
}
