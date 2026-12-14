package exevms

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

const factorySelector = `service="factory",env="factory"`

// Factory VM alerts: the VMs send host metrics to production's VictoriaMetrics (jobs/vm-metrics), and the watch collector
// reads them every minute. A failed read raises nothing here: readVM's own alert says the metrics host can't be read, and
// while it is down nothing can tell how the factory VMs are.

// factoryLimits are the alerts. A limit's query is the lowest value over 10 minutes, so a burst never raises and a value
// is above the limit only if it held there. stopped has no limit: its query answers for each VM that reported lately.
var factoryLimits = map[string]struct {
	title, what string
	query       string
	limit       float64
}{
	"disk":    {"disk almost full", "root disk", `min_over_time((1 - node_filesystem_avail_bytes{` + factorySelector + `,mountpoint="/"} / node_filesystem_size_bytes{` + factorySelector + `,mountpoint="/"})[10m:1m])`, 0.85},
	"memory":  {"memory almost full", "memory", `min_over_time((1 - node_memory_MemAvailable_bytes{` + factorySelector + `} / node_memory_MemTotal_bytes{` + factorySelector + `})[10m:1m])`, 0.90},
	"stopped": {"stopped reporting", "metrics", `count_over_time(node_boot_time_seconds{` + factorySelector + `}[10m])`, 0},
}

// Metrics checks the configured VMs against the maintenance thresholds.
type Metrics struct {
	VMs       []string
	Dashboard string
	Query     MetricQuery
	Host      factory.Host
	Now       func() time.Time
	Every     time.Duration
}

// MetricQuery reads values by VM for a metric expression.
type MetricQuery func(context.Context, string) (map[string]float64, error)

// factoryBreached says whether the VM is past this limit, given its value and whether it has one. A VM with no value has
// stopped; for disk and memory that says nothing, so it is not a breach.
func factoryBreached(kind string, v float64, ok bool) bool {
	if kind == "stopped" {
		return !ok
	}
	return ok && v > factoryLimits[kind].limit
}

// Check raises an alert per VM past a limit; each alert's check closes it. A failed read costs only its own
// limit, until the next pass.
func (m Metrics) Check(ctx context.Context) error {
	all, err := m.Host.ListAlertStates(ctx)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	open := map[string]bool{}
	for _, alert := range all {
		if alert.Open {
			open[alert.Key] = true
		}
	}
	for _, alert := range all {
		if strings.HasPrefix(alert.Key, "factory-vm:disk:") && m.Now().Sub(alert.RaisedAt) < 24*time.Hour {
			open[alert.Key] = true
		}
	}
	var failures []error
	for kind, l := range factoryLimits {
		values, err := m.Query(ctx, l.query)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", kind, err))
			continue
		}
		for _, vm := range m.VMs {
			key := "factory-vm:" + kind + ":" + vm
			v, ok := values[vm]
			if open[key] || !factoryBreached(kind, v, ok) {
				continue
			}
			cause := "No metrics from this VM for 10 minutes: the VM, its factory-vmagent, or the route through production's metrics host is down. If every VM stopped, suspect the route. Nothing is acting on it yet; check the VM."
			if kind != "stopped" {
				cause = fmt.Sprintf("The %s stayed above %.0f%% for 10 minutes, lowest %.0f%%. Nothing is acting on it yet; free space or memory on the VM.", l.what, l.limit*100, v*100)
			}
			if err := m.Host.RaiseCheckedAlert(ctx, factory.CheckedAlert{Key: key, Title: vm + ": " + l.title, Cause: cause,
				Links: []string{"Factory dashboard=" + m.Dashboard}, CheckArgs: []string{"factory-vm", kind, vm}}); err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", key, err))
			}
		}
	}
	return errors.Join(failures...)
}

func (m Metrics) Tick(ctx context.Context, id string) {
	if id != "metrics" {
		return
	}
	for {
		checkCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		if err := m.Check(checkCtx); err != nil {
			slog.Error(fmt.Sprintf("watch collector: factory VMs: %v", err))
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-time.After(m.Every):
		}
	}
}

// MetricOver is an alert's check: over once the VM is back within the limit, and an error when metrics can't be read,
// so the alert stays open saying it can't verify.
func MetricOver(ctx context.Context, query MetricQuery, kind, vm string) (bool, error) {
	l, known := factoryLimits[kind]
	if !known {
		return false, fmt.Errorf("no factory limit %q", kind)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	values, err := query(ctx, l.query)
	if err != nil {
		return false, err
	}
	v, ok := values[vm]
	if !ok && kind != "stopped" {
		return false, fmt.Errorf("no %s value from %s: it may have stopped reporting", kind, vm)
	}
	return !factoryBreached(kind, v, ok), nil
}
