package release

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/factoryconfig"
)

func ok(rate float64, p95 time.Duration) Sample {
	return Sample{ErrorRate: rate, LatencyP95: p95, Volume: 10}
}

func TestWorse(t *testing.T) {
	base := ok(0.01, 100*time.Millisecond)
	for _, tc := range []struct {
		name string
		now  Sample
		want bool
	}{
		{"same", base, false},
		{"small error rise", ok(0.02, 100*time.Millisecond), false},
		{"error spike", ok(0.10, 100*time.Millisecond), true},
		{"a bit slower", ok(0.01, 250*time.Millisecond), false},
		{"much slower", ok(0.01, 400*time.Millisecond), true},
	} {
		if got := worse(base, tc.now); got != tc.want {
			t.Errorf("%s: worse = %t, want %t", tc.name, got, tc.want)
		}
	}
	if !worse(Sample{Volume: 1000}, Sample{Volume: 400}) {
		t.Error("halved traffic is not worse")
	}
	if worse(Sample{Volume: 10}, Sample{Volume: 4}) {
		t.Error("too little traffic to judge a drop")
	}
}

func TestRegressedNeedsARun(t *testing.T) {
	base, bad, good := ok(0, 50*time.Millisecond), ok(0.5, 50*time.Millisecond), ok(0, 50*time.Millisecond)
	if Regressed(base, []Sample{bad, bad, good, bad, bad}, nil) {
		t.Error("two bad windows twice is not a confirmed regression")
	}
	if !Regressed(base, []Sample{good, bad, bad, bad}, nil) {
		t.Error("three bad windows in a row is a regression")
	}
}

func TestRegressedIgnoresTheUsualDeployDip(t *testing.T) {
	base, dip := ok(0, 50*time.Millisecond), ok(0.2, 50*time.Millisecond)
	past := []Record{{Windows: []Sample{dip, dip, dip}}, {Windows: []Sample{dip, dip, dip}}}
	if Regressed(base, []Sample{dip, dip, dip}, past) {
		t.Error("a dip every recent release showed is not a regression")
	}
	if !Regressed(base, []Sample{ok(0.9, 0), ok(0.9, 0), ok(0.9, 0)}, past) {
		t.Error("far worse than the usual dip is a regression")
	}
}

func TestURLSignal(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1)%2 == 0 {
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer srv.Close()
	s, err := URLSignal{URL: srv.URL, Every: 5 * time.Millisecond}.Sample(context.Background(), 40*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if s.Volume < 4 || s.ErrorRate < 0.3 || s.ErrorRate > 0.6 {
		t.Errorf("sample %+v: want about half of several probes failing", s)
	}
	one, err := URLSignal{URL: srv.URL}.Sample(context.Background(), 0)
	if err != nil || one.Volume != 1 {
		t.Errorf("a zero window takes one probe, got %+v %v", one, err)
	}
}

// health serves 200s until broken is set, then 500s.
type health struct{ broken atomic.Bool }

func (h *health) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	if h.broken.Load() {
		w.WriteHeader(http.StatusInternalServerError)
	}
}

func runner(t *testing.T, url, deploy, rollback string, auto *bool) (*Runner, *bytes.Buffer) {
	t.Helper()
	cfg := factoryconfig.Config{Release: &factoryconfig.Release{Repo: "acme/shop", Branch: "main", Deploy: factoryconfig.Hook{Command: deploy}, AutoRollback: auto}}
	if rollback != "" {
		cfg.Release.Rollback = &factoryconfig.Hook{Command: rollback}
	}
	out := &bytes.Buffer{}
	return &Runner{Config: cfg, Signal: URLSignal{URL: url, Every: 2 * time.Millisecond},
		History: filepath.Join(t.TempDir(), "releases.jsonl"), Window: 6 * time.Millisecond, Watch: 30 * time.Millisecond,
		Out: out, Now: time.Now}, out
}

func TestDeployHealthyThenRegressedRollsBack(t *testing.T) {
	h := &health{}
	srv := httptest.NewServer(h)
	defer srv.Close()
	log := filepath.Join(t.TempDir(), "hooks")
	r, out := runner(t, srv.URL, `echo "deploy $SHA" >> `+log, `echo "rollback $SHA to $PREVIOUS_SHA" >> `+log, nil)

	if code, err := r.Deploy(context.Background(), "aaaaaaa"); code != ExitHealthy || err != nil {
		t.Fatalf("first release: %d %v\n%s", code, err, out)
	}
	// production breaks right after the second release's baseline
	r.Signal = flipAfterFirst{inner: r.Signal, h: h}
	if code, err := r.Deploy(context.Background(), "bbbbbbb"); code != ExitRolledBack || err != nil {
		t.Fatalf("second release: %d %v\n%s", code, err, out)
	}
	hooks, _ := os.ReadFile(log)
	if got, want := string(hooks), "deploy aaaaaaa\ndeploy bbbbbbb\nrollback bbbbbbb to aaaaaaa\n"; got != want {
		t.Errorf("hooks ran:\n%s\nwant:\n%s", got, want)
	}
	past, err := r.read()
	if err != nil || len(past) != 2 || past[0].Verdict != Healthy || past[1].Verdict != RolledBack {
		t.Fatalf("history %+v %v", past, err)
	}
	if !strings.Contains(out.String(), "REGRESSION confirmed") {
		t.Errorf("output does not say the regression:\n%s", out)
	}
}

