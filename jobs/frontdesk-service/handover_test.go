package frontdesk

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestHandoverHelper(t *testing.T) {
	dir := os.Getenv("FRONTDESK_TEST_HANDOVER_DIR")
	if dir == "" {
		return
	}
	successorArgs = os.Args[1:]
	pid := strconv.Itoa(os.Getpid())
	listeners, err := openListeners("127.0.0.1:0", filepath.Join(dir, "admin.sock"))
	if err != nil {
		log.Fatal(err)
	}
	lockPath := filepath.Join(dir, "background.lock")
	if listeners.readyPipe == nil {
		if err := lockService(lockPath); err != nil {
			log.Fatal(err)
		}
	}
	statePath := filepath.Join(dir, "state")
	var state string
	reload := func() error {
		raw, err := os.ReadFile(statePath)
		state = string(raw)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/live/tasks" && os.Getenv(handoverEnv) == "1" && os.Getenv("FRONTDESK_TEST_FAIL_HEALTH") == "1" {
			w.WriteHeader(503)
			return
		}
		if r.URL.Path == "/stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "data: %s\n\n", pid)
			w.(http.Flusher).Flush()
			select {
			case <-stopping:
				if err := os.WriteFile(statePath, []byte(pid), 0o600); err != nil {
					log.Fatal(err)
				}
			case <-r.Context().Done():
			}
			return
		}
		if r.URL.Path == "/state" {
			_, _ = io.WriteString(w, state)
			return
		}
		_, _ = io.WriteString(w, pid)
	})
	if err := warmUp(func(context.Context) error {
		time.Sleep(200 * time.Millisecond)
		return reload()
	}, handler); err != nil {
		if err := os.WriteFile(filepath.Join(dir, "rejected"), []byte(pid), 0o600); err != nil {
			log.Fatal(err)
		}
		log.Fatal(err)
	}
	if err := serveUntilSignal(&http.Server{Handler: handler}, handler, listeners, shutdownGrace, lockPath, reload, []func(context.Context){func(context.Context) {
		guard, err := os.OpenFile(filepath.Join(dir, "exclusive"), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			log.Fatal(err)
		}
		defer guard.Close()
		if err := syscall.Flock(int(guard.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			_ = os.WriteFile(filepath.Join(dir, "overlap"), []byte(pid), 0o600)
			log.Fatal("overlapping background loops: ", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "loop-"+pid), nil, 0o600); err != nil {
			log.Fatal(err)
		}
		select {}
	}}); err != nil {
		log.Fatal(err)
	}
	os.Exit(0)
}

type handoverTraffic struct {
	method   string        // GET when empty
	pause    time.Duration // between requests, so a keep-alive connection sits idle
	mu       sync.Mutex
	pidOrder []string
	requests int
	err      error
}

func (traffic *handoverTraffic) run(ctx context.Context, transport *http.Transport, url string) {
	defer transport.CloseIdleConnections()
	for ctx.Err() == nil {
		pid, err := handoverRequest(ctx, transport, traffic.method, url)
		traffic.mu.Lock()
		if err == nil {
			traffic.requests++
			if len(traffic.pidOrder) == 0 || traffic.pidOrder[len(traffic.pidOrder)-1] != pid {
				traffic.pidOrder = append(traffic.pidOrder, pid)
			}
		} else if ctx.Err() == nil || !errors.Is(err, context.Canceled) {
			traffic.err = err
		}
		traffic.mu.Unlock()
		if err != nil {
			return
		}
		time.Sleep(traffic.pause)
	}
}

func handoverRequest(ctx context.Context, transport *http.Transport, method, url string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, shutdownGrace+3*time.Second)
	defer cancel()
	var payload io.Reader
	if method == http.MethodPost {
		payload = strings.NewReader("posted") // RoundTrip never retries it, so a cut connection shows as an error
	}
	req, err := http.NewRequestWithContext(ctx, cmp.Or(method, http.MethodGet), url, payload)
	if err != nil {
		return "", err
	}
	res, err := transport.RoundTrip(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return "", err
	}
	if res.StatusCode != 200 {
		return "", fmt.Errorf("HTTP %d: %s", res.StatusCode, body)
	}
	return string(body), nil
}

