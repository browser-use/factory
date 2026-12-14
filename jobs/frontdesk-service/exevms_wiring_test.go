package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/alerts"
)

func TestExeVMPluginCommands(t *testing.T) {
	home, _ := vmWiringFixture(t, "dry")
	commands := builtinPlugins(DefaultPlugins(), home, tasksDB(home)).commands()
	for _, command := range []string{"disk-clean", "job-tmp", "vm-archive", "vm-facts"} {
		if commands[command] == nil {
			t.Fatalf("builtin command %q missing", command)
		}
	}
	check, broken := exeVMCommandCheck(t, commands)
	check("disk-clean", []string{"checks-worker"}, "checks-worker: 55% used, nothing to do\n", "", 0, false)
	check("disk-clean", []string{"not-listed"}, "", "not-listed is not a permanent VM\n", 1, false)
	check("disk-clean", []string{"checks-worker"}, "", broken.Error()+"\n", 1, true)
	check("job-tmp", nil, "job tmp: would free 0 folders, 0 bytes (0.0 GB); kept 0, unsure 0\n", "", 0, false)
	check("job-tmp", nil, "", broken.Error()+"\n", 1, true)
	check("vm-archive", nil, "", "usage: frontdesk-service vm-archive <vm>\n", 1, false)
	check("vm-archive", []string{"go-cleanup"}, "", "a permanent VM is never archived or deleted\n", 1, false)
	check("vm-archive", []string{"refusal"}, "", "refused: running: codex; related live workers: none\n", 1, false)
	archiveArgs := []string{"done"}
	var out, diagnostics bytes.Buffer
	if code := commands["vm-archive"](archiveArgs, commandOutput(&out, &diagnostics)); code != 0 || diagnostics.Len() != 0 {
		t.Fatalf("vm-archive: exit %d, stderr %q", code, diagnostics.String())
	}
	root := filepath.Join(home, "factory-notes", "vm-archive", "done")
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("archive directories: %v, %v", entries, err)
	}
	dir := filepath.Join(root, entries[0].Name())
	want := "archived to " + dir + "\nrelated live workers: none\n"
	if out.String() != want || vmFixtureRead(t, filepath.Join(dir, "manifest.txt")) != want {
		t.Errorf("archive output %q, want %q (also in manifest)", out.String(), want)
	}
	check("vm-archive", archiveArgs, "", broken.Error()+"\n", 1, true)
}