func TestRegressionLeftToAPersonWhenAutoRollbackIsOff(t *testing.T) {
	h := &health{}
	srv := httptest.NewServer(h)
	defer srv.Close()
	off := false
	r, out := runner(t, srv.URL, "true", "false", &off)
	if code, _ := r.Deploy(context.Background(), "aaaaaaa"); code != ExitHealthy {
		t.Fatalf("first release failed:\n%s", out)
	}
	r.Signal = flipAfterFirst{inner: r.Signal, h: h}
	if code, err := r.Deploy(context.Background(), "bbbbbbb"); code != ExitRegressed || err != nil {
		t.Fatalf("got %d %v, want regressed and left to a person\n%s", code, err, out)
	}
}

// flipAfterFirst breaks production after the first sample it takes, the baseline.
type flipAfterFirst struct {
	inner Signal
	h     *health
}

func (f flipAfterFirst) Sample(ctx context.Context, window time.Duration) (Sample, error) {
	s, err := f.inner.Sample(ctx, window)
	f.h.broken.Store(true)
	return s, err
}

func TestDeployHookFailure(t *testing.T) {
	srv := httptest.NewServer(&health{})
	defer srv.Close()
	r, _ := runner(t, srv.URL, "exit 7", "", nil)
	if code, err := r.Deploy(context.Background(), "aaaaaaa"); code != ExitDeployFailed || err == nil {
		t.Fatalf("got %d %v", code, err)
	}
	if code, err := r.Deploy(context.Background(), "not a sha; rm -rf /"); code != ExitError || err == nil {
		t.Fatalf("a non-SHA was accepted: %d %v", code, err)
	}
}

