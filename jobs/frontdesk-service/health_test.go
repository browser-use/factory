package frontdesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHealthEventsRecordsThePagesReports(t *testing.T) {
	h, cfg := fixture(t)
	if w := do(h, "POST", "/health/events", bearer, `{"sender":"admin","phase":"showing","ms":10000,"read":"conversation","status":503,"page":"/factory"}`); w.Code != 503 {
		t.Fatalf("with no health dir = %d %s, want 503", w.Code, w.Body)
	}
	cfg.healthDir = filepath.Join(t.TempDir(), "health")
	h = newHandler(cfg)
	for _, body := range []string{
		`{"sender":"admin","phase":"showing","ms":10000,"read":"conversation","status":503,"page":"/factory"}`,
		`{"sender":"alice@staff.example.com","phase":"failed","ms":0,"read":"status","status":0,"page":"/factory"}`,
	} {
		if w := do(h, "POST", "/health/events", bearer, body); w.Code != 200 {
			t.Fatalf("POST %s = %d %s", body, w.Code, w.Body)
		}
	}
	for _, body := range []string{
		`{"sender":"admin","phase":"down","ms":0,"read":"conversation","status":503}`,
		`{"sender":"admin","phase":"failed","ms":0,"read":"tasks","status":503}`,
		`{"sender":"admin","phase":"failed","ms":-1,"read":"status","status":503}`,
		`{"sender":"admin","phase":"failed","ms":0,"read":"status","status":700}`,
		`{"sender":"admin","phase":"failed","ms":0,"read":"status","status":503,"page":"https://x"}`,
		`{"sender":"sa rath","phase":"failed","ms":0,"read":"status","status":503}`,
		`{"sender":"admin","phase":"failed","ms":0,"read":"status","status":503,"extra":1}`,
		`{"sender":"admin","phase":"failed","ms":0,"read":"status","status":503} garbage`,
		`{"sender":"admin","phase":"failed","ms":0,"read":"status","status":503}{"sender":"admin"}`,
		`{"sender":"admin","phase":"failed","ms":0,"read":"status","status":503}` + strings.Repeat(" ", 5000),
	} {
		if w := do(h, "POST", "/health/events", bearer, body); w.Code != 400 {
			t.Errorf("POST %s = %d, want 400", body, w.Code)
		}
	}
	if w := do(h, "POST", "/health/events", "", `{"sender":"admin","phase":"failed","ms":0,"read":"status","status":503}`); w.Code != 401 {
		t.Errorf("without the key = %d, want 401", w.Code)
	}
	now := time.Now()
	events, err := readHealthEvents(cfg.healthDir, now.Add(-time.Minute), now)
	if err != nil || len(events) != 2 {
		t.Fatalf("events = %+v, %v; want the two valid reports", events, err)
	}
	if e := events[0]; e.Who != "admin" || e.Test || e.Phase != "showing" || e.MS != 10000 || e.Code != 503 || e.Page != "/factory" {
		t.Errorf("first = %+v", e)
	}
	if e := events[1]; e.Who != "alice@staff.example.com" || e.Phase != "failed" {
		t.Errorf("the staff member's failed read = %+v", e)
	}
}

