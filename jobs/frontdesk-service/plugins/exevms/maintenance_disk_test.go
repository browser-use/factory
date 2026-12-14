package exevms

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestDiskCleanScript runs the script on a made-up home: the caches (a review's Go cache and temp folder too) and the old /tmp file and folder
// go, the bun cache entries no install links to go, the linked ones, the fresh /tmp file, the /tmp folder with a fresh file and the folder off
// the list stay, and a dry run removes nothing.
func TestDiskCleanScript(t *testing.T) {
	home, tmp := t.TempDir(), t.TempDir()
	mk := func(p string, size int) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk(filepath.Join(home, ".npm", "_cacache", "a"), 64<<10)
	mk(filepath.Join(home, ".bun", "install", "cache", "unused@1", "b"), 64<<10)
	mk(filepath.Join(home, ".bun", "install", "cache", "used@1", "b"), 64<<10)
	if err := os.MkdirAll(filepath.Join(home, "app", "node_modules", "used"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(home, ".bun", "install", "cache", "used@1", "b"), filepath.Join(home, "app", "node_modules", "used", "b")); err != nil {
		t.Fatal(err)
	}
	mk(filepath.Join(home, "go-build", "c"), 64<<10)
	mk(filepath.Join(home, "notes", "keep"), 64<<10)
	// a review's Go cache and temp folder go; the review's other files and a gocache folder elsewhere stay
	mk(filepath.Join(home, "rv-1", ".rv", "gocache", "00", "x-d"), 64<<10)
	mk(filepath.Join(home, "rv-1", ".rv", "tmp", "go-build1", "b001", "x.a"), 64<<10)
	mk(filepath.Join(home, "rv-1", ".rv", "review.md"), 1)
	// a review whose .rv changed in the last hour may have started after the in-use snapshot: it stays
	mk(filepath.Join(home, "rv-new", ".rv", "tmp", "x"), 1)
	mk(filepath.Join(home, "proj", "gocache", "keep"), 1)
	mk(filepath.Join(tmp, "old"), 8<<10)
	mk(filepath.Join(tmp, "odd\nname"), 8<<10)
	mk(filepath.Join(tmp, "olddir", "cache", "f"), 8<<10)
	// a test cannot move a ctime back, so the cutoff sits after the old entries and before the fresh ones
	since := ctime(t, filepath.Join(tmp, "olddir", "cache", "f"))
	mk(filepath.Join(tmp, "new"), 8<<10)
	mk(filepath.Join(tmp, "newdir", "f"), 8<<10)
	// Node and Bun keep their compile cache in /tmp and it grows without bound, so it goes as a cache, fresh or not
	mk(filepath.Join(tmp, "node-compile-cache", "v1", "x"), 8<<10)
	for _, p := range []string{"new", "newdir/f", "node-compile-cache/v1/x"} {
		for p := filepath.Join(tmp, p); !ctime(t, p).After(since); {
			os.Chtimes(p, time.Now(), time.Now())
		}
	}
	old := time.Now().Add(-5 * 24 * time.Hour)
	if err := filepath.WalkDir(filepath.Join(home, "rv-1", ".rv"), func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(p, old, old)
	}); err != nil {
		t.Fatal(err)
	}
	run := func(mode string) string {
		t.Helper()
		cmd := exec.Command("bash", "-s")
		cmd.Stdin = strings.NewReader("set -- " + mode + " 100 0\n" + diskCleanScript)
		cmd.Env = append(os.Environ(), "HOME="+home, "DISK_TMP="+tmp, fmt.Sprintf("DISK_TMP_SINCE=@%d.%09d", since.Unix(), since.Nanosecond()), "GOCACHE="+filepath.Join(home, "go-build")+"/",
			"UV_CACHE_DIR="+filepath.Join(home, "uv"), "PIP_CACHE_DIR="+filepath.Join(home, "pip"), "NODE_COMPILE_CACHE=", "DOCKER_HOST=unix:///nonexistent")
		cmd.Dir = home
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		return string(out)
	}
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }

	var dry diskReport
	if err := parseDiskClean(run("dry"), &dry); err != nil {
		t.Fatal(err)
	}
	if len(dry.Items) != 7 || !exists(filepath.Join(home, ".npm", "_cacache")) || !exists(filepath.Join(tmp, "old")) {
		t.Fatalf("dry run: %+v", dry)
	}

	var act diskReport
	if err := parseDiskClean(run("act"), &act); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{".npm/_cacache", "go-build", "rv-1/.rv/gocache", "rv-1/.rv/tmp", ".bun/install/cache/unused@1"} {
		if exists(filepath.Join(home, gone)) {
			t.Errorf("%s still there", gone)
		}
	}
	if !exists(filepath.Join(home, "rv-1", ".rv", "review.md")) || !exists(filepath.Join(home, "proj", "gocache", "keep")) ||
		!exists(filepath.Join(home, "rv-new", ".rv", "tmp", "x")) {
		t.Errorf("review cache neighbours gone: %+v", act)
	}
	if exists(filepath.Join(tmp, "old")) || exists(filepath.Join(tmp, "node-compile-cache")) || !exists(filepath.Join(tmp, "new")) || !exists(filepath.Join(home, "notes", "keep")) ||
		!exists(filepath.Join(home, ".bun", "install", "cache", "used@1", "b")) ||
		!exists(filepath.Join(tmp, "odd\nname")) || exists(filepath.Join(tmp, "olddir")) || !exists(filepath.Join(tmp, "newdir", "f")) {
		t.Errorf("tmp or notes wrong after act: %+v", act)
	}
	if len(act.Items) != 7 || act.Items[5].What != "bun cache entries no install uses "+filepath.Join(home, ".bun", "install", "cache") || act.Items[6].What != "2 entries in "+tmp+" unchanged for a day" || len(act.Big) != 0 {
		t.Errorf("act report: %+v", act)
	}
}

