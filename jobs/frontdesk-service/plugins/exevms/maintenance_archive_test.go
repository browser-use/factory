package exevms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

func writeIn(t *testing.T, home, rel, text string) {
	t.Helper()
	p := filepath.Join(home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// archiveHome builds a task VM's home directory with work worth keeping and secrets that must never leave it.
func archiveHome(t *testing.T) (home string, files []string, shas map[string]string) {
	t.Helper()
	home = t.TempDir()
	run := func(dir string, args ...string) string { return gitIn(t, dir, args...) }
	write := func(rel, text string) { writeIn(t, home, rel, text) }
	origin := filepath.Join(t.TempDir(), "origin.git")
	run(home, "init", "-q", "--bare", origin)
	repo := filepath.Join(home, "cloud")
	run(home, "clone", "-q", origin, repo)
	write("cloud/f.go", "package f\n")
	run(repo, "add", "f.go")
	run(repo, "commit", "-qm", "pushed")
	run(repo, "push", "-q", "origin", "HEAD:main")
	run(repo, "checkout", "-qb", "fix")
	write("cloud/f.go", "package f // fixed\n")
	run(repo, "commit", "-qam", "unpushed")
	worktree := filepath.Join(home, "wt-2")
	run(repo, "worktree", "add", "-q", worktree, "HEAD")
	write("wt-2/README.md", "a tracked file of a second worktree, which GitHub has\n")
	run(worktree, "add", "README.md")
	run(worktree, "commit", "-qm", "in the second worktree")
	shas = map[string]string{"unpushed commit": run(repo, "rev-parse", "HEAD")}
	for _, text := range []string{"package f // first stash\n", "package f // second stash\n"} {
		write("cloud/f.go", text)
		run(repo, "stash", "-q")
	}
	shas["older stash"] = run(repo, "rev-parse", "stash@{1}")
	shas["commit in a second worktree"] = run(worktree, "rev-parse", "HEAD")
	write("wt-2/build.log", "an ignored log in a worktree\n")
	write("wt-2/.gitignore", "build.log\n")
	files = append(files, "wt-2/build.log", "wt-2/.gitignore")
	write("cloud/f.go", "package f // uncommitted\n")
	run(repo, "config", "core.fsmonitor", "touch "+filepath.Join(home, "hook-ran")+"; false")
	other := filepath.Join(home, "infra")
	run(home, "init", "-q", other)
	write("infra/main.tf", "x\n")
	run(other, "add", "main.tf")
	run(other, "commit", "-qm", "local")
	write("infra/main.tf", "password = \"hunter2hunter2hunter2\"\n")
	hidden := filepath.Join(home, "go", "work")
	run(home, "init", "-q", hidden)
	write("go/work/w.go", "package w\n")
	run(hidden, "add", "w.go")
	run(hidden, "commit", "-qm", "in a folder a cache prune would skip")
	shas["commit under ~/go"] = run(hidden, "rev-parse", "HEAD")
	write("go/work/w.go", "package w // stashed\n")
	run(hidden, "stash", "-q")
	shas["stash whose reflog expired"] = run(hidden, "rev-parse", "refs/stash")
	run(hidden, "reflog", "expire", "--expire=now", "refs/stash")
	gone := filepath.Join(home, "wt-gone")
	run(hidden, "worktree", "add", "-q", "--detach", gone, "HEAD")
	run(gone, "commit", "-q", "--allow-empty", "-m", "in a worktree whose folder was deleted")
	shas["commit in a deleted worktree"] = run(gone, "rev-parse", "HEAD")
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	siteOrigin := filepath.Join(t.TempDir(), "site.git")
	run(home, "init", "-q", "--bare", siteOrigin)
	site := filepath.Join(home, "site")
	run(home, "clone", "-q", siteOrigin, site)
	write("site/app.env", "MODE=dev\n")
	run(site, "add", "app.env")
	run(site, "commit", "-qm", "pushed")
	run(site, "push", "-q", "origin", "HEAD:main")
	write("site/app.env", "MODE=SECRET-tracked-env\n")
	run(site, "checkout", "-qb", "gone")
	write("site/gone.go", "package gone\n")
	run(site, "add", "gone.go")
	run(site, "commit", "-qm", "pushed once, then the remote branch was deleted")
	run(site, "update-ref", "refs/remotes/origin/gone", "HEAD")
	shas["commit only a stale remote-tracking ref holds"] = run(site, "rev-parse", "HEAD")
	run(site, "checkout", "-q", "main")
	write("cloud/.git/info/attributes", "*.go filter=demo\n")
	run(repo, "config", "filter.demo.clean", "touch "+filepath.Join(home, "filter-ran")+"; cat")
	run(repo, "config", "remote.origin.uploadpack", "touch "+filepath.Join(home, "upload-ran")+"; git-upload-pack")
	run(repo, "remote", "add", "self", "self") // a URL git reads as the remote's own name
	run(repo, "config", "remote.self.uploadpack", "touch "+filepath.Join(home, "self-ran")+"; git-upload-pack")
	linked := filepath.Join(t.TempDir(), "linked")
	run(home, "init", "-q", linked)
	write("../"+filepath.Base(filepath.Dir(linked))+"/linked/l.go", "package l\n") // the checkout lives outside home
	run(linked, "add", "l.go")
	run(linked, "commit", "-qm", "only reached through a link")
	shas["commit behind a symlink"] = run(linked, "rev-parse", "HEAD")
	child := filepath.Join(linked, "child")
	run(home, "init", "-q", child)
	write("../"+filepath.Base(filepath.Dir(linked))+"/linked/child/c.go", "package c\n")
	run(child, "add", "c.go")
	run(child, "commit", "-qm", "below a symlinked folder")
	shas["commit below a symlinked folder"] = run(child, "rev-parse", "HEAD")
	if err := os.Symlink(linked, filepath.Join(home, "linked")); err != nil {
		t.Fatal(err)
	}
	// a blob:none partial clone whose origin gained a branch after the clone: asking git about that tip would fetch it onto the VM
	partialOrigin := filepath.Join(t.TempDir(), "p.git")
	run(home, "clone", "-q", "--bare", origin, partialOrigin)
	run(partialOrigin, "config", "uploadpack.allowFilter", "true")
	newer := filepath.Join(t.TempDir(), "newer")
	run(home, "clone", "-q", partialOrigin, newer)
	run(newer, "checkout", "-q", "--detach", "origin/main")
	write("../"+filepath.Base(filepath.Dir(newer))+"/newer/old.txt", "o\n")
	run(newer, "add", "old.txt")
	run(newer, "commit", "-qm", "a branch deleted on GitHub after the partial clone")
	run(newer, "push", "-q", "origin", "HEAD:refs/heads/old")
	run(newer, "checkout", "-q", "--detach", "origin/main")
	partial := filepath.Join(home, "partial")
	run(home, "clone", "-q", "--filter=blob:none", "file://"+partialOrigin, partial)
	run(partialOrigin, "branch", "-D", "old") // a stale origin/old whose blob the partial clone never fetched
	run(partial, "checkout", "-q", "-B", "main", "origin/main")
	write("partial/f.go", "package f // a draft amended away\n")
	run(partial, "commit", "-qam", "draft")
	shas["commit only a reflog holds"] = run(partial, "rev-parse", "HEAD")
	run(partial, "reset", "-q", "--hard", "HEAD~1")
	write("../"+filepath.Base(filepath.Dir(newer))+"/newer/n.txt", "n\n")
	run(newer, "add", "n.txt")
	run(newer, "commit", "-qm", "a branch the partial clone never fetched")
	run(newer, "push", "-q", "origin", "HEAD:refs/heads/later")
	plugins := filepath.Join(home, ".codex", ".tmp", "plugins")
	run(home, "init", "-q", plugins)
	write(".codex/.tmp/plugins/tokens.css", "a{}\n")
	run(plugins, "add", "tokens.css")
	write(".codex/.tmp/plugins/README.md", "the cache's own notes\n")
	run(plugins, "commit", "-qm", "Codex's plugin cache, which the hourly check vets itself")
	nested := filepath.Join(plugins, "nested")
	run(home, "init", "-q", nested)
	write(".codex/.tmp/plugins/nested/n.go", "package n\n")
	run(nested, "add", "n.go")
	for i := range 21 { // more commits than the manifest names
		run(nested, "commit", "-q", "--allow-empty", "-m", fmt.Sprint("work in a checkout inside the plugin cache ", i))
	}
	run(nested, "commit", "-qam", "last", "--allow-empty")
	shas["commit in a checkout inside the plugin cache"] = run(nested, "rev-parse", "HEAD")

	for rel, text := range map[string]string{
		"cloud/notes.md":                         "what I found\n",
		"plan.md":                                "the plan\n",
		"a/b/c/deep.log":                         "four levels down\n",
		".codex/sessions/2026/11/25/clean.jsonl": `{"text":"ran the tests"}` + "\n",
		"cloud/note\twith a tab.md":              "a tab in its name\n",
	} {
		write(rel, text)
		files = append(files, rel)
	}
	write("a/b/c/d/too-deep.md", "five levels down\n")
	write("cloud/.rv/base/plan.md", "a review's copy of the base\n")
	for _, rel := range []string{"cloud/.env", ".ssh/id_ed25519", ".ssh/config.txt", ".aws/sso/cache/x.json", ".codex/auth.json",
		".claude/.credentials.json", ".claude.json", "my-token.txt", ".config/gh/hosts.json", "cloud/.config/pip/pip.conf", "cloud/rclone.conf"} {
		write(rel, "SECRET-BY-NAME\n")
	}
	write("cloud/config.json", `{"api_key": "SECRET-BY-CONTENT-0123456789"}`+"\n")
	write("cloud/setup.txt", "index-url = https://user:SECRETpw@pypi.example/simple\n")
	write(".codex/sessions/2026/11/25/leaky.jsonl", `{"text":"ghp_SECRETBYCONTENT0123456789abcd"}`+"\n")
	return home, files, shas
}

// anyRemoteOnGitHub makes the fixtures' local remotes count as GitHub repositories, so their pull requests are looked up; each subtest restores it.
func anyRemoteOnGitHub() { gitHubURL = regexp.MustCompile(".") }

// diskOf lists every file and folder under home with its size and modification time, to show the archive wrote nothing there.
func diskOf(t *testing.T, home string) []string {
	t.Helper()
	var out []string
	filepath.Walk(home, func(p string, info os.FileInfo, err error) error {
		if err == nil {
			out = append(out, fmt.Sprintf("%s %d %d", p, info.Size(), info.ModTime().UnixNano()))
		}
		return nil
	})
	return out
}

// archiveMaintainer runs the archive's scripts on this machine against home, with ps answering procs.
func archiveMaintainer(t *testing.T, s *testTasks, home, procs string) *Maintainer {
	m := testMaintainer(t, s)
	m.archives = t.TempDir()
	m.openHeads = func(context.Context, string) ([]string, error) { return nil, nil }
	m.mainTree = func(context.Context, string) (map[string]bool, error) { return nil, nil }
	m.sh = func(ctx context.Context, _ string, script string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "bash", "-s")
		cmd.Env = append(os.Environ(), "HOME="+home)
		cmd.Stdin = strings.NewReader("ps() { printf '%s' " + shQuote(procs) + "; }\nexport -f ps\n" + script)
		return cmd.Output()
	}
	return m
}

// savedAs is the archive file the manifest names for what it saved from dir.
func savedAs(t *testing.T, manifest, what, dir string) string {
	t.Helper()
	m := regexp.MustCompile("saved " + what + " " + regexp.QuoteMeta(dir) + " as (\\S+)").FindStringSubmatch(manifest)
	if m == nil {
		t.Fatalf("no %s of %s in the manifest:\n%s", what, dir, manifest)
	}
	return m[1]
}

// the archive keeps every commit, stash, change and note, runs no git hook, and copies no file a secret is in, by name, path or content
func TestArchiveKeepsWorkAndNoSecret(t *testing.T) {
	home, want, shas := archiveHome(t)
	m := archiveMaintainer(t, taskFixtures(t), home, "")
	before := diskOf(t, home)
	a, err := m.archiveVM(context.Background(), "vm1", "")
	if err != nil {
		t.Fatal(err)
	}
	if after := diskOf(t, home); !slices.Equal(before, after) {
		t.Errorf("the archive changed the VM's disk:\n%v", slices.DeleteFunc(slices.Clone(after), func(e string) bool { return slices.Contains(before, e) }))
	}
	var got []string
	filepath.Walk(a.Dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		if raw, _ := os.ReadFile(p); strings.Contains(string(raw), "SECRET") || strings.Contains(string(raw), "hunter2") {
			t.Errorf("a secret was copied into %s", p)
		}
		if rel, _ := filepath.Rel(filepath.Join(a.Dir, "files"), p); filepath.IsLocal(rel) {
			got = append(got, rel)
		}
		return nil
	})
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("files/ holds %v, want %v", got, want)
	}
	for _, ran := range []string{"hook-ran", "filter-ran", "upload-ran", "self-ran"} {
		if _, err := os.Stat(filepath.Join(home, ran)); err == nil {
			t.Errorf("the archive ran a program the checkout configured (%s)", ran)
		}
	}
	raw, _ := os.ReadFile(filepath.Join(a.Dir, "manifest.txt"))
	manifest := string(raw)
	clone := filepath.Join(t.TempDir(), "c")
	gitIn(t, home, "clone", "-q", gitIn(t, filepath.Join(home, "cloud"), "remote", "get-url", "origin"), clone) // a bundle holds only what the remote lacks
	cloudDir := filepath.Join(home, "cloud")                                                                    // the repository is listed under whichever of its worktrees comes first
	if !strings.Contains(manifest, "saved bundle "+cloudDir+" ") {
		cloudDir = filepath.Join(home, "wt-2")
	}
	gitIn(t, clone, "bundle", "unbundle", filepath.Join(a.Dir, savedAs(t, manifest, "bundle", cloudDir)))
	hidden := t.TempDir()
	gitIn(t, hidden, "init", "-q")
	gitIn(t, hidden, "bundle", "unbundle", filepath.Join(a.Dir, savedAs(t, manifest, "bundle", filepath.Join(home, "go", "work"))))
	linked := t.TempDir()
	gitIn(t, linked, "init", "-q")
	gitIn(t, linked, "bundle", "unbundle", filepath.Join(a.Dir, savedAs(t, manifest, "bundle", filepath.Join(home, "linked"))))
	gitIn(t, linked, "bundle", "unbundle", filepath.Join(a.Dir, savedAs(t, manifest, "bundle", filepath.Join(home, "linked", "child"))))
	site := filepath.Join(t.TempDir(), "s")
	gitIn(t, home, "clone", "-q", gitIn(t, filepath.Join(home, "site"), "remote", "get-url", "origin"), site)
	gitIn(t, site, "bundle", "unbundle", filepath.Join(a.Dir, savedAs(t, manifest, "bundle", filepath.Join(home, "site"))))
	nested := t.TempDir()
	gitIn(t, nested, "init", "-q")
	gitIn(t, nested, "bundle", "unbundle", filepath.Join(a.Dir, savedAs(t, manifest, "bundle", filepath.Join(home, ".codex", ".tmp", "plugins", "nested"))))
	partial := filepath.Join(t.TempDir(), "p")
	gitIn(t, home, "clone", "-q", gitIn(t, filepath.Join(home, "partial"), "remote", "get-url", "origin"), partial)
	gitIn(t, partial, "bundle", "unbundle", filepath.Join(a.Dir, savedAs(t, manifest, "bundle", filepath.Join(home, "partial"))))
	for what, sha := range shas {
		if !slices.ContainsFunc([]string{clone, hidden, site, linked, nested, partial}, func(d string) bool { return exec.Command("git", "-C", d, "cat-file", "-e", sha).Run() == nil }) {
			t.Errorf("the bundles lost the %s %s", what, sha)
		}
	}
	if raw, err := os.ReadFile(filepath.Join(a.Dir, savedAs(t, manifest, "patch", filepath.Join(home, "cloud")))); err != nil || !strings.Contains(string(raw), "uncommitted") {
		t.Errorf("tracked changes not saved: %v %q", err, raw)
	}
	if strings.Contains(strings.ReplaceAll(manifest, ".codex/.tmp/plugins/nested", ""), ".codex/.tmp/plugins") {
		t.Errorf("the archive read Codex's plugin cache:\n%s", manifest)
	}
	for _, line := range []string{"~/cloud/.env: credential file name", "~/.ssh/config.txt: credential folder", "~/.codex/auth.json: credential path",
		"~/cloud/config.json: holds credentials: 1 lines match (api[_-]?key|secret|token|password|passwd|pwd)", "~/cloud/setup.txt: holds credentials", "~/.codex/sessions/2026/11/25/leaky.jsonl: holds credentials",
		"patch of " + home + "/infra: holds credentials", "~/cloud/rclone.conf: credential file name",
		"patch of " + home + "/site: changes app.env (credential file name)", "related live workers: none"} {
		if !strings.Contains(manifest, line) {
			t.Errorf("manifest misses %q:\n%s", line, manifest)
		}
	}
}

