package frontdesk

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory/wire"
	"golang.org/x/sys/unix"
)

const (
	pluginWorkerCommand = "plugin-worker"
	pluginLaunchCommand = "plugin-launch"
	pluginProbeCommand  = "isolation-probe"
	pluginWorkerImage   = "/proc/self/fd/3"
	pluginLaunchTimeout = 5 * time.Second

	// One shared pool for staged workers, sized for the two daemon workers plus two transient launches.
	pluginLaunchLimit = 4
)

var pluginLaunchSlots = make(chan struct{}, pluginLaunchLimit)

func startAdmittedPlugin(ctx context.Context, cmd *exec.Cmd, stdout, childOut *os.File, launch func(context.Context, *exec.Cmd, *os.File, *os.File, int) error, fault int) (func(), error) {
	select {
	case <-ctx.Done():
		return nil, &pluginLaunchError{"admission", wire.Overload}
	case pluginLaunchSlots <- struct{}{}:
	}
	release := func() { <-pluginLaunchSlots }
	started := false
	defer func() {
		if !started {
			release()
		}
	}()
	if ctx.Err() != nil {
		return nil, &pluginLaunchError{"admission", wire.Overload}
	}
	if err := launch(ctx, cmd, stdout, childOut, fault); err != nil {
		return nil, err
	}
	started = true
	return release, nil
}

func newPluginWorkerCommand(ctx context.Context, id string, profile ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, pluginWorkerImage, pluginWorkerCommand)
	cmd.Args = append(cmd.Args, id)
	cmd.Args = append(cmd.Args, profile...)
	return cmd
}

var pluginLaunchStages = [...]string{
	"confirmed", "contract", "parent death", "namespaces", "private mounts", "root mount",
	"scratch mount", "pin worker", "read-only worker", "pivot", "detach", "read-only root",
	"descriptors", "capabilities", "no_new_privs", "seccomp",
}

type pluginLaunchError struct {
	step string
	err  error
}

func (failure *pluginLaunchError) Error() string {
	return fmt.Sprintf("plugin isolation bootstrap %s: %v", failure.step, failure.err)
}

func (failure *pluginLaunchError) Unwrap() error { return failure.err }

func pluginNamespaceIDs() (string, error) {
	var ids []string
	for _, kind := range []string{"user", "mnt", "net", "pid", "ipc"} {
		var info unix.Stat_t
		if err := unix.Stat("/proc/self/ns/"+kind, &info); err != nil {
			return "", err
		}
		ids = append(ids, strconv.FormatUint(info.Ino, 10))
	}
	return strings.Join(ids, ","), nil
}

func readPluginLaunchStatus(pipe io.Reader) error {
	var status [7]byte
	if _, err := io.ReadFull(pipe, status[:]); err != nil {
		return &pluginLaunchError{"status", err}
	}
	step := int(status[4])
	number := syscall.Errno(binary.LittleEndian.Uint16(status[5:]))
	if string(status[:4]) != "FCP\x01" || step >= len(pluginLaunchStages) || (step == 0) != (number == 0) {
		return &pluginLaunchError{"status", errors.New("invalid bootstrap record")}
	}
	if step != 0 {
		return &pluginLaunchError{pluginLaunchStages[step], number}
	}
	return nil
}

