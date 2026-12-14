package exevms

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

func testMaintainer(t *testing.T, s *testTasks) *Maintainer {
	real := filepath.Join(t.TempDir(), "maintenance.log")
	if err := os.WriteFile(real, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return &Maintainer{cfg: testConfig(), host: s, real: real, raise: func(context.Context, factory.CheckedAlert) error { return nil },
		agents:  func(context.Context) ([]Agent, error) { return []Agent{{ID: "fd", Name: "Front desk", PID: 1}}, nil },
		scan:    func(context.Context, string) (vmScan, error) { return vmScan{Home: "/home/u"}, nil },
		covered: func(context.Context, string, string) (bool, error) { return false, nil },
		archive: func(context.Context, string, string) (vmArchive, error) { return vmArchive{Dir: "/archive"}, nil }}
}

// cleanup-vm runs the Go cleanup routine for good, so a finished, clean task of its name never deletes it
func TestGoCleanupVMIsPermanent(t *testing.T) {
	s := taskFixtures(t)
	deployedTask(t, s, "cleanup-vm")
	if v := testMaintainer(t, s).judge(context.Background(), "cleanup-vm", "cleanup-vm: simplify backend/go", time.Now()); v.delete() || v.Why != "permanent" {
		t.Fatalf("cleanup-vm judged %+v, want kept as permanent", v)
	}
}

// a VM goes only when every check passes; each one failing, or any read failing, keeps it
func TestVMKeptWhenAnyCheckFails(t *testing.T) {
	s := taskFixtures(t)
	deployedTask(t, s, "done1")
	deployedTask(t, s, "held1", "held by a note after the finish")
	now := time.Now()
	ctx := context.Background()
	if v := testMaintainer(t, s).judge(ctx, "done1", "", now); !v.delete() {
		t.Fatalf("clean VM kept: %+v", v)
	}
	if v := testMaintainer(t, s).judge(ctx, "other", "done1: a comment", now); !v.delete() || v.Task != "done1" {
		t.Fatalf("comment match: %+v", v)
	}
	for vm := range permanentVMs {
		if v := testMaintainer(t, s).judge(ctx, vm, "done1", now); v.delete() {
			t.Fatalf("permanent VM %s judged deletable", vm)
		}
	}
	deployedTask(t, s, "build-vm") // a finished task with the VM name must not make the shared build VM a task VM
	if v := testMaintainer(t, s).judge(ctx, "build-vm", "build-vm: permanent; one build machine for every issue fix", now); v.Why != "permanent" {
		t.Fatalf("build-vm judged %+v, want permanent", v)
	}
	bad := errors.New("down")
	for name, tweak := range map[string]func(*Maintainer){
		"agents unreadable": func(m *Maintainer) { m.agents = func(context.Context) ([]Agent, error) { return nil, bad } },
		"scan failed":       func(m *Maintainer) { m.scan = func(context.Context, string) (vmScan, error) { return vmScan{}, bad } },
		"live session": func(m *Maintainer) {
			m.agents = func(context.Context) ([]Agent, error) {
				return []Agent{{ID: "a", Name: "done1", PID: 5, Status: "busy"}}, nil
			}
		},
		"blocked session with no process": func(m *Maintainer) {
			m.agents = func(context.Context) ([]Agent, error) {
				return []Agent{{ID: "a", Name: "done1", State: "blocked", Status: "idle"}}, nil
			}
		},
		"listed earlier": func(m *Maintainer) {
			m.real = filepath.Join(t.TempDir(), "log")
			os.WriteFile(m.real, []byte("2026-11-06 20:03 IST listed done1 an unmerged branch\n"), 0o644)
		},
		"log unreadable":   func(m *Maintainer) { m.real = t.TempDir() },
		"agents malformed": func(m *Maintainer) { m.agents = func(context.Context) ([]Agent, error) { return []Agent{{}}, nil } },
		"log missing":      func(m *Maintainer) { m.real = filepath.Join(t.TempDir(), "gone") },
		"agents empty":     func(m *Maintainer) { m.agents = func(context.Context) ([]Agent, error) { return nil, nil } },
		"process": func(m *Maintainer) {
			m.scan = func(context.Context, string) (vmScan, error) {
				return vmScan{Home: "/h", Procs: []string{"codex exec"}}, nil
			}
		},
		"stash": func(m *Maintainer) {
			m.scan = func(context.Context, string) (vmScan, error) { return vmScan{Home: "/h", Stash: []string{"/h/x"}}, nil }
		},
		"unmerged commits": func(m *Maintainer) {
			m.scan = func(context.Context, string) (vmScan, error) {
				return vmScan{Home: "/h", Refs: []vmRef{{Dir: "/h/x", Name: "b", Sha: "abc", Repo: "o/r"}}}, nil
			}
		},
		"commit lookup failed": func(m *Maintainer) {
			m.scan = func(context.Context, string) (vmScan, error) {
				return vmScan{Home: "/h", Refs: []vmRef{{Dir: "/h/x", Name: "b", Sha: "abc", Repo: "o/r"}}}, nil
			}
			m.covered = func(context.Context, string, string) (bool, error) { return false, bad }
		},
	} {
		m := testMaintainer(t, s)
		tweak(m)
		if v := m.judge(ctx, "done1", "", now); v.delete() {
			t.Errorf("%s: VM deletable", name)
		}
	}
	for _, c := range []struct{ vm, comment, why string }{
		{"held1", "", "held"}, {"nobody", "", "no task"}, {"done1", "held1: x", "different tasks"}, {"done1", "", "waiting for the hour"},
	} {
		at := now
		if c.why == "waiting for the hour" {
			at = now.Add(-90 * time.Minute)
		}
		if v := testMaintainer(t, s).judge(ctx, c.vm, c.comment, at); v.delete() || !strings.Contains(v.Why, c.why) {
			t.Errorf("%+v: %+v", c, v)
		}
	}
}

func TestParseVMScan(t *testing.T) {
	s, err := parseVMScan("HOME\t/home/u\nPROC\tcodex codex exec\nREF\t/home/u/c\tb\tabc\t1\to/r\n")
	if err != nil || s.Home != "/home/u" || len(s.Procs) != 1 || len(s.Refs) != 1 || !s.Refs[0].InMain {
		t.Fatalf("%+v %v", s, err)
	}
	if _, err := parseVMScan("garbage"); err == nil {
		t.Fatal("unreadable scan accepted")
	}
	for args, want := range map[string]string{
		"codex exec x": "codex", "/usr/bin/node /opt/@openai/codex/bin/codex.js": "codex", "claude --bg": "claude",
		"go test ./...": "go test", "go -C /x test ./...": "go test", "/tmp/go-build1/a.test -test.v": "go test",
		"sshd: worker": "", "go build ./test": "", "bash -s": "", "vim /home/u/.claude/notes": "",
	} {
		if got := workerIn(args); got != want {
			t.Errorf("workerIn(%q) = %q, want %q", args, got, want)
		}
	}
}

// the scan finds every checkout, however deep, and any git failure fails it
func TestVMScanScriptFailsClosed(t *testing.T) {
	home := t.TempDir()
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	origin := filepath.Join(home, "origin.git")
	deep := filepath.Join(home, "a/b/c/d/e/f/node_modules/repo")
	os.MkdirAll(filepath.Dir(deep), 0o755)
	git(home, "init", "-q", "--bare", "-b", "main", origin)
	git(home, "clone", "-q", origin, deep)
	git(deep, "commit", "-q", "--allow-empty", "-m", "base")
	git(deep, "push", "-q", "origin", "HEAD:main")
	git(deep, "checkout", "-q", "-b", "work")
	git(deep, "commit", "-q", "--allow-empty", "-m", "unmerged")
	uv := filepath.Join(home, ".cache/uv") // uv cache: an empty .git marker and a git dependency clone with no main
	os.MkdirAll(filepath.Join(uv, "sdists-v10"), 0o755)
	os.WriteFile(filepath.Join(uv, "sdists-v10", ".git"), nil, 0o644)
	git(home, "init", "-q", "-b", "dep", filepath.Join(uv, "git-v1/checkouts/x"))
	git(filepath.Join(uv, "git-v1/checkouts/x"), "remote", "add", "origin", origin+".none")
	os.Symlink(filepath.Join(uv, "git-v1/checkouts/x"), filepath.Join(home, "uvlink")) // reached through a link: still uv's
	run := func() (string, error) {
		cmd := exec.Command("bash", "-s")
		cmd.Env = append(os.Environ(), "HOME="+home)
		cmd.Stdin = strings.NewReader(vmScanScript)
		out, err := cmd.Output()
		return string(out), err
	}
	out, err := run()
	if err != nil {
		t.Fatalf("clean scan failed: %v %s", err, out)
	}
	s, err := parseVMScan(out)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range s.Refs {
		found = found || (r.Name == "work" && !r.InMain)
	}
	if !found {
		t.Fatalf("deep unmerged branch not reported: %+v", s.Refs)
	}
	broken := filepath.Join(home, "broken")
	unborn := filepath.Join(home, "unborn")
	for _, c := range []struct {
		name         string
		breakIt, fix func()
	}{
		{"broken checkout", func() {
			os.MkdirAll(broken, 0o755)
			os.WriteFile(filepath.Join(broken, ".git"), []byte("gitdir: /nonexistent\n"), 0o644)
		}, func() { os.RemoveAll(broken) }},
		{"no origin/main in an empty clone", func() {
			empty := filepath.Join(home, "empty.git")
			git(home, "init", "-q", "--bare", empty)
			git(home, "clone", "-q", empty, unborn)
		}, func() { os.RemoveAll(unborn) }},
		{"fetch fails", func() { os.Rename(origin, origin+".gone") }, func() { os.Rename(origin+".gone", origin) }},
	} {
		c.breakIt()
		if out, err := run(); err == nil {
			t.Errorf("%s: scan exited 0: %s", c.name, out)
		}
		c.fix()
		if out, err := run(); err != nil {
			t.Fatalf("after %s: clean scan failed: %v %s", c.name, err, out)
		}
	}
}

func pluginGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Plugin Author", "-c", "user.email=a@plugins.example"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// fullCloneOf clones to dir a new repository whose main is on its origin: an ordinary checkout that would pass step 7 elsewhere
func fullCloneOf(t *testing.T, dir string) {
	t.Helper()
	origin := t.TempDir()
	pluginGit(t, origin, "init", "-q", "-b", "main")
	pluginGit(t, origin, "commit", "-q", "--allow-empty", "-m", "upstream")
	os.MkdirAll(filepath.Dir(dir), 0o755)
	pluginGit(t, origin, "clone", "-q", origin, dir)
}

// only a plain Codex plugin copy at exactly ~/.codex/.tmp/plugins is left out; anything else there holds the VM
func TestVMScanLeavesOutOnlyAPlainPluginCopy(t *testing.T) {
	home := t.TempDir()
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=Plugin Author", "-c", "user.email=a@plugins.example"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	plugins := filepath.Join(home, ".codex", ".tmp", "plugins")
	fresh := func() {
		t.Helper()
		os.RemoveAll(filepath.Join(home, ".codex"))
		os.MkdirAll(plugins, 0o755)
		git(plugins, "init", "-q", "-b", "main")
		os.WriteFile(filepath.Join(plugins, "f"), []byte("x"), 0o644)
		git(plugins, "add", "f")
		git(plugins, "commit", "-q", "-m", "copy")
	}
	run := func() (string, error) {
		cmd := exec.Command("bash", "-s")
		cmd.Env = append(os.Environ(), "HOME="+home)
		cmd.Stdin = strings.NewReader(vmScanScript)
		out, err := cmd.Output()
		return string(out), err
	}
	fresh()
	out, err := run()
	if err != nil {
		t.Fatalf("a plain copy failed the scan: %v %s", err, out)
	}
	sha := pluginGit(t, plugins, "rev-parse", "HEAD")
	if s, err := parseVMScan(out); err != nil || len(s.Kept) != 1 || s.Kept[0] != "~/.codex/.tmp/plugins "+sha[:9] {
		t.Errorf("the plain copy's commit is not reported: %v %v", s.Kept, err)
	}
	// Codex's later syncs keep the newer upstream commit under refs/codex/ beside main
	git(plugins, "commit", "-q", "--allow-empty", "-m", "upstream")
	synced := pluginGit(t, plugins, "rev-parse", "HEAD")
	git(plugins, "update-ref", "refs/codex/curated-sync", synced)
	git(plugins, "reset", "-q", "--hard", sha)
	if out, err := run(); err != nil {
		t.Errorf("a synced copy failed the scan: %v %s", err, out)
	} else if s, err := parseVMScan(out); err != nil || len(s.Kept) != 2 {
		t.Errorf("the synced copy's commits are not reported: %v %v", s.Kept, err)
	}
	for _, c := range []struct {
		name   string
		change func()
	}{
		{"untracked file", func() { os.WriteFile(filepath.Join(plugins, "u"), nil, 0o644) }},
		{"ignored file", func() {
			os.WriteFile(filepath.Join(plugins, ".git", "info", "exclude"), []byte("i\n"), 0o644)
			os.WriteFile(filepath.Join(plugins, "i"), nil, 0o644)
		}},
		{"edit", func() { os.WriteFile(filepath.Join(plugins, "f"), []byte("y"), 0o644) }},
		{"stash", func() { os.WriteFile(filepath.Join(plugins, "f"), []byte("y"), 0o644); git(plugins, "stash", "-q") }},
		{"remote", func() { git(plugins, "remote", "add", "origin", "/nonexistent") }},
		{"our second commit", func() { git(plugins, "-c", "user.name=Maintainer", "commit", "-q", "--allow-empty", "-m", "ours") }},
		{"a tag", func() { git(plugins, "tag", "v1") }},
		{"second branch", func() {
			git(plugins, "checkout", "-q", "--orphan", "other")
			git(plugins, "commit", "-q", "-m", "other")
		}},
		{"unreachable commit", func() { git(plugins, "commit", "-q", "--amend", "-m", "again") }},
		{"a clone with a working origin", func() {
			os.RemoveAll(plugins)
			fullCloneOf(t, plugins)
		}},
		{"linked worktree", func() { git(plugins, "worktree", "add", "-q", "--detach", filepath.Join(home, ".codex", "wt")) }},
		{"our author", func() {
			git(plugins, "-c", "user.name=Maintainer", "-c", "user.email=a@b", "commit", "-q", "--amend", "--reset-author", "-m", "x")
			git(plugins, "reflog", "expire", "--expire=now", "--all")
			git(plugins, "gc", "-q", "--prune=now")
		}},
		{"our email", func() {
			git(plugins, "-c", "user.name=a", "-c", "user.email=X@EXAMPLE.TEST", "commit", "-q", "--amend", "--reset-author", "-m", "x")
			git(plugins, "reflog", "expire", "--expire=now", "--all")
			git(plugins, "gc", "-q", "--prune=now")
		}},
		{"checkout nested inside", func() { git(plugins, "init", "-q", filepath.Join(plugins, "nested")) }},
		{"another checkout beside it", func() { git(home, "init", "-q", filepath.Join(home, ".codex", ".tmp", "plugins-clone-x")) }},
		{"checkout behind a symlink", func() {
			elsewhere := filepath.Join(t.TempDir(), "repo")
			git(home, "init", "-q", elsewhere)
			os.Symlink(elsewhere, filepath.Join(home, ".codex", "other"))
		}},
		{"the copy itself a symlink", func() {
			elsewhere := filepath.Join(t.TempDir(), "plugins")
			os.Rename(plugins, elsewhere)
			os.Symlink(elsewhere, plugins)
		}},
		{"not git at all", func() {
			os.WriteFile(filepath.Join(plugins, ".git", "HEAD"), []byte("garbage"), 0o644)
		}},
	} {
		fresh()
		c.change()
		if out, err := run(); err == nil {
			t.Errorf("%s: the scan passed: %s", c.name, out)
		}
	}
	// git's own variables in the environment can't point the checks at something else
	fresh()
	os.WriteFile(filepath.Join(plugins, "f"), []byte("y"), 0o644)
	clean := t.TempDir()
	os.WriteFile(filepath.Join(clean, "f"), []byte("x"), 0o644)
	cmd := exec.Command("bash", "-s")
	cmd.Env = append(os.Environ(), "HOME="+home, "GIT_WORK_TREE="+clean)
	cmd.Stdin = strings.NewReader(vmScanScript)
	if out, err := cmd.Output(); err == nil {
		t.Errorf("GIT_WORK_TREE hid an edit: %s", out)
	}
}

// only a finished or interrupted Codex plugin sync directly at ~/.codex/.tmp/plugins-clone-* is left out; anything else there holds the VM
func TestVMScanLeavesOutOnlyAnInterruptedPluginClone(t *testing.T) {
	home := t.TempDir()
	tmp := filepath.Join(home, ".codex", ".tmp")
	clone := filepath.Join(tmp, "plugins-clone-AbC123")
	git := func(dir string, args ...string) string {
		t.Helper()
		return pluginGit(t, dir, args...)
	}
	// the commit an interrupted sync fetched: into refs/codex, with no branch, HEAD, index or files
	build := func(dir string) {
		t.Helper()
		os.MkdirAll(dir, 0o755)
		git(dir, "init", "-q", "-b", "main")
		os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644)
		git(dir, "add", "f")
		git(dir, "commit", "-q", "-m", "upstream")
		git(dir, "update-ref", "refs/codex/curated-sync", "HEAD")
		git(dir, "update-ref", "-d", "refs/heads/main")
		os.RemoveAll(filepath.Join(dir, ".git", "logs"))
		os.Remove(filepath.Join(dir, ".git", "index"))
		os.Remove(filepath.Join(dir, "f"))
	}
	fresh := func() {
		t.Helper()
		os.RemoveAll(filepath.Join(home, ".codex"))
		build(clone)
	}
	run := func() (string, error) {
		cmd := exec.Command("bash", "-s")
		cmd.Env = append(os.Environ(), "HOME="+home)
		cmd.Stdin = strings.NewReader(vmScanScript)
		out, err := cmd.Output()
		return string(out), err
	}
	// a new commit on the fetched one, by the given author, moved to refs/codex/curated-sync
	commitAs := func(name string) {
		t.Helper()
		tree := git(clone, "rev-parse", "refs/codex/curated-sync^{tree}")
		sha := git(clone, "-c", "user.name="+name, "-c", "user.email=a@b", "commit-tree", tree, "-p", "refs/codex/curated-sync", "-m", "x")
		git(clone, "update-ref", "refs/codex/curated-sync", sha)
	}
	fresh()
	out, err := run()
	if err != nil {
		t.Fatalf("an interrupted clone failed the scan: %v %s", err, out)
	}
	sha := git(clone, "rev-parse", "refs/codex/curated-sync")
	if s, err := parseVMScan(out); err != nil || len(s.Kept) != 1 || s.Kept[0] != "~/.codex/.tmp/plugins-clone-AbC123 "+sha[:9] {
		t.Errorf("the clone's commit is not reported: %v %v", s.Kept, err)
	}
	// a finished sync: the plugin copy's own commit checked out on main beside refs/codex, and the copy itself
	finished := func() string {
		t.Helper()
		fresh()
		git(clone, "update-ref", "refs/heads/main", "refs/codex/curated-sync")
		git(clone, "reset", "-q", "--hard")
		if out, err := exec.Command("cp", "-a", clone, filepath.Join(tmp, "plugins")).CombinedOutput(); err != nil {
			t.Fatalf("cp: %v %s", err, out)
		}
		return git(clone, "rev-parse", "HEAD")
	}
	fsha := finished()
	if out, err := run(); err != nil {
		t.Errorf("a finished clone failed the scan: %v %s", err, out)
	} else if s, err := parseVMScan(out); err != nil || !slices.Contains(s.Kept, "~/.codex/.tmp/plugins-clone-AbC123 "+fsha[:9]) {
		t.Errorf("the finished clone's commit is not reported: %v %v", s.Kept, err)
	}
	for _, c := range []struct {
		name   string
		change func()
	}{
		{"no plugin copy", func() { os.RemoveAll(filepath.Join(tmp, "plugins")) }},
		{"a plugin copy that fails its own checks", func() { os.WriteFile(filepath.Join(tmp, "plugins", "u"), nil, 0o644) }},
		{"another commit than the plugin copy's", func() {
			git(clone, "-c", "user.name=Other Developer", "commit", "-q", "--amend", "--allow-empty", "-m", "implement task")
			git(clone, "update-ref", "-d", "refs/codex/curated-sync")
			git(clone, "reflog", "expire", "--expire=now", "--all")
			git(clone, "gc", "-q", "--prune=now")
		}},
		{"an extra commit under refs/codex", func() {
			git(clone, "-c", "user.name=Other Developer", "commit", "-q", "--allow-empty", "-m", "implement task")
			git(clone, "update-ref", "refs/codex/extra", "HEAD")
			git(clone, "reset", "-q", "--hard", "HEAD~1")
		}},
	} {
		finished()
		c.change()
		if out, err := run(); err == nil {
			t.Errorf("finished clone, %s: the scan passed: %s", c.name, out)
		}
	}
	for _, c := range []struct {
		name   string
		change func()
	}{
		{"a clone with a working origin", func() {
			os.RemoveAll(clone)
			fullCloneOf(t, clone)
		}},
		{"a file in the work tree", func() { os.WriteFile(filepath.Join(clone, "u"), nil, 0o644) }},
		{"an ignored file", func() {
			os.WriteFile(filepath.Join(clone, ".git", "info", "exclude"), []byte("i\n"), 0o644)
			os.WriteFile(filepath.Join(clone, "i"), nil, 0o644)
		}},
		{"an empty directory", func() { os.Mkdir(filepath.Join(clone, "d"), 0o755) }},
		{"a staged file", func() { git(clone, "read-tree", "refs/codex/curated-sync") }},
		{"a stash", func() { git(clone, "update-ref", "refs/stash", "refs/codex/curated-sync") }},
		{"a remote", func() { git(clone, "remote", "add", "origin", "/nonexistent") }},
		{"a branch", func() { git(clone, "update-ref", "refs/heads/other", "refs/codex/curated-sync") }},
		{"a HEAD commit", func() { git(clone, "update-ref", "refs/heads/main", "refs/codex/curated-sync") }},
		{"a detached HEAD", func() { git(clone, "update-ref", "--no-deref", "HEAD", "refs/codex/curated-sync") }},
		{"a ref outside refs/codex", func() { git(clone, "update-ref", "refs/notes/x", "refs/codex/curated-sync") }},
		{"no refs", func() { git(clone, "update-ref", "-d", "refs/codex/curated-sync") }},
		{"a tag under refs/codex", func() {
			git(clone, "tag", "-a", "t", "-m", "x", "refs/codex/curated-sync")
			git(clone, "update-ref", "refs/codex/tag", git(clone, "rev-parse", "refs/tags/t"))
			git(clone, "update-ref", "-d", "refs/tags/t")
		}},
		{"a blob under refs/codex", func() {
			git(clone, "update-ref", "refs/codex/blob", git(clone, "rev-parse", "refs/codex/curated-sync:f"))
		}},
		{"our author at the tip", func() { commitAs("Maintainer") }},
		{"our author under the tip", func() { commitAs("Maintainer"); commitAs("Plugin Author") }},
		{"our email", func() {
			tree := git(clone, "rev-parse", "refs/codex/curated-sync^{tree}")
			sha := git(clone, "-c", "user.name=a", "-c", "user.email=X@EXAMPLE.TEST", "commit-tree", tree, "-m", "x")
			git(clone, "update-ref", "refs/codex/curated-sync", sha)
			git(clone, "gc", "-q", "--prune=now")
		}},
		{"an unreachable commit", func() {
			commitAs("Plugin Author")
			git(clone, "update-ref", "refs/codex/curated-sync", "refs/codex/curated-sync^")
		}},
		{"a linked worktree", func() {
			git(clone, "worktree", "add", "-q", "--detach", filepath.Join(home, ".codex", "wt"), "refs/codex/curated-sync")
		}},
		{"a checkout nested inside", func() { git(clone, "init", "-q", filepath.Join(clone, "nested")) }},
		{"a second, plain checkout beside it", func() { git(home, "init", "-q", filepath.Join(tmp, "plugins-clone-other")) }},
		{"the same shape one level deeper", func() { build(filepath.Join(tmp, "sub", "plugins-clone-x")) }},
		{"the same shape under another name", func() { build(filepath.Join(tmp, "plugins-cloned")) }},
		{"the same shape with no suffix", func() { build(filepath.Join(tmp, "plugins-clone-")) }},
		{"the same shape outside .tmp", func() { build(filepath.Join(home, ".codex", "plugins-clone-x")) }},
		{"the clone itself a symlink", func() {
			elsewhere := filepath.Join(t.TempDir(), "plugins-clone-x")
			os.Rename(clone, elsewhere)
			os.Symlink(elsewhere, clone)
		}},
		{"a .git file pointing elsewhere", func() {
			elsewhere := filepath.Join(t.TempDir(), "gitdir")
			os.Rename(filepath.Join(clone, ".git"), elsewhere)
			os.WriteFile(filepath.Join(clone, ".git"), []byte("gitdir: "+elsewhere+"\n"), 0o644)
		}},
		{"not git at all", func() { os.WriteFile(filepath.Join(clone, ".git", "HEAD"), []byte("garbage"), 0o644) }},
	} {
		fresh()
		c.change()
		if out, err := run(); err == nil {
			t.Errorf("%s: the scan passed: %s", c.name, out)
		}
	}
	// a checkout below such a name, with no checkout at the name itself, is judged like any other
	os.RemoveAll(filepath.Join(home, ".codex"))
	nested := filepath.Join(tmp, "plugins-clone-dir", "nested")
	fullCloneOf(t, nested)
	out, err = run()
	if err != nil {
		t.Fatalf("a checkout below a plugins-clone directory failed the scan: %v %s", err, out)
	}
	if s, err := parseVMScan(out); err != nil || len(s.Refs) != 1 || s.Refs[0].Dir != nested || !s.Refs[0].InMain {
		t.Errorf("it was not judged like any other: %+v %v", s.Refs, err)
	}
}