func TestCommitSecretPathCountsOnlyCredentialFiles(t *testing.T) {
	for rel, secret := range map[string]bool{
		".env": true, "app/.env.local": true, "deploy.pem": true, "ca.p12": true, "tls.key": true, "id_rsa": true, "id_dsa": true,
		"id_ecdsa.pub": true, "id_ed25519": true, ".netrc": true, ".npmrc": true, ".pypirc": true, ".pgpass": true, ".git-credentials": true,
		"x/credentials.json": true, "auth.json": true, "kubeconfig": true, ".ssh/config": true, "a/.aws/config": true, ".gnupg/x": true,
		"token_limits_test.go": false, "account_keys.go": false, "zdr_onepassword_test.go": false, "api_feedback_no_key.sql": false,
	} {
		if got := commitSecretPath(rel); got != secret {
			t.Errorf("commitSecretPath(%q) = %v, want %v", rel, got, secret)
		}
	}
}

func TestSecretPathExcludesCredentialFiles(t *testing.T) {
	for rel, secret := range map[string]bool{
		".ssh/config": true, "x/.aws/credentials": true, ".gnupg/a.txt": true, ".config/gh/hosts.yml": true, ".codex/auth.json": true,
		".claude/.credentials.json": true, ".claude.json": true, ".env": true, "app/.env.local": true, "prod.env": true, "a/server.PEM": true,
		"id_rsa.pub": true, "notes/api-key.md": true, "Tokens.txt": true, "db_password.sql": true, ".netrc": true, "gcp-creds.json": true,
		".config/pip/pip.conf": true, "prod.tfvars": true, "x/rclone.conf": true, "cloud/.config/gh/hosts.yml": true,
		"plan.md": false, "cloud/notes/fix.go": false, ".claude/projects/x/s.jsonl": false, "run.log": false,
	} {
		if got := secretPath(rel) != ""; got != secret {
			t.Errorf("secretPath(%q) excludes: %v, want %v", rel, got, secret)
		}
	}
}