// ctime is the time of a file's last change, its content or its metadata.
func ctime(t *testing.T, p string) time.Time {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Stat(p, &st); err != nil {
		t.Fatal(err)
	}
	return time.Unix(st.Ctim.Unix())
}

// a review's Go cache stays while a process works in its worktree, and a symlinked worktree is never followed
func TestDiskCleanKeepsReviewCacheInUse(t *testing.T) {
	home, outside := t.TempDir(), t.TempDir()
	for _, d := range []string{filepath.Join(home, "rv-busy", ".rv", "gocache"), filepath.Join(outside, ".rv", "gocache")} {
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "c"), []byte("x"), 0o644)
	}
	if err := os.Symlink(outside, filepath.Join(home, "rv-link")); err != nil {
		t.Fatal(err)
	}
	review := exec.Command("sleep", "60")
	review.Dir = filepath.Join(home, "rv-busy")
	if err := review.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { review.Process.Kill(); review.Wait() })
	out, err := runDiskClean(home, filepath.Join(home, "go-build"))
	var r diskReport
	if err == nil {
		err = parseDiskClean(string(out), &r)
	}
	_, busy := os.Stat(filepath.Join(home, "rv-busy", ".rv", "gocache", "c"))
	_, linked := os.Stat(filepath.Join(outside, ".rv", "gocache", "c"))
	if err != nil || busy != nil || linked != nil || len(r.Skipped) != 1 {
		t.Fatalf("review caches: %v busy=%v linked=%v %+v", err, busy, linked, r)
	}
}

// the Node/Bun compile cache stays while a process works in it, also when NODE_COMPILE_CACHE names it by a longer path
func TestDiskCleanKeepsCompileCacheInUse(t *testing.T) {
	home := t.TempDir()
	cache := filepath.Join(home, "tmp", "node-compile-cache")
	os.MkdirAll(filepath.Join(home, "tmp", "other"), 0o755)
	os.MkdirAll(cache, 0o755)
	os.WriteFile(filepath.Join(cache, "c"), []byte("x"), 0o644)
	node := exec.Command("sleep", "60")
	node.Dir = cache
	if err := node.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { node.Process.Kill(); node.Wait() })
	out, err := runDiskClean(home, filepath.Join(home, "go-build"), "NODE_COMPILE_CACHE="+filepath.Join(home, "tmp", "other")+"/../node-compile-cache/")
	if _, gone := os.Stat(filepath.Join(cache, "c")); err != nil || gone != nil || !strings.Contains(string(out), "SKIP\tnode compile cache") {
		t.Fatalf("compile cache in use: %v gone=%v\n%s", err, gone, out)
	}
}