// a dry run deletes nothing; act mode deletes a VM that still passes on the second look, and only that
func TestVMSweepDeletesOnlyInActMode(t *testing.T) {
	s := taskFixtures(t)
	deployedTask(t, s, "done1")
	dir := t.TempDir()
	var removed []string
	m := testMaintainer(t, s)
	raised := alertRecorder{path: filepath.Join(dir, "tasks.db")}
	m.raise = raised.raise
	m.log, m.mode = filepath.Join(dir, "go"), filepath.Join(dir, "mode")
	m.last = map[string]string{}
	m.list = func(context.Context) ([]VM, error) {
		return []VM{{Name: "done1"}, {Name: "review-vm"}}, nil
	}
	m.remove = func(_ context.Context, vm string) error { removed = append(removed, vm); return nil }
	if err := m.SweepVMs(context.Background()); err != nil || len(removed) > 0 {
		t.Fatalf("dry run: %v, removed %v", err, removed)
	}
	if raw, _ := os.ReadFile(m.real); len(raw) > 0 {
		t.Fatalf("a dry run wrote to maintenance.log: %s", raw)
	}
	os.WriteFile(m.mode, []byte("act\n"), 0o644)
	calls := 0
	m.list = func(context.Context) ([]VM, error) { // gone by the second look
		calls++
		if calls > 1 {
			return nil, nil
		}
		return []VM{{Name: "done1"}}, nil
	}
	if err := m.SweepVMs(context.Background()); err != nil || len(removed) > 0 {
		t.Fatalf("VM gone at the second look: %v, removed %v", err, removed)
	}
	m.list = func(context.Context) ([]VM, error) {
		return []VM{{Name: "done1"}, {Name: "review-vm"}}, nil
	}
	m.hold = filepath.Join(dir, "incident-hold")
	os.WriteFile(m.hold, nil, 0o644)
	if err := m.SweepVMs(context.Background()); err != nil || len(removed) > 0 {
		t.Fatalf("incident hold: %v, removed %v", err, removed)
	}
	os.Remove(m.hold)
	if err := m.SweepVMs(context.Background()); err != nil || !slices.Equal(removed, []string{"done1"}) {
		t.Fatalf("act: %v, removed %v", err, removed)
	}
	if raw, _ := os.ReadFile(m.real); !strings.Contains(string(raw), "deleted done1 task done1 archived /archive") {
		t.Errorf("the log does not say where the VM was archived: %s", raw)
	}
	removed = nil
	m.archive = func(context.Context, string, string) (vmArchive, error) {
		return vmArchive{}, errors.New("refused: running: codex")
	}
	if err := m.SweepVMs(context.Background()); err != nil || len(removed) > 0 {
		t.Fatalf("deleted although the archive refused: %v, removed %v", err, removed)
	}
	m.archive = func(context.Context, string, string) (vmArchive, error) {
		m.scan = func(context.Context, string) (vmScan, error) {
			return vmScan{Home: "/h", Procs: []string{"codex"}}, nil
		}
		return vmArchive{Dir: "/archive"}, nil
	}
	if err := m.SweepVMs(context.Background()); err != nil || len(removed) > 0 {
		t.Fatalf("deleted although a worker started during the archive: %v, removed %v", err, removed)
	}
	m.scan = func(context.Context, string) (vmScan, error) { return vmScan{Home: "/h"}, nil }
	m.archive = func(context.Context, string, string) (vmArchive, error) {
		os.WriteFile(m.hold, nil, 0o644)
		return vmArchive{Dir: "/archive"}, nil
	}
	if err := m.SweepVMs(context.Background()); err != nil || len(removed) > 0 {
		t.Fatalf("deleted although an incident hold began during the archive: %v, removed %v", err, removed)
	}
	os.Remove(m.hold)
	m.archive = func(ctx context.Context, _, _ string) (vmArchive, error) {
		s.add(Task{ID: "done1-2"})
		s.wait("done1-2")
		return vmArchive{Dir: "/archive"}, nil
	}
	if err := m.SweepVMs(context.Background()); err != nil || len(removed) > 0 {
		t.Fatalf("deleted although a follow-up declared a wait during the archive: %v, removed %v", err, removed)
	}
}