// each refusal copies nothing and says why, with the related live workers
func TestArchiveRefusalsUseHoldKind(t *testing.T) {
	for _, tc := range []struct {
		name string
		hold factory.TaskHold
		want []string
	}{
		{
			name: "declared wait with unrelated text",
			hold: factory.TaskHold{Kind: factory.HoldDeclaredWait, Until: "2100-01-01T00:00:00Z", Text: "waiting for CI"},
			want: []string{"a declared wait until 2100-01-01T00:00:00Z on task-2"},
		},
		{
			name: "later event with declared wait text",
			hold: factory.TaskHold{Kind: factory.HoldLaterEvent, Text: "a declared wait until 2100-01-01T00:00:00Z"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tasks := taskFixtures(t)
			tasks.add(Task{ID: "task"})
			tasks.add(Task{ID: "task-2"})
			facts := tasks.facts["task-2"]
			facts.Holds = []factory.TaskHold{tc.hold}
			tasks.facts["task-2"] = facts
			got, err := testMaintainer(t, tasks).archiveRefusals(context.Background(), &vmArchive{}, "task")
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("archive refusals = %q, %v; want %q, nil", got, err, tc.want)
			}
		})
	}
}

func TestArchiveRefusesAndCopiesNothing(t *testing.T) {
	ctx := context.Background()
	probe := t.TempDir()
	gitIn(t, probe, "init", "-q")
	defaultBranch := gitIn(t, probe, "branch", "--show-current")
	commit := func(home, rel, text string) {
		writeIn(t, home, "cloud/"+rel, text)
		gitIn(t, filepath.Join(home, "cloud"), "add", "-f", rel)
		gitIn(t, filepath.Join(home, "cloud"), "commit", "-qm", "local")
	}
	for name, c := range map[string]struct {
		procs string
		why   []string
		ok    bool   // the archive goes ahead
		task  string // the archived VM's task, t1 when empty
		kept  bool   // the refused archive's folder stays, as an incident hold keeps every file
		tweak func(*Maintainer, *testTasks, string)
	}{
		"worker running": {procs: "codex exec\n", why: []string{"running: codex"}},
		"unreadable repo": {why: []string{"unreadable repo"}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			writeIn(t, home, "gone/.git", "gitdir: /nowhere\n")
		}},
		"unreadable folder": {why: []string{"listing"}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			if os.Geteuid() == 0 {
				t.Skip("root reads every folder")
			}
			os.MkdirAll(filepath.Join(home, "x", "y", "z", "w", "locked"), 0o700)
			os.Chmod(filepath.Join(home, "x", "y", "z", "w", "locked"), 0)
			t.Cleanup(func() { os.Chmod(filepath.Join(home, "x", "y", "z", "w", "locked"), 0o700) })
		}},
		"a key in an unpushed commit": {why: []string{"hold credentials: 1 lines match a key shape: notes.txt in ", "((AKIA|ASIA)"}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			commit(home, "notes.txt", "aws = AKIAABCDEFGHIJKLMNOP\n")
		}},
		"a key on an added line that starts like a file header": {why: []string{"hold credentials: 1 lines match a key shape: notes.txt in "}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			commit(home, "notes.txt", "++ AKIAABCDEFGHIJKLMNOP\n")
		}},
		"a key next to text main has only as part of a line": {why: []string{"hold credentials: 1 lines match a key shape"}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			commit(home, "fixture.txt", "prefix AKIAABCDEFGHIJKLMNOP suffix\n")
			gitIn(t, filepath.Join(home, "cloud"), "push", "-q", "origin", "HEAD:main")
			commit(home, "copy.txt", "AKIAABCDEFGHIJKLMNOP\n")
		}},
		"a commit message posing as a file header": {why: []string{"(commit message)"}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			writeIn(t, home, "cloud/m.txt", "m\n")
			gitIn(t, filepath.Join(home, "cloud"), "add", "m.txt")
			gitIn(t, filepath.Join(home, "cloud"), "commit", "-qm", "subject\n\n+++ b/AKIAQRSTUVWXYZABCDEF\n+AKIAABCDEFGHIJKLMNOP")
		}},
		"a key only a reflog holds": {why: []string{"hold credentials: 1 lines match a key shape: notes.txt in "}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			commit(home, "notes.txt", "aws = AKIAABCDEFGHIJKLMNOP\n")
			gitIn(t, filepath.Join(home, "cloud"), "reset", "-q", "--hard", "HEAD~1") // an amended draft
		}},
		"a password word in an unpushed commit": {ok: true, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			commit(home, "notes.txt", "password = hunter2hunter2\ntask-abcdefghijklmnopqrstuvwxyz\n") // words and a task- name, mostly code: the bundle is archived
		}},
		"a key origin/main already has": {ok: true, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			commit(home, "fixture.txt", "aws = AKIAABCDEFGHIJKLMNOP\n")
			gitIn(t, filepath.Join(home, "cloud"), "push", "-q", "origin", "HEAD:main")
			commit(home, "copy.txt", "aws = AKIAABCDEFGHIJKLMNOP\n")
		}},
		"a credential file origin/main already has": {ok: true, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			commit(home, "deploy.pem", "fixture\n")
			gitIn(t, filepath.Join(home, "cloud"), "push", "-q", "origin", "HEAD:main")
			commit(home, "deploy.pem", "fixture, changed\n")
		}},
		"code named like a key in an unpushed commit": {ok: true, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			commit(home, "token_limits_test.go", "package limits\n")
		}},
		"AWS's documented example key": {ok: true, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			commit(home, "docs.md", "aws_access_key_id = AKIAIOSFODNN7EXAMPLE\n")
		}},
		"a real key beside the example on a line main has without the example": {why: []string{"hold credentials"}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			commit(home, "fixture.txt", "AKIAABCDEFGHIJKLMNOP\n")
			gitIn(t, filepath.Join(home, "cloud"), "push", "-q", "origin", "HEAD:main")
			commit(home, "copy.txt", "AKIAIOSFODNN7EXAMPLEAKIAABCDEFGHIJKLMNOP\n")
		}},
		"a key in a file named like a key": {why: []string{"(a file whose name holds a key shape) in "}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			commit(home, "AKIAABCDEFGHIJKLMNOP.txt", "AKIAABCDEFGHIJKLMNOP\n")
		}},
		"a credential-like name main has on GitHub but not in the VM's stale origin/main": {ok: true, tweak: func(m *Maintainer, _ *testTasks, home string) {
			anyRemoteOnGitHub()
			commit(home, "deploy.pem", "fixture\n")
			m.mainTree = func(context.Context, string) (map[string]bool, error) {
				return map[string]bool{"deploy.pem": true}, nil
			}
		}},
		"a credential file in an unpushed commit": {why: []string{"touch .env (credential file)"}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			commit(home, ".env", "X=1\n")
		}},
		"open pull request from a fork that is no remote": {why: []string{"open pull request from alice/infra:fix2 for branch fix2", "open pull request from example-org/infra:" + defaultBranch},
			tweak: func(m *Maintainer, _ *testTasks, home string) {
				anyRemoteOnGitHub()
				upstream := filepath.Join(t.TempDir(), "example-org", "infra.git")
				gitIn(t, home, "init", "-q", "--bare", upstream)
				gitIn(t, filepath.Join(home, "infra"), "branch", "fix2")
				gitIn(t, filepath.Join(home, "infra"), "remote", "add", "origin", upstream)
				m.openHeads = func(_ context.Context, repo string) ([]string, error) {
					if repo == "example-org/infra" {
						return []string{"alice/infra:fix2", "alice/infra:" + defaultBranch, "example-org/infra:" + defaultBranch}, nil
					}
					return nil, nil
				}
			}},
		"a partial clone missing a blob it would need": {why: []string{"unreadable repo", "open pull request from a/o:draft for branch draft"}, tweak: func(m *Maintainer, _ *testTasks, home string) {
			anyRemoteOnGitHub()
			m.openHeads = func(context.Context, string) ([]string, error) { return []string{"a/o:draft"}, nil }
			// the archive must never fetch: a fetch writes on the VM, and on a blob:none clone it once filled a disk
			origin := filepath.Join(t.TempDir(), "o.git")
			gitIn(t, home, "init", "-q", "--bare", origin)
			gitIn(t, origin, "config", "uploadpack.allowFilter", "true")
			seed := filepath.Join(t.TempDir(), "seed")
			gitIn(t, home, "clone", "-q", origin, seed)
			for _, text := range []string{"one\n", "two\n"} {
				os.WriteFile(filepath.Join(seed, "f.txt"), []byte(text), 0o600)
				gitIn(t, seed, "add", "f.txt")
				gitIn(t, seed, "commit", "-qm", text)
			}
			gitIn(t, seed, "push", "-q", "origin", "HEAD:main")
			partial := filepath.Join(home, "draft-clone")
			gitIn(t, home, "clone", "-q", "--filter=blob:none", "--no-checkout", "file://"+origin, partial)
			// a draft on top of main~1 whose parent's blob is not here, made without a checkout, so log -p would have to fetch it
			index := filepath.Join(t.TempDir(), "index")
			git := func(stdin string, args ...string) string {
				cmd := exec.Command("git", append([]string{"-C", partial, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
				cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+index)
				cmd.Stdin = strings.NewReader(stdin)
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v %s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			git("", "read-tree", "origin/main~1")
			blob := git("three\n", "hash-object", "-w", "--stdin")
			git("", "update-index", "--cacheinfo", "100644,"+blob+",f.txt")
			draft := git("draft\n", "commit-tree", git("", "write-tree"), "-p", "origin/main~1")
			git("", "update-ref", "refs/heads/draft", draft)
			packs, _ := os.ReadDir(filepath.Join(partial, ".git", "objects", "pack"))
			sh := m.sh
			m.sh = func(ctx context.Context, vm, script string) ([]byte, error) {
				out, err := sh(ctx, vm, script)
				if after, _ := os.ReadDir(filepath.Join(partial, ".git", "objects", "pack")); len(after) != len(packs) {
					t.Errorf("the archive fetched into the partial clone: %d packs, then %d", len(packs), len(after))
				}
				return out, err
			}
		}},
		"a file over 20 MB": {why: []string{"the archive would leave out ~/big.log: over 20 MB"}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			writeIn(t, home, "big.log", "")
			os.Truncate(filepath.Join(home, "big.log"), archiveFileCap+1)
		}},
		"a file removed during the archive": {why: []string{"~/gone.log: unreadable"}, tweak: removedDuringArchive(t, false)},
		"a file removed during the archive under an incident hold": {why: []string{"~/gone.log: unreadable"}, kept: true,
			tweak: removedDuringArchive(t, true)},
		"a binary change in a checkout": {why: []string{"changes binary files"}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			writeIn(t, home, "go/work/w.bin", "\x00\x01")
			gitIn(t, filepath.Join(home, "go", "work"), "add", "w.bin")
			gitIn(t, filepath.Join(home, "go", "work"), "commit", "-qm", "binary")
			writeIn(t, home, "go/work/w.bin", "\x00\x02")
		}},
		"a commit in a clean repository during the archive": {why: []string{"commits changed during the archive"}, tweak: func(m *Maintainer, _ *testTasks, home string) {
			fresh := filepath.Join(home, "fresh")
			gitIn(t, home, "clone", "-q", gitIn(t, filepath.Join(home, "site"), "remote", "get-url", "origin"), fresh)
			sh, once := m.sh, false
			m.sh = func(ctx context.Context, vm, script string) ([]byte, error) {
				if strings.Contains(script, "bundle create") && !once {
					once = true
					writeIn(t, home, "fresh/late.txt", "late\n")
					gitIn(t, fresh, "add", "late.txt")
					gitIn(t, fresh, "commit", "-qm", "late")
				}
				return sh(ctx, vm, script)
			}
		}},
		"a credential file hidden by a replacement commit": {why: []string{"touch .env"}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			commit(home, ".env", "X=1\n")
			cloud := filepath.Join(home, "cloud")
			clean := gitIn(t, cloud, "commit-tree", gitIn(t, cloud, "rev-parse", "HEAD~1^{tree}"), "-p", "HEAD~1", "-m", "clean")
			gitIn(t, cloud, "replace", "HEAD", clean)
		}},
		"a repository inside a credential folder": {why: []string{"touch notes.txt (credential file)"}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			dir := filepath.Join(home, ".ssh", "repo")
			gitIn(t, home, "init", "-q", dir)
			writeIn(t, home, ".ssh/repo/notes.txt", "x\n")
			gitIn(t, dir, "add", "notes.txt")
			gitIn(t, dir, "commit", "-qm", "local")
		}},
		"a repository linked into a credential folder": {why: []string{"touch config.txt (credential file)"}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			dir := filepath.Join(t.TempDir(), "repo")
			gitIn(t, home, "init", "-q", dir)
			os.WriteFile(filepath.Join(dir, "config.txt"), []byte("x\n"), 0o600)
			gitIn(t, dir, "add", "config.txt")
			gitIn(t, dir, "commit", "-qm", "local")
			os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
			os.Symlink(dir, filepath.Join(home, ".ssh", "repo"))
		}},
		"a key in a binary unpushed commit": {why: []string{"hold credentials"}, tweak: func(_ *Maintainer, _ *testTasks, home string) {
			commit(home, "blob.bin", "\x00AKIAABCDEFGHIJKLMNOP\n")
		}},
		"a commit made during the archive": {why: []string{"changed during the archive"}, tweak: func(m *Maintainer, _ *testTasks, home string) {
			sh := m.sh
			m.sh = func(ctx context.Context, vm, script string) ([]byte, error) {
				if strings.Contains(script, "bundle create") && (strings.Contains(script, "/cloud'") || strings.Contains(script, "/wt-2'")) {
					commit(home, "late.txt", "late\n")
				}
				return sh(ctx, vm, script)
			}
		}},
		"a stranger's fork pull request from main": {ok: true, tweak: func(m *Maintainer, _ *testTasks, home string) {
			anyRemoteOnGitHub()
			upstream := filepath.Join(t.TempDir(), "example-org", "infra.git")
			gitIn(t, home, "init", "-q", "--bare", upstream)
			gitIn(t, filepath.Join(home, "infra"), "remote", "add", "origin", upstream)
			m.openHeads = func(context.Context, string) ([]string, error) {
				return []string{"stranger/infra:" + defaultBranch}, nil
			}
		}},
		"pull request lookup failed": {why: []string{"open pull requests of"}, tweak: func(m *Maintainer, _ *testTasks, _ string) {
			anyRemoteOnGitHub()
			m.openHeads = func(context.Context, string) ([]string, error) { return nil, errors.New("down") }
		}},
		"a remote that is no GitHub repository": {ok: true, tweak: func(m *Maintainer, _ *testTasks, _ string) {
			m.openHeads = func(context.Context, string) ([]string, error) { return nil, errors.New("never asked") }
		}},
		"live session of a follow-up": {why: []string{"live session t1-2 of t1-2", "t9 (t9)"}, tweak: func(m *Maintainer, _ *testTasks, _ string) {
			m.agents = func(context.Context) ([]Agent, error) {
				return []Agent{{ID: "a", Name: "t1-2", PID: 3, Status: "busy"}, {ID: "b", Name: "t9", PID: 4, Status: "busy"}}, nil
			}
		}},
		"declared wait in the family": {why: []string{"a declared wait until "}, tweak: func(_ *Maintainer, s *testTasks, _ string) {
			s.wait("t1-2")
		}},
		"a wait on a task that only shares a numbered prefix": {ok: true, task: "issue-m-794",
			tweak: func(_ *Maintainer, s *testTasks, home string) {
				for _, id := range []string{"issue-m-794", "issue-m-853"} {
					s.add(Task{ID: id})
				}
				s.wait("issue-m-853")
			}},
	} {
		t.Run(name, func(t *testing.T) {
			was := gitHubURL
			defer func() { gitHubURL = was }()
			s := taskFixtures(t)
			for _, id := range []string{"t1", "t1-2", "t9"} {
				s.add(Task{ID: id, Area: "Service"})
			}
			home, _, _ := archiveHome(t)
			m := archiveMaintainer(t, s, home, c.procs)
			if c.tweak != nil {
				c.tweak(m, s, home)
			}
			task := c.task
			if task == "" {
				task = "t1"
			}
			_, err := m.archiveVM(ctx, "vm1", task)
			if c.ok && err != nil {
				t.Fatalf("refused: %v", err)
			}
			if c.ok {
				return
			}
			if err == nil || slices.ContainsFunc(c.why, func(w string) bool { return !strings.Contains(err.Error(), w) }) {
				t.Fatalf("got %v, want a refusal naming %q", err, c.why)
			}
			if left, _ := os.ReadDir(filepath.Join(m.archives, "vm1")); (len(left) > 0) != c.kept {
				t.Errorf("a refused archive copied %d entries", len(left))
			}
		})
	}
}

