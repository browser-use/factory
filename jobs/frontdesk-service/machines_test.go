package frontdesk

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/exevms"
)

func testMachines(vms []exevms.VM, tasks []Task, now *time.Time) (*machines, *int) {
	lists := 0
	return &machines{
		list:      func(context.Context) ([]exevms.VM, error) { lists++; return vms, nil },
		tasks:     func(context.Context) (Tasks, error) { return Tasks{Tasks: tasks}, nil },
		permanent: func(n string) bool { return n == "coord" || n == "fixes" || n == "dash" },
		coordVM:   "coord", fixesVM: "fixes",
		now: func() time.Time { return *now },
	}, &lists
}

func TestMachinesView(t *testing.T) {
	now := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	vms := []exevms.VM{
		{Name: "zz-old", Comment: "old-task: done long ago", Status: "running"},
		{Name: "fixes", Comment: "issue-worker: permanent", Status: "running"},
		{Name: "paused-task", Comment: "p: paused", Status: "paused"},
		{Name: "my-vm", Comment: "machines-page: build the page", Status: "running"},
		{Name: "dash", Comment: "checks-worker: permanent", Status: "running"},
		{Name: "coord", Comment: "coordinator", Status: "running"},
		{Name: "lost", Comment: "", Status: "running"},
		{Name: "other", Comment: "machines-page: two tasks", Status: "running"},
	}
	tasks := []Task{
		{ID: "machines-page", Title: "Machines page", State: "running", StatusLine: "building"},
		{ID: "old-task", Title: "Old", State: "done"},
		{ID: "issue-m-1", State: "running"},
		{ID: "issue-m-2", State: "done"},
		{ID: "other", State: "running"},
	}
	m, _ := testMachines(vms, tasks, &now)
	v, err := m.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, fm := range v.Machines {
		names = append(names, fm.Name)
	}
	want := []string{"coord", "dash", "fixes", "my-vm", "lost", "other", "zz-old"}
	if len(names) != len(want) {
		t.Fatalf("machines %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("machines %v, want %v", names, want)
		}
	}
	by := map[string]factoryMachine{}
	for _, fm := range v.Machines {
		by[fm.Name] = fm
	}
	if by["coord"].Running == nil || *by["coord"].Running != 3 || by["fixes"].Running == nil || *by["fixes"].Running != 1 ||
		by["dash"].Running != nil {
		t.Fatalf("running: coord %v fixes %v dash %v", by["coord"].Running, by["fixes"].Running, by["dash"].Running)
	}
	if task := by["my-vm"].Task; task == nil || task.ID != "machines-page" || task.StatusLine != "building" {
		t.Fatalf("my-vm task %+v", task)
	}
	if by["lost"].Task != nil || by["dash"].Task != nil || by["other"].Task != nil {
		t.Fatal("a machine without a matching task, or a permanent one, names none")
	}
	if !by["dash"].Permanent || by["my-vm"].Permanent {
		t.Fatal("permanent flags")
	}
}

func TestMachinesReadsTheListOnceAMinute(t *testing.T) {
	now := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	m, lists := testMachines([]exevms.VM{{Name: "coord", Status: "running"}}, nil, &now)
	for range 3 {
		if _, err := m.read(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(machinesFresh)
	if _, err := m.read(t.Context()); err != nil {
		t.Fatal(err)
	}
	if *lists != 2 {
		t.Fatalf("listed %d times, want 2", *lists)
	}
}

func TestMachinesReadIsAdminsAndSaysWhenTheListFails(t *testing.T) {
	now := time.Now()
	m, _ := testMachines(nil, nil, &now)
	m.list = func(context.Context) ([]exevms.VM, error) { return nil, errors.New("ssh down") }
	s := &server{machines: m}
	for _, tc := range []struct {
		as   string
		code int
	}{{"", 403}, {"bob", 403}, {"admin", 503}} {
		w := httptest.NewRecorder()
		s.machinesRead(w, httptest.NewRequest(http.MethodGet, "/machines?as="+tc.as, nil))
		if w.Code != tc.code {
			t.Errorf("as %q: %d, want %d", tc.as, w.Code, tc.code)
		}
	}
}

func TestMachinesFailingListRunsOnceAMinute(t *testing.T) {
	now := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	m, _ := testMachines(nil, nil, &now)
	calls := 0
	m.list = func(context.Context) ([]exevms.VM, error) { calls++; return nil, errors.New("ssh down") }
	for range 5 {
		if _, err := m.read(t.Context()); err == nil {
			t.Fatal("a failed list must fail the read")
		}
	}
	if calls != 1 {
		t.Fatalf("listed %d times within the minute, want 1", calls)
	}
	now = now.Add(machinesFresh)
	m.list = func(context.Context) ([]exevms.VM, error) {
		calls++
		return []exevms.VM{{Name: "coord", Status: "running"}}, nil
	}
	if v, err := m.read(t.Context()); err != nil || len(v.Machines) != 1 {
		t.Fatalf("after a minute: %v %v", v, err)
	}
}

func TestMachinesACancelledRequestIsNotCached(t *testing.T) {
	now := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	m, _ := testMachines(nil, nil, &now)
	m.list = func(ctx context.Context) ([]exevms.VM, error) {
		return []exevms.VM{{Name: "coord", Status: "running"}}, ctx.Err()
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.read(ctx); err != nil {
		t.Fatalf("a cancelled request failed the shared read: %v", err)
	}
}