func TestExeVMPluginFactsCLI(t *testing.T) {
	home, store := vmWiringFixture(t, "dry")
	socket := filepath.Join(home, "admin.sock")
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	admin := &http.Server{Handler: adminHandler("", store, nil, nil, nil, nil), ReadHeaderTimeout: time.Second}
	served := make(chan error, 1)
	go func() { served <- admin.Serve(listener) }()
	t.Cleanup(func() {
		_ = admin.Close()
		if err := <-served; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	flags, prefix := log.Flags(), log.Prefix()
	log.SetFlags(0)
	log.SetPrefix("")
	t.Cleanup(func() { log.SetFlags(flags); log.SetPrefix(prefix) })
	check, broken := exeVMCommandCheck(t, (pluginRegistry{exevmsCommands(home, socket)}).commands())
	check("vm-facts", nil, "", "usage: frontdesk-service vm-facts <task id or alias>\n", 1, false)
	check("vm-facts", []string{"none/none"}, "", "404 Not Found: {\"error\":\"no task with that id\"}\n", 1, false)
	check("vm-facts", []string{"stale"}, `{"task":"stale","session":"","closed":false,"merged_prs":0,"open_issues":0,"issues_version":0,"finished_at":null,"holds":["not finished"]}`+"\n", "", 0, false)
	check("vm-facts", []string{"stale"}, "", broken.Error()+"\n", 1, true)
}

func exeVMCommandCheck(t *testing.T, commands map[string]func([]string, func(factory.CommandOutput) (int, error)) int) (func(string, []string, string, string, int, bool), error) {
	t.Helper()
	broken := errors.New("fixture writer failed")
	return func(name string, args []string, stdout, stderr string, code int, failedWrite bool) {
		t.Helper()
		var out, diagnostics bytes.Buffer
		emit := commandOutput(&out, &diagnostics)
		got := commands[name](args, func(output factory.CommandOutput) (int, error) {
			if failedWrite && len(output.Stdout) > 0 {
				return 0, broken
			}
			return emit(output)
		})
		if got != code || out.String() != stdout || diagnostics.String() != stderr {
			t.Errorf("%s %v: exit %d, stdout %q, stderr %q; want %d, %q, %q", name, args, got, out.String(), diagnostics.String(), code, stdout, stderr)
		}
	}, broken
}

func vmFixtureWrite(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func vmFixtureRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The SSH fixture never interprets its input as shell code and never dispatches to real SSH.
const vmFixtureSSH = `#!/bin/sh
set -eu
case "$*" in
  'vm-inventory ls --json'|'exe.dev ls --json') cat "$HOME/inventory.json" ;;
  'vm-inventory rm done') printf 'delete done\n' >> "$HOME/actions" ;;
  '-o BatchMode=yes '*)
    script=$(cat)
    case "$3:$script" in
      checks-worker` + exeVMHostSuffix + `:'df --output=pcent / | tail -1 | tr -dc 0-9') printf 55 ;;
      unreadable` + exeVMHostSuffix + `:*) printf 'fixture scan failed\n' >&2; exit 81 ;;
      *:*[Aa][Rr][Cc][Hh][Ii][Vv][Ee]_SESSION*)
        case "$script" in
          *'DIRTY\t'*)
            printf 'archive %s\n' "$3" >> "$HOME/actions"
            printf 'HOME\t/fixture\000'
            if [ "$3" = refusal` + exeVMHostSuffix + ` ]; then printf 'PROC\tcodex exec\000'; fi ;;
        esac ;;
      *:*)
        printf 'scan %s\n' "$3" >> "$HOME/actions"
        printf 'HOME\t/fixture\n'
        if [ "$3" = process` + exeVMHostSuffix + ` ]; then printf 'PROC\tcodex exec\n'; fi
        if [ "$3" = stash` + exeVMHostSuffix + ` ]; then printf 'STASH\t/fixture/repo\n'; fi ;;
    esac ;;
  *) printf 'unexpected fixture ssh: %s\n' "$*" >> "$HOME/actions"; exit 81 ;;
esac
`

var wantPermanentVMs = map[string]bool{
	"checks-worker": true, "ui-test-worker": true, "ui-scheduler": true, "factory-host": true,
	"review-worker": true, "review-worker-agents": true, "review-worker-hooks": true, "content": true,
	"crosstalk": true, "go-cleanup": true, "issue-worker": true, "bob-emil": true, "cloud-watch": true,
}

func vmWiringFixture(t *testing.T, mode string) (string, *store) {
	local, sshHost, sweep, build, protected := localHost, inventorySSH, sweepVM, buildVM, permanentVMs
	t.Cleanup(func() {
		localHost, inventorySSH, sweepVM, buildVM, permanentVMs = local, sshHost, sweep, build, protected
	})
	localHost, inventorySSH, sweepVM, buildVM, permanentVMs = "factory-host", "vm-inventory", "checks-worker", "issue-worker", wantPermanentVMs
	t.Setenv("FRONTDESK_VM_DISK_HOSTS", "checks-worker,factory-host")
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", filepath.Join(home, "bin")+":/usr/bin:/bin")
	vmFixtureWrite(t, filepath.Join(home, "bin", "ssh"), vmFixtureSSH, 0o700)
	vmFixtureWrite(t, filepath.Join(home, "bin", "claude"), `#!/bin/sh
case "$*" in
  'agents --json --all') printf '%s\n' '[{"id":"front","name":"Front desk","pid":1},{"id":"live","name":"live","pid":2,"state":"working"},{"id":"family","name":"family-2","pid":3,"state":"working"}]' ;;
  '-p '*) printf '%s\n' "$*" >> "$HOME/messages"; printf '%s\n' '{"result":"SENT"}' ;;
  *) exit 81 ;;
esac
`, 0o700)
	if err := os.Mkdir(filepath.Join(home, "software-factory"), 0o700); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(home, "factory-notes")
	vmFixtureWrite(t, filepath.Join(notes, "maintenance.log"), "2026-11-06 20:03 IST listed listed a prior reason\n", 0o600)
	vmFixtureWrite(t, filepath.Join(notes, "maintenance-go.mode"), mode, 0o600)
	if mode == "held" {
		vmFixtureWrite(t, filepath.Join(notes, "maintenance-go.mode"), "act", 0o600)
		vmFixtureWrite(t, filepath.Join(notes, "incident-hold"), "", 0o600)
	}
	vmFixtureWrite(t, filepath.Join(home, "actions"), "", 0o600)
	vmFixtureWrite(t, filepath.Join(home, ".claude", "jobs", ".keep"), "", 0o600)
	if err := os.MkdirAll(filepath.Dir(tasksDB(home)), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, err := openStore(DefaultPlugins(), ctx, tasksDB(home))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.close() })
	if err := st.syncThreads(ctx, []agent{{Name: "someone", State: "working", PID: 1}}); err != nil {
		t.Fatal(err)
	}
	for _, task := range []string{"live", "done", "issue-worker", "waiting", "listed", "process", "stash", "refusal", "family", "family-2"} {
		deployedTask(t, st, task)
	}
	st.setWait(ctx, "waiting", time.Now().Add(time.Hour), "CI")
	st.update(ctx, "stale", newTask("Old but unfinished"), &TaskEvent{At: time.Now().Add(-72 * time.Hour), Text: "Started"}, "")
	type inventoryVM struct {
		Name    string `json:"vm_name"`
		Comment string `json:"comment"`
	}
	var inventory []inventoryVM
	for _, name := range slices.Sorted(maps.Keys(wantPermanentVMs)) {
		inventory = append(inventory, inventoryVM{name, "done: permanent even with a matching finished task"})
	}
	inventory = append(inventory, inventoryVM{"stale", "missing-task: does not name a task"})
	for _, name := range []string{"live", "done", "unknown", "waiting", "listed", "process", "stash", "refusal", "family"} {
		inventory = append(inventory, inventoryVM{name, ""})
	}
	data, err := json.Marshal(map[string][]inventoryVM{"vms": inventory})
	if err != nil {
		t.Fatal(err)
	}
	vmFixtureWrite(t, filepath.Join(home, "inventory.json"), string(data), 0o600)
	return home, st
}

// permanent VMs the hourly check keeps even when their comment names a finished task or no task at all
func TestNamedPermanentVMsAreKept(t *testing.T) {
	for vm, comment := range map[string]string{
		"go-cleanup":  "go-cleanup: simplify backend/go",
		"cloud-watch": "cloud-watch: permanent; the only factory AWS place: security-watch queue reader and read-only AWS reviews, locked down",
	} {
		t.Run(vm, func(t *testing.T) {
			home, st := vmWiringFixture(t, "dry")
			ctx := context.Background()
			deployedTask(t, st, vm)
			inventory, err := json.Marshal(map[string][]map[string]string{"vms": {{"vm_name": vm, "comment": comment}, {"vm_name": "done"}}})
			if err != nil {
				t.Fatal(err)
			}
			vmFixtureWrite(t, filepath.Join(home, "inventory.json"), string(inventory), 0o600)
			gh := newGitHub("", nil)
			if err := newMaintainer(st, gh, home).SweepVMs(ctx); err != nil {
				t.Fatal(err)
			}
			log := vmFixtureRead(t, filepath.Join(home, "factory-notes", "maintenance-go.log"))
			if !strings.Contains(log, "keep "+vm+": permanent\n") || !strings.Contains(log, "would delete done task done\n") {
				t.Errorf("want permanent %s and an eligible control VM:\n%s", vm, log)
			}
			if got := maintenanceConfig(st, gh, home).PermanentVMs; !maps.Equal(got, wantPermanentVMs) {
				t.Errorf("wired permanent VMs = %v, want %v", got, wantPermanentVMs)
			}
		})
	}
}

func TestVMAlertClosesOnlyAfterACleanSweep(t *testing.T) {
	home, st := vmWiringFixture(t, "act")
	ctx := context.Background()
	m := newMaintainer(st, newGitHub("", nil), home)
	inventory := filepath.Join(home, "inventory.json")
	path := tasksDB(home)
	args := []string{"fresh", filepath.Join(home, "factory-notes", "maintenance-go.log.clean"), "3000"}
	check := func() (bool, error) { return runAlertCheck(home, args, time.Now()) }
	command := alertCheckCommand(args...)
	checker := &alerts.Checker{CheckerConfig: alerts.CheckerConfig{Policy: alertPolicy, Command: alertCommandPath, FindingExample: "Not a regression: sample renderer unavailable", Brief: genericAlertBrief, Hold: sessionHold, Path: path, Now: time.Now, RunCheck: func(_ context.Context, saved string) (int, string) {
		if saved != command {
			return 2, "unexpected maintenance alert check: " + saved
		}
		over, err := check()
		if err != nil {
			return 2, err.Error()
		}
		if over {
			return 0, ""
		}
		return 1, ""
	}}}
	sweep := func(vms string) {
		t.Helper()
		vmFixtureWrite(t, inventory, vms, 0o600)
		if err := m.SweepVMs(ctx); err != nil {
			t.Fatal(err)
		}
	}
	readAlert := func() Alert {
		t.Helper()
		all, err := latestAlerts(ctx, path)
		if err != nil || len(all) != 1 || all[0].Key != "maintenance-vms" || all[0].Source != "Maintenance" || all[0].Check != command {
			t.Fatalf("want one maintenance-vms alert with the fresh check, got %+v (%v)", all, err)
		}
		return all[0]
	}
	pass := func() Alert {
		t.Helper()
		if err := checker.Pass(ctx); err != nil {
			t.Fatal(err)
		}
		return readAlert()
	}

	const clean = `{"vms":[{"vm_name":"issue-worker"}]}`
	sweep(clean)
	if over, err := check(); err != nil || !over {
		t.Fatalf("clean sweep did not pass the fresh check: over=%v, err=%v", over, err)
	}
	sweep(`{"vms":[{"vm_name":"unreadable","comment":"done: finished task"}]}`)
	if over, err := check(); err != nil || over {
		t.Fatalf("unsure sweep should immediately fail the fresh check: over=%v, err=%v", over, err)
	}
	if alert := readAlert(); alert.ClearedAt != nil {
		t.Fatalf("unsure sweep should raise an open alert: %+v", alert)
	}
	for range alertCheckPasses {
		if alert := pass(); alert.ClearedAt != nil || alert.Passes != 0 || alert.Verify != "" {
			t.Fatalf("unsure sweep should keep the alert open without a check error: %+v", alert)
		}
	}
	sweep(clean)
	for count := 1; count <= alertCheckPasses; count++ {
		if alert := pass(); alert.Passes != count || (alert.ClearedAt != nil) != (count == alertCheckPasses) {
			t.Fatalf("after %d clean checks, unexpected alert state: %+v", count, alert)
		}
	}
}

func TestExeVMMaintenanceWiring(t *testing.T) {
	for _, mode := range []string{"dry", "held", "act"} {
		t.Run(mode, func(t *testing.T) {
			home, st := vmWiringFixture(t, mode)
			gh := newGitHub("http://127.0.0.1:1", &http.Client{Timeout: time.Second})
			m := newMaintainer(st, gh, home)
			if err := m.SweepVMs(context.Background()); err != nil {
				t.Fatal(err)
			}
			notes := filepath.Join(home, "factory-notes")
			got := vmFixtureRead(t, filepath.Join(notes, "maintenance-go.log"))
			actions := vmFixtureRead(t, filepath.Join(home, "actions"))
			record := vmFixtureRead(t, filepath.Join(notes, "maintenance.log"))
			if !strings.Contains(got, "keep stale: task not finished\n") {
				t.Errorf("stale should keep its base verdict when its comment names no task:\n%s", got)
			}
			for _, line := range []string{"keep issue-worker: permanent", "keep live: session live is working",
				"unknown matches no task", "waiting held: a declared wait", "keep process: running: codex", "stash stash in /fixture/repo",
				"keep listed: listed earlier, Factory main decides"} {
				if !strings.Contains(got, line) {
					t.Errorf("missing %q in:\n%s", line, got)
				}
			}
			if strings.Contains(actions, "unexpected fixture ssh:") || strings.Contains(actions, "scan issue-worker") || strings.Contains(actions, "scan live") {
				t.Errorf("unexpected SSH actions:\n%s", actions)
			}
			if mode != "act" {
				if strings.Contains(actions, "archive ") || strings.Contains(actions, "delete ") || strings.Count(record, "\n") != 1 || !strings.Contains(got, "would delete done task done") {
					t.Errorf("non-acting sweep acted: %s\n%s\n%s", actions, record, got)
				}
				return
			}
			for _, line := range []string{"scan done" + exeVMHostSuffix, "archive done" + exeVMHostSuffix, "delete done", "archive refusal" + exeVMHostSuffix, "archive family" + exeVMHostSuffix} {
				if !strings.Contains(actions, line+"\n") {
					t.Errorf("missing action %q in:\n%s", line, actions)
				}
			}
			if strings.Count(actions, "delete ") != 1 || !strings.Contains(record, "deleted done task done archived ") || !strings.Contains(record, "listed unknown matches no task") {
				t.Errorf("wrong deletions or records: %s\n%s", actions, record)
			}
			if messages := vmFixtureRead(t, filepath.Join(home, "messages")); !strings.Contains(messages, `to="Factory main"`) || !strings.Contains(messages, "unknown: matches no task") {
				t.Errorf("unexpected listing message: %s", messages)
			}
			if !strings.Contains(got, "archive refused: running: codex") || !strings.Contains(got, "live session family-2 of family-2") {
				t.Errorf("archive refusal missing: %s", got)
			}
			manifest, err := filepath.Glob(filepath.Join(notes, "vm-archive", "*", "*", "manifest.txt"))
			if err != nil || len(manifest) != 1 || !strings.Contains(manifest[0], "/done/") {
				t.Fatalf("wrong archive manifests: %v, %v", manifest, err)
			}
			if text := vmFixtureRead(t, manifest[0]); !strings.Contains(text, "related live workers: none") {
				t.Errorf("wrong manifest: %s", text)
			}
			if raw, err := alertsJSON(tasksDB(home)); err != nil || !strings.Contains(string(raw), "maintenance-vms") {
				t.Errorf("missing SQLite alert: %s (%v)", raw, err)
			}
		})
	}
	t.Run("leftovers-and-build", testExeVMLeftoversWiring)
}

func testExeVMLeftoversWiring(t *testing.T) {
	home, st := vmWiringFixture(t, "act")
	ctx := context.Background()
	notes := filepath.Join(home, "factory-notes")
	vmFixtureWrite(t, filepath.Join(notes, "issue-worker-worktrees.mode"), "act", 0o600)
	vmFixtureWrite(t, filepath.Join(home, "bin", "ssh"), `#!/bin/sh
set -eu
script=$(cat)
case "$3:$script" in
  checks-worker`+exeVMHostSuffix+`:*) printf 'PS\t1\t0\t/fixture\tinit\n' ;;
  issue-worker`+exeVMHostSuffix+`:*"worktree remove '/fixture/wt/done'"*)
    printf 'remove build worktree\n' >> "$HOME/actions" ;;
  issue-worker`+exeVMHostSuffix+`:*'status --porcelain --ignored=matching'*)
    printf 'WT\tdone\t/fixture/wt/done\t/fixture/repo\to/r\tdone\tabc\t1\t0\t0\t0\n'
    printf 'WT\tlive\t/fixture/wt/live\t/fixture/repo\to/r\tlive\tabc\t1\t0\t0\t0\n' ;;
  *) printf 'unexpected ssh\n' >> "$HOME/actions"; exit 81 ;;
esac
`, 0o700)
	vmFixtureWrite(t, filepath.Join(home, "bin", "bash"), `#!/bin/sh
set -eu
case "$(cat)" in
  "claude rm 'dead-record'") printf 'remove dead record\n' >> "$HOME/actions" ;;
  *'worktree list --porcelain'*) printf 'WT\t/fixture/repo\to/r\t/fixture/repo\tabc\tmain\t0\t0\t1\t0\n' ;;
  *) printf 'unexpected local script\n' >> "$HOME/actions"; exit 81 ;;
esac
`, 0o700)
	vmFixtureWrite(t, filepath.Join(home, "bin", "claude"), `#!/bin/sh
test "$*" = 'agents --json --all' || exit 81
printf '[{"id":"front","name":"Front desk","pid":1},{"id":"live","name":"live","pid":2,"state":"working","sessionId":"active"},{"id":"dead-record","name":"closed","state":"stopped","cwd":"/fixture/repo","startedAt":1}]\n'
`, 0o700)
	vmFixtureWrite(t, filepath.Join(home, ".claude", "projects", "fixture", "active.jsonl"), `{"text":"wt/live"}`, 0o600)
	if err := st.update(ctx, "closed", newTask("Closed"), &TaskEvent{Text: "Marked done", Kind: eventDone}, ""); err != nil {
		t.Fatal(err)
	}
	vmFixtureWrite(t, filepath.Join(notes, "stale", "notes.md"), "Keep referenced-archive.", 0o600)
	old := time.Now().Add(-31 * 24 * time.Hour)
	archiveRoot := filepath.Join(notes, "vm-archive")
	for _, name := range []string{"old-archive", "referenced-archive"} {
		dir := filepath.Join(archiveRoot, name)
		path := filepath.Join(dir, "manifest.txt")
		vmFixtureWrite(t, path, "archive", 0o600)
		for _, entry := range []string{path, dir} {
			if err := os.Chtimes(entry, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	m := newMaintainer(st, newGitHub("", nil), home)
	m.SweepLeftovers(ctx, time.Now())
	m.SweepBuildTrees(ctx)
	if got := vmFixtureRead(t, filepath.Join(home, "actions")); got != "remove dead record\nremove build worktree\n" {
		t.Errorf("unexpected operations: %q", got)
	}
	if _, err := os.Stat(filepath.Join(archiveRoot, "old-archive")); !os.IsNotExist(err) {
		t.Errorf("unreferenced old archive still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(archiveRoot, "referenced-archive")); err != nil {
		t.Errorf("open task's archive missing: %v", err)
	}
	if got := vmFixtureRead(t, filepath.Join(notes, "maintenance-go.log")); !strings.Contains(got, "keep issue-worker /fixture/wt/live: session live is working") {
		t.Errorf("no live build-worktree verdict: %s", got)
	}
}
