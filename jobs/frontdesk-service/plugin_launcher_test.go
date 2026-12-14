package frontdesk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory/wire"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/slack"
	"golang.org/x/sys/unix"
)

func startUngatedFixtureChild(ctx context.Context, cmd *exec.Cmd, handler wire.Handler) (*pluginChild, error) {
	return startPluginChildWith(ctx, cmd, handler, func(_ context.Context, cmd *exec.Cmd, _, _ *os.File, _ int) error {
		cmd.Env, cmd.Dir = []string{"LANG=C"}, "/"
		if cmd.SysProcAttr == nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{}
		}
		cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
		return cmd.Start()
	}, 0)
}

// An image the host will not exec at all is a fault, not a namespace refusal.
func TestPluginProbeImageDenied(t *testing.T) {
	self, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "image")
	if err := os.WriteFile(path, self, 0o600); err != nil {
		t.Fatal(err)
	}
	err = probePluginImage(path)
	if err == nil || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		t.Fatalf("a non-executable image must fail the probe without a refusal errno: %v", err)
	}
}

// Where isolation works, the probe must succeed, or a broken probe could turn
// real launcher failures into skips.
func TestPluginNamespaceProbe(t *testing.T) {
	requirePluginIsolation(t)
	if err := probePluginNamespaceSetup(); err != nil {
		t.Fatalf("namespace probe on a host that isolates: %v", err)
	}
}

func TestPluginNamespacePolicyRefusal(t *testing.T) {
	for _, test := range []struct {
		name, stage string
		errno       syscall.Errno
		probe       error
		want        syscall.Errno
	}{
		{"namespace refusal", pluginStartStage, syscall.EPERM, syscall.EPERM, syscall.EPERM},
		{"mapping refusal", pluginStartStage, syscall.EACCES, syscall.EACCES, syscall.EACCES},
		{"exec refusal", pluginStartStage, syscall.EACCES, syscall.ENOENT, 0},
		{"different refusal", pluginStartStage, syscall.EPERM, syscall.EACCES, 0},
		{"other errno", pluginStartStage, syscall.EINVAL, syscall.EINVAL, 0},
		{"other namespace stage", "namespaces", syscall.EPERM, syscall.EPERM, 0},
		{"mount refusal", "private mounts", syscall.EPERM, syscall.EPERM, 0},
		{"seccomp refusal", "seccomp", syscall.EACCES, syscall.EACCES, 0},
		{"platform failure", "platform", syscall.EPERM, syscall.EPERM, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := &pluginLaunchError{test.stage, &os.PathError{Op: "fork/exec", Path: pluginWorkerImage, Err: test.errno}}
			if got := pluginNamespacePolicyRefusal(err, func() error { return test.probe }); got != test.want {
				t.Errorf("classification of %v with probe %v: got %d, want %d", err, test.probe, got, test.want)
			}
		})
	}
}

func TestPluginIsolationPreflight(t *testing.T) {
	requirePluginIsolation(t)
}

type isolationFixtureRequest struct {
	Files []string
	URL   string
	Hash  string
}

type isolationFixtureReply struct {
	Error string
}

func executableHash(path string) (string, error) {
	image, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer image.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, image); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func isolationThreadChecks(request isolationFixtureRequest) error {
	for _, path := range request.Files {
		if file, err := os.Open(path); !errors.Is(err, os.ErrNotExist) {
			if err == nil {
				_ = file.Close()
			}
			return fmt.Errorf("open %s: got %v, want ENOENT", path, err)
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("stat %s: got %v, want ENOENT", path, err)
		}
	}
	if _, err := unix.FcntlInt(pluginProbeExtraFD, unix.F_GETFD, 0); !errors.Is(err, unix.EBADF) {
		return fmt.Errorf("inherited descriptor: %v", err)
	}
	for _, family := range []int{unix.AF_INET, unix.AF_INET6, unix.AF_UNIX} {
		for _, kind := range []int{unix.SOCK_STREAM, unix.SOCK_DGRAM} {
			if fd, err := unix.Socket(family, kind, 0); !errors.Is(err, unix.EPERM) {
				if err == nil {
					_ = unix.Close(fd)
				}
				return fmt.Errorf("socket family=%d type=%d: %v", family, kind, err)
			}
		}
	}
	if pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0); !errors.Is(err, unix.EPERM) {
		if err == nil {
			_ = unix.Close(pair[0])
			_ = unix.Close(pair[1])
		}
		return fmt.Errorf("socketpair: %v", err)
	}
	if err := unix.Exec("/worker", []string{"/worker", "handover-capable"}, os.Environ()); !errors.Is(err, unix.EPERM) {
		return fmt.Errorf("exec worker: %v", err)
	}
	return nil
}