func TestRollbackByHand(t *testing.T) {
	srv := httptest.NewServer(&health{})
	defer srv.Close()
	log := filepath.Join(t.TempDir(), "hooks")
	r, out := runner(t, srv.URL, "true", `echo "$SHA->$PREVIOUS_SHA" >> `+log, nil)
	if err := r.Rollback(context.Background()); err == nil {
		t.Error("rollback with no history succeeded")
	}
	for _, sha := range []string{"aaaaaaa", "bbbbbbb"} {
		if code, err := r.Deploy(context.Background(), sha); code != ExitHealthy {
			t.Fatalf("%s: %d %v\n%s", sha, code, err, out)
		}
	}
	if err := r.Rollback(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := r.Rollback(context.Background()); err == nil {
		t.Error("a second rollback of the same release succeeded")
	}
	hooks, _ := os.ReadFile(log)
	if string(hooks) != "bbbbbbb->aaaaaaa\n" {
		t.Errorf("rollback hook ran %q", hooks)
	}
}

func TestMedianOfAnEvenCount(t *testing.T) {
	base := ok(0, 50*time.Millisecond)
	bad := ok(0.9, 50*time.Millisecond)
	zero := []Sample{ok(0, 50*time.Millisecond), ok(0, 50*time.Millisecond), ok(0, 50*time.Millisecond)}
	high := []Sample{ok(0.8, 50*time.Millisecond), ok(0.8, 50*time.Millisecond), ok(0.8, 50*time.Millisecond)}
	if !Regressed(base, []Sample{bad, bad, bad}, []Record{{Windows: zero}, {Windows: high}}) {
		t.Error("0.9 is more than double the 0.4 median of 0 and 0.8, so it is a regression")
	}
	if got := median([]float64{0.8, 0}); got != 0.4 {
		t.Errorf("median = %v", got)
	}
}

func TestShortWatchStillTakesEnoughWindows(t *testing.T) {
	srv := httptest.NewServer(&health{})
	defer srv.Close()
	r, out := runner(t, srv.URL, "true", "", nil)
	r.Watch = r.Window // shorter than three windows
	if code, err := r.Deploy(context.Background(), "aaaaaaa"); code != ExitHealthy || err != nil {
		t.Fatalf("%d %v\n%s", code, err, out)
	}
	past, _ := r.read()
	if len(past[0].Windows) != confirmAfter {
		t.Errorf("took %d windows, want %d", len(past[0].Windows), confirmAfter)
	}
}

func TestURLSampleLastsItsWindow(t *testing.T) {
	srv := httptest.NewServer(&health{})
	defer srv.Close()
	start := time.Now()
	if _, err := (URLSignal{URL: srv.URL, Every: 20 * time.Millisecond}).Sample(context.Background(), 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took < 50*time.Millisecond {
		t.Errorf("a 50ms window ended after %s", took)
	}
}

func TestUnsavedHistoryIsNotAPlainSuccess(t *testing.T) {
	srv := httptest.NewServer(&health{})
	defer srv.Close()
	home := t.TempDir()
	cfg := filepath.Join(home, "factory.config")
	history := filepath.Join(home, ".local", "state", "factory", "releases.jsonl")
	// the deploy makes the history path a directory, so the record cannot be appended
	t.Setenv("HISTORY_DIR", history) // passed through the environment, so no quoting is needed
	deploy := `{"release": {"repo": "acme/shop", "branch": "main", "deploy": {"command": "mkdir -p \"$HISTORY_DIR\""}}, "health": {"url": "` + srv.URL + `", "watch_minutes": 15}}`
	if err := os.WriteFile(cfg, []byte(deploy), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_CONFIG", cfg)
	r, err := NewRunner(home, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	r.Signal, r.Window, r.Watch = URLSignal{URL: srv.URL, Every: time.Millisecond}, 3*time.Millisecond, 9*time.Millisecond
	code, err := r.Deploy(context.Background(), "aaaaaaa")
	if code != ExitError || err == nil || !strings.Contains(err.Error(), "history was not saved") {
		t.Fatalf("got %d %v, want an error exit saying the history was not saved", code, err)
	}
}

func TestWatchRoundsUpToWholeWindows(t *testing.T) {
	srv := httptest.NewServer(&health{})
	defer srv.Close()
	r, out := runner(t, srv.URL, "true", "", nil)
	r.Watch = 3*r.Window + r.Window/2 // three and a half windows
	if code, err := r.Deploy(context.Background(), "aaaaaaa"); code != ExitHealthy || err != nil {
		t.Fatalf("%d %v\n%s", code, err, out)
	}
	if past, _ := r.read(); len(past[0].Windows) != 4 {
		t.Errorf("took %d windows, want 4 to cover the whole watch", len(past[0].Windows))
	}
}

func TestARolledBackReleaseDoesNotExcuseTheNext(t *testing.T) {
	h := &health{}
	srv := httptest.NewServer(h)
	defer srv.Close()
	r, out := runner(t, srv.URL, "true", "true", nil)
	if code, _ := r.Deploy(context.Background(), "aaaaaaa"); code != ExitHealthy {
		t.Fatalf("first:\n%s", out)
	}
	for _, sha := range []string{"bbbbbbb", "ccccccc"} {
		h.broken.Store(false)
		r.Signal = flipAfterFirst{inner: URLSignal{URL: srv.URL, Every: 2 * time.Millisecond}, h: h}
		if code, err := r.Deploy(context.Background(), sha); code != ExitRolledBack || err != nil {
			t.Fatalf("%s: %d %v, want rolled back\n%s", sha, code, err, out)
		}
	}
}

func TestCancelledProbeIsNotAFailure(t *testing.T) {
	srv := httptest.NewServer(&health{})
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (URLSignal{URL: srv.URL}).Sample(ctx, time.Second); err == nil {
		t.Error("a cancelled sample returned a result")
	}
}

func TestNoRollbackAfterAFailedDeploy(t *testing.T) {
	srv := httptest.NewServer(&health{})
	defer srv.Close()
	r, out := runner(t, srv.URL, "true", "true", nil)
	if code, _ := r.Deploy(context.Background(), "aaaaaaa"); code != ExitHealthy {
		t.Fatalf("first:\n%s", out)
	}
	r.Config.Release.Deploy.Command = "exit 1"
	if code, _ := r.Deploy(context.Background(), "bbbbbbb"); code != ExitDeployFailed {
		t.Fatalf("second:\n%s", out)
	}
	if err := r.Rollback(context.Background()); err == nil || !strings.Contains(err.Error(), "check what is live") {
		t.Errorf("rolled back after a failed deploy: %v", err)
	}
}

func TestCheckShowsTheHooks(t *testing.T) {
	srv := httptest.NewServer(&health{})
	defer srv.Close()
	r, out := runner(t, srv.URL, "", "", nil)
	r.Config.Release.Deploy = factoryconfig.Hook{Workflow: "deploy.yml"}
	r.Config.Release.Rollback = &factoryconfig.Hook{Command: "./rollback.sh"}
	r.GH = "true" // gh workflow view finds it
	if err := r.Check(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"deploy: workflow deploy.yml in acme/shop on main", "rollback: ./rollback.sh (a command: check shows it but does not run it) (automatic: true)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	r.Signal, r.signalErr = nil, errors.New("datadog keys unreadable")
	if err := r.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "keys unreadable") {
		t.Errorf("check passed without its signal: %v", err)
	}
}
