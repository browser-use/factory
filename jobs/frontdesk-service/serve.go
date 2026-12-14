package frontdesk

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// stopping closes when the service begins to stop: every stream returns at once, so only ordinary requests use the grace.
var stopping = make(chan struct{})

// shutdownGrace is how long a stopping service lets ordinary requests finish; streams end at once.
const shutdownGrace = 5 * time.Second

// listen returns the socket systemd passed (factory-frontdesk.socket, at descriptor fd), or else listens on addr itself.
// systemd keeps its socket open while the service restarts, so a deploy queues new connections instead of refusing them.
func listen(addr string, fd int) (net.Listener, error) {
	ours := os.Getenv("LISTEN_PID") == strconv.Itoa(os.Getpid()) && os.Getenv("LISTEN_FDS") == "1"
	// unset either way, so no program this one starts (a successor included) reads them as its own
	_ = os.Unsetenv("LISTEN_PID")
	_ = os.Unsetenv("LISTEN_FDS")
	_ = os.Unsetenv("LISTEN_FDNAMES")
	if !ours {
		return (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
	}
	ln, err := inheritedListener(fd)
	if err != nil {
		return nil, fmt.Errorf("socket from systemd: %w", err)
	}
	return ln, nil
}

func warmUp(prepare func(context.Context) error, routes http.Handler) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		if err := prepare(ctx); err != nil {
			result <- fmt.Errorf("warm-up: %w", err)
			return
		}
		// not /conversation: building a chat files messages into threads, a write the old program may be making too
		for _, path := range []string{"/status", "/live/tasks"} {
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, path+"?as="+primaryAdminLogin, nil)
			response := httptest.NewRecorder()
			routes.ServeHTTP(response, req)
			if response.Code >= 500 {
				result <- fmt.Errorf("warm-up GET %s returned %d: %.200s", path, response.Code, response.Body.Bytes())
				return
			}
		}
		result <- ctx.Err()
	}()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return fmt.Errorf("warm-up: %w", ctx.Err())
	}
}

// lockService keeps the descriptor open until process exit, including throughout shutdown.
func lockService(path string) error {
	fd, err := openLock(path)
	if err != nil {
		return err
	}
	return waitLock(fd)
}

// openLock opens the background lock without taking it: a successor opens it before it says ready, so nothing that can
// fail is left once the old program has let go.
func openLock(path string) (int, error) {
	return syscall.Open(path, syscall.O_CREAT|syscall.O_RDWR|syscall.O_CLOEXEC, 0o600)
}

// waitLock takes the lock, waiting while another program holds it; the descriptor stays open until process exit.
func waitLock(fd int) error {
	for {
		err := syscall.Flock(fd, syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			if err != nil {
				_ = syscall.Close(fd)
			}
			return err
		}
	}
}

// Shutdown drops even a first request if its connection was accepted but its headers have not yet been read, and closing
// an idle keep-alive connection can cut a request the client is sending on it. So stop accepting first, answer with
// Connection: close (closeWhenStopping; SetKeepAlivesEnabled(false) would close idle connections at once), let requests
// under way finish, and give idle connections idleGrace to bring one more request before telling net/http to stop. The
// successor serves only once this program has exited, so new connections wait in the backlog for that long.
type connectionDrain struct {
	mu      sync.Mutex
	idle    map[net.Conn]bool // every open connection, and whether it is idle
	changed chan struct{}
}

// idleGrace is how long a stopping program keeps idle keep-alive connections open; this program's own loops keep some that
// never bring another request.
const idleGrace = time.Second

func (drain *connectionDrain) onState(conn net.Conn, state http.ConnState) {
	drain.mu.Lock()
	switch state {
	case http.StateNew, http.StateActive:
		drain.idle[conn] = false
	case http.StateIdle:
		drain.idle[conn] = true
	case http.StateHijacked, http.StateClosed:
		delete(drain.idle, conn)
	}
	drain.mu.Unlock()
	select {
	case drain.changed <- struct{}{}:
	default:
	}
}

