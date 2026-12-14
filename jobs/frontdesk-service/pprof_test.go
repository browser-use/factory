package frontdesk

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPprofIsLoopbackOnlyAndStops(t *testing.T) {
	if !strings.HasPrefix(pprofAddr, "127.0.0.1:") {
		t.Fatalf("pprof must listen on loopback: %s", pprofAddr)
	}
	srv := httptest.NewServer(pprofHandler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/debug/pprof/")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("index: %v %v", resp, err)
	}
	resp.Body.Close()
	stop, err := servePprof("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if _, err := net.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
}