func TestReadHealthEventsDropsOldLines(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for _, at := range []time.Time{now.Add(-25 * time.Hour), now.Add(-time.Hour), now.Add(-time.Minute)} {
		if err := appendHealthEvent(dir, healthEvent{At: at, Who: "probe", Phase: "probe", OK: true}); err != nil {
			t.Fatal(err)
		}
	}
	events, err := readHealthEvents(dir, now.Add(-healthWindow), now)
	if err != nil || len(events) != 1 {
		t.Fatalf("in the window: %+v, %v; want 1", events, err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if n := strings.Count(string(raw), "\n"); n != 2 {
		t.Errorf("kept %d lines, want the 2 under a day old:\n%s", n, raw)
	}
}

func TestHealthVerdict(t *testing.T) {
	now := time.Now()
	ev := func(who, phase string, ms int64) healthEvent {
		return healthEvent{At: now, Who: who, Test: strings.HasSuffix(who, "-test"), Phase: phase, MS: ms, Read: "conversation", Code: 503}
	}
	probe := func(ok bool) healthEvent {
		return healthEvent{At: now, Who: "probe", Phase: "probe", OK: ok, Error: map[bool]string{false: "the chat answered 503"}[ok]}
	}
	failed := func(n int, who string) []healthEvent {
		out := []healthEvent{}
		for range n {
			out = append(out, ev(who, "failed", 0))
		}
		return out
	}
	hidden := func(e healthEvent) healthEvent { e.Hidden = true; return e }
	hiddenAll := func(es []healthEvent) []healthEvent {
		for i := range es {
			es[i].Hidden = true
		}
		return es
	}
	cases := []struct {
		name   string
		events []healthEvent
		title  string
		want   string
	}{
		{"quiet", []healthEvent{probe(true)}, "", ""},
		{"a short reconnect", []healthEvent{ev("admin", "ended", 4000), probe(true)}, "", ""},
		{"shown for 10 s", []healthEvent{ev("admin", "showing", 10000)}, `People see "Reconnecting to Front desk"`, "admin saw"},
		{"showing reported early", []healthEvent{ev("admin", "showing", 4000)}, "", ""},
		{"a long one, reported after", []healthEvent{ev("a@staff.example.com", "ended", 42000)}, `People see "Reconnecting to Front desk"`, "longest reported: 42s"},
		{"nine failed reads", failed(9, "admin"), "", ""},
		{"ten failed reads", failed(10, "admin"), "Front desk reads failing for people", "conversation 503 ×10"},
		{"the probe failed", []healthEvent{probe(true), probe(false)}, "Front desk chat not loading", "the chat answered 503"},
		{"the probe failed and recovered", []healthEvent{probe(false), probe(true)}, "", ""},
		{"test reports are not people's", []healthEvent{ev("factory-test", "showing", 10000)}, "", ""},
		{"a hidden tab's long outage", []healthEvent{hidden(ev("admin", "ended", 3360540)), probe(true)}, "", ""},
		{"a hidden tab's failed reads", hiddenAll(failed(10, "admin")), "", ""},
		{"a hidden tab beside a visible one", []healthEvent{hidden(ev("admin", "ended", 3360540)), ev("a@staff.example.com", "ended", 42000)}, `People see "Reconnecting to Front desk"`, "longest reported: 42s"},
	}
	for _, c := range cases {
		title, cause := healthVerdict(c.events)
		if title != c.title || !strings.Contains(cause, c.want) {
			t.Errorf("%s: %q, %q; want %q containing %q", c.name, title, cause, c.title, c.want)
		}
	}
}

// probeFixture is a probe against a fake dashboard that answers with status, and the notices it sent Front desk.
func probeFixture(t *testing.T, status *int) (*healthProbe, *[]string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/factory":
			http.Redirect(w, r, "/auth/gate?callbackUrl=%2Ffactory", http.StatusTemporaryRedirect)
		case "/auth/gate":
			w.WriteHeader(*status)
		case "/api/gate/session":
			http.Error(w, "no active session", http.StatusUnauthorized)
		default:
			t.Errorf("unexpected probe request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	var told []string
	p := newHealthProbe(dir)
	p.dir, p.alerts, p.origin = filepath.Join(dir, "health"), filepath.Join(dir, "tasks.db"), srv.URL
	p.tell = func(title string) error { told = append(told, title); return nil }
	p.sleep = func(time.Duration) {}
	p.clocks = []string{srv.URL + "/auth/gate"}
	p.command = func(_ context.Context, name string, _ ...string) ([]byte, error) {
		t.Errorf("unexpected command %s", name)
		return nil, nil
	}
	return p, &told
}

func TestHealthProbeRejectsFactoryWithoutSigninRedirect(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusOK, http.StatusTemporaryRedirect} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if len(r.Header.Values("Cookie")) != 0 {
					t.Errorf("probe sent a Cookie header to %s", r.URL.Path)
				}
				if r.Method != http.MethodGet || r.URL.Path != "/factory" {
					t.Errorf("unexpected probe request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if status == http.StatusTemporaryRedirect {
					w.Header().Set("Location", "/auth/signin?callbackUrl=%2Ffactory")
				}
				w.WriteHeader(status)
			}))
			defer server.Close()
			dir := t.TempDir()
			p := newHealthProbe(dir)
			p.dir, p.origin = dir, server.URL
			_, err := p.load(context.Background())
			want := fmt.Sprintf("GET /factory answered %d, not the gate's sign-in redirect", status)
			if err == nil || err.Error() != want {
				t.Errorf("load error = %v, want %q", err, want)
			}
		})
	}
}

