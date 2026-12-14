package exevms

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

// Config supplies the account, deployment paths and maintenance-specific integrations.
type Config struct {
	Home, Notes, BuildMode                  string
	InventorySSH, LocalVM, SweepVM, BuildVM string
	VMHostSuffix                            string
	PermanentVMs                            map[string]bool
	DiskVMs                                 []string
	MainSession, DeskPrefix                 string
	DiskEscalationContact                   string
	ProtectedPluginPathParts                []string
	PinnedSourcePath, PinnedSourceURL       string
	RollUpUsage                             func(context.Context, time.Time) (int64, error)
	GitHub                                  func(context.Context, string, any) error
	GitHubUnprocessable                     error
	GitHubProxyHost                         string
}

// IsPermanent reports whether a VM is exempt from task-VM deletion.
func (c Config) IsPermanent(name string) bool { return c.PermanentVMs[name] }

// HostName returns the configured SSH address for a VM.
func (c Config) HostName(name string) string { return name + c.VMHostSuffix }

// Task is the maintenance view of a task in the host application's snapshot.
type Task = factory.TaskSummary

// Agent is the maintenance view of a session record.
type Agent = factory.WorkerSession

type Facts = factory.TaskHistory

var ist = time.FixedZone("IST", 5*3600+1800)

func (c Config) vmScanScript() string {
	return "protectedPluginPathParts=(" + shWords(c.ProtectedPluginPathParts) + ")\n" +
		"pinnedSourcePath=" + shQuote(c.PinnedSourcePath) + "\n" +
		"pinnedSourceURL=" + shQuote(c.PinnedSourceURL) + "\n" + scanScript
}

func trimTo(text string, limit int) string {
	text = strings.TrimSpace(text)
	return text[:min(len(text), limit)]
}

// New wires the configured account, task data, and alert services into a maintainer.
func New(cfg Config, host factory.Host) *Maintainer {
	notes := cfg.Notes
	holding := prsHolding(cfg.GitHub, cfg.GitHubUnprocessable)
	get := ghGet(cfg.GitHub)
	m := &Maintainer{cfg: cfg, host: host, list: func(ctx context.Context) ([]VM, error) {
		machines, err := host.ListMachines(ctx)
		if err != nil {
			return nil, err
		}
		vms := make([]VM, 0, len(machines))
		for _, machine := range machines {
			vms = append(vms, VM{Name: machine.Name, Comment: machine.Comment})
		}
		return vms, nil
	}, agents: host.ListWorkers, covered: prCovers(holding), mergedPRs: holding,
		real: filepath.Join(notes, "maintenance.log"), log: filepath.Join(notes, "maintenance-go.log"),
		mode: filepath.Join(notes, "maintenance-go.mode"), hold: filepath.Join(notes, "incident-hold"),
		issueMode: cfg.BuildMode, projects: filepath.Join(cfg.Home, ".claude", "projects"),
		jobs: filepath.Join(cfg.Home, ".claude", "jobs"), archives: filepath.Join(notes, "vm-archive"), last: map[string]string{},
		tell: func(ctx context.Context, text string) error {
			return host.SendSessionMessage(ctx, cfg.MainSession, text)
		},
		raise: host.RaiseCheckedAlert, openPR: openPRLookup(cfg.GitHub), openHeads: openPRHeads(get), mainTree: mainFiles(get),
		remove: func(ctx context.Context, vm string) error {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			return exec.CommandContext(ctx, "ssh", cfg.InventorySSH, "rm "+vm).Run() //nolint:gosec // The VM name comes from the operator VM inventory.
		}}
	m.scan, m.sh, m.archive = m.sshScan, m.sshOrLocal, m.archiveVM
	m.hostScan = func(ctx context.Context, host string) (hostScan, error) {
		out, err := m.sh(ctx, host, sweepScanScript)
		if err != nil {
			return hostScan{}, err
		}
		return parseHostScan(string(out))
	}
	m.runOn = func(ctx context.Context, host, command string) error {
		_, err := m.sh(ctx, host, command)
		return err
	}
	return m
}