// a listing that can't be recorded stops the sweep, or the VM could be deleted later with nothing saying it was listed
func TestVMSweepStopsWhenListingFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to read-only files")
	}
	s := taskFixtures(t)
	dir := t.TempDir()
	m := testMaintainer(t, s)
	raised := alertRecorder{path: filepath.Join(dir, "tasks.db")}
	m.raise = raised.raise
	m.log, m.mode, m.last = filepath.Join(dir, "go"), filepath.Join(dir, "mode"), map[string]string{}
	os.WriteFile(m.mode, []byte("act"), 0o644)
	os.Chmod(m.real, 0o444)
	m.list = func(context.Context) ([]VM, error) { return []VM{{Name: "nobody"}}, nil }
	if err := m.SweepVMs(context.Background()); err == nil {
		t.Fatal("sweep carried on after a listing it could not record")
	}
}

// the alert's check fails from the moment a sweep is unsure, even right after a clean one
func TestVMAlertClosesOnlyAfterACleanSweep(t *testing.T) {
	dir := t.TempDir()
	raised := alertRecorder{path: filepath.Join(dir, "tasks.db")}
	m := &Maintainer{log: filepath.Join(dir, "go"), cfg: testConfig(), raise: raised.raise}
	over := func() bool {
		info, err := os.Stat(m.log + ".clean")
		return err == nil && time.Since(info.ModTime()) < 3000*time.Second
	}
	m.alertUnsure(context.Background(), nil)
	if !over() {
		t.Fatal("clean sweep did not pass the check")
	}
	m.alertUnsure(context.Background(), []string{"vm: unsure"})
	if over() {
		t.Fatal("check passes with a VM unsure")
	}
	if raw, _ := os.ReadFile(raised.path); !strings.Contains(string(raw), "maintenance-vms") {
		t.Fatalf("no alert raised: %s", raw)
	}
}