func TestHealthProbeGateReads(t *testing.T) {
	for _, check := range []struct {
		name          string
		pageStatus    int
		sessionStatus int
		sessionBody   string
		slow          bool
		wantError     string
	}{
		{name: "healthy"},
		{name: "sign-in unavailable", pageStatus: 503, wantError: "GET /auth/gate answered 503"},
		{name: "OIDC refused", sessionStatus: 403, wantError: "GET /api/gate/session answered 403"},
		{name: "wrong unauthorized body", sessionStatus: 401, sessionBody: "unauthorized", wantError: `GET /api/gate/session answered 401 without "no active session"`},
		{name: "slow gate checks", slow: true, wantError: "took 6.0 s (over 5 s)"},
	} {
		t.Run(check.name, func(t *testing.T) {
			p := newHealthProbe(t.TempDir())
			if check.slow {
				start := time.Now()
				p.now = func() time.Time {
					defer func() { start = start.Add(6 * time.Second) }()
					return start
				}
			}
			public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
					t.Error("public gate checks must use anonymous GETs")
				}
				switch r.URL.Path {
				case "/factory":
					http.Redirect(w, r, "/auth/gate?callbackUrl=%2Ffactory", http.StatusTemporaryRedirect)
				case "/auth/gate":
					if r.URL.RawQuery != "" {
						t.Error("the probe followed the redirect instead of checking /auth/gate")
					}
					w.WriteHeader(cmp.Or(check.pageStatus, http.StatusOK))
				case "/api/gate/session":
					http.Error(w, cmp.Or(check.sessionBody, "no active session"), cmp.Or(check.sessionStatus, http.StatusUnauthorized))
				default:
					t.Errorf("unexpected public path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer public.Close()
			p.origin = public.URL
			_, err := p.load(context.Background())
			if check.wantError == "" && err != nil || check.wantError != "" && (err == nil || !strings.Contains(err.Error(), check.wantError)) {
				t.Fatalf("load error = %v, want %q", err, check.wantError)
			}
		})
	}
}

func openHealthAlerts(t *testing.T, path string) []Alert {
	t.Helper()
	all, err := latestAlerts(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return openAlerts(all)
}

func TestHealthProbeRaisesOneAlertAndClosesByItsCheck(t *testing.T) {
	status := 200
	p, told := probeFixture(t, &status)
	ctx := context.Background()
	if err := p.run(ctx); err != nil {
		t.Fatalf("healthy run: %v", err)
	}
	if as := openHealthAlerts(t, p.alerts); len(as) != 0 || len(*told) != 0 {
		t.Fatalf("healthy: alerts %+v, told %v", as, *told)
	}
	if _, err := os.Stat(filepath.Join(p.dir, "ok")); err != nil {
		t.Fatalf("healthy run left no ok file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(p.dir, "session")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("gate probe must not write a session file: %v", err)
	}
	okBefore, _ := os.Stat(filepath.Join(p.dir, "ok"))

	status = 503
	for range 2 { // still failing on the next run: the same alert, told once
		if err := p.run(ctx); err == nil {
			t.Fatal("a failing run returned no error")
		}
	}
	as := openHealthAlerts(t, p.alerts)
	if len(as) != 1 || as[0].Key != healthKey || as[0].Title != "Front desk chat not loading" || !strings.Contains(as[0].Cause, "503") ||
		as[0].Brief == "" || !strings.Contains(as[0].Check, "alert-check 'fresh'") || as[0].Group == "" {
		t.Fatalf("alerts = %+v; want one Front desk chat alert with a brief and a check", as)
	}
	if len(*told) != 1 || !strings.Contains((*told)[0], "Front desk chat not loading") {
		t.Errorf("told %v, want one notice", *told)
	}
	// a notice that did not go is sent on the next run
	tell := p.tell
	p.tell = func(string) error { return errors.New("service down") }
	_ = os.Remove(filepath.Join(p.dir, "told-frontdesk-health"))
	_ = p.run(ctx)
	p.tell = tell
	_ = p.run(ctx)
	if len(*told) != 2 {
		t.Errorf("after a failed notice, told %v; want it sent again", *told)
	}
	if okAfter, _ := os.Stat(filepath.Join(p.dir, "ok")); !okAfter.ModTime().Equal(okBefore.ModTime()) {
		t.Error("a failing run touched the ok file")
	}
	brief, _ := os.ReadFile(as[0].Brief)
	if !strings.Contains(string(brief), "find why people can't reach Front desk") {
		t.Errorf("brief = %s", brief)
	}

	status = 200
	if err := p.run(ctx); err != nil {
		t.Fatal(err)
	}
	over, err := runAlertCheck(t.TempDir(), []string{"fresh", filepath.Join(p.dir, "ok"), "90"}, time.Now())
	if err != nil || !over {
		t.Errorf("after a healthy run the alert's check says over=%v, %v", over, err)
	}
}

func TestHealthProbeRetriesOnceAndTimesTheLoad(t *testing.T) {
	status := 503
	p, _ := probeFixture(t, &status)
	tries := 0
	p.sleep = func(time.Duration) { tries++; status = 200 }
	if err := p.run(context.Background()); err != nil || tries != 1 {
		t.Fatalf("a blip read again: %v after %d retries", err, tries)
	}
	if as := openHealthAlerts(t, p.alerts); len(as) != 0 {
		t.Errorf("a blip raised %+v", as)
	}
	// slow is a failure too
	start := time.Now()
	calls := 0
	p.now = func() time.Time { calls++; return start.Add(time.Duration(calls) * 6 * time.Second) }
	if _, err := p.load(context.Background()); err == nil || !strings.Contains(err.Error(), "over 5 s") {
		t.Errorf("a 6 s load = %v, want slow", err)
	}
}

func TestHealthProbeClockDriftRaisesTheClockAlert(t *testing.T) {
	status := 200
	p, told := probeFixture(t, &status)
	ahead := []time.Duration{0, 0}
	p.clocks = nil
	for i := range ahead {
		clock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Date", time.Now().Add(ahead[i]).UTC().Format(http.TimeFormat))
		}))
		t.Cleanup(clock.Close)
		p.clocks = append(p.clocks, clock.URL)
	}
	var ran []string
	p.command = func(_ context.Context, name string, args ...string) ([]byte, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		if name == "journalctl" {
			return []byte("refused\nrefused\n"), nil
		}
		return nil, nil
	}
	ctx := context.Background()

	ahead[0] = 65 * time.Second // one wrong source alone raises nothing
	if err := p.run(ctx); err != nil {
		t.Fatal(err)
	}
	if as := openHealthAlerts(t, p.alerts); len(as) != 0 || len(ran) != 0 {
		t.Fatalf("one wrong source: alerts %+v, commands %v; want none", as, ran)
	}

	ahead[1] = 65 * time.Second
	for range 2 {
		if err := p.run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	as := openHealthAlerts(t, p.alerts)
	if len(as) != 1 || as[0].Key != clockKey || !strings.Contains(as[0].Cause, "behind") ||
		!strings.Contains(as[0].Cause, "2 gate envelopes were refused as skew") || !strings.Contains(as[0].Check, "clock-ok") {
		t.Fatalf("alerts = %+v; want one clock alert naming the drift and the skew refusals", as)
	}
	restarts := slices.DeleteFunc(slices.Clone(ran), func(c string) bool { return !strings.HasPrefix(c, "sudo ") })
	if !slices.Equal(restarts, []string{"sudo -n systemctl restart systemd-timesyncd"}) || len(*told) != 1 {
		t.Errorf("restarts %v, told %v; want one timesyncd restart and one notice over two drifting runs", restarts, *told)
	}
	if _, err := os.Stat(filepath.Join(p.dir, "clock-ok")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a drifting run kept the clock-ok file: %v", err)
	}

	start := time.Now() // a slow answer is no measure
	calls := 0
	p.now = func() time.Time { calls++; return start.Add(time.Duration(calls) * 3 * time.Second) }
	if _, err := p.clockDrift(ctx); err == nil || !strings.Contains(err.Error(), "over 2s") {
		t.Errorf("a 3 s answer = %v, want too slow", err)
	}
	p.now = time.Now

	ahead[0], ahead[1] = 0, 0
	if err := p.run(ctx); err != nil {
		t.Fatal(err)
	}
	over, err := runAlertCheck(t.TempDir(), []string{"fresh", filepath.Join(p.dir, "clock-ok"), "90"}, time.Now())
	if err != nil || !over {
		t.Errorf("after a run with the right time the clock alert's check says over=%v, %v", over, err)
	}
	p.clocks = append(p.clocks, "http://127.0.0.1:1") // a run without a reading keeps no ok file
	if err := p.run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.dir, "clock-ok")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a run with a failed source kept the clock-ok file: %v", err)
	}
}

