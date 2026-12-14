package frontdesk

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/exevms"
)

// factoryServer answers the three limit queries from the given values, or with status when it is not 200.
func factoryServer(t *testing.T, status int, disk, memory map[string]string, reporting []string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		values := map[string]string{}
		q := r.URL.Query().Get("query")
		switch {
		case strings.Contains(q, "node_filesystem"):
			values = disk
		case strings.Contains(q, "node_memory"):
			values = memory
		default:
			for _, vm := range reporting {
				values[vm] = "10"
			}
		}
		result := []map[string]any{}
		for vm, v := range values {
			result = append(result, map[string]any{"metric": map[string]string{"instance": vm}, "value": []any{1.0, v}})
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"result": result}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

const factoryDashboard = "https://metrics.example.com/dashboard"

var factoryVMs = []string{"factory-host", "ui-test-worker", "ui-scheduler", "review-worker", "review-worker-agents", "review-worker-hooks", "checks-worker"}

func factoryCollector(t *testing.T, base string) (string, exevms.Metrics) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.db")
	return path, vmMetrics(path, base, factoryDashboard, factoryVMs)
}

func openFactoryKeys(t *testing.T, path string) map[string]Alert {
	t.Helper()
	all, err := latestAlerts(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]Alert{}
	for _, a := range openAlerts(all) {
		keys[a.Key] = a
	}
	return keys
}

func TestFactoryVMsRaiseOncePerBreach(t *testing.T) {
	srv := factoryServer(t, http.StatusOK,
		map[string]string{"review-worker": "0.86", "checks-worker": "0.85"},
		map[string]string{"ui-test-worker": "0.91", "review-worker": "0.90"},
		[]string{"factory-host", "ui-test-worker", "ui-scheduler", "review-worker", "review-worker-agents", "checks-worker"})
	path, metric := factoryCollector(t, srv.URL)
	for range 2 {
		if err := metric.Check(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	got := openFactoryKeys(t, path)
	want := []string{"factory-vm:disk:review-worker", "factory-vm:memory:ui-test-worker", "factory-vm:stopped:review-worker-hooks"}
	if len(got) != len(want) {
		t.Fatalf("open alerts %v, want %v", got, want)
	}
	for _, k := range want {
		a, ok := got[k]
		if !ok {
			t.Fatalf("no alert %s in %v", k, got)
		}
		if a.Check == "" || a.URL != factoryDashboard || a.Cause == "" {
			t.Errorf("%s lacks a check, link or cause: %+v", k, a)
		}
	}
	if !strings.Contains(got["factory-vm:disk:review-worker"].Cause, "above 85% for 10 minutes, lowest 86%") {
		t.Errorf("disk cause: %s", got["factory-vm:disk:review-worker"].Cause)
	}
}

// A failed read says nothing about the VMs: readVM's own alert covers the metrics host.
func TestFactoryVMsFailedReadRaisesNothing(t *testing.T) {
	path, metric := factoryCollector(t, factoryServer(t, http.StatusBadGateway, nil, nil, nil).URL)
	if err := metric.Check(context.Background()); err == nil {
		t.Fatal("want the failed read reported")
	}
	if got := openFactoryKeys(t, path); len(got) != 0 {
		t.Fatalf("raised %v on a failed read", got)
	}
}

func TestFactoryVMOver(t *testing.T) {
	srv := factoryServer(t, http.StatusOK, map[string]string{"review-worker": "0.90", "checks-worker": "0.40", "ui-scheduler": "NaN"}, nil, []string{"review-worker"})
	for _, tc := range []struct {
		kind, vm  string
		over, bad bool
	}{
		{"disk", "checks-worker", true, false},
		{"disk", "review-worker", false, false},
		{"disk", "ui-test-worker", false, true}, // no value: can't verify, so it stays open
		{"stopped", "review-worker", true, false},
		{"stopped", "ui-test-worker", false, false},
		{"disk", "ui-scheduler", false, true}, // NaN is not a recovery
		{"nonsense", "review-worker", false, true},
	} {
		over, err := factoryVMOver(context.Background(), http.DefaultClient, srv.URL, tc.kind, tc.vm)
		if over != tc.over || (err != nil) != tc.bad {
			t.Errorf("%s %s: over %v, err %v; want %v, error %v", tc.kind, tc.vm, over, err, tc.over, tc.bad)
		}
	}
	down := factoryServer(t, http.StatusBadGateway, nil, nil, nil)
	if over, err := factoryVMOver(context.Background(), http.DefaultClient, down.URL, "stopped", "review-worker"); over || err == nil {
		t.Errorf("metrics host down: over %v, err %v; want an error", over, err)
	}
}

// A VM's disk alert comes once a day: a closed one raised in the last day keeps the next quiet, an older one doesn't, and
// memory alerts still come on every new breach.
func TestFactoryVMDiskAlertOncePerDay(t *testing.T) {
	srv := factoryServer(t, http.StatusOK, map[string]string{"checks-worker": "0.90", "review-worker": "0.90"},
		map[string]string{"checks-worker": "0.95"}, factoryVMs)
	path, metric := factoryCollector(t, srv.URL)
	now := time.Now()
	closed := func(key string, raised time.Time) Alert {
		cleared := raised.Add(10 * time.Minute)
		return Alert{ID: key, Key: key, Title: key, Source: "Factory VM metrics", Cause: "c", URL: factoryDashboard, Check: "true", RaisedAt: raised, ClearedAt: &cleared}
	}
	err := withAlerts(context.Background(), path, func(_ []Alert, save func(Alert) error) error {
		for _, a := range []Alert{
			closed("factory-vm:disk:checks-worker", now.Add(-23*time.Hour)),
			closed("factory-vm:disk:review-worker", now.Add(-25*time.Hour)),
			closed("factory-vm:memory:checks-worker", now.Add(-time.Hour)),
		} {
			if err := save(a); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := metric.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := openFactoryKeys(t, path)
	for key, want := range map[string]bool{"factory-vm:disk:checks-worker": false, "factory-vm:disk:review-worker": true, "factory-vm:memory:checks-worker": true} {
		if _, open := got[key]; open != want {
			t.Errorf("%s open %v, want %v", key, open, want)
		}
	}
}
