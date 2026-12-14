package frontdesk

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/lib/metrics"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/exevms"
)

const exeVMHostSuffix = ".exe.xyz"

var (
	localHost    = env("FRONTDESK_VM_LOCAL", "")
	inventorySSH = env("FRONTDESK_VM_INVENTORY_SSH", "")
	permanentVMs = configuredPermanentVMs()
)

func exeVMConfig(home string) exevms.Config {
	notes := filepath.Join(home, "factory-notes")
	return exevms.Config{
		Home: home, Notes: notes, BuildMode: filepath.Join(notes, "issue-worker-worktrees.mode"),
		InventorySSH: inventorySSH, LocalVM: localHost, SweepVM: sweepVM, BuildVM: buildVM,
		VMHostSuffix: exeVMHostSuffix,
		DiskVMs:      configList("FRONTDESK_VM_DISK_HOSTS"),
		PermanentVMs: permanentVMs, MainSession: factoryMainSession, DeskPrefix: "Front desk",
		DiskEscalationContact:    primaryAdminLogin,
		ProtectedPluginPathParts: configList("FRONTDESK_VM_PROTECTED_PATH_PARTS"),
		PinnedSourcePath:         env("FRONTDESK_VM_PINNED_SOURCE_PATH", ""), PinnedSourceURL: env("FRONTDESK_VM_PINNED_SOURCE_URL", ""),
		GitHubProxyHost: env("FRONTDESK_GITHUB_PULL_HOST", ""),
	}
}

func newMaintainer(st *store, gh *github, home string) *exevms.Maintainer {
	return exevms.New(maintenanceConfig(st, gh, home), pluginHost{store: st, home: home, path: tasksDB(home), source: "Maintenance"})
}

func maintenanceConfig(st *store, gh *github, home string) exevms.Config {
	cfg := exeVMConfig(home)
	cfg.RollUpUsage = st.rollUpUsage
	cfg.GitHub, cfg.GitHubUnprocessable = gh.Get, errUnprocessable
	return cfg
}

func exevmsBackground(st *store, gh *github, home string) pluginRegistry {
	descriptor := exevms.Plugin()
	descriptor.Routes, descriptor.Commands = nil, nil
	maintainer := newMaintainer(st, gh, home)
	vms := strings.FieldsFunc(os.Getenv("FRONTDESK_METRICS_VMS"), func(r rune) bool { return r == ',' || r == ' ' })
	base := metricsURL()
	if base == "" || len(vms) == 0 {
		descriptor.Ticks = descriptor.Ticks[:1]
	}
	metrics := vmMetrics(tasksDB(home), base, os.Getenv("FRONTDESK_METRICS_DASHBOARD"), vms)
	return pluginRegistry{{descriptor: descriptor, run: func(ctx context.Context, tick string) {
		if tick == "metrics" {
			metrics.Tick(ctx, tick)
			return
		}
		if inventorySSH != "" && githubEnabled() {
			maintainer.Tick(ctx, tick)
		}
	}}}
}

func vmMetrics(path, base, dashboard string, vms []string) exevms.Metrics {
	return exevms.Metrics{VMs: vms, Dashboard: dashboard, Query: factoryMetricQuery(http.DefaultClient, base),
		Host: pluginHost{path: path, source: "Factory VM metrics"}, Now: time.Now, Every: time.Minute}
}

func exevmsAdmin(st *store) pluginRegistry {
	descriptor := exevms.Plugin()
	descriptor.Commands, descriptor.Ticks = nil, nil
	return pluginRegistry{{descriptor: descriptor, route: exevms.FactsHandler(pluginHost{store: st}, time.Now)}}
}

func exevmsCommands(home, socket string) pluginBinding {
	descriptor := exevms.Plugin()
	descriptor.Routes, descriptor.Ticks = nil, nil
	return pluginBinding{descriptor: descriptor, command: func(name string, args []string, emit func(factory.CommandOutput) (int, error)) int {
		errs := commandErrorWriter(emit)
		if name == "vm-facts" {
			err := exevms.FactsCommand(args, emit, func(route string, out io.Writer) error { return getAdmin(socket, route, out) })
			if err != nil {
				log.New(errs, log.Prefix(), log.Flags()).Print(err)
				return 1
			}
			return 0
		}
		gh := configuredGitHub(nil, nil)
		st, err := openHomeStoreReadOnly(context.Background(), home)
		if err == nil {
			defer func() { _ = st.close() }()
			err = newMaintainer(st, gh, home).Command(name, args, emit)
		}
		if err != nil {
			_, _ = fmt.Fprintln(errs, err)
			return 1
		}
		return 0
	}}
}

type vmFacts = factory.TaskHistory

var sshRetryWait = exevms.SSHRetryWait

func sshRetry(ctx context.Context, command func() *exec.Cmd) ([]byte, string, error) {
	return exevms.SSHRetry(ctx, command, sshRetryWait)
}

