package frontdesk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

func TestRegistrationEffectsHost(t *testing.T) {
	ctx := context.Background()
	st, err := openStore(nil, ctx, filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	runtime := &effectsRuntime{}
	var got, other factory.Effects
	registration := func(name string, grant bool, target *factory.Effects) Registration {
		d := factory.Plugin{Name: name, Version: "1"}
		return NewRegistration(PluginSpec{Descriptor: d, EffectsHost: grant, Bind: func(c PluginContext) Binding { *target = c.Effects; return Binding{Descriptor: d} }})
	}
	regs := []Registration{registration("example/one", true, &got), registration("example/two", false, &other)}
	servicePlugins(regs, t.TempDir(), "", runtime)
	if got == nil || other != nil {
		t.Fatalf("opt in host=%v, other=%v", got, other)
	}
	if _, err := got.MessageExists(ctx, "m"); !errors.Is(err, errEffectsUnavailable) {
		t.Fatalf("before configuration: %v", err)
	}
	wakes := 0
	runtime.configure(pluginHost{store: st, recipientExists: func(id string) bool { return id == "desk" }, notify: func() { wakes++ }, spendApproval: st.ledgerUseForPlugin, releaseApproval: st.ledgerReleaseForPlugin})
	if !got.RecipientExists("desk") || got.RecipientExists("missing") {
		t.Fatal("recipient lookup")
	}
	msg := factory.InboxMessage{ID: "m", Recipient: "desk", Sender: "worker", Text: "hello", At: time.Now(), ReplyAgent: "agent", ReplyTo: "reply"}
	if err := got.AppendMessage(ctx, msg); err != nil {
		t.Fatal(err)
	}
	exists, err := got.MessageExists(ctx, "m")
	if err != nil || !exists || wakes != 1 {
		t.Fatalf("message exists=%v wakes=%d err=%v", exists, wakes, err)
	}
	rows := st.inbox(ctx, "desk")
	if len(rows) != 1 || rows[0].Crosstalk == nil || rows[0].Crosstalk.Message != "reply" {
		t.Fatalf("message: %+v", rows)
	}
	exists, done, err := got.TaskDone(ctx, "missing", time.Now())
	if err != nil || exists || done {
		t.Fatalf("task: %v %v %v", exists, done, err)
	}
	if err := st.appendRecord(ctx, "ledger", map[string]any{"id": "approval", "approval_statement": map[string]string{"feature": "task", "sig": "signature"}}); err != nil {
		t.Fatal(err)
	}
	statement, err := got.ReadApprovalStatement(ctx, "approval")
	if err != nil || !strings.Contains(string(statement), "signature") {
		t.Fatalf("statement %s: %v", statement, err)
	}
	spent, err := got.SpendApproval(ctx, "approval", "request")
	if err != nil || spent {
		t.Fatalf("first spend: %v %v", spent, err)
	}
	spent, err = got.SpendApproval(ctx, "approval", "request")
	if err != nil || !spent {
		t.Fatalf("repeat spend: %v %v", spent, err)
	}
	if err := got.ReleaseApproval(ctx, "approval", "wrong"); err == nil {
		t.Fatal("released another request's spend")
	}
	if err := got.ReleaseApproval(ctx, "approval", "request"); err != nil {
		t.Fatal(err)
	}
	runtime.close()
	if got.RecipientExists("desk") {
		t.Fatal("closed host returned recipient")
	}
	if err := got.AppendMessage(ctx, msg); !errors.Is(err, errEffectsUnavailable) {
		t.Fatalf("after close: %v", err)
	}
	if _, err := got.MessageExists(ctx, "m"); !errors.Is(err, errEffectsUnavailable) {
		t.Fatalf("MessageExists after close: %v", err)
	}
	if _, err := got.ReadApprovalStatement(ctx, "approval"); !errors.Is(err, errEffectsUnavailable) {
		t.Fatalf("ReadApprovalStatement after close: %v", err)
	}
	if _, _, err := got.TaskDone(ctx, "task", time.Now()); !errors.Is(err, errEffectsUnavailable) {
		t.Fatalf("TaskDone after close: %v", err)
	}
	if _, err := got.SpendApproval(ctx, "approval", "request"); !errors.Is(err, errEffectsUnavailable) {
		t.Fatalf("SpendApproval after close: %v", err)
	}
	if err := got.ReleaseApproval(ctx, "approval", "request"); !errors.Is(err, errEffectsUnavailable) {
		t.Fatalf("ReleaseApproval after close: %v", err)
	}
}

func TestRegistrationEffectsParity(t *testing.T) {
	type result struct {
		recipient, missing, before, after         bool
		statement                                 string
		task, done, absent, absentDone            bool
		first, second, afterRelease, wrongRelease bool
		inbox, wakes                              int
	}
	run := func(t *testing.T, registered bool) result {
		t.Helper()
		ctx := t.Context()
		st := testStore(t)
		if _, err := st.writer.ExecContext(ctx, `INSERT INTO tasks (id, title, updated) VALUES ('task', 'Task', '')`); err != nil {
			t.Fatal(err)
		}
		if err := st.appendRecord(ctx, "ledger", map[string]any{"id": "approval", "approval_statement": map[string]string{"feature": "task"}}); err != nil {
			t.Fatal(err)
		}
		var r result
		direct := pluginHost{store: st, recipientExists: func(id string) bool { return id == "desk" }, notify: func() { r.wakes++ }, spendApproval: st.ledgerUseForPlugin, releaseApproval: st.ledgerReleaseForPlugin}
		var host factory.Effects = direct
		if registered {
			runtime := &effectsRuntime{}
			descriptor := factory.Plugin{Name: "example/parity", Version: "1"}
			reg := NewRegistration(PluginSpec{Descriptor: descriptor, EffectsHost: true, Bind: func(c PluginContext) Binding { host = c.Effects; return Binding{Descriptor: descriptor} }})
			servicePlugins([]Registration{reg}, t.TempDir(), "", runtime)
			if host == nil {
				t.Fatal("missing effects host")
			}
			runtime.configure(direct)
			defer runtime.close()
		}
		r.recipient, r.missing = host.RecipientExists("desk"), host.RecipientExists("other")
		var err error
		r.before, err = host.MessageExists(ctx, "message")
		if err != nil {
			t.Fatal(err)
		}
		err = host.AppendMessage(ctx, factory.InboxMessage{ID: "message", Recipient: "desk", Sender: "worker", Text: "hello", At: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ReplyAgent: "agent", ReplyTo: "reply"})
		if err != nil {
			t.Fatal(err)
		}
		r.after, err = host.MessageExists(ctx, "message")
		if err != nil {
			t.Fatal(err)
		}
		r.inbox = len(st.inbox(ctx, "desk"))
		statement, err := host.ReadApprovalStatement(ctx, "approval")
		if err != nil {
			t.Fatal(err)
		}
		r.statement = string(statement)
		r.task, r.done, err = host.TaskDone(ctx, "task", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		r.absent, r.absentDone, err = host.TaskDone(ctx, "absent", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		r.first, err = host.SpendApproval(ctx, "approval", "first")
		if err != nil {
			t.Fatal(err)
		}
		r.second, err = host.SpendApproval(ctx, "approval", "second")
		if err != nil {
			t.Fatal(err)
		}
		r.wrongRelease = host.ReleaseApproval(ctx, "approval", "second") != nil
		if err = host.ReleaseApproval(ctx, "approval", "first"); err != nil {
			t.Fatal(err)
		}
		r.afterRelease, err = host.SpendApproval(ctx, "approval", "second")
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	direct, registered := run(t, false), run(t, true)
	if direct != registered {
		t.Fatalf("direct = %+v; registration = %+v", direct, registered)
	}
	if !registered.recipient || registered.missing || registered.before || !registered.after || registered.inbox != 1 || registered.wakes != 1 || !registered.task || registered.done || registered.absent || registered.absentDone || registered.first || !registered.second || !registered.wrongRelease || registered.afterRelease || registered.statement != `{"feature":"task"}` {
		t.Fatalf("unexpected effects: %+v", registered)
	}
}

func TestRegistrationEffectsConcurrentApprovalSpend(t *testing.T) {
	ctx := t.Context()
	st := testStore(t)
	if err := st.appendRecord(ctx, "ledger", map[string]any{"id": "approval"}); err != nil {
		t.Fatal(err)
	}
	runtime := &effectsRuntime{}
	var host factory.Effects
	descriptor := factory.Plugin{Name: "example/concurrent", Version: "1"}
	reg := NewRegistration(PluginSpec{Descriptor: descriptor, EffectsHost: true, Bind: func(c PluginContext) Binding { host = c.Effects; return Binding{Descriptor: descriptor} }})
	servicePlugins([]Registration{reg}, t.TempDir(), "", runtime)
	d := newDeliverer(st, "desk", "", "", "")
	s := newServer(config{store: st, desksDir: t.TempDir()})
	configureServiceEffects(runtime, st, d, s)
	defer runtime.close()
	const count = 12
	type outcome struct {
		reused bool
		err    error
	}
	results := make(chan outcome, count)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			reused, err := host.SpendApproval(ctx, "approval", fmt.Sprintf("request-%d", i))
			results <- outcome{reused, err}
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)
	fresh := 0
	for r := range results {
		if r.err != nil {
			if r.reused || r.err.Error() != "approval approval is already used or revoked" {
				t.Errorf("unexpected spend outcome: reused=%v err=%v", r.reused, r.err)
			}
		} else if !r.reused {
			fresh++
		}
	}
	if fresh != 1 {
		t.Fatalf("fresh spends = %d, want 1", fresh)
	}
	lines := ledgerOf(t, st)
	if len(lines) != 2 || lines[1]["used"] != "approval" {
		t.Fatalf("ledger after concurrent spend: %v", lines)
	}
}

func TestRegistrationEffectsServiceWiring(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	st, err := openHomeStore(nil, ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	runtime := &effectsRuntime{}
	var host factory.Effects
	descriptor := factory.Plugin{Name: "example/service", Version: "1"}
	reg := NewRegistration(PluginSpec{Descriptor: descriptor, EffectsHost: true, Bind: func(c PluginContext) Binding { host = c.Effects; return Binding{Descriptor: descriptor} }})
	servicePlugins([]Registration{reg}, home, "", runtime)
	if host == nil {
		t.Fatal("missing effects host")
	}
	d := newDeliverer(st, "desk", "", "", "")
	s := newServer(config{store: st, desksDir: home})
	configureServiceEffects(runtime, st, d, s)
	if err := st.appendRecord(ctx, "ledger", map[string]any{"id": "approval"}); err != nil {
		t.Fatal(err)
	}
	err = serveWithCapabilities(runtime, nil, func() error {
		if err := host.AppendMessage(ctx, factory.InboxMessage{ID: "message", Recipient: "desk", Sender: "worker", Text: "hello", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-d.wake:
		default:
			t.Fatal("message did not wake deliverer")
		}
		spent, err := host.SpendApproval(ctx, "approval", "first")
		if err != nil || spent {
			t.Fatalf("first spend: %v, %v", spent, err)
		}
		spent, err = host.SpendApproval(ctx, "approval", "second")
		if err != nil || !spent {
			t.Fatalf("second spend: %v, %v", spent, err)
		}
		if err := host.ReleaseApproval(ctx, "approval", "first"); err != nil {
			t.Fatal(err)
		}
		spent, err = host.SpendApproval(ctx, "approval", "second")
		if err != nil || spent {
			t.Fatalf("spend after release: %v, %v", spent, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.MessageExists(ctx, "message"); !errors.Is(err, errEffectsUnavailable) {
		t.Fatalf("after service shutdown: %v", err)
	}
}

// observedEffectContext reports when database/sql checks the blocked effect's context.
type observedEffectContext struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func (c *observedEffectContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

// Exercise the real serve path with an effect held across signal shutdown.
func TestProductionEffectsShutdown(t *testing.T) {
	if os.Getenv("EFFECTS_SHUTDOWN_CHILD") == "1" {
		var host factory.Effects
		inflight := make(chan error, 1)
		returned := make(chan struct{})
		recorded := make(chan error, 1)
		descriptor := factory.Plugin{Name: "example/shutdown", Version: "1", Ticks: []string{"run"}}
		reg := NewRegistration(PluginSpec{Descriptor: descriptor, EffectsHost: true, Bind: func(c PluginContext) Binding {
			host = c.Effects
			return Binding{Descriptor: descriptor, Run: func(context.Context, string) {
				ctx := context.Background()
				if _, err := host.MessageExists(ctx, "before"); err != nil {
					inflight <- fmt.Errorf("before shutdown: %w", err)
					return
				}
				runtime := host.(*effectsHost).runtime
				writer := runtime.host.store.writer
				conn, err := writer.Conn(ctx)
				if err != nil {
					inflight <- err
					return
				}
				defer conn.Close()
				effectCtx := &observedEffectContext{Context: ctx, waiting: make(chan struct{})}
				result := make(chan error, 1)
				go func() {
					result <- host.AppendMessage(effectCtx, factory.InboxMessage{ID: "overlap", Recipient: "desk", Sender: "worker", Text: "hello", At: time.Now()})
				}()
				select {
				case <-effectCtx.waiting:
				case <-time.After(10 * time.Second):
					inflight <- errors.New("effect did not reach busy writer")
					return
				}
				if err := os.WriteFile(filepath.Join(c.Home, "ready"), []byte("ready"), 0600); err != nil {
					inflight <- err
					return
				}
				<-stopping
				_ = conn.Close()
				inflight <- <-result
				<-returned
				if _, err := host.MessageExists(ctx, "after"); !errors.Is(err, errEffectsUnavailable) {
					recorded <- fmt.Errorf("after shutdown: %v", err)
					return
				}
				recorded <- os.WriteFile(filepath.Join(c.Home, "result"), []byte("unavailable"), 0600)
			}}
		}})
		composition := OpenComposition()
		composition.Registrations = append(composition.Registrations, reg)
		composition.Manifest = append(composition.Manifest, ManifestEntry{Descriptor: descriptor})
		os.Args = []string{"frontdesk-service", "serve"}
		MainComposition(composition)
		err := <-inflight
		if err != nil && !errors.Is(err, errEffectsUnavailable) {
			t.Fatalf("in-flight effect: %v", err)
		}
		close(returned)
		if err := <-recorded; err != nil {
			t.Fatal(err)
		}
		return
	}
	home := t.TempDir()
	key := filepath.Join(home, ".config", "frontdesk-service", "key")
	if err := os.MkdirAll(filepath.Dir(key), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, []byte("test-key"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "/proc/self/exe", "-test.run=^TestProductionEffectsShutdown$")
	cmd.Env = []string{"HOME=" + home, "PATH=" + home, "EFFECTS_SHUTDOWN_CHILD=1", "FRONTDESK_ADDR=127.0.0.1:0", "HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1", "NO_PROXY=127.0.0.1,localhost"}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	deadline := time.After(30 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(home, "ready")); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("child exited before ready: %v\n%s", err, &output)
		case <-deadline:
			_ = cmd.Process.Kill()
			<-done
			t.Fatalf("child did not become ready: %s", &output)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("child shutdown: %v\n%s", err, &output)
		}
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("child shutdown timed out: %s", &output)
	}
	result, err := os.ReadFile(filepath.Join(home, "result"))
	if err != nil || string(result) != "unavailable" {
		t.Fatalf("shutdown result %q: %v\n%s", result, err, &output)
	}
}

// Shutdown stops new effects at once and waits for in-flight ones only up to effectsDrain.
func TestEffectsCloseBoundedByStuckCall(t *testing.T) {
	old := effectsDrain
	effectsDrain = 50 * time.Millisecond
	defer func() { effectsDrain = old }()
	runtime := &effectsRuntime{}
	runtime.configure(pluginHost{})
	host := runtime.newHost()
	runtime.mu.RLock() // a call that never returns
	defer runtime.mu.RUnlock()
	done := make(chan struct{})
	go func() { runtime.close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("close blocked on a stuck effect")
	}
	if _, err := host.MessageExists(context.Background(), "m"); !errors.Is(err, errEffectsUnavailable) {
		t.Fatalf("effect after close: %v", err)
	}
}