func awaitHandover(t *testing.T, what string, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if check() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func handoverNotifications(t *testing.T, address string) <-chan string {
	t.Helper()
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: address, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	notifications := make(chan string, 16)
	go func() {
		defer close(notifications)
		for {
			body, control := make([]byte, 64), make([]byte, 64)
			size, controlSize, _, _, err := conn.ReadMsgUnix(body, control)
			if err != nil {
				return
			}
			message := string(body[:size])
			if message == "BARRIER=1" {
				messages, _ := unix.ParseSocketControlMessage(control[:controlSize])
				for _, msg := range messages {
					fds, _ := unix.ParseUnixRights(&msg)
					for _, fd := range fds {
						_ = unix.Close(fd)
					}
				}
				continue
			}
			notifications <- message
		}
	}()
	return notifications
}

func nextHandoverNotification(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case message := <-ch:
		return message
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for systemd notification")
		return ""
	}
}

func openHandoverStream(t *testing.T, url, pid string) *http.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Close = true
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	line, err := bufio.NewReader(res.Body).ReadString('\n')
	if err != nil || line != "data: "+pid+"\n" || res.StatusCode != 200 {
		t.Fatalf("stream: HTTP %d, first line %q, error %v", res.StatusCode, line, err)
	}
	return res
}

func TestHandover(t *testing.T) {
	for _, failHealth := range []bool{false, true} {
		name := "two_successors"
		if failHealth {
			name = "failed_health_check"
		}
		t.Run(name, func(t *testing.T) { testHandover(t, failHealth) })
	}
}

func testHandover(t *testing.T, failHealth bool) {
	dir := t.TempDir()
	notifyAddress := "@" + filepath.Base(filepath.Dir(dir))
	notifications := handoverNotifications(t, notifyAddress)
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	file, err := duplicateListener(held)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", `export LISTEN_PID=$$; exec "$@"`, "systemd", executable, "-test.run=^TestHandoverHelper$")
	cmd.ExtraFiles = []*os.File{file}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(), handoverEnv+"=0", "LISTEN_FDS=1", "NOTIFY_SOCKET="+notifyAddress,
		"FRONTDESK_TEST_HANDOVER_DIR="+dir, "FRONTDESK_TEST_FAIL_HEALTH="+map[bool]string{true: "1", false: "0"}[failHealth])
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	first := cmd.Process.Pid
	firstDone := make(chan error, 1)
	go func() { firstDone <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = syscall.Kill(-first, syscall.SIGKILL)
	})
	if message := nextHandoverNotification(t, notifications); message != "READY=1" {
		t.Fatalf("first notification: %q", message)
	}
	url := "http://" + held.Addr().String()
	admin := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(dir, "admin.sock"))
	}}
	defer admin.CloseIdleConnections()
	initial := strconv.Itoa(first)
	waitForLoop := func(pid string) {
		awaitHandover(t, "background loop in "+pid, func() bool {
			_, err := os.Stat(filepath.Join(dir, "loop-"+pid))
			return err == nil
		})
	}
	waitForLoop(initial)
	ctx, cancel := context.WithCancel(context.Background())
	var clients sync.WaitGroup
	defer func() { cancel(); clients.Wait() }()
	// a new connection per request, a busy keep-alive one, and keep-alive POSTs that leave their connection idle a while
	traffic := []*handoverTraffic{{}, {}, {method: http.MethodPost, pause: 10 * time.Millisecond}, {method: http.MethodPost, pause: 40 * time.Millisecond}}
	for index, sample := range traffic {
		clients.Go(func() { sample.run(ctx, &http.Transport{DisableKeepAlives: index == 0}, url) })
	}
	waitForTraffic := func(pid string) {
		awaitHandover(t, "both clients seeing "+pid, func() bool {
			for _, sample := range traffic {
				sample.mu.Lock()
				seen, err := slices.Contains(sample.pidOrder, pid) && sample.requests >= 25, sample.err
				sample.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				if !seen {
					return false
				}
			}
			return true
		})
	}
	waitForTraffic(initial)
	want := []string{initial}
	if failHealth {
		if err := syscall.Kill(first, syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
		awaitHandover(t, "unhealthy successor to exit", func() bool {
			raw, _ := os.ReadFile(filepath.Join(dir, "rejected"))
			_, err := os.Stat("/proc/" + string(raw) + "/exe")
			return len(raw) > 0 && errors.Is(err, os.ErrNotExist)
		})
		select {
		case message := <-notifications:
			t.Fatalf("unhealthy successor led to %q", message)
		default:
		}
	} else {
		pid := first
		stream := openHandoverStream(t, url, initial)
		for range 2 {
			if err := syscall.Kill(pid, syscall.SIGHUP); err != nil {
				t.Fatal(err)
			}
			message := nextHandoverNotification(t, notifications)
			successor, ok := strings.CutPrefix(message, "MAINPID=")
			if !ok || slices.Contains(want, successor) {
				t.Fatalf("unexpected notification %q", message)
			}
			if _, err := io.Copy(io.Discard, stream.Body); err != nil {
				t.Fatalf("old stream did not end cleanly: %v", err)
			}
			_ = stream.Body.Close()
			waitForLoop(successor)
			waitForTraffic(successor)
			t.Run("reloads_state_after_warmup", func(subtest *testing.T) {
				if got, err := handoverRequest(ctx, admin, "", "http://admin/state"); got != strconv.Itoa(pid) || err != nil {
					subtest.Fatalf("state written by draining PID %d: got %q (%v)", pid, got, err)
				}
			})
			stream = openHandoverStream(t, url, successor)
			if got, err := handoverRequest(ctx, admin, "", "http://admin/"); got != successor || err != nil {
				t.Fatalf("inherited admin socket: wanted %s, got %q (%v)", successor, got, err)
			}
			pid, err = strconv.Atoi(successor)
			if err != nil || pid <= 0 {
				t.Fatalf("invalid MAINPID %q", successor)
			}
			want = append(want, successor)
		}
		if err := <-firstDone; err != nil {
			t.Fatalf("old server did not exit cleanly: %v", err)
		}
	}
	if got, err := handoverRequest(ctx, http.DefaultTransport.(*http.Transport), "", url); got != want[len(want)-1] || err != nil {
		t.Fatalf("expected active PID %s, got %q (%v)", want[len(want)-1], got, err)
	}
	cancel()
	clients.Wait()
	for index, sample := range traffic {
		if sample.err != nil || !slices.Equal(sample.pidOrder, want) || sample.requests < 25 {
			t.Errorf("client %d: %d answers, PIDs %v (want %v), error %v", index, sample.requests, sample.pidOrder, want, sample.err)
		}
		t.Logf("keep-alive=%t: %d answers, PIDs %v, error %v", index != 0, sample.requests, sample.pidOrder, sample.err)
	}
	if _, err := os.Stat(filepath.Join(dir, "overlap")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("background loops overlapped or marker could not be checked: %v", err)
	}
}