// wait returns once no request is under way and no connection is open, or no request is under way and idleGrace has
// passed, or ctx ends.
func (drain *connectionDrain) wait(ctx context.Context) {
	idleEnd := time.NewTimer(idleGrace)
	defer idleEnd.Stop()
	idleOver := false
	for {
		drain.mu.Lock()
		busy := false
		for _, idle := range drain.idle {
			busy = busy || !idle
		}
		open := len(drain.idle)
		drain.mu.Unlock()
		if !busy && (open == 0 || idleOver) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-idleEnd.C:
			idleOver = true
		case <-drain.changed:
		}
	}
}

// closeWhenStopping answers with Connection: close once the program is stopping, so net/http closes each connection
// after its response.
func closeWhenStopping(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-stopping:
			w.Header().Set("Connection", "close")
		default:
		}
		next.ServeHTTP(w, r)
	})
}

func serveUntilSignal(srv *http.Server, admin http.Handler, listeners serviceListeners, grace time.Duration, lockPath string, activate func() error, loops []func(context.Context), shutdown ...func()) error {
	stopPlugins := sync.OnceFunc(func() {
		for _, stop := range shutdown {
			stop()
		}
	})
	defer stopPlugins()
	sig := make(chan os.Signal, 4)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer signal.Stop(sig)
	if listeners.readyPipe != nil {
		lock, err := openLock(lockPath)
		if err != nil {
			return fmt.Errorf("background lock: %w", err)
		}
		if err := listeners.ready(); err != nil {
			return err
		}
		if err := waitLock(lock); err != nil {
			return fmt.Errorf("background lock: %w", err)
		}
	}
	if err := activate(); err != nil {
		return err
	}
	done := make(chan error, 2)
	drain := connectionDrain{idle: map[net.Conn]bool{}, changed: make(chan struct{}, 1)}
	srv.ConnState = drain.onState
	srv.Handler = closeWhenStopping(srv.Handler)
	log.Printf("serving on %s", listeners.http.Addr())
	go func() { done <- srv.Serve(listeners.http) }()
	adminServer := serveAdmin(listeners.admin, closeWhenStopping(admin), drain.onState, done)
	if listeners.readyPipe == nil {
		if err := listeners.ready(); err != nil {
			return err
		}
	}
	for _, run := range loops {
		go run(context.Background())
	}

	var next *handover
	var outcome <-chan error
	successor := 0
serving:
	for {
		select {
		case err := <-done:
			if next != nil {
				next.kill()
			}
			return err
		case got := <-sig:
			if got == syscall.SIGHUP {
				if next == nil {
					var err error
					next, err = startHandover(listeners)
					if err != nil {
						log.Printf("handover: %v; still serving", err)
					} else {
						outcome = next.ready
					}
				}
				continue
			}
			if next != nil {
				next.kill()
			}
			log.Printf("stopping on %v", got)
			break serving
		case err := <-outcome:
			pid := next.process.Pid
			if err == nil {
				err = next.process.Signal(syscall.Signal(0)) // it may have exited since it said ready
			}
			if err == nil {
				err = notifySystemd(fmt.Sprintf("MAINPID=%d", pid))
			}
			if err != nil {
				next.kill()
				log.Printf("handover: %v; still serving", err)
				next, outcome = nil, nil
				continue
			}
			successor = pid
			if err := notifyBarrier(); err != nil {
				log.Printf("handover notification barrier: %v", err)
				time.Sleep(time.Second) // unconfirmed: give systemd time to take MAINPID before this program exits
			}
			log.Printf("handing over to %d", successor)
			break serving
		}
	}
	close(stopping)
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	_ = listeners.http.Close()
	_ = listeners.admin.Close()
	childrenDone := make(chan struct{})
	go func() {
		defer close(childrenDone)
		stopSideChats(context.WithoutCancel(ctx), sideChatKill, successor)
	}()
	<-done
	<-done
	drain.wait(ctx)
	adminDone := make(chan error, 1)
	go func() { adminDone <- adminServer.Shutdown(ctx) }()
	if err := srv.Shutdown(ctx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		slog.Error(fmt.Sprintf("shutdown: %v", err))
	}
	if err := <-adminDone; err != nil && !errors.Is(err, context.DeadlineExceeded) {
		slog.Error(fmt.Sprintf("admin shutdown: %v", err))
	}
	stopPlugins()
	<-childrenDone
	stopChildren(context.WithoutCancel(ctx), 0, successor)
	log.Printf("stopped")
	return nil
}
