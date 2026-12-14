package frontdesk

import (
	"net"
	"net/http"
	"os"
	"strconv"
	"testing"
)

func startTestAdmin(t *testing.T, socket string, handler http.Handler) {
	t.Helper()
	ln, err := listenAdmin(socket)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	srv := serveAdmin(ln, handler, nil, done)
	t.Cleanup(func() {
		_ = srv.Close()
		<-done
		_ = ln.Close()
	})
}

// Under systemd the service must serve on the socket it was handed, which outlives restarts, not open the port itself.
func TestListenTakesTheSocketSystemdPassed(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	f, err := held.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	t.Setenv("LISTEN_PID", strconv.Itoa(os.Getpid()))
	t.Setenv("LISTEN_FDS", "1")
	ln, err := listen(held.Addr().String(), int(f.Fd())) // listening on the address itself would fail: it is taken
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if ln.Addr().String() != held.Addr().String() || os.Getenv("LISTEN_FDS") != "" {
		t.Fatalf("listening on %s, LISTEN_FDS %q", ln.Addr(), os.Getenv("LISTEN_FDS"))
	}
}
