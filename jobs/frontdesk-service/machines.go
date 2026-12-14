package frontdesk

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/exevms"
)

// The Machines page shows each permanent exe.dev machine with its role and other running machines with their tasks.
// Tasks are matched by the VM's name or the first word of its comment. The page is Admin-only and reads the list at most once a minute.
const (
	machinesFresh   = time.Minute
	machinesReadFor = 20 * time.Second // one read of the list and the tasks; well inside the server's write timeout
)

type machineTask struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	State      string `json:"state"`
	StatusLine string `json:"status_line,omitempty"`
}

type factoryMachine struct {
	Name      string `json:"name"`
	Role      string `json:"role"`   // its exe.dev comment
	Status    string `json:"status"` // as exe.dev says: running, paused...
	Permanent bool   `json:"permanent"`
	// Running is how many tasks run on it where the factory's rules say so: every session on the coordinator, every
	// issue fix on the issue-worker machine; absent elsewhere, so an idle coordinator still says 0.
	Running *int         `json:"running,omitempty"`
	Task    *machineTask `json:"task,omitempty"`
}

type machinesView struct {
	At       time.Time        `json:"at"`
	Machines []factoryMachine `json:"machines"`
}

type machines struct {
	list      func(context.Context) ([]exevms.VM, error)
	tasks     func(context.Context) (Tasks, error)
	permanent func(string) bool
	coordVM   string // the coordinator, where every session runs
	fixesVM   string // the machine every issue fix is built on
	now       func() time.Time

	mu     sync.Mutex
	cached *machinesView
	tried  time.Time // the last read of the list, kept so a failing list is not run again within the minute
	err    error     // that read's failure, nil when it worked
}

func newMachines(home string, st *store) *machines {
	cfg := exeVMConfig(home)
	return &machines{
		list:      func(ctx context.Context) ([]exevms.VM, error) { return exevms.ListVMs(ctx, cfg.InventorySSH) },
		tasks:     st.snapshot,
		permanent: cfg.IsPermanent,
		coordVM:   cfg.LocalVM,
		fixesVM:   cfg.BuildVM,
		now:       time.Now,
	}
}

func (m *machines) read(ctx context.Context) (machinesView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.tried.IsZero() && m.now().Sub(m.tried) < machinesFresh {
		if m.err != nil {
			return machinesView{}, m.err
		}
		return *m.cached, nil
	}
	m.tried = m.now()
	// the result is shared: one person leaving the page must not fail it for the minute, and a stuck read must not hold the
	// lock for every later request
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), machinesReadFor)
	defer cancel()
	vms, err := m.list(ctx)
	if err == nil {
		var snap Tasks
		if snap, err = m.tasks(ctx); err == nil {
			v := m.shape(vms, snap.Tasks)
			m.cached = &v
		}
	}
	m.err = err
	if err != nil {
		return machinesView{}, err
	}
	return *m.cached, nil
}

func (m *machines) shape(vms []exevms.VM, tasks []Task) machinesView {
	byID := make(map[string]Task, len(tasks))
	running, fixes := 0, 0
	for _, t := range tasks {
		byID[t.ID] = t
		if t.State == "running" {
			running++
			if strings.HasPrefix(t.ID, "issue-") {
				fixes++
			}
		}
	}
	v := machinesView{At: m.now().UTC(), Machines: []factoryMachine{}}
	for _, vm := range vms {
		fm := factoryMachine{Name: vm.Name, Role: vm.Comment, Status: vm.Status, Permanent: m.permanent(vm.Name)}
		switch vm.Name {
		case m.coordVM:
			fm.Running = &running
		case m.fixesVM:
			fm.Running = &fixes
		}
		if !fm.Permanent {
			if vm.Status != "running" {
				continue // a paused task machine does nothing
			}
			fm.Task = taskOf(byID, vm)
		}
		v.Machines = append(v.Machines, fm)
	}
	// permanent machines first, then task machines whose task still runs, each by name
	rank := func(fm factoryMachine) int {
		switch {
		case fm.Permanent:
			return 0
		case fm.Task != nil && fm.Task.State == "running":
			return 1
		default:
			return 2
		}
	}
	slices.SortStableFunc(v.Machines, func(a, b factoryMachine) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), strings.Compare(a.Name, b.Name))
	})
	return v
}

// taskOf is the one task a task machine was made for. Its name and the first word of its comment may name two different
// tasks; the hourly VM check calls that unsure, so the card names neither.
func taskOf(byID map[string]Task, vm exevms.VM) *machineTask {
	var found *machineTask
	for _, name := range exevms.TaskNames(vm.Name, vm.Comment) {
		t, ok := byID[name]
		if !ok {
			continue
		}
		if found != nil && found.ID != t.ID {
			return nil
		}
		found = &machineTask{ID: t.ID, Title: t.Title, State: t.State, StatusLine: t.StatusLine}
	}
	return found
}

// machinesRead serves GET /machines.
func (s *server) machinesRead(w http.ResponseWriter, r *http.Request) {
	if who, ok := viewer(r); !ok || who != primaryAdminLogin {
		fail(w, 403, "the Machines page is Admin's only")
		return
	}
	if s.machines == nil {
		fail(w, 404, "no machine list here")
		return
	}
	v, err := s.machines.read(r.Context())
	if err != nil {
		fail(w, 503, "the machine list can't be read now")
		return
	}
	respond(w, 200, v)
}