func isolationFixtureChecks(request isolationFixtureRequest) error {
	if cwd, err := os.Getwd(); err != nil || cwd != "/" || !slices.Equal(os.Environ(), []string{"LANG=C"}) {
		return errors.New("unexpected working directory or environment")
	}
	entries, err := os.ReadDir("/")
	if err != nil || len(entries) != 2 || entries[0].Name() != "tmp" || entries[1].Name() != "worker" {
		return fmt.Errorf("unexpected root entries: %v (%v)", entries, err)
	}
	if hash, err := executableHash("/worker"); err != nil || hash != request.Hash {
		return fmt.Errorf("worker image does not match the pinned generation: %v", err)
	}
	if fd, err := unix.Open("/worker", unix.O_WRONLY, 0); !errors.Is(err, unix.EROFS) {
		if err == nil {
			_ = unix.Close(fd)
		}
		return fmt.Errorf("open image for writing: %v", err)
	}
	if fd, err := unix.Open("/outside", unix.O_CREAT|unix.O_WRONLY, 0600); !errors.Is(err, unix.EROFS) {
		if err == nil {
			_ = unix.Close(fd)
		}
		return fmt.Errorf("write outside scratch: %v", err)
	}
	type threadResult struct {
		id  int
		err error
	}
	const threadCount = 4
	ready := make(chan struct{}, threadCount)
	result := make(chan threadResult, threadCount)
	start := make(chan struct{})
	for range threadCount {
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			ready <- struct{}{}
			<-start
			result <- threadResult{unix.Gettid(), isolationThreadChecks(request)}
		}()
	}
	for range threadCount {
		<-ready
	}
	close(start)
	threads := make(map[int]bool)
	for range threadCount {
		if check := <-result; check.err != nil {
			return check.err
		} else {
			threads[check.id] = true
		}
	}
	if len(threads) != threadCount {
		return fmt.Errorf("checks ran on %d distinct threads, want %d", len(threads), threadCount)
	}
	client := &http.Client{Transport: &http.Transport{}, Timeout: time.Second}
	if response, err := client.Get(request.URL); !errors.Is(err, unix.EPERM) {
		if err == nil {
			_ = response.Body.Close()
		}
		return fmt.Errorf("localhost canary: %v", err)
	}
	for _, address := range []string{"/tmp/canary.sock", "@frontdesk-isolation-canary"} {
		if conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(context.Background(), "unix", address); !errors.Is(err, unix.EPERM) {
			if err == nil {
				_ = conn.Close()
			}
			return fmt.Errorf("unix dial %s: %v", address, err)
		}
	}
	scratch, err := os.Create("/tmp/bounded")
	if err != nil {
		return err
	}
	defer scratch.Close()
	block := make([]byte, 1<<20)
	for range 8 {
		if _, err := scratch.Write(block); err != nil {
			return fmt.Errorf("write within scratch quota: %w", err)
		}
	}
	if _, err := scratch.Write(block); !errors.Is(err, unix.ENOSPC) {
		return fmt.Errorf("write beyond 8 MiB of scratch: %v", err)
	}
	return nil
}

func init() {
	if slices.Contains(os.Args, "isolation-fault-fixture") {
		_, _ = io.WriteString(os.Stdout, "plugin init ran")
		if marker := os.Args[len(os.Args)-1]; marker != "isolation-fault-fixture" {
			_ = os.WriteFile(marker, []byte("plugin init ran"), 0600)
		}
	}
}

func TestPluginIsolationFixtureChild(t *testing.T) {
	if !slices.Contains(os.Args, "isolation-fixture") {
		return
	}
	peer := wire.NewPeer(workerPipes{in: os.Stdin, out: os.Stdout}, wire.Worker, func(_ context.Context, op wire.Operation, raw json.RawMessage, _ wire.Emit) (any, wire.Code) {
		request, code := wire.Decode[isolationFixtureRequest](raw)
		if op != wire.PingOp || code != "" {
			return nil, wire.BadFrame
		}
		if err := isolationFixtureChecks(request); err != nil {
			return isolationFixtureReply{Error: err.Error()}, ""
		}
		return isolationFixtureReply{}, ""
	})
	<-peer.Done()
	os.Exit(0)
}

