package frontdesk

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/factory/wire"
)

const (
	workerBackoffStart = 100 * time.Millisecond
	workerBackoffCap   = 5 * time.Second
	workerPingInterval = 30 * time.Second
	workerPingTimeout  = 10 * time.Second
)

type workerPipes struct{ in, out *os.File }

func (pipes workerPipes) Read(body []byte) (int, error)  { return pipes.in.Read(body) }
func (pipes workerPipes) Write(body []byte) (int, error) { return pipes.out.Write(body) }
func (pipes workerPipes) Close() error {
	_ = pipes.in.Close()
	return pipes.out.Close()
}

func runPluginWorker(registrations []Registration, args []string) {
	if len(args) == 1 && args[0] == pluginProbeCommand {
		if !runPluginIsolationProbe() {
			os.Exit(126)
		}
		return
	}
	worker, profile, ok := registeredWorker(registrations, args)
	if !ok {
		log.Fatal("unsupported plugin worker")
	}
	peer := worker.serve(workerPipes{in: os.Stdin, out: os.Stdout}, profile)
	<-peer.Done()
}

func registeredWorker(registrations []Registration, args []string) (*workerRegistration, string, bool) {
	if len(args) < 1 || len(args) > 2 {
		return nil, "", false
	}
	registration, ok := findModeRegistration(registrations, args[0])
	if !ok || registration.worker == nil {
		return nil, "", false
	}
	profile := ""
	if len(args) == 2 {
		profile = args[1]
		if profile == "" {
			return nil, "", false
		}
	}
	if !slices.Contains(registration.worker.profiles, profile) {
		return nil, "", false
	}
	return registration.worker, profile, true
}

func nextWorkerBackoff(previous time.Duration) time.Duration {
	return min(2*previous, workerBackoffCap)
}

type pluginChild struct {
	peer    *wire.Peer
	cmd     *exec.Cmd
	release func()
}

type pluginChildStarter func(context.Context, *exec.Cmd, wire.Handler) (*pluginChild, error)

func startPluginChild(ctx context.Context, cmd *exec.Cmd, handler wire.Handler) (*pluginChild, error) {
	return startPluginChildWith(ctx, cmd, handler, launchIsolatedPlugin, 0)
}

func startPluginChildWith(ctx context.Context, cmd *exec.Cmd, handler wire.Handler, launch func(context.Context, *exec.Cmd, *os.File, *os.File, int) error, fault int) (*pluginChild, error) {
	childIn, parentOut, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer func() { _ = childIn.Close() }()
	parentIn, childOut, err := os.Pipe()
	if err != nil {
		_ = parentOut.Close()
		return nil, err
	}
	defer func() { _ = childOut.Close() }()
	cmd.Stdin, cmd.Stdout = childIn, childOut
	pipes := workerPipes{in: parentIn, out: parentOut}
	release, err := startAdmittedPlugin(ctx, cmd, parentIn, childOut, launch, fault)
	if err != nil {
		_ = pipes.Close()
		return nil, err
	}
	return &pluginChild{wire.NewPeerContext(ctx, pipes, wire.Core, handler), cmd, release}, nil
}

func (child *pluginChild) stop() {
	_ = child.cmd.Process.Kill()
	child.peer.Close()
	child.wait()
	child.peer.Wait()
}

func (child *pluginChild) wait() {
	_ = child.cmd.Wait()
	child.release()
}

type pluginSupervisor struct {
	command      func() *exec.Cmd
	startChild   pluginChildStarter
	handler      wire.Handler
	descriptor   factory.Plugin
	init         any
	ctx          context.Context
	cancel       context.CancelFunc
	done         chan struct{}
	enabled      atomic.Bool
	mu           sync.Mutex
	changed      chan struct{}
	peer         *wire.Peer
	pingInterval time.Duration
	pingTimeout  time.Duration
}

func newPluginSupervisor(descriptor factory.Plugin, init any, handler wire.Handler, command func(context.Context) *exec.Cmd) *pluginSupervisor {
	ctx, cancel := context.WithCancel(context.Background())
	return &pluginSupervisor{
		startChild: startPluginChild,
		command:    func() *exec.Cmd { return command(ctx) },
		handler:    handler, descriptor: descriptor, init: init,
		ctx: ctx, cancel: cancel, done: make(chan struct{}), changed: make(chan struct{}),
		pingInterval: workerPingInterval, pingTimeout: workerPingTimeout,
	}
}