// TestReconnectedKeepsHidden: the page's hidden flag reaches events.jsonl through /factory/reconnected.
func TestReconnectedKeepsHidden(t *testing.T) {
	cfg := config{healthDir: filepath.Join(t.TempDir(), "health")}
	service := http.NewServeMux()
	service.HandleFunc("POST /health/events", newServer(cfg).healthEvents)
	h := newServer(config{}).factoryRoutes(service)
	for _, body := range []string{
		`{"phase":"ended","ms":3360540,"read":"status","status":0,"page":"/factory","kind":"network","hidden":true}`,
		`{"phase":"ended","ms":42000,"read":"status","status":0,"page":"/factory","kind":"timeout","hidden":false}`,
		`{"phase":"ended","ms":12000,"read":"status","status":0,"page":"/factory"}`,
	} {
		if w := factoryTestCall(h, "POST", "/reconnected", body, factoryAdminUser); w.Code != 204 {
			t.Fatalf("POST %s = %d %s", body, w.Code, w.Body)
		}
	}
	now := time.Now()
	events, err := readHealthEvents(cfg.healthDir, now.Add(-time.Minute), now)
	if err != nil || len(events) != 3 {
		t.Fatalf("events = %+v, %v; want 3", events, err)
	}
	if !events[0].Hidden || events[1].Hidden || events[2].Hidden {
		t.Errorf("hidden = %v %v %v; want true false false", events[0].Hidden, events[1].Hidden, events[2].Hidden)
	}
}