func launchIsolatedPlugin(ctx context.Context, cmd *exec.Cmd, stdout, childOut *os.File, fault int) error {
	if nativePluginLauncherState() != 0 {
		return &pluginLaunchError{"platform", errors.New("requires a native Linux glibc/cgo launcher")}
	}
	namespaces, err := pluginNamespaceIDs()
	if err != nil {
		return &pluginLaunchError{"namespaces", err}
	}
	image, err := os.Open("/proc/self/exe")
	if err != nil {
		return &pluginLaunchError{"pin worker", err}
	}
	defer func() { _ = image.Close() }()
	root, err := os.MkdirTemp("/tmp", "frontdesk-worker-")
	if err != nil {
		return &pluginLaunchError{"root mount", err}
	}
	defer func() { _ = os.Remove(root) }()
	cmd.Path = pluginWorkerImage
	cmd.Args = append([]string{"frontdesk-service", pluginLaunchCommand, root, namespaces, strconv.Itoa(fault)}, cmd.Args[1:]...)
	cmd.ExtraFiles = append([]*os.File{image}, cmd.ExtraFiles...)
	cmd.Env = []string{"LANG=C"}
	cmd.Dir = "/"
	cmd.Stderr = nil
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Cloneflags = unix.CLONE_NEWUSER | unix.CLONE_NEWNS | unix.CLONE_NEWNET | unix.CLONE_NEWPID | unix.CLONE_NEWIPC
	cmd.SysProcAttr.UidMappings = []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Geteuid(), Size: 1}}
	cmd.SysProcAttr.GidMappings = []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getegid(), Size: 1}}
	if err := cmd.Start(); err != nil {
		return &pluginLaunchError{"namespace creation or exec", err}
	}
	_ = childOut.Close()
	if err := stdout.SetReadDeadline(time.Now().Add(pluginLaunchTimeout)); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return &pluginLaunchError{"status deadline", err}
	}
	stop := context.AfterFunc(ctx, func() { _ = stdout.SetReadDeadline(time.Now()) })
	err = readPluginLaunchStatus(stdout)
	stop()
	_ = stdout.SetReadDeadline(time.Time{})
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	return err
}

func pluginLaunchArgs() bool {
	if len(os.Args) < 6 || os.Args[1] != pluginLaunchCommand {
		return false
	}
	if nativePluginLauncherState() != 1 {
		os.Exit(125)
	}
	os.Args = append(os.Args[:1], os.Args[5:]...)
	return true
}

var pluginLauncherQualified atomic.Bool

func requireQualifiedPluginLauncher(ctx context.Context) error {
	if pluginLauncherQualified.Load() {
		return nil
	}
	if err := qualifyPluginLauncher(ctx); err != nil {
		return err
	}
	pluginLauncherQualified.Store(true)
	return nil
}

func qualifyPluginLauncher(ctx context.Context) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ctx, cancel := context.WithTimeout(ctx, pluginLaunchTimeout)
	defer cancel()
	cmd := newPluginWorkerCommand(ctx, pluginProbeCommand)
	readable, writable, err := os.Pipe()
	if err != nil {
		return err
	}
	defer func() { _ = readable.Close() }()
	defer func() { _ = writable.Close() }()
	workerIn, coreOut, err := os.Pipe()
	if err != nil {
		return err
	}
	defer func() { _ = workerIn.Close() }()
	defer func() { _ = coreOut.Close() }()
	cmd.Stdin, cmd.Stdout = workerIn, writable
	cmd.ExtraFiles = make([]*os.File, pluginProbeExtraFD-3)
	cmd.ExtraFiles[len(cmd.ExtraFiles)-1] = workerIn
	release, err := startAdmittedPlugin(ctx, cmd, readable, writable, launchIsolatedPlugin, 0)
	if err != nil {
		return err
	}
	defer release()
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("isolation preflight probe: %w", err)
	}
	reply, err := io.ReadAll(io.LimitReader(readable, 3))
	if err != nil || string(reply) != "OK" {
		return errors.New("isolation preflight probe did not confirm restrictions")
	}
	return nil
}

const pluginProbeExtraFD = 64

func runPluginIsolationProbe() bool {
	if !slices.Equal(os.Environ(), []string{"LANG=C"}) || os.Getpid() != 1 {
		return false
	}
	entries, err := os.ReadDir("/")
	if err != nil || len(entries) != 2 || entries[0].Name() != "tmp" || entries[1].Name() != "worker" {
		return false
	}
	if _, err := unix.FcntlInt(pluginProbeExtraFD, unix.F_GETFD, 0); !errors.Is(err, unix.EBADF) {
		return false
	}
	if _, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0); !errors.Is(err, unix.EPERM) {
		return false
	}
	if err := unix.Exec("/worker", []string{"/worker", "handover-capable"}, os.Environ()); !errors.Is(err, unix.EPERM) {
		return false
	}
	if err := os.WriteFile("/tmp/probe", []byte("scratch"), 0600); err != nil {
		return false
	}
	_, err = io.WriteString(os.Stdout, "OK")
	return err == nil
}