// on a shared VM the caches stay while another task holds heavy.lock, so a running build keeps its Go cache
func TestDiskCleanSkipsCachesUnderHeavyLock(t *testing.T) {
	home := t.TempDir()
	cache := filepath.Join(home, "go-build")
	os.MkdirAll(cache, 0o755)
	os.WriteFile(filepath.Join(cache, "c"), []byte("x"), 0o644)
	lock := filepath.Join(home, "heavy.lock")
	os.WriteFile(lock, nil, 0o644)
	build := exec.Command("flock", lock, "sleep", "60")
	if err := build.Start(); err != nil {
		t.Skip("no flock:", err)
	}
	t.Cleanup(func() { build.Process.Kill(); build.Wait() })
	for deadline := time.Now().Add(10 * time.Second); ; {
		if locks, _ := os.ReadFile("/proc/locks"); strings.Contains(string(locks), fmt.Sprintf(" %d ", build.Process.Pid)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the build never took heavy.lock")
		}
	}
	out, err := runDiskClean(home, cache)
	var r diskReport
	if err == nil {
		err = parseDiskClean(string(out), &r)
	}
	if _, statErr := os.Stat(filepath.Join(cache, "c")); err != nil || statErr != nil || len(r.Skipped) != 1 {
		t.Fatalf("cache under a held lock: %v %v %+v", err, statErr, r)
	}
}

// the disk clean holds heavy.lock while caches go and frees it after, so a build can start during the Docker, /tmp and du steps
func TestDiskCleanFreesHeavyLockAfterCaches(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(home, "heavy.lock"), nil, 0o644)
	os.MkdirAll(filepath.Join(home, "go-build"), 0o755)
	// du sizes each cache before its removal: it records whether a build could take the lock then
	os.WriteFile(filepath.Join(bin, "du"), []byte("#!/bin/sh\nif flock -n \"$HOME/heavy.lock\" true; then echo free; else echo held; fi > \"$HOME/seen-du\"\nprintf '4\\t%s\\n' \"$2\"\n"), 0o755)
	// docker is the first step after the caches: it records whether a build could take the lock, then reports no Docker
	os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nif flock -n \"$HOME/heavy.lock\" true; then echo free; else echo held; fi > \"$HOME/seen\"\nexit 1\n"), 0o755)
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("no flock")
	}
	if out, err := runDiskClean(home, filepath.Join(home, "go-build"), "PATH="+bin+":"+os.Getenv("PATH")); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if seen, _ := os.ReadFile(filepath.Join(home, "seen-du")); string(seen) != "held\n" {
		t.Errorf("a build during the cache step found heavy.lock %q, want held", seen)
	}
	if seen, _ := os.ReadFile(filepath.Join(home, "seen")); string(seen) != "free\n" {
		t.Errorf("a build during the Docker step found heavy.lock %q, want free", seen)
	}
}