// a failed read keeps the VM and raises the alert, and never lists it: the next sweep may read it fine
func TestVMFailedReadIsAlertedNotListed(t *testing.T) {
	s := taskFixtures(t)
	deployedTask(t, s, "done1")
	dir := t.TempDir()
	m := testMaintainer(t, s)
	raised := alertRecorder{path: filepath.Join(dir, "tasks.db")}
	m.raise = raised.raise
	m.log, m.mode, m.last = filepath.Join(dir, "go"), filepath.Join(dir, "mode"), map[string]string{}
	os.WriteFile(m.mode, []byte("act"), 0o644)
	m.list = func(context.Context) ([]VM, error) { return []VM{{Name: "done1"}}, nil }
	m.scan = func(context.Context, string) (vmScan, error) { return vmScan{}, errors.New("ssh down") }
	m.remove = func(context.Context, string) error { t.Fatal("deleted on a failed read"); return nil }
	if err := m.SweepVMs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(m.real); len(raw) > 0 {
		t.Fatalf("a failed read was listed: %s", raw)
	}
	if raw, _ := os.ReadFile(raised.path); !strings.Contains(string(raw), "maintenance-vms") {
		t.Fatalf("no alert: %s", raw)
	}
	if _, err := os.Stat(m.log + ".clean"); err == nil {
		t.Fatal("a sweep with a failed read counted as clean")
	}
	m.list = func(context.Context) ([]VM, error) { return nil, nil }
	if err := m.SweepVMs(context.Background()); err == nil {
		t.Fatal("an empty inventory counted as a sweep")
	}
}