func (supervisor *pluginSupervisor) start() error {
	ready := make(chan error, 1)
	go supervisor.supervise(ready)
	if err := <-ready; err != nil {
		<-supervisor.done
		return fmt.Errorf("start plugin %s: %w", supervisor.descriptor.Name, err)
	}
	return nil
}

func (supervisor *pluginSupervisor) stop() {
	supervisor.enabled.Store(false)
	supervisor.cancel()
	<-supervisor.done
}

func (supervisor *pluginSupervisor) publish(peer *wire.Peer) {
	supervisor.mu.Lock()
	defer supervisor.mu.Unlock()
	supervisor.peer = peer
	close(supervisor.changed)
	supervisor.changed = make(chan struct{})
}

func (supervisor *pluginSupervisor) current() (*wire.Peer, <-chan struct{}) {
	supervisor.mu.Lock()
	defer supervisor.mu.Unlock()
	return supervisor.peer, supervisor.changed
}

func (supervisor *pluginSupervisor) handshake(peer *wire.Peer) error {
	ctx, cancel := context.WithTimeout(supervisor.ctx, 5*time.Second)
	defer cancel()
	var ready wire.Ready
	if _, code := peer.Call(ctx, wire.InitOp, supervisor.init, &ready); code != "" {
		return fmt.Errorf("handshake: %w", code)
	}
	if !compatibleWorker(supervisor.descriptor, ready) {
		return fmt.Errorf("incompatible worker descriptor or wire version")
	}
	return nil
}

func compatibleWorker(want factory.Plugin, ready wire.Ready) bool {
	got := ready.Descriptor
	return ready.Version == wire.Version && want.Name == got.Name && want.Version == got.Version && slices.Equal(want.Routes, got.Routes) &&
		slices.Equal(want.Ticks, got.Ticks) && slices.Equal(want.Commands, got.Commands)
}

func (supervisor *pluginSupervisor) supervise(initial chan<- error) {
	defer close(supervisor.done)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	backoff := workerBackoffStart
	for supervisor.ctx.Err() == nil {
		var ready atomic.Bool
		child, err := supervisor.startChild(supervisor.ctx, supervisor.command(), func(ctx context.Context, op wire.Operation, args json.RawMessage, emit wire.Emit) (any, wire.Code) {
			if !ready.Load() || !supervisor.enabled.Load() {
				return nil, wire.Unavailable
			}
			return supervisor.handler(ctx, op, args, emit)
		})
		if err == nil {
			err = supervisor.handshake(child.peer)
		}
		if err == nil {
			ready.Store(true)
			supervisor.publish(child.peer)
		}
		if initial != nil {
			initial <- err
			initial = nil
			if err != nil {
				if child != nil {
					child.stop()
				}
				return
			}
		}
		if err == nil {
			started := time.Now()
			supervisor.monitor(child.peer)
			ready.Store(false)
			supervisor.publish(nil)
			if time.Since(started) >= time.Minute {
				backoff = workerBackoffStart
			}
		}
		if child != nil {
			child.stop()
		}
		if supervisor.ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("plugin %s launch failed: %v", supervisor.descriptor.Name, err)
		}
		log.Printf("plugin %s unavailable; restarting in %s", supervisor.descriptor.Name, backoff)
		timer := time.NewTimer(backoff)
		select {
		case <-supervisor.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff = nextWorkerBackoff(backoff)
	}
}

func (supervisor *pluginSupervisor) monitor(peer *wire.Peer) {
	ticker := time.NewTicker(supervisor.pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-supervisor.ctx.Done():
			return
		case <-peer.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(supervisor.ctx, supervisor.pingTimeout)
			_, code := peer.Call(ctx, wire.PingOp, wire.Done{}, &wire.Done{})
			cancel()
			if code != "" {
				peer.Close()
				return
			}
		}
	}
}

func (supervisor *pluginSupervisor) run(ctx context.Context, id string) {
	for ctx.Err() == nil && supervisor.ctx.Err() == nil {
		peer, changed := supervisor.current()
		if peer != nil {
			var result wire.Done
			_, _ = peer.Call(ctx, wire.RunOp, wire.Run{Loop: id}, &result)
			if ctx.Err() == nil && supervisor.ctx.Err() == nil {
				peer.Close()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-supervisor.ctx.Done():
			return
		case <-changed:
		}
	}
}
