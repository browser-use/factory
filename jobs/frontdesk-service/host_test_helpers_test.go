package frontdesk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func processTestMux(t *testing.T, binding pluginBinding) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := (pluginRegistry{binding}).mountAdmin(mux); err != nil {
		t.Fatal(err)
	}
	return mux
}

func processTestPost(mux http.Handler, env, body string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/security-watch/"+env, strings.NewReader(body)))
	return response
}

func processTestStartLoops(ctx context.Context, binding pluginBinding) <-chan struct{} {
	loops := (pluginRegistry{binding}).loops()
	stopped := make(chan struct{}, len(loops))
	for _, run := range loops {
		go func() {
			run(ctx)
			stopped <- struct{}{}
		}()
	}
	return stopped
}

const pluginStartStage = "namespace creation or exec"

var pluginIsolationCheck = sync.OnceValues(func() (error, syscall.Errno) {
	err := requireQualifiedPluginLauncher(context.Background())
	return err, pluginNamespacePolicyRefusal(err, probePluginNamespaceSetup)
})

func requirePluginIsolation(t *testing.T) {
	t.Helper()
	err, refusal := pluginIsolationCheck()
	if refusal != 0 {
		t.Skipf("plugin isolation bootstrap namespace creation or UID/GID mapping: %v (errno %d); the gate refuses process mode on this host", refusal, refusal)
	}
	if err != nil {
		t.Fatalf("plugin isolation preflight: %v", err)
	}
}

func pluginNamespacePolicyRefusal(err error, probe func() error) syscall.Errno {
	var failure *pluginLaunchError
	if !errors.As(err, &failure) || failure.step != pluginStartStage {
		return 0
	}
	var errno syscall.Errno
	if !errors.As(failure.err, &errno) || (errno != syscall.EPERM && errno != syscall.EACCES) {
		return 0
	}
	if !errors.Is(probe(), errno) {
		return 0
	}
	return errno
}

// probePluginNamespaceSetup execs this test image the way the launcher does
// (fd 3, LANG=C, cwd /) and runs no tests: first without namespaces, where any
// failure is a fault, then in all five namespaces with the same ID maps, where
// a host that refuses that step returns the launcher's errno.
func probePluginNamespaceSetup() error { return probePluginImage("/proc/self/exe") }

func probePluginImage(path string) error {
	image, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("namespace probe image: %v", err)
	}
	defer func() { _ = image.Close() }()
	// %v, not %w: a failure without namespaces must fail the test, never match a refusal.
	if err := runPluginProbe(image, &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}); err != nil {
		return fmt.Errorf("namespace probe control: %v", err)
	}
	return runPluginProbe(image, &syscall.SysProcAttr{
		Pdeathsig:   syscall.SIGKILL,
		Cloneflags:  unix.CLONE_NEWUSER | unix.CLONE_NEWNS | unix.CLONE_NEWNET | unix.CLONE_NEWPID | unix.CLONE_NEWIPC,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Geteuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getegid(), Size: 1}},
	})
}

// Start can block past the deadline; a late result fails the test, never
// skips it. A child stuck inside Start has no PID yet, so it ends with the
// test process.
func runPluginProbe(image *os.File, attr *syscall.SysProcAttr) error {
	ctx, cancel := context.WithTimeout(context.Background(), pluginLaunchTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, pluginWorkerImage, "-test.run=^$")
	cmd.ExtraFiles = []*os.File{image}
	cmd.Env = []string{"LANG=C"}
	cmd.Dir = "/"
	cmd.SysProcAttr = attr
	result := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // Pdeathsig follows the thread that started the child
		defer runtime.UnlockOSThread()
		result <- cmd.Run()
	}()
	select {
	case err := <-result:
		if ctx.Err() != nil {
			return fmt.Errorf("namespace probe: %w", ctx.Err())
		}
		return err
	case <-ctx.Done():
		return fmt.Errorf("namespace probe: %w", ctx.Err())
	}
}