// removedDuringArchive removes a listed file just before the copy reads it, so only the copy finds the archive incomplete.
func removedDuringArchive(t *testing.T, hold bool) func(*Maintainer, *testTasks, string) {
	return func(m *Maintainer, _ *testTasks, home string) {
		writeIn(t, home, "gone.log", "x")
		if hold {
			m.hold = filepath.Join(t.TempDir(), "incident-hold")
			writeIn(t, filepath.Dir(m.hold), "incident-hold", "")
		}
		sh := m.sh
		m.sh = func(ctx context.Context, vm, script string) ([]byte, error) {
			if strings.Contains(script, "base64 -w0") {
				os.Remove(filepath.Join(home, "gone.log"))
			}
			return sh(ctx, vm, script)
		}
	}
}

// open pull requests are read from every page, and from the fork's parent too
func TestOpenPRHeadsReadsEveryPageAndTheParent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pr := func(repo, ref string) map[string]any {
			return map[string]any{"head": map[string]any{"ref": ref, "repo": map[string]any{"full_name": repo}}}
		}
		var body any
		switch r.URL.Path + "?" + r.URL.RawQuery {
		case "/repos/alice/infra?":
			body = map[string]any{"parent": map[string]any{"full_name": "example-org/infra"}}
		case "/repos/alice/infra/pulls?state=open&per_page=100&page=1":
			body = []any{}
		case "/repos/example-org/infra/pulls?state=open&per_page=100&page=2":
			body = []any{pr("alice/infra", "fix2")}
		case "/repos/example-org/infra/pulls?state=open&per_page=100&page=1":
			var prs []any
			for i := range 100 {
				prs = append(prs, pr("example-org/infra", fmt.Sprint("b", i)))
			}
			body = prs
		default:
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(body)
	}))
	defer srv.Close()
	heads, err := openPRHeads(testGitHub(srv))(context.Background(), "alice/infra")
	if err != nil || len(heads) != 101 || !slices.Contains(heads, "alice/infra:fix2") {
		t.Fatalf("got %d heads, %v; want 101 with alice/infra:fix2 from the parent's second page", len(heads), err)
	}
}

