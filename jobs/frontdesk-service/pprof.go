package frontdesk

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// pprofAddr is where the profiler listens while it is on. It is off at start; SIGUSR1 turns it on and off again, so a
// running service can be profiled without a restart. It is loopback only and carries no key, so nothing else may bind it.
const pprofAddr = "127.0.0.1:6060"

func pprofHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return mux
}

// servePprof listens on addr and returns what stops it.
func servePprof(addr string) (stop func(), err error) {
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
	if err != nil {
		return nil, err
	}
	srv := &http.Server{Handler: pprofHandler()}
	go func() { _ = srv.Serve(ln) }()
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		_ = srv.Close()
	}, nil
}

func pprofOnSignal() {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGUSR1)
	var stop func()
	for range sig {
		if stop != nil {
			stop()
			stop = nil
			log.Printf("pprof off")
			continue
		}
		var err error
		if stop, err = servePprof(pprofAddr); err != nil {
			slog.Error(fmt.Sprintf("pprof: %v", err))
			continue
		}
		log.Printf("pprof on at %s", pprofAddr)
	}
}