var errStaleIssues = errors.New("the task's issues changed since you read them: read vm-facts again before resolving")

var vmHistory = History{
	ParseStored:      parseStored,
	NamesLegacyIssue: namesAdmin,
	AllowedRecord: func(text string) bool {
		return text == reapEvent || text == "Stopped: card posted for Admin: close, backlog or restart" || stallReportEvent(text)
	},
	LegacyWaitCutoff: time.Date(2026, 11, 6, 6, 31, 55, 0, time.UTC),
	EventDone:        eventDone, EventCancelled: eventCancelled, EventNoNote: eventNoNote,
	IssueRaised: issueRaised, IssueResolved: issueResolved,
}

var adminExceptPrefixes = []string{"PR opened:", "PR merged:", "Approved by Admin", "Admin approved", "approvals.jsonl: Admin approved"}

// namesAdmin is rule step 5's issue from Admin: an event that names him, apart from approvals, PR titles, declared
// waits and legacy stall notices.
func namesAdmin(text string) bool {
	if !strings.Contains(strings.ToLower(text), "admin") || text == "Stopped: card posted for Admin: close, backlog or restart" || stallReportEvent(text) ||
		waitLine.MatchString(text) {
		return false
	}
	for _, p := range adminExceptPrefixes {
		if strings.HasPrefix(text, p) {
			return false
		}
	}
	return true
}

// vmFacts reads the task's facts in one transaction that holds the write lock (store.go opens with _txlock=immediate),
// so every part comes from the same moment and nothing, in this process or another, commits until the answer is
// returned: a hold written meanwhile waits for the read and is seen by the next one. A read-only transaction would be
// consistent too, but could return a moment that a later commit had already overtaken.
func (s *store) vmFacts(ctx context.Context, name string, now time.Time) (vmFacts, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return vmFacts{}, err
	}
	defer func() { _ = tx.Rollback() }()

	id, err := taskIDIn(ctx, tx, name)
	if err != nil {
		return vmFacts{}, err
	}
	if id == "" {
		return vmFacts{}, nil
	}
	snap, err := s.tasksIn(ctx, tx, id)
	if err != nil {
		return vmFacts{}, err
	}
	var t Task
	for _, c := range snap.Tasks {
		if c.ID == id {
			t = c
		}
	}
	if t.ID == "" {
		return vmFacts{}, sql.ErrNoRows
	}
	f := vmFacts{Found: true, Task: id, Session: t.Session, Closed: t.closed != "", Holds: []factory.TaskHold{}}

	prs, err := readPRs(ctx, tx, false)
	if err != nil {
		return vmFacts{}, err
	}
	deployed, notDeployed, open := 0, 0, 0
	for _, r := range prs {
		if r.TaskID != id || r.State == "closed" {
			continue
		}
		if r.State == "open" {
			open++
		}
		if r.State == "merged" {
			f.MergedPRs++
		}
		if r.State == "merged" && r.Step == "deployed" {
			deployed++
		} else {
			notDeployed++
		}
	}
	if open > 0 {
		f.Holds = append(f.Holds, factory.TaskHold{Kind: factory.HoldOpenPRs, Count: open})
	}
	var unanswered int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM ("+cardWaits+") WHERE id = ? AND answered = ''", id).Scan(&unanswered); err != nil {
		return vmFacts{}, err
	}
	if unanswered > 0 {
		f.Holds = append(f.Holds, factory.TaskHold{Kind: factory.HoldUnansweredCard})
	}

	return vmHistory.readFacts(ctx, tx, f, deployed != 0 && notDeployed == 0, now)
}

// taskIDStrict is taskID for a reader that must not mistake a failed lookup for no task: "" means none, an error a failed read.
func (s *store) taskIDStrict(ctx context.Context, name string) (string, error) {
	return taskIDIn(ctx, s.db, name)
}

// taskIDIn is taskIDStrict through db, a transaction or the store's connection.
func taskIDIn(ctx context.Context, db dbReader, name string) (string, error) {
	var id string
	switch err := db.QueryRowContext(ctx, "SELECT task_id FROM aliases WHERE alias = ?", name).Scan(&id); {
	case err == nil:
		return id, nil
	case err != sql.ErrNoRows:
		return "", err
	}
	switch err := db.QueryRowContext(ctx, "SELECT id FROM tasks WHERE id = ?", name).Scan(&id); err {
	case nil:
		return id, nil
	case sql.ErrNoRows:
		return "", nil
	default:
		return "", err
	}
}

func metricsURL() string { return os.Getenv("FRONTDESK_METRICS_URL") }

func factoryMetricQuery(client *http.Client, base string) exevms.MetricQuery {
	return func(ctx context.Context, query string) (map[string]float64, error) {
		return metrics.Vector(ctx, client, base, query, "instance")
	}
}

func factoryVMOver(ctx context.Context, client *http.Client, base, kind, vm string) (bool, error) {
	return exevms.MetricOver(ctx, factoryMetricQuery(client, base), kind, vm)
}