// an archive folder goes after 30 quiet days, hand-made ones too, unless an open task's notes or brief name its VM; a dry run removes nothing
func TestPruneArchivesKeepsRecentAndNamed(t *testing.T) {
	ctx := context.Background()
	s := taskFixtures(t)
	notes := t.TempDir()
	m := testMaintainer(t, s)
	m.archives = filepath.Join(notes, "vm-archive")
	old := time.Now().Add(-31 * 24 * time.Hour)
	for vm, file := range map[string]string{"old-vm": "2026-10-01-120000/repo-1.bundle", "hand-vm": "sdk.bundle", "new-vm": "2026-11-25-120000/repo-1.bundle",
		"noted-vm": "x.bundle", "briefed-vm": "x.bundle", "closed-noted-vm": "x.bundle"} {
		writeIn(t, m.archives, filepath.Join(vm, file), "b")
		if vm == "new-vm" {
			continue
		}
		filepath.Walk(filepath.Join(m.archives, vm), func(p string, _ os.FileInfo, _ error) error { return os.Chtimes(p, old, old) })
	}
	s.add(Task{ID: "open1"})
	writeIn(t, notes, "open1/notes.md", "look at noted-vm first\n")
	writeIn(t, notes, "brief-open1.md", "the VM is briefed-vm\n")
	deployedTask(t, s, "closed1", "closed")
	writeIn(t, notes, "closed1/notes.md", "closed-noted-vm\n")
	want := []string{"closed-noted-vm", "hand-vm", "old-vm"}
	if removed, unsure := m.pruneArchives(ctx, time.Now(), false); !slices.Equal(removed, want) || len(unsure) > 0 {
		t.Fatalf("dry run: would remove %v (unsure %v), want %v", removed, unsure, want)
	}
	if _, err := os.Stat(filepath.Join(m.archives, "old-vm")); err != nil {
		t.Fatal("a dry run removed an archive")
	}
	m.hold = filepath.Join(notes, "incident-hold")
	os.WriteFile(m.hold, nil, 0o644)
	if removed, _ := m.pruneArchives(ctx, time.Now(), true); len(removed) > 0 {
		t.Fatalf("incident hold: removed %v", removed)
	}
	os.Remove(m.hold)
	if removed, unsure := m.pruneArchives(ctx, time.Now(), true); !slices.Equal(removed, want) || len(unsure) > 0 {
		t.Fatalf("act: removed %v (unsure %v), want %v", removed, unsure, want)
	}
	left, _ := os.ReadDir(m.archives)
	var names []string
	for _, e := range left {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"briefed-vm", "new-vm", "noted-vm"}) {
		t.Errorf("left %v", names)
	}
}