// a bad agents read is read once more: a passing second read is used, a second bad one keeps the VM
func TestVMAgentsReadRetriedOnce(t *testing.T) {
	agentsRetry = 0
	s := taskFixtures(t)
	deployedTask(t, s, "done1")
	good := []Agent{{ID: "fd", Name: "Front desk", PID: 1}}
	for name, c := range map[string]struct {
		reads [][]Agent
		keep  bool
	}{
		"no id, then fine": {[][]Agent{{{Name: "starting"}}, good}, false},
		"empty, then fine": {[][]Agent{nil, good}, false},
		"no id twice":      {[][]Agent{{{Name: "starting"}}, {{Name: "starting"}}}, true},
	} {
		m := testMaintainer(t, s)
		n := 0
		m.agents = func(context.Context) ([]Agent, error) { n++; return c.reads[min(n, len(c.reads))-1], nil }
		if v := m.judge(context.Background(), "done1", "", time.Now()); v.delete() == c.keep {
			t.Errorf("%s: %+v", name, v)
		}
		if n != 2 {
			t.Errorf("%s: %d reads, want 2", name, n)
		}
	}
	// a `claude -p` call is listed as interactive with no id: left out, and alone it is an empty answer
	m := testMaintainer(t, s)
	n := 0
	p := Agent{Name: "worker-fe", Kind: "interactive", Status: "busy", PID: 2, SessionID: "s"}
	m.agents = func(context.Context) ([]Agent, error) { n++; return append([]Agent{p}, good...), nil }
	if got, err := m.checkedAgents(context.Background()); err != nil || n != 1 || len(got) != 1 || got[0].ID != "fd" {
		t.Errorf("claude -p record: %+v %v after %d reads", got, err, n)
	}
	m.agents = func(context.Context) ([]Agent, error) { return []Agent{p}, nil }
	if _, err := m.checkedAgents(context.Background()); err == nil {
		t.Error("only a claude -p record: want a bad read")
	}
	// a nameless background record with a session id but no id is still a bad read
	m.agents = func(context.Context) ([]Agent, error) { return []Agent{{SessionID: "s", PID: 42, Status: "busy"}}, nil }
	if _, err := m.checkedAgents(context.Background()); err == nil {
		t.Error("record with only a session id: want a bad read")
	}
}