// node_modules goes only from a linked worktree whose HEAD and node_modules stayed unchanged for a day, never from the main checkout,
// and stays when its HEAD moves after it was picked (the fake du moves it while the size is measured) or a package in it changed.
func TestDiskCleanRemovesIdleWorktreeNodeModules(t *testing.T) {
	home := t.TempDir()
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	repo := filepath.Join(home, "repo")
	git(home, "init", "-q", "repo")
	git(repo, "commit", "-q", "--allow-empty", "-m", "x")
	git(repo, "worktree", "add", "-q", "--detach", filepath.Join(home, "wt", "idle"))
	git(repo, "worktree", "add", "-q", "--detach", filepath.Join(home, "wt", "fresh"))
	git(repo, "worktree", "add", "-q", "--detach", filepath.Join(home, "wt", "moved"))
	git(repo, "worktree", "add", "-q", "--detach", filepath.Join(home, "wt", "updated"))
	old := time.Now().Add(-2 * 24 * time.Hour)
	for _, d := range []string{"repo/ui/node_modules", "wt/idle/ui/node_modules", "wt/fresh/ui/node_modules", "wt/moved/ui/node_modules", "wt/updated/ui/node_modules"} {
		p := filepath.Join(home, d)
		if err := os.MkdirAll(filepath.Join(p, "pkg"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{filepath.Join(p, "pkg"), p} {
			if err := os.Chtimes(q, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	// an install that updated a package in place leaves node_modules itself old
	if err := os.Chtimes(filepath.Join(home, "wt/updated/ui/node_modules/pkg"), time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"repo/.git/logs/HEAD", "repo/.git/worktrees/idle/logs/HEAD", "repo/.git/worktrees/moved/logs/HEAD", "repo/.git/worktrees/updated/logs/HEAD"} {
		if err := os.Chtimes(filepath.Join(home, d), old, old); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(home, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	du := "#!/bin/sh\ntouch \"$HOME/repo/.git/worktrees/moved/logs/HEAD\"\nprintf '4\\t%s\\n' \"$2\"\n"
	if err := os.WriteFile(filepath.Join(bin, "du"), []byte(du), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := runDiskClean(home, filepath.Join(home, "go-build"), "PATH="+bin+":"+os.Getenv("PATH")); err != nil {
		t.Fatal(err)
	}
	for d, want := range map[string]bool{"repo/ui/node_modules": true, "wt/idle/ui/node_modules": false, "wt/fresh/ui/node_modules": true, "wt/moved/ui/node_modules": true, "wt/updated/ui/node_modules": true} {
		if _, err := os.Stat(filepath.Join(home, d)); (err == nil) != want {
			t.Errorf("%s exists=%v, want %v", d, err == nil, want)
		}
	}
}

// A private Go or golangci-lint build cache goes as the shared one does, even one just written; one a process has open and a folder
// that only looks like one stay.
func TestDiskCleanRemovesIdlePrivateGoCache(t *testing.T) {
	home := outsideReview(t)
	readme := "This directory holds cached build artifacts from the Go build system.\n"
	old := time.Now().Add(-3 * time.Hour)
	for _, d := range []string{"wt/a/.gocache", "tmp/x-go-cache", "tmp/x-lint-cache", "fresh-cache", "busy-cache", "notes"} {
		text := readme
		switch d {
		case "notes":
			text = "Project notes:\nThis directory holds cached build artifacts from golangci-lint.\n"
		case "tmp/x-lint-cache":
			text = "This directory holds cached build artifacts from golangci-lint.\n"
		}
		if err := os.MkdirAll(filepath.Join(home, d, "00"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"README", "00/x-d"} {
			if err := os.WriteFile(filepath.Join(home, d, f), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if d == "fresh-cache" || d == "busy-cache" {
			continue
		}
		for _, f := range []string{"README", "00/x-d", "00", "."} {
			if err := os.Chtimes(filepath.Join(home, d, f), old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	build := exec.Command("sleep", "60")
	build.Dir = filepath.Join(home, "busy-cache")
	if err := build.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { build.Process.Kill(); build.Wait() })
	if _, err := runDiskClean(home, filepath.Join(home, "go-build")); err != nil {
		t.Fatal(err)
	}
	for d, want := range map[string]bool{"wt/a/.gocache": false, "tmp/x-go-cache": false, "tmp/x-lint-cache": false, "fresh-cache": false, "busy-cache": true, "notes": true} {
		if _, err := os.Stat(filepath.Join(home, d)); (err == nil) != want {
			t.Errorf("%s exists=%v, want %v", d, err == nil, want)
		}
	}
}

// During an incident hold the build caches go, and so do /tmp entries made after the hold began; what existed before it (any part
// last modified or changed before the hold's start) stays, /tmp entries and worktree node_modules alike.
func TestDiskCleanHeldKeepsWhatCameBefore(t *testing.T) {
	home := t.TempDir()
	git := exec.Command("bash", "-c", "git init -q repo && git -C repo -c user.name=t -c user.email=t@t commit -q --allow-empty -m x && git -C repo worktree add -q --detach ../wt")
	git.Dir = home
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("git: %v %s", err, out)
	}
	mk := func(old bool, ps ...string) {
		t.Helper()
		for _, p := range ps {
			p = filepath.Join(home, p)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			if old {
				o := time.Now().Add(-5 * 24 * time.Hour)
				if err := os.Chtimes(p, o, o); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	mk(true, ".npm/_cacache/a", "go-build/c", "tmp/before", "tmp/beforedir/f", "wt/ui/node_modules/pkg/x")
	old := time.Now().Add(-5 * 24 * time.Hour)
	for _, p := range []string{"tmp/beforedir", "wt/ui/node_modules/pkg", "wt/ui/node_modules", "repo/.git/worktrees/wt/logs/HEAD"} {
		if err := os.Chtimes(filepath.Join(home, p), old, old); err != nil {
			t.Fatal(err)
		}
	}
	// a test cannot move a ctime back, so the hold starts just after the files that came before it
	held := ctime(t, filepath.Join(home, "wt/ui/node_modules/pkg/x"))
	for !time.Now().After(held) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(10 * time.Millisecond)
	mk(false, "tmp/after", "tmp/afterdir/f")
	// a folder made during the hold that holds a file whose modification time is from before it stays
	mk(true, "tmp/copied/f")
	// a cutoff in the future makes every /tmp entry old enough to go but for the hold
	out, err := runDiskClean(home, filepath.Join(home, "go-build"), fmt.Sprintf("DISK_HELD=@%d.%09d", held.Unix(), held.Nanosecond()),
		fmt.Sprintf("DISK_TMP_SINCE=@%d", time.Now().Add(time.Hour).Unix()))
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{".npm/_cacache": false, "go-build": false, "tmp/before": true, "tmp/beforedir/f": true, "tmp/copied/f": true,
		"tmp/after": false, "tmp/afterdir": false, "wt/ui/node_modules": true} {
		if _, err := os.Stat(filepath.Join(home, p)); (err == nil) != want {
			t.Errorf("%s exists=%v, want %v\n%s", p, err == nil, want, out)
		}
	}
	if !strings.Contains(string(out), "2 entries in "+filepath.Join(home, "tmp")) {
		t.Errorf("report:\n%s", out)
	}
}

// runDiskClean runs the disk clean script on a test home folder, in act mode unless DISK_MODE in env names another, and held since
// DISK_HELD when env sets it.
func runDiskClean(home, cache string, env ...string) ([]byte, error) {
	cmd := exec.Command("bash", "-s")
	cmd.Stdin = strings.NewReader("set -- ${DISK_MODE:-act} 100 0 ${DISK_HELD:-}\n" + diskCleanScript)
	cmd.Env = append(append(os.Environ(), "HOME="+home, "DISK_TMP="+filepath.Join(home, "tmp"), "GOCACHE="+cache, "UV_CACHE_DIR="+filepath.Join(home, "uv"),
		"PIP_CACHE_DIR="+filepath.Join(home, "pip"), "NODE_COMPILE_CACHE=", "DOCKER_HOST=unix:///nonexistent"), env...)
	return cmd.Output()
}

func TestCleanDisk(t *testing.T) {
	var ran []string
	m := &Maintainer{
		cfg:      testConfig(),
		agents:   func(context.Context) ([]Agent, error) { return []Agent{{ID: "a", Name: "x"}}, nil },
		hostScan: func(context.Context, string) (hostScan, error) { return hostScan{}, nil },
		runOn:    func(_ context.Context, _, c string) error { ran = append(ran, c); return nil },
	}
	use := "75"
	m.sh = func(_ context.Context, _, script string) ([]byte, error) {
		if script == diskUseScript {
			return []byte(use + "\n"), nil
		}
		if !strings.HasPrefix(script, "set -- act 70 0\n") {
			return nil, errors.New("unexpected script")
		}
		return []byte("ITEM\tnpm cache\t2097152\t/h/.npm/_cacache\nSKIP\tgo build cache\t10\t/h/.cache/go-build\nAFTER\t72\nBIG\t5242880\tworker\t/home/worker/cloud\n"), nil
	}
	r, err := m.cleanDisk(context.Background(), "sweep-vm", 70, true)
	if err != nil {
		t.Fatal(err)
	}
	if r.Before != 75 || r.After != 72 || r.freedKB() != 2097152 || len(r.Skipped) != 1 || len(r.Big) != 1 {
		t.Fatalf("report: %+v", r)
	}
	msg := diskMessage(r, "the operator")
	if !strings.Contains(msg, "sweep-vm is still 72% full") || !strings.Contains(msg, "5.0 GB  worker  /home/worker/cloud") {
		t.Errorf("message: %s", msg)
	}

	use = "70"
	if r, err := m.cleanDisk(context.Background(), "sweep-vm", 70, true); err != nil || len(r.Items) != 0 || r.After != 70 {
		t.Errorf("at the limit: %+v %v", r, err)
	}
	if len(ran) != 0 {
		t.Errorf("ran %v", ran)
	}

	m.hold = filepath.Join(t.TempDir(), "incident-hold")
	m.hostScan = func(context.Context, string) (hostScan, error) { return hostScan{}, os.WriteFile(m.hold, nil, 0o644) }
	var sent string
	m.sh = func(_ context.Context, _, script string) ([]byte, error) {
		if script == diskUseScript {
			return []byte("75\n"), nil
		}
		sent, _, _ = strings.Cut(script, "\n")
		return []byte("AFTER\t75\n"), nil
	}
	if r, err := m.cleanDisk(context.Background(), "sweep-vm", 70, true); err != nil || !r.Act || !r.Held || !strings.HasPrefix(sent, "set -- act 70 0 @") {
		t.Errorf("incident hold began during the scan: act %v, sent %q, %v", r.Act, sent, err)
	}
}

// TestDiskWorktreePlanReadsNoBranches: the hourly disk check looked up every local branch on GitHub and dropped the answers.
func TestDiskWorktreePlanReadsNoBranches(t *testing.T) {
	m := sweepMaintainer(t, taskFixtures(t))
	var looked []string
	merged := m.mergedPRs
	m.mergedPRs = func(ctx context.Context, repo, sha string) ([]int, error) {
		looked = append(looked, sha)
		return merged(ctx, repo, sha)
	}
	m.covered = func(_ context.Context, _, sha string) (bool, error) { looked = append(looked, sha); return true, nil }
	m.hostScan = func(context.Context, string) (hostScan, error) {
		return hostScan{
			Trees:    []sweepTree{{Root: "/h/r", Repo: "o/r", Path: "/h/r/wt/t1", Sha: "abc", Branch: "t1"}},
			Branches: []sweepBranch{{Root: "/h/r", Repo: "o/r", Name: "old", Sha: "def"}},
		}, nil
	}
	if _, err := m.worktreePlan(context.Background(), localHost); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(looked, []string{"abc"}) {
		t.Errorf("looked up %v, want only the worktree's [abc]", looked)
	}
}

// TestCheckDisksTellsOnce: a VM still over the limit reaches Coordinator once, and again only after it went under.
// notInUse refuses a path a process works in, and only that path and what is under it
func TestNotInUse(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("sleep", "30")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	test := func(path string) bool { return exec.Command("bash", "-c", notInUse(path)).Run() == nil }
	if test(dir) || test(filepath.Dir(dir)) {
		t.Errorf("a folder in use passed")
	}
	other := filepath.Join(t.TempDir(), `back\slash`)
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	held, err := os.Create(filepath.Join(other, "held"))
	if err != nil {
		t.Fatal(err)
	}
	reader := exec.Command("sleep", "30")
	reader.Stdin = held
	if err := reader.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Process.Kill(); _ = reader.Wait() }()
	_ = held.Close()
	if test(other) {
		t.Errorf("a folder with an open file passed")
	}
	if !test(dir+"x") || !test(filepath.Join(dir, "sub")) {
		t.Errorf("a folder not in use failed")
	}
}

func TestCheckDisksTellsOnce(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mode"), []byte("act"), 0o644); err != nil {
		t.Fatal(err)
	}
	var told []string
	use := map[string]string{}
	m := &Maintainer{
		cfg:  testConfig(),
		mode: filepath.Join(dir, "mode"), log: filepath.Join(dir, "go.log"), real: filepath.Join(dir, "real.log"), last: map[string]string{},
		agents:   func(context.Context) ([]Agent, error) { return []Agent{{ID: "a", Name: "x"}}, nil },
		hostScan: func(context.Context, string) (hostScan, error) { return hostScan{}, nil },
		tell:     func(_ context.Context, text string) error { told = append(told, text); return nil },
	}
	m.sh = func(_ context.Context, host, script string) ([]byte, error) {
		u := use[host]
		if u == "" {
			u = "20"
		}
		if script == diskUseScript {
			return []byte(u), nil
		}
		return []byte("AFTER\t" + u + "\nBIG\t1048576\troot\t/var/lib/docker\n"), nil
	}
	// a check that cleaned under an incident hold says so, even when the hold ends before the check does
	m.hold = filepath.Join(dir, "incident-hold")
	if err := os.WriteFile(m.hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	unheld := m.sh
	m.sh = func(ctx context.Context, host, script string) ([]byte, error) {
		if script != diskUseScript {
			os.Remove(m.hold)
		}
		return unheld(ctx, host, script)
	}
	use["media-vm"] = "80"
	m.checkDisks(context.Background(), diskLimit)
	if len(told) != 1 || !strings.Contains(told[0], "An incident hold was on during this clean") {
		t.Fatalf("told after a clean under an incident hold: %v", told)
	}
	m.sh = unheld
	m.checkDisks(context.Background(), diskLimit)
	m.checkDisks(context.Background(), diskLimit)
	if len(told) != 1 || !strings.Contains(told[0], "media-vm is still 80% full") {
		t.Fatalf("told %v", told)
	}
	use["media-vm"] = "40"
	m.checkDisks(context.Background(), diskLimit)
	use["media-vm"] = "80"
	m.checkDisks(context.Background(), diskLimit)
	if len(told) != 2 {
		t.Fatalf("told %d times, want 2", len(told))
	}
	// a quick check leaves a VM between the two limits alone: no cleanup, and Coordinator is not told again
	cleaned := 0
	sh := m.sh
	m.sh = func(ctx context.Context, host, script string) ([]byte, error) {
		if script != diskUseScript {
			cleaned++
		}
		return sh(ctx, host, script)
	}
	use["media-vm"] = "75"
	m.checkDisks(context.Background(), diskQuickLimit)
	if cleaned != 0 {
		t.Errorf("a quick check at 75%% ran %d cleanup scripts, want 0", cleaned)
	}
	use["media-vm"] = "80"
	m.checkDisks(context.Background(), diskLimit)
	if len(told) != 2 {
		t.Errorf("told %d times after a quick check, want 2", len(told))
	}
}

// a heavy run holds its slot, not heavy.lock, so a held slot alone keeps the caches too
func TestDiskCleanSkipsCachesUnderHeavySlot(t *testing.T) {
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("no flock")
	}
	home := t.TempDir()
	cache := filepath.Join(home, "go-build")
	os.MkdirAll(cache, 0o755)
	os.WriteFile(filepath.Join(cache, "c"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(home, "heavy.lock"), nil, 0o644)
	ready := filepath.Join(home, "ready")
	build := exec.Command("flock", filepath.Join(home, "heavy.slot.1"), "sh", "-c", `touch "$0"; sleep 60`, ready)
	if err := build.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { build.Process.Kill(); build.Wait() })
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the build never took its slot")
		}
	}
	out, err := runDiskClean(home, cache)
	var r diskReport
	if err == nil {
		err = parseDiskClean(string(out), &r)
	}
	if _, statErr := os.Stat(filepath.Join(cache, "c")); err != nil || statErr != nil || len(r.Skipped) != 1 {
		t.Fatalf("cache under a held slot: %v %v %+v", err, statErr, r)
	}
}

// A review's Go build cache keeps its own rule wherever its .rv is, also in a /tmp outside home.
func TestDiskCleanKeepsReviewCacheInTmp(t *testing.T) {
	home, tmp := t.TempDir(), t.TempDir()
	cache := filepath.Join(tmp, "r", ".rv", "gocache")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "README"), []byte("This directory holds cached build artifacts from the Go build system.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runDiskClean(home, filepath.Join(home, "go-build"), "DISK_TMP="+tmp); err != nil {
		t.Fatal(err)
	} else if _, err := os.Stat(cache); err != nil {
		t.Fatalf("review cache in /tmp deleted:\n%s", out)
	}
}

// outsideReview is a temporary folder outside any .rv, since a review's tests may run with their temporary folder in one (skill
// exe-dev, review-template.md) and the disk check leaves every cache under a .rv to its own rule.
func outsideReview(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "disk-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}