// a linked archive root or a note that exists but can't be read stops the clean-up, removing nothing
func TestPruneArchivesStopsOnLinks(t *testing.T) {
	ctx := context.Background()
	old := time.Now().Add(-31 * 24 * time.Hour)
	setup := func(t *testing.T) (*Maintainer, *testTasks, string) {
		s := taskFixtures(t)
		notes := t.TempDir()
		m := testMaintainer(t, s)
		m.archives = filepath.Join(notes, "vm-archive")
		return m, s, notes
	}
	t.Run("linked root", func(t *testing.T) {
		m, _, _ := setup(t)
		outside := t.TempDir()
		writeIn(t, outside, "victim/data", "keep")
		os.Chtimes(filepath.Join(outside, "victim", "data"), old, old)
		os.Chtimes(filepath.Join(outside, "victim"), old, old)
		if err := os.Symlink(outside, m.archives); err != nil {
			t.Fatal(err)
		}
		if removed, unsure := m.pruneArchives(ctx, time.Now(), true); len(removed) > 0 || len(unsure) == 0 {
			t.Fatalf("removed %v, unsure %v", removed, unsure)
		}
		if _, err := os.Stat(filepath.Join(outside, "victim", "data")); err != nil {
			t.Fatal("a file outside vm-archive was removed")
		}
	})
	t.Run("dangling note", func(t *testing.T) {
		m, s, notes := setup(t)
		writeIn(t, m.archives, "victim/x.bundle", "b")
		filepath.Walk(filepath.Join(m.archives, "victim"), func(p string, _ os.FileInfo, _ error) error { return os.Chtimes(p, old, old) })
		s.add(Task{ID: "open1"})
		os.MkdirAll(filepath.Join(notes, "open1"), 0o700)
		if err := os.Symlink(filepath.Join(notes, "gone.md"), filepath.Join(notes, "open1", "notes.md")); err != nil {
			t.Fatal(err)
		}
		if removed, unsure := m.pruneArchives(ctx, time.Now(), true); len(removed) > 0 || len(unsure) == 0 {
			t.Fatalf("removed %v, unsure %v", removed, unsure)
		}
	})
}

