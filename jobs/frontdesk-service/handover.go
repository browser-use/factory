package frontdesk

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const handoverEnv = "FRONTDESK_HANDOVER"

// notifySocket is systemd's notification socket, taken out of the environment so the programs this service starts do
// not inherit it (systemd logs every message they send); only a successor gets it back.
var notifySocket string

type serviceListeners struct {
	http, admin net.Listener
	readyPipe   *os.File
}

func openListeners(addr, adminPath string) (serviceListeners, error) {
	notifySocket = os.Getenv("NOTIFY_SOCKET")
	_ = os.Unsetenv("NOTIFY_SOCKET")
	var listeners serviceListeners
	var err error
	if os.Getenv(handoverEnv) == "1" {
		syscall.CloseOnExec(5)
		listeners.readyPipe = os.NewFile(5, "handover ready")
		listeners.http, err = inheritedListener(3)
		if err == nil {
			listeners.admin, err = inheritedListener(4)
		}
	} else {
		listeners.http, err = listen(addr, 3)
		if err == nil {
			listeners.admin, err = listenAdmin(adminPath)
		}
	}
	return listeners, err
}

func inheritedListener(fd int) (net.Listener, error) {
	syscall.CloseOnExec(fd)
	file := os.NewFile(uintptr(fd), "inherited listener")
	defer func() { _ = file.Close() }()
	return net.FileListener(file)
}

// Listener.File().Fd() would make the shared socket blocking, racing the old server's Accept and Shutdown.
func duplicateListener(listener net.Listener) (*os.File, error) {
	conn, ok := listener.(syscall.Conn)
	if !ok {
		return nil, errors.New("listener has no socket descriptor")
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return nil, err
	}
	var fd int
	var dupErr error
	if err := raw.Control(func(source uintptr) {
		fd, dupErr = unix.FcntlInt(source, unix.F_DUPFD_CLOEXEC, 0)
	}); err != nil {
		return nil, err
	}
	if dupErr != nil {
		return nil, dupErr
	}
	return os.NewFile(uintptr(fd), "handover listener"), nil
}

func (listeners serviceListeners) ready() error {
	if pipe := listeners.readyPipe; pipe != nil {
		_, err := io.WriteString(pipe, "ready\n")
		_ = pipe.Close()
		if err != nil {
			return fmt.Errorf("handover ready pipe: %w", err)
		}
		return nil // the unit is ready already; the old program names this one its main PID
	}
	return notifySystemd("READY=1")
}

type handover struct {
	process *os.Process
	ready   <-chan error
}

func (next *handover) kill() { _ = next.process.Kill() }

// successorArgs start the successor serving, whatever this program was started with: the new program may no longer serve
// when started without a command. A test helper sets its own.
var successorArgs = []string{"serve"}

func startHandover(listeners serviceListeners) (*handover, error) {
	path := os.Args[0]
	if !filepath.IsAbs(path) {
		var err error
		path, err = os.Executable()
		if err != nil {
			return nil, err
		}
	}
	httpFile, err := duplicateListener(listeners.http)
	if err != nil {
		return nil, err
	}
	defer func() { _ = httpFile.Close() }()
	adminFile, err := duplicateListener(listeners.admin)
	if err != nil {
		return nil, err
	}
	defer func() { _ = adminFile.Close() }()
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer func() { _ = writer.Close() }()
	cmd := exec.CommandContext(context.Background(), path, successorArgs...) //nolint:gosec // Re-exec the service from its original path.
	cmd.Env = append(os.Environ(), handoverEnv+"=1")
	if notifySocket != "" {
		cmd.Env = append(cmd.Env, "NOTIFY_SOCKET="+notifySocket)
	}
	cmd.ExtraFiles = []*os.File{httpFile, adminFile, writer}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		_ = reader.Close()
		return nil, err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	pipe := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(reader).ReadString('\n')
		if err == nil && line != "ready\n" {
			err = errors.New("invalid readiness message")
		}
		pipe <- err
	}()
	ready := make(chan error, 1)
	go func() {
		defer func() { _ = reader.Close() }()
		timer := time.NewTimer(10 * time.Minute)
		defer timer.Stop()
		select {
		case err := <-pipe:
			if err == nil {
				select {
				case exit := <-exited:
					err = fmt.Errorf("successor exited after ready: %v", exit) //nolint:errorlint // A zero exit is also a failure.
				default:
				}
			}
			ready <- err
		case err := <-exited:
			ready <- fmt.Errorf("successor exited before ready: %v", err) //nolint:errorlint // A zero exit is also a failure.
		case <-timer.C:
			ready <- errors.New("successor not ready after 10 minutes")
		}
	}()
	return &handover{process: cmd.Process, ready: ready}, nil
}

func notifySystemd(message string) error {
	return sendNotification(message, nil)
}

func sendNotification(message string, rights []byte) error {
	path := notifySocket
	if path == "" {
		return nil
	}
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	return unix.Sendmsg(fd, []byte(message), rights, &unix.SockaddrUnix{Name: path}, 0)
}

// systemd must attribute MAINPID to the still-live parent before it exits. It closes the barrier fd after processing it.
func notifyBarrier() error {
	if notifySocket == "" {
		return nil
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer func() { _ = reader.Close() }()
	err = sendNotification("BARRIER=1", unix.UnixRights(int(writer.Fd())))
	_ = writer.Close()
	if err != nil {
		return err
	}
	if err := reader.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	_, err = reader.Read(make([]byte, 1))
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}