// A stopping program answers a request that arrives on a keep-alive connection that was idle when it began to stop,
// instead of closing the connection under it (a POST cut that way is lost: clients never retry it).
func TestStopAnswersARequestOnAnIdleConnection(t *testing.T) {
	dir := t.TempDir()
	notifyAddress := "@" + filepath.Base(filepath.Dir(dir))
	notifications := handoverNotifications(t, notifyAddress)
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	file, err := duplicateListener(held)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", `export LISTEN_PID=$$; exec "$@"`, "systemd", executable, "-test.run=^TestHandoverHelper$")
	cmd.ExtraFiles = []*os.File{file}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(), handoverEnv+"=0", "LISTEN_FDS=1", "NOTIFY_SOCKET="+notifyAddress, "FRONTDESK_TEST_HANDOVER_DIR="+dir)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Wait() })
	if message := nextHandoverNotification(t, notifications); message != "READY=1" {
		t.Fatalf("first notification: %q", message)
	}
	url := "http://" + held.Addr().String()
	client := &http.Transport{MaxConnsPerHost: 1}
	defer client.CloseIdleConnections()
	ctx := context.Background()
	if _, err := handoverRequest(ctx, client, "", url); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // the program has stopped accepting and is draining
	if got, err := handoverRequest(ctx, client, http.MethodPost, url); got != strconv.Itoa(cmd.Process.Pid) || err != nil {
		t.Fatalf("POST on the idle connection while stopping: %q, %v", got, err)
	}
}

// TestSuccessorServes pins the arguments a handover starts the next program with: it serves only under serve.
func TestSuccessorServes(t *testing.T) {
	if os.Getenv("FRONTDESK_TEST_HANDOVER_DIR") == "" && !slices.Equal(successorArgs, []string{"serve"}) {
		t.Fatalf("successorArgs = %q, want [serve]", successorArgs)
	}
}