// main's files come from the default branch's whole tree, and a tree GitHub cuts short is an error, not a short list
func TestMainFilesReadsTheDefaultBranch(t *testing.T) {
	truncated := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r":
			json.NewEncoder(w).Encode(map[string]any{"default_branch": "trunk"})
		case "/repos/o/r/git/trees/trunk":
			json.NewEncoder(w).Encode(map[string]any{"truncated": truncated, "tree": []any{map[string]any{"path": "a/account_keys.go"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	files := mainFiles(testGitHub(srv))
	if paths, err := files(context.Background(), "o/r"); err != nil || !paths["a/account_keys.go"] {
		t.Fatalf("got %v, %v", paths, err)
	}
	truncated = true
	if _, err := files(context.Background(), "o/r"); err == nil {
		t.Fatal("a truncated tree passed as complete")
	}
}

// a stuck archive script and everything it started are killed within the limit, so nothing keeps running on the VM after ssh gives up
func TestArchiveScriptKillsItselfWhenStuck(t *testing.T) {
	was := archiveScriptLimit
	archiveScriptLimit = 2
	defer func() { archiveScriptLimit = was }()
	t.Setenv("ARCHIVE_SESSION", "1") // a value the VM may hold already must not skip the wrapper
	home := t.TempDir()
	m := archiveMaintainer(t, taskFixtures(t), home, "")
	pidFile := filepath.Join(home, "pid")
	start := time.Now()
	_, err := m.vmScript(context.Background(), "vm1", "trap '' TERM\nsleep 120 & echo $! > "+shQuote(pidFile)+"\nwait\n") // it even ignores SIGTERM
	if err == nil || time.Since(start) > 30*time.Second {
		t.Fatalf("a stuck script returned %v after %s", err, time.Since(start))
	}
	raw, _ := os.ReadFile(pidFile)
	if pid := strings.TrimSpace(string(raw)); pid == "" {
		t.Fatal("the script never started its child")
	} else {
		for range 50 { // the killed child is reaped by init a moment later
			if _, err := os.Stat("/proc/" + pid); err != nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Errorf("the stuck script's child %s still runs", pid)
	}
}

// a script that finished leaves nothing behind on the VM: no timer, no shell
func TestArchiveScriptLeavesNothingRunning(t *testing.T) {
	home := t.TempDir()
	m := archiveMaintainer(t, taskFixtures(t), home, "")
	out, err := m.vmScript(context.Background(), "vm1", "awk '{print $6}' /proc/$$/stat\n") // the session setsid made
	if err != nil {
		t.Fatal(err)
	}
	sid := strings.TrimSpace(string(out))
	if sid == "" || sid == fmt.Sprint(os.Getpid()) {
		t.Fatalf("the script ran in no session of its own: %q", sid)
	}
	timer := "kill -KILL -- -" + sid // the kill timer runs in a session of its own
	for range 50 {
		session, _ := exec.Command("ps", "-o", "pid=", "-s", sid).Output()
		all, _ := exec.Command("ps", "-eo", "args=").Output()
		if strings.TrimSpace(string(session)) == "" && !strings.Contains(string(all), timer) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	raw, _ := exec.Command("ps", "-eo", "pid=,sid=,args=").Output()
	t.Errorf("a finished script left its session or its timer running:\n%s", raw)
}