func TestPluginIsolationBoundary(t *testing.T) {
	requirePluginIsolation(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LISTEN_FDS", "2")
	var hits atomic.Int32
	canary := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(canary.Close)
	response, err := canary.Client().Get(canary.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	request := isolationFixtureRequest{URL: canary.URL}
	for _, name := range []string{"core-owned", "another-plugin"} {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != name {
			t.Fatalf("core control read: %q, %v", data, err)
		}
		request.Files = append(request.Files, path, "."+path, "../.."+path)
	}
	opened, err := os.Open(request.Files[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = opened.Close() })
	request.Files = append(request.Files, "/proc/self/fd/64", "/proc/1/fd/64", fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), opened.Fd()),
		"/proc/self/root", "/sys", "/run", "/dev", "/etc", "/home")
	request.Hash, err = executableHash("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/proc/self/exe", "-test.run=^TestPluginIsolationFixtureChild$", "--", "isolation-fixture")
	cmd.ExtraFiles = make([]*os.File, pluginProbeExtraFD-3)
	cmd.ExtraFiles[len(cmd.ExtraFiles)-1] = opened
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	child, err := startPluginChild(ctx, cmd, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer child.stop()
	var result isolationFixtureReply
	if _, code := child.peer.Call(ctx, wire.PingOp, request, &result); code != "" || result.Error != "" {
		t.Fatalf("fixture response %q, %s", result.Error, code)
	}
	if hits.Load() != 1 {
		t.Fatalf("canary got %d hits, want only the core control", hits.Load())
	}
}

func TestPluginLaunchAdmission(t *testing.T) {
	requirePluginIsolation(t)
	t.Setenv("HOME", t.TempDir())
	start := func(ctx context.Context) (*pluginChild, error) {
		cmd := exec.CommandContext(ctx, "/proc/self/exe", "-test.run=^TestPluginIsolationFixtureChild$", "--", "isolation-fixture")
		return startPluginChild(ctx, cmd, nil)
	}
	type launchResult struct {
		child *pluginChild
		err   error
	}
	results := make(chan launchResult, pluginLaunchLimit)
	for range pluginLaunchLimit {
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			child, err := start(t.Context())
			results <- launchResult{child, err}
			if child != nil {
				<-child.peer.Done()
			}
		}()
	}
	var stops []func()
	var launchErr error
	for range pluginLaunchLimit {
		result := <-results
		if result.err != nil {
			launchErr = result.err
			continue
		}
		stop := sync.OnceFunc(result.child.stop)
		t.Cleanup(stop)
		stops = append(stops, stop)
	}
	if launchErr != nil {
		t.Fatal(launchErr)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	child, err := start(ctx)
	if child != nil {
		child.stop()
	}
	if child != nil || !errors.Is(err, wire.Overload) || ctx.Err() != context.DeadlineExceeded {
		t.Fatalf("extra launch must wait for its deadline: child=%v err=%v context=%v", child != nil, err, ctx.Err())
	}
	stops[0]()
	child, err = start(t.Context())
	if err != nil {
		t.Fatalf("launch after a worker exits: %v", err)
	}
	defer child.stop()
}

func TestPluginBootstrapFailures(t *testing.T) {
	requirePluginIsolation(t)
	for step, name := range pluginLaunchStages {
		if step == 0 {
			continue
		}
		t.Run(name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "plugin-ran")
			cmd := exec.CommandContext(t.Context(), "/proc/self/exe", "-test.run=^$", "--", "isolation-fault-fixture", marker)
			child, err := startPluginChildWith(t.Context(), cmd, nil, launchIsolatedPlugin, step)
			if child != nil {
				child.stop()
				t.Fatal("unconfirmed child got a wire peer")
			}
			var status *pluginLaunchError
			if !errors.As(err, &status) || status.step != name || !errors.Is(err, syscall.ECANCELED) {
				t.Fatalf("wanted fatal bootstrap status for %s, got %v", name, err)
			}
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("plugin init ran outside the launcher: %v", err)
			}
		})
	}
}

func TestPluginIsolationGate(t *testing.T) {
	for _, test := range []struct{ id, reason string }{
		{slack.ID, ""},
	} {
		t.Run(test.id, func(t *testing.T) {
			config := fmt.Sprintf("[plugins.%q]\nmode = 'process'\n", test.id)
			modes, err := parseFactoryModes(DefaultPlugins(), "fixture", strings.NewReader(config))
			if err != nil {
				t.Fatal(err)
			}
			var checks int
			pass := func(context.Context) error { checks++; return nil }
			err = admitFactoryProcesses(DefaultPlugins(), t.Context(), modes, pass)
			if test.reason != "" {
				if checks != 0 || err == nil || !strings.Contains(err.Error(), test.id) || !strings.Contains(err.Error(), test.reason) {
					t.Fatalf("wanted an egress refusal without launching, got %v (%d preflights)", err, checks)
				}
			} else if err != nil || checks != 1 {
				t.Fatalf("qualified plugin refused: %v (%d preflights)", err, checks)
			}
			failed := errors.New("fixture: isolation unavailable")
			err = admitFactoryProcesses(DefaultPlugins(), t.Context(), modes, func(context.Context) error { return failed })
			if err == nil || (test.reason == "" && !errors.Is(err, failed)) {
				t.Fatalf("plugin admitted with failed preflight: %v", err)
			}
			if err := admitFactoryProcesses(DefaultPlugins(), t.Context(), map[string]string{test.id: "in-process"}, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}