// in act mode Coordinator hears once about each newly listed VM; a listing it already heard of raises nothing, and a
// message that fails goes to the alert instead
func TestVMNewListingsGoToFactoryMain(t *testing.T) {
	s := taskFixtures(t)
	dir := t.TempDir()
	m := testMaintainer(t, s)
	raised := alertRecorder{path: filepath.Join(dir, "alerts")}
	m.raise = raised.raise
	m.log, m.mode, m.last = filepath.Join(dir, "go"), filepath.Join(dir, "mode"), map[string]string{}
	os.WriteFile(m.mode, []byte("act"), 0o600)
	m.list = func(context.Context) ([]VM, error) { return []VM{{Name: "nobody"}}, nil }
	var told []string
	m.tell = func(_ context.Context, text string) error { told = append(told, text); return nil }
	for range 2 {
		if err := m.SweepVMs(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(told) != 1 || !strings.Contains(told[0], "nobody: matches no task") {
		t.Fatalf("told %q", told)
	}
	if raw, _ := os.ReadFile(raised.path); strings.Contains(string(raw), "maintenance-vms") {
		t.Fatalf("a listing Coordinator heard of raised the alert: %s", raw)
	}
	m.list = func(context.Context) ([]VM, error) { return []VM{{Name: "nobody2"}}, nil }
	m.tell = func(context.Context, string) error { return errors.New("no session") }
	if err := m.SweepVMs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(raised.path); !strings.Contains(string(raw), "maintenance-vms") {
		t.Fatalf("a failed message raised no alert: %s", raw)
	}
	m = &Maintainer{cfg: m.cfg, host: m.host, real: m.real, agents: m.agents, scan: m.scan, covered: m.covered, list: m.list, // a restart
		log: m.log, mode: m.mode, raise: raised.raise, last: map[string]string{}}
	m.tell = func(_ context.Context, text string) error { told = append(told, text); return nil }
	if err := m.SweepVMs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(told) != 2 || !strings.Contains(told[1], "nobody2") {
		t.Fatalf("an undelivered listing was not sent again: %q", told)
	}
}

// cloud's Pi build cache has no remote: the scan reads it against the Pi upstream, and a local commit there still shows unmerged
func TestVMScanScriptReadsPiSource(t *testing.T) {
	home := t.TempDir()
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	upstream := filepath.Join(t.TempDir(), "example-org-pi.git")
	seed := t.TempDir()
	git(seed, "init", "-q", "-b", "main")
	git(seed, "commit", "-q", "--allow-empty", "-m", "pin")
	git(seed, "clone", "-q", "--bare", seed, upstream)
	cache := filepath.Join(home, "app", pinnedTestPath)
	os.MkdirAll(cache, 0o755)
	git(cache, "init", "-q") // as build-pi.sh does
	git(cache, "fetch", "-q", "--depth", "1", "file://"+upstream, "main")
	git(cache, "checkout", "-q", "--detach", "FETCH_HEAD")
	cfg := testConfig()
	cfg.PinnedSourceURL = upstream
	script := cfg.vmScanScript()
	scan := func() vmScan {
		t.Helper()
		cmd := exec.Command("bash", "-s")
		cmd.Env = append(os.Environ(), "HOME="+home)
		cmd.Stdin = strings.NewReader(script)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("scan failed: %v %s", err, out)
		}
		s, err := parseVMScan(string(out))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := scan(); len(s.Refs) != 1 || !s.Refs[0].InMain || s.Refs[0].Name != "(detached)" {
		t.Fatalf("pinned cache not read as in main: %+v", s.Refs)
	}
	git(cache, "commit", "-q", "--allow-empty", "-m", "local work")
	if s := scan(); len(s.Refs) != 1 || s.Refs[0].InMain {
		t.Fatalf("local commit in the cache not reported: %+v", s.Refs)
	}
}

// TestSSHScanRetriesRefusedLogin: exe.dev now and then refuses a registered key with exit 255; the scan tries again,
// but a failure of the scan script itself is not retried, even one that exits 255.
func TestSSHScanRetriesRefusedLogin(t *testing.T) {
	old := sshRetryWait
	sshRetryWait = time.Millisecond
	t.Cleanup(func() { sshRetryWait = old })
	const refused = "None of the SSH keys offered is registered with exe.dev."
	for _, c := range []struct {
		name    string
		fails   int    // refused logins before the scan runs
		code    int    // exit code of each failure
		out     string // what each failure prints first: a refused login prints nothing
		refusal string // its stderr, after 300 bytes so a cut to 200 would lose it
		ok      bool
		tries   int
	}{
		{"refused once", 1, 255, "", refused, true, 2},
		{"refused twice", 2, 255, "", refused, true, 3},
		{"refused under BatchMode", 1, 255, "", "worker@vm.example.test: Permission denied (publickey,keyboard-interactive).", true, 2},
		{"refused three times", 3, 255, "", refused, false, 3},
		{"script failed", 1, 1, "", refused, false, 1},
		{"script exited 255", 1, 255, "HOME\\t/home/worker\\n", refused, false, 1},
		{"script exited 255 with only a publickey denial", 1, 255, "", "", false, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			count := filepath.Join(dir, "count")
			stderr := filepath.Join(dir, "stderr")
			if err := os.WriteFile(stderr, []byte(strings.Repeat("debug ", 50)+c.refusal+"\n\nworker@vm.example.test: Permission denied (publickey).\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			script := fmt.Sprintf("#!/bin/sh\ncat >/dev/null\necho x >>%q\nif [ \"$(wc -l <%q)\" -le %d ]; then printf %q; cat %q >&2; exit %d; fi\nprintf 'HOME\\t/home/worker\\n'\n", count, count, c.fails, c.out, stderr, c.code)
			if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil { //nolint:gosec // A test helper must be executable.
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			s, err := New(testConfig(), taskFixtures(t)).sshScan(context.Background(), "vm")
			if (err == nil) != c.ok || (c.ok && s.Home != "/home/worker") {
				t.Fatalf("got %+v, %v", s, err)
			}
			raw, _ := os.ReadFile(count)
			if n := strings.Count(string(raw), "\n"); n != c.tries {
				t.Fatalf("ssh ran %d times, want %d", n, c.tries)
			}
		})
	}
}

// a linked worktree's folder is never read: a deleted, locked or reused one no longer fails the scan, its detached HEAD from git's
// list is still checked in the main checkout, so a local-only commit there still shows unmerged; uv's cache stays out
func TestVMScanReadsGoneWorktree(t *testing.T) {
	home := t.TempDir()
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	origin := filepath.Join(t.TempDir(), "cloud.git")
	seed := t.TempDir()
	git(seed, "init", "-q", "-b", "main")
	git(seed, "commit", "-q", "--allow-empty", "-m", "base")
	git(seed, "clone", "-q", "--bare", seed, origin)
	clone := filepath.Join(home, "cloud")
	git(home, "clone", "-q", origin, clone)
	scan := func() map[string]vmRef {
		t.Helper()
		cmd := exec.Command("bash", "-s")
		cmd.Env = append(os.Environ(), "HOME="+home)
		cmd.Stdin = strings.NewReader(vmScanScript)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("scan failed: %v %s", err, out)
		}
		s, err := parseVMScan(string(out))
		if err != nil {
			t.Fatal(err)
		}
		refs := map[string]vmRef{}
		for _, r := range s.Refs {
			refs[r.Dir+" "+r.Name] = r
		}
		return refs
	}
	gone := func(repo, wt string, add []string, local bool) {
		t.Helper()
		git(repo, append(append([]string{"worktree", "add", "-q"}, add...), wt)...)
		if local {
			git(wt, "commit", "-q", "--allow-empty", "-m", "local work")
		}
		if err := os.RemoveAll(wt); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name  string
		add   []string
		local bool
	}{
		{"merged", []string{"--detach"}, false},
		{"local commit", []string{"--detach"}, true},
		{"locked", []string{"--detach", "--lock"}, true},
	} {
		wt := filepath.Join(t.TempDir(), "before "+c.name)
		gone(clone, wt, c.add, c.local)
		refs := scan()
		if r, ok := refs[wt+" (detached)"]; !ok || r.InMain == c.local || len(refs) != 2 {
			t.Fatalf("%s: gone worktree read as %+v", c.name, refs)
		}
		git(clone, "worktree", "remove", "-f", "-f", wt)
	}
	reused := filepath.Join(t.TempDir(), "reused") // the folder of a deleted worktree now holds another clone
	gone(clone, reused, []string{"--detach"}, true)
	git(home, "clone", "-q", origin, reused)
	if r, ok := scan()[reused+" (detached)"]; !ok || r.InMain {
		t.Fatal("local commit of a worktree whose folder was reused not reported")
	}
	if err := os.RemoveAll(filepath.Join(clone, ".git/worktrees/reused")); err != nil { // prune keeps it: the folder exists
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link") // or now links to the main checkout of the same repository
	gone(clone, link, []string{"--detach"}, true)
	if err := os.Symlink(clone, link); err != nil {
		t.Fatal(err)
	}
	if r, ok := scan()[link+" (detached)"]; !ok || r.InMain {
		t.Fatal("local commit of a worktree whose folder links to its main checkout not reported")
	}
	if err := os.RemoveAll(filepath.Join(clone, ".git/worktrees/link")); err != nil {
		t.Fatal(err)
	}
	gone(clone, filepath.Join(t.TempDir(), "side"), []string{"-b", "side"}, true)
	if r, ok := scan()[clone+" side"]; !ok || r.InMain {
		t.Fatal("branch of a gone worktree not read in the main checkout")
	}
	git(clone, "worktree", "prune")
	git(clone, "branch", "-q", "-D", "side")
	os.MkdirAll(filepath.Join(home, ".cache/uv"), 0o755)
	gone(clone, filepath.Join(home, ".cache/uv/x"), []string{"--detach"}, true)
	if refs := scan(); len(refs) != 1 {
		t.Fatalf("uv's cache was read: %+v", refs)
	}
	nl := filepath.Join(t.TempDir(), "real\nworktree "+home+"/.cache/uv/fake") // a newline can't pass for another worktree
	git(clone, "worktree", "add", "-q", "--detach", nl)
	cmd := exec.Command("bash", "-s")
	cmd.Env = append(os.Environ(), "HOME="+home)
	cmd.Stdin = strings.NewReader(vmScanScript)
	if out, err := cmd.Output(); err == nil {
		t.Fatalf("a worktree path with a newline did not fail the scan: %s", out)
	}
	git(clone, "worktree", "remove", "-f", nl)
	// a repository whose main checkout is in uv's cache still shows its branches and stash through a worktree outside it
	uv := filepath.Join(home, ".cache/uv/main")
	git(home, "clone", "-q", origin, uv)
	git(uv, "worktree", "add", "-q", "-b", "local", filepath.Join(home, "linked"))
	git(filepath.Join(home, "linked"), "commit", "-q", "--allow-empty", "-m", "local work")
	if err := os.WriteFile(filepath.Join(home, "linked", "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(filepath.Join(home, "linked"), "stash", "-q", "-u")
	cmd = exec.Command("bash", "-s")
	cmd.Env = append(os.Environ(), "HOME="+home)
	cmd.Stdin = strings.NewReader(vmScanScript)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("scan failed: %v %s", err, out)
	}
	if s, _ := parseVMScan(string(out)); len(s.Stash) != 1 || !slices.ContainsFunc(s.Refs, func(r vmRef) bool { return r.Name == "local" && !r.InMain }) {
		t.Fatalf("branch or stash of a uv-cache repository not read: %+v", s)
	}
}

// a bare repository's linked worktree is read: stash and branches come from the bare repository, which has no work tree, and a
// stash there is still found
func TestVMScanReadsBareMain(t *testing.T) {
	home := t.TempDir()
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	origin := filepath.Join(t.TempDir(), "cloud.git")
	seed := t.TempDir()
	git(seed, "init", "-q", "-b", "main")
	git(seed, "commit", "-q", "--allow-empty", "-m", "base")
	git(seed, "clone", "-q", "--bare", seed, origin)
	bare := filepath.Join(home, "cloud.git")
	git(home, "clone", "-q", "--bare", origin, bare)
	git(bare, "remote", "set-url", "origin", origin)
	wt := filepath.Join(home, "wt")
	git(bare, "worktree", "add", "-q", "--detach", wt, "main")
	if err := os.WriteFile(filepath.Join(wt, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(wt, "stash", "-q", "-u")
	cmd := exec.Command("bash", "-s")
	cmd.Env = append(os.Environ(), "HOME="+home)
	cmd.Stdin = strings.NewReader(vmScanScript)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("scan failed: %v %s", err, out)
	}
	s, err := parseVMScan(string(out))
	if err != nil || len(s.Stash) != 1 || len(s.Refs) != 2 || slices.ContainsFunc(s.Refs, func(r vmRef) bool { return !r.InMain }) {
		t.Fatalf("bare repository not read: %+v %v", s, err)
	}
}

// A commit GitHub does not have (422) is held by no merged pull request; any other failed read stays an error.
func TestPRsHoldingCommitGitHubLacks(t *testing.T) {
	for status, wantErr := range map[int]bool{http.StatusUnprocessableEntity: false, http.StatusInternalServerError: true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		prs, err := prsHolding(testGitHub(srv), errUnprocessable)(context.Background(), "example-org/service", "abc")
		srv.Close()
		if (err != nil) != wantErr || len(prs) != 0 {
			t.Errorf("status %d: prs %v, err %v; want error %v", status, prs, err, wantErr)
		}
	}
}
