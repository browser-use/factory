package exevms

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

const vmGrace = 60 * time.Minute // a task VM goes this long after its task finished

// vmVerdict is the hourly check's decision about one VM. Delete only when Why is empty; anything else keeps the VM, and
// Unsure says the coordinator should decide (unmatched, or held by something a person should look at), not only waiting.
// Unread says a read failed: it is alerted but not listed, since the next sweep may read it fine.
type vmVerdict struct {
	VM, Task, Why string
	Unsure        bool
	Unread        bool
	Kept          []string // the checkouts that passed because their commits are merged, for the log
}

func (v vmVerdict) delete() bool { return v.Why == "" }

// vmScan is what the VM itself says: its processes, stashes, every branch or detached HEAD of every checkout, and the commits
// of the plugin checkouts left out of those.
type vmScan struct {
	Home  string
	Procs []string
	Stash []string // checkouts with a stash
	Refs  []vmRef
	Kept  []string
}

type vmRef struct {
	Dir, Name, Sha, Repo string
	InMain               bool // the tip is an ancestor of origin/main
}

// scanScript prints one line per fact: HOME, PROC, STASH, REF, KEPT (tab separated). Any failure anywhere exits non-zero, which
// keeps the VM: a git command that fails, a checkout that can't fetch, one with no origin/main. The only checkouts left out are
// Codex's plugin copy at exactly ~/.codex/.tmp/plugins while plainPlugin holds, and its interrupted sync directly at
// ~/.codex/.tmp/plugins-clone-* while interruptedClone holds (step 7). Anything else at those paths fails the scan. uv's cache,
// ~/.cache/uv, is never task work and is skipped, a checkout there also when reached through a link: it holds git clones without
// main and an empty .git marker. The configured pinned build-cache checkout is read against its configured upstream.
const scanScript = `set -euo pipefail
shopt -s inherit_errexit
gitvars=$(git rev-parse --local-env-vars)
unset $gitvars
cd ~
echo "HOME	$PWD"
ps -eo args= | tr '\t' ' ' | sed 's/^/PROC\t/'
inmain() {
  local rc=0
  git -C "$1" merge-base --is-ancestor "$2" origin/main || rc=$?
  case $rc in 0) echo 1 ;; 1) echo 0 ;; *) exit "$rc" ;; esac
}
notOurs() {
  local protected
  for protected in "${protectedPluginPathParts[@]}"; do
    case "${1,,}" in *"$protected"*) return 1 ;; esac
  done
}
pluginChecks() {
  local d=$1 out
  [ "$(git -C "$d" rev-parse --absolute-git-dir)" = "$d/.git" ] || return 1
  out=$(git -C "$d" status --porcelain --ignored -uall) || return 1
  [ -z "$out" ] || return 1
  out=$(git -C "$d" stash list) || return 1
  [ -z "$out" ] || return 1
  out=$(git -C "$d" remote) || return 1
  [ -z "$out" ] || return 1
  out=$(git -C "$d" worktree list --porcelain | grep '^worktree ') || return 1
  [ "$out" = "worktree $d" ] || return 1
  out=$(git -C "$d" fsck --no-reflogs --unreachable 2>/dev/null) || return 1
  case "$out" in *commit*) return 1 ;; esac
}
plainPlugin() {
  local d=$1 out line
  pluginChecks "$d" || return 1
  out=$(git -C "$d" for-each-ref --format='%(objecttype) %(refname)') || return 1
  while read -r line; do
    case "$line" in "commit refs/heads/main" | "commit refs/codex/"*) ;; *) return 1 ;; esac
  done <<<"$out"
  out=$(git -C "$d" log --all --format='%an %ae') || return 1
  notOurs "$out"
}
interruptedClone() {
  local d=$1 out line rc=0
  [ "$d" != "$PWD/.codex/.tmp/plugins-clone-" ] || return 1
  pluginChecks "$d" || return 1
  out=$(ls -A "$d") || return 1
  [ "$out" = .git ] || return 1
  git -C "$d" rev-parse -q --verify HEAD >/dev/null || rc=$?
  [ "$rc" = 1 ] || return 1
  out=$(git -C "$d" for-each-ref --format='%(objecttype) %(refname)') || return 1
  [ -n "$out" ] || return 1
  while read -r line; do
    case "$line" in "commit refs/codex/"*) ;; *) return 1 ;; esac
  done <<<"$out"
  out=$(git -C "$d" log --all --format='%an %ae') || return 1
  notOurs "$out"
}
finishedClone() {
  local d=$1 plugins=$PWD/.codex/.tmp/plugins sha mine theirs
  plainPlugin "$d" || return 1
  plainPlugin "$plugins" || return 1
  sha=$(git -C "$plugins" rev-parse HEAD) || return 1
  [ "$(git -C "$d" rev-parse HEAD)" = "$sha" ] || return 1
  mine=$(git -C "$d" rev-list --all | sort) || return 1
  theirs=$(git -C "$plugins" rev-list --all | sort) || return 1
  [ -z "$(comm -23 <(echo "$mine") <(echo "$theirs"))" ] # duplicates of the plugin copy's commits, never a new one
}
kept() {
  git -C "$1" rev-list --all | while read -r s; do printf 'KEPT\t%s\t%s\n' "$1" "$s"; done
}
# worktrees prints each worktree with its main checkout (listed first) and its HEAD when detached, from git worktree list -z; a
# path the tab-separated lines can't carry fails the scan
worktrees() {
  local l p= h= main=
  while IFS= read -r -d '' l; do
    case "$l" in
      "worktree "*) p=${l#worktree }; main=${main:-$p}; h= ;;
      "HEAD "*) h=${l#HEAD } ;;
      "branch "*) h= ;;
      "")
        case "$p" in *$'\t'* | *$'\n'*) exit 1 ;; esac
        [ -z "$p" ] || printf '%s\t%s\t%s\n' "$p" "$main" "$h"
        p=
        ;;
    esac
  done
  [ -z "$p" ] # every record ends in an empty line
}
{
  find "$PWD" -path "$PWD/.cache/uv" -prune -o -name .git -print
  find "$PWD" -path "$PWD/.cache/uv" -prune -o -type l -print | while read -r l; do
    if [ -e "$l/.git" ]; then echo "$l/.git"; fi # a checkout behind a symlink, which find does not follow
  done
} | while read -r g; do
  git -C "$(dirname "$g")" worktree list --porcelain -z | worktrees
done | sort -u | { declare -A seen; while IFS='	' read -r d main head; do
  case "$d" in
    "$PWD/.cache/uv/"*) continue ;;
    "$PWD/.codex/.tmp/plugins")
      if plainPlugin "$d"; then kept "$d"; continue; fi
      exit 1
      ;;
    "$PWD/.codex/.tmp/plugins-clone-"*/*) ;;
    "$PWD/.codex/.tmp/plugins-clone-"*)
      if interruptedClone "$d" || finishedClone "$d"; then kept "$d"; continue; fi
      exit 1
      ;;
  esac
  # a linked worktree's folder is never read: its branches and stash live in the main checkout, and its detached HEAD comes from
  # git's own list, so a deleted, locked or reused folder can't fail the scan or hide a commit
  url=origin
  case "$main" in
    */"$pinnedSourcePath") # The configured pinned build cache is fetched by URL and has no remote
      remotes=$(git -C "$main" remote)
      [ -n "$remotes" ] || url=$pinnedSourceURL
      ;;
  esac
  git -C "$main" fetch -q "$url" +refs/heads/main:refs/remotes/origin/main # main by name: a narrowed refspec can't leave it stale
  git -C "$main" rev-parse -q --verify origin/main >/dev/null
  [ "$url" != origin ] || url=$(git -C "$main" remote get-url origin)
  repo=$(printf '%s\n' "$url" | sed -E 's#^.*[:/]([^/]+/[^/]+)$#\1#; s#\.git$##')
  if [ -n "$head" ]; then
    m=$(inmain "$main" "$head")
    printf 'REF\t%s\t(detached)\t%s\t%s\t%s\n' "$d" "$head" "$m" "$repo"
  fi
  [ -z "${seen[$main]:-}" ] || continue # stash and branches belong to the repository: read once, from whichever worktree comes first
  seen[$main]=1
  st=$(git -C "$main" for-each-ref --format='%(refname)' refs/stash) # a ref, unlike git stash list, also reads in a bare repository
  [ -z "$st" ] || printf 'STASH\t%s\n' "$main"
  git -C "$main" for-each-ref --format='%(refname:short) %(objectname)' refs/heads | while read -r n s; do
    m=$(inmain "$main" "$s")
    printf 'REF\t%s\t%s\t%s\t%s\t%s\n' "$main" "$n" "$s" "$m" "$repo"
  done
done; }`

// workerIn names the worker a process command line belongs to: codex, claude or go test (step 6), however it was started.
func workerIn(args string) string {
	fields := strings.Fields(args)
	for _, f := range fields {
		base := strings.TrimSuffix(filepath.Base(f), ".js")
		if base == "codex" || base == "claude" {
			return base
		}
		if strings.HasSuffix(base, ".test") {
			return "go test"
		}
	}
	if len(fields) > 0 && filepath.Base(fields[0]) == "go" && slices.Contains(fields[1:], "test") {
		return "go test"
	}
	return ""
}

func parseVMScan(out string) (vmScan, error) {
	var s vmScan
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		f := strings.Split(line, "\t")
		switch {
		case f[0] == "HOME" && len(f) == 2:
			s.Home = f[1]
		case f[0] == "PROC" && len(f) <= 2: // a process may have no command line
			if w := workerIn(strings.Join(f[1:], " ")); w != "" {
				s.Procs = append(s.Procs, w)
			}
		case f[0] == "STASH" && len(f) == 2:
			s.Stash = append(s.Stash, f[1])
		case f[0] == "KEPT" && len(f) == 3:
			s.Kept = append(s.Kept, fmt.Sprintf("~%s %.9s", strings.TrimPrefix(f[1], s.Home), f[2]))
		case f[0] == "REF" && len(f) == 6:
			s.Refs = append(s.Refs, vmRef{Dir: f[1], Name: f[2], Sha: f[3], InMain: f[4] == "1", Repo: f[5]})
		default:
			return vmScan{}, fmt.Errorf("unreadable scan line %q", line)
		}
	}
	if s.Home == "" {
		return vmScan{}, fmt.Errorf("the scan did not report the VM's home")
	}
	return s, nil
}

// Maintainer runs the VM checks. Every read that fails keeps the VM.
type Maintainer struct {
	cfg       Config
	host      factory.Host
	list      func(context.Context) ([]VM, error)
	agents    func(context.Context) ([]Agent, error) // claude agents --json --all
	scan      func(ctx context.Context, vm string) (vmScan, error)
	covered   func(ctx context.Context, repo, sha string) (bool, error)  // a merged pull request holds the commit, with nothing local-only
	mergedPRs func(ctx context.Context, repo, sha string) ([]int, error) // the merged pull requests that hold the commit that way
	remove    func(ctx context.Context, vm string) error
	archive   func(ctx context.Context, vm, task string) (vmArchive, error) // what to keep, copied off the VM before remove
	tell      func(ctx context.Context, text string) error                  // a message to the coordinator
	openPR    func(ctx context.Context, repo, branch string) (bool, error)
	openHeads func(ctx context.Context, repo string) ([]string, error)        // heads of the open pull requests into the repository or its fork parent
	mainTree  func(ctx context.Context, repo string) (map[string]bool, error) // the paths on the repository's default branch on GitHub
	hostScan  func(ctx context.Context, host string) (hostScan, error)
	runOn     func(ctx context.Context, host, command string) error
	sh        func(ctx context.Context, host, script string) ([]byte, error) // a script on the host, its output
	real      string                                                         // maintenance.log: what was deleted and listed, by Maintenance or by this file in act mode
	log       string                                                         // maintenance-go.log: every verdict, when it changes
	mode      string                                                         // file holding "act"; anything else is a dry run
	hold      string                                                         // while this file exists, every automatic run is a dry run
	raise     func(context.Context, factory.CheckedAlert) error
	jobs      string            // ~/.claude/jobs
	archives  string            // vm-archive under the configured notes directory
	last      map[string]string // the verdict last logged per VM
	mu        sync.Mutex

	issueMode  string    // file holding "act" for the shared build VM worktree removals; anything else is a dry run
	memLow     time.Time // when the shared build VM VM went under its memory floor, zero while above
	loadLogged time.Time // the hour of the last shared build VM load line
	projects   string    // ~/.claude/projects, the session transcripts
}

// judge applies the rules of the hourly check, steps 1 to 7, to one VM in the account inventory.
func (m *Maintainer) judge(ctx context.Context, vm, comment string, now time.Time) vmVerdict {
	v := vmVerdict{VM: vm}
	if m.cfg.IsPermanent(vm) {
		v.Why = "permanent"
		return v
	}
	// 2: one task, by the VM's name or the first word of its comment, never fuzzier
	var facts Facts
	for _, name := range TaskNames(vm, comment) {
		f, err := m.host.TaskHistory(context.WithoutCancel(ctx), name, now)
		switch {
		case err != nil:
			v.Why, v.Unread = "read failed: "+err.Error(), true
			return v
		case !f.Found:
			continue
		case v.Task != "" && f.Task != v.Task:
			v.Why, v.Unsure = "name and comment name different tasks: "+v.Task+" and "+f.Task, true
			return v
		}
		v.Task, facts = f.Task, f
	}
	if v.Task == "" {
		v.Why, v.Unsure = "matches no task", true
		return v
	}
	if v.Why, v.Unsure, v.Unread = m.taskOver(ctx, facts, now); v.Why != "" {
		return v
	}
	// 6, 7: the VM itself
	s, err := m.scan(ctx, vm)
	if err != nil {
		v.Why, v.Unread = "scan failed: "+err.Error(), true
		return v
	}
	if len(s.Procs) > 0 {
		v.Why = "running: " + s.Procs[0]
		return v
	}
	v.Kept = append(v.Kept, s.Kept...)
	var lost []string
	for _, dir := range s.Stash {
		lost = append(lost, "stash in "+dir)
	}
	for _, r := range s.Refs {
		if r.InMain {
			continue
		}
		if r.Name == "(detached)" && filepath.Dir(r.Dir) == s.Home && strings.HasPrefix(filepath.Base(r.Dir), "rv") && facts.MergedPRs >= 1 {
			v.Kept = append(v.Kept, fmt.Sprintf("%s %.9s", filepath.Base(r.Dir), r.Sha))
			continue // a review checkout of a task whose pull request merged
		}
		if ok, err := m.covered(ctx, r.Repo, r.Sha); err != nil || !ok {
			lost = append(lost, fmt.Sprintf("commits not merged: %s %s %.9s", r.Dir, r.Name, r.Sha))
			continue
		}
		v.Kept = append(v.Kept, fmt.Sprintf("%s %s %.9s", filepath.Base(r.Dir), r.Name, r.Sha))
	}
	if len(lost) > 0 {
		v.Why, v.Unsure = strings.Join(lost, "; "), true
		return v
	}
	// a VM listed once goes only by the coordinator's hand, whatever has changed since
	raw, err := os.ReadFile(m.real)
	if err != nil { // a missing log too: it is the only record of what was listed
		v.Why, v.Unread = "log unreadable: "+err.Error(), true
		return v
	}
	if _, listed := listedVMs(string(raw))[vm]; listed {
		v.Why = m.listedEarlier() // the coordinator was told when it was listed: it decides, with no alert
	}
	return v
}

// taskOver applies steps 3 to 6 to the task alone: finished over an hour ago, nothing holds it, and no session of it is live.
func (m *Maintainer) taskOver(ctx context.Context, facts Facts, now time.Time) (why string, unsure, unread bool) {
	// 3, 4
	if facts.FinishedAt == nil {
		return "task not finished", false, false
	}
	if now.Sub(*facts.FinishedAt) < vmGrace {
		return "finished " + now.Sub(*facts.FinishedAt).Round(time.Minute).String() + " ago, waiting for the hour", false, false
	}
	// 5
	if len(facts.Holds) > 0 {
		return "held: " + strings.Join(holdTexts(facts.Holds), "; "), true, false
	}
	// 3 (session of a task finished only by its deploys) and 6
	agents, err := m.checkedAgents(ctx)
	if err != nil {
		return "agents unreadable: " + err.Error(), false, true
	}
	for _, ag := range agents {
		if ag.Name == "" {
			continue
		}
		if !facts.Closed && ag.Name == facts.Session && ag.PID > 0 {
			return "session " + ag.Name + " still has a process", false, false
		}
		if (ag.Name == facts.Session || ag.Name == facts.Task) && agentLive(ag) {
			return "session " + ag.Name + " is " + ag.State, false, false
		}
	}
	return "", false, false
}

func (m *Maintainer) listedEarlier() string {
	return "listed earlier, " + m.cfg.MainSession + " decides"
}

// TaskNames are the names that may match a VM to its task: the VM's name and the first word of its comment, never fuzzier.
func TaskNames(vm, comment string) []string {
	names := []string{vm}
	if words := strings.Fields(comment); len(words) > 0 && strings.TrimSuffix(words[0], ":") != vm {
		names = append(names, strings.TrimSuffix(words[0], ":"))
	}
	return names
}

// live says a session is still at work, since --all also lists records long finished and idle with done is finished.
func agentLive(ag Agent) bool {
	over := ag.PID == 0 && (ag.State == "done" || ag.State == "stopped" || ag.State == "failed")
	return !over && (ag.Status != "idle" || ag.State != "done")
}

// listedVMs is the reasons in maintenance.log for each VM listed and not deleted since.
func listedVMs(logText string) map[string][]string {
	listed := map[string][]string{}
	for _, line := range strings.Split(logText, "\n") {
		f := strings.Fields(line) // date, time, IST, verb, vm, why
		if len(f) < 5 {
			continue
		}
		switch f[3] {
		case "listed":
			listed[f[4]] = append(listed[f[4]], strings.Join(f[5:], " "))
		case "deleted":
			delete(listed, f[4])
		}
	}
	return listed
}

// SweepVMs judges every VM and, in act mode, deletes the ones that pass twice: the second look reads everything again,
// the inventory too, since the first takes long. A dry run deletes, lists and alerts nothing, and only logs what it would do.
func (m *Maintainer) SweepVMs(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	vms, err := m.list(ctx)
	if err != nil {
		return err
	}
	if len(vms) == 0 { // the permanent VMs are always there, so an empty answer is a bad read
		return errors.New("the VM inventory came back empty")
	}
	act := m.acting()
	var unsure, newly []string
	deleted, listed := 0, 0
	for _, vm := range vms {
		v := m.judge(ctx, vm.Name, vm.Comment, time.Now())
		archived := ""
		if v.delete() && act {
			// the archive takes a while, so the second look comes after it, just before the delete
			if a, err := m.archive(ctx, vm.Name, v.Task); err != nil {
				v = vmVerdict{VM: vm.Name, Task: v.Task, Why: "archive " + err.Error(), Unread: true}
			} else {
				archived = " archived " + a.Dir
				v = m.judgeAgain(ctx, vm.Name)
			}
			if v.delete() { // the archive's own refusals too, since a follow-up may have started or declared a wait meanwhile
				if refuse, err := m.archiveRefusals(ctx, &vmArchive{}, v.Task); err != nil || len(refuse) > 0 {
					v = vmVerdict{VM: vm.Name, Task: v.Task, Why: fmt.Sprintf("after the archive: %v %v", refuse, err), Unread: true}
				}
			}
		}
		kept := ""
		if len(v.Kept) > 0 {
			kept = " kept commits " + strings.Join(v.Kept, ", ")
		}
		kept += archived
		if v.Unread {
			unsure = append(unsure, vm.Name+": "+v.Why)
		}
		switch {
		case v.delete() && act && m.acting(): // the hold is read again, since an incident can begin during the archive
			if err := m.remove(ctx, vm.Name); err != nil {
				unsure = append(unsure, vm.Name+": delete failed: "+err.Error())
				m.verdict(vm.Name, "delete failed "+vm.Name+": "+err.Error())
				continue
			}
			deleted++
			m.verdict(vm.Name, "deleted "+vm.Name+" task "+v.Task+kept)
			if err := appendLog(m.real, "deleted "+vm.Name+" task "+v.Task+kept); err != nil {
				slog.Error(fmt.Sprintf("maintenance: %v", err))
			}
		case v.delete():
			deleted++
			m.verdict(vm.Name, "would delete "+vm.Name+" task "+v.Task+kept)
		case v.Unsure && act:
			listed++
			m.verdict(vm.Name, "listed "+vm.Name+" "+v.Why)
			isNew, err := m.listOnce(vm.Name, v.Why)
			if err != nil {
				m.saveUntold(append(m.loadUntold(), newly...))    // what this run recorded still reaches the coordinator
				return fmt.Errorf("listing %s: %w", vm.Name, err) // unrecorded, it could be deleted later: stop until the log works
			}
			if isNew {
				newly = append(newly, vm.Name+": "+v.Why)
			}
		case v.Unsure:
			listed++
			m.verdict(vm.Name, "would list "+vm.Name+" "+v.Why)
		default:
			m.verdict(vm.Name, "keep "+vm.Name+": "+v.Why)
		}
	}
	if err := appendLog(m.log, fmt.Sprintf("run: %d VMs, %d deleted or to delete, %d listed, %d unread (act %v)", len(vms), deleted, listed, len(unsure), act)); err != nil {
		slog.Error(fmt.Sprintf("maintenance: %v", err))
	}
	if !act {
		return nil
	}
	// as Maintenance did: the coordinator hears once about each new reason a VM is kept, and names the ones to delete
	newly = append(m.loadUntold(), newly...) // what an earlier message failed to deliver goes again
	if len(newly) > 0 {
		if err := m.tell(ctx, listedMessage(newly)); err != nil {
			slog.Error(fmt.Sprintf("maintenance: telling %s: %v", m.cfg.MainSession, err))
			unsure = append(unsure, newly...) // the alert carries them until a message gets through
		} else {
			newly = nil
		}
		m.saveUntold(newly)
	}
	m.alertUnsure(ctx, unsure)
	return nil
}

// loadUntold and saveUntold keep the new listings a message failed to deliver, across a restart too.
func (m *Maintainer) loadUntold() []string {
	raw, err := os.ReadFile(m.log + ".untold")
	if err != nil || len(raw) == 0 {
		return nil
	}
	return strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
}

func (m *Maintainer) saveUntold(lines []string) {
	text := ""
	if len(lines) > 0 {
		text = strings.Join(lines, "\n") + "\n"
	}
	if err := os.WriteFile(m.log+".untold", []byte(text), 0o600); err != nil {
		slog.Error(fmt.Sprintf("maintenance: %v", err))
	}
}

// listedMessage is what the coordinator is told about newly listed VMs.
func listedMessage(newly []string) string {
	return fmt.Sprintf("Maintenance (Go VM check): %d task VM(s) newly kept. A listed VM is deleted only when you name it and say to delete it, and never while it has an open PR, an unanswered card, a declared wait, an unresolved issue or a live worker (skill factory-main).\n- %s",
		len(newly), strings.Join(newly, "\n- "))
}

func (m *Maintainer) acting() bool { return m.modeActs(m.mode) }

// held says whether the incident hold file exists; an unreadable answer counts as held.
func (m *Maintainer) held() bool {
	_, held := m.holdStart()
	return held
}

// holdStart says whether the incident hold is on and since when: the hold file's modification time. A line added or removed later
// only moves it later, so more stays. A hold file that can't be read, or isn't a plain file, counts as a hold begun now, which keeps
// everything there is.
func (m *Maintainer) holdStart() (time.Time, bool) {
	fi, err := os.Lstat(m.hold)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, false
	}
	if err != nil || !fi.Mode().IsRegular() {
		return time.Now(), true
	}
	if _, err := os.ReadFile(m.hold); err != nil {
		return time.Now(), true
	}
	return fi.ModTime(), true
}

// holdArg is the hold's start as holdPrior reads it, empty with no hold.
func holdArg(start time.Time, held bool) string {
	if !held {
		return ""
	}
	return fmt.Sprintf("@%d.%09d", start.Unix(), start.Nanosecond())
}

// keptForHold says why a path on the host stays during an incident hold: it existed before the hold began, or that can't be read.
// With no hold it says nothing.
func (m *Maintainer) keptForHold(ctx context.Context, host, path string) string {
	arg := holdArg(m.holdStart())
	if arg == "" {
		return ""
	}
	out, err := m.sh(ctx, host, "held="+arg+"\n"+holdPrior+"if prior "+shQuote(path)+"; then echo prior; else echo after; fi")
	switch {
	case err != nil:
		return "kept, incident hold: " + err.Error()
	case strings.TrimSpace(string(out)) != "after":
		return "kept, existed before the incident hold"
	}
	return ""
}

// modeActs keeps every VM, worktree and file while the incident hold exists, so an open incident's evidence stays.
func (m *Maintainer) modeActs(mode string) bool { return !m.held() && modeSaysAct(mode) }

// modeSaysAct says whether the mode file says act, whatever the incident hold.
func modeSaysAct(mode string) bool {
	raw, err := os.ReadFile(mode) //nolint:gosec // The mode file path is fixed in newMaintainer.
	return err == nil && strings.TrimSpace(string(raw)) == "act"
}

// agentsRetry is how long a bad agents read waits before the one retry: a record can briefly lack its id while a session starts.
var agentsRetry = 5 * time.Second

// checkedAgents is `claude agents --json --all`, read again once if the answer looks wrong. This service's own sessions are
// always listed, so an empty answer (JSON null parses) or a record with no id ([{}] parses) is a bad read. A `claude -p`
// call is listed as kind interactive with no id; factory sessions are all background, so those records are left out.
func (m *Maintainer) checkedAgents(ctx context.Context) ([]Agent, error) {
	read := func() ([]Agent, error) {
		all, err := m.agents(ctx)
		var agents []Agent
		for _, ag := range all {
			if ag.ID == "" && ag.Kind == "interactive" && ag.SessionID != "" {
				continue
			}
			if err == nil && ag.ID == "" {
				err = fmt.Errorf("a record with no id (name %q, state %q, status %q, pid %d, kind %q)", ag.Name, ag.State, ag.Status, ag.PID, ag.Kind)
			}
			agents = append(agents, ag)
		}
		if err == nil && len(agents) == 0 {
			err = errors.New("empty answer")
		}
		return agents, err
	}
	agents, err := read()
	if err == nil {
		return agents, nil
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(agentsRetry):
	}
	agents, err2 := read()
	if err2 != nil {
		return nil, fmt.Errorf("%w; again: %w", err, err2)
	}
	return agents, nil
}

// judgeAgain is the fresh look just before a delete. A VM that left the inventory or changed its comment is read as it now is.
func (m *Maintainer) judgeAgain(ctx context.Context, name string) vmVerdict {
	vms, err := m.list(ctx)
	if err != nil {
		return vmVerdict{VM: name, Why: "inventory unreadable: " + err.Error(), Unread: true}
	}
	for _, vm := range vms {
		if vm.Name == name {
			return m.judge(ctx, name, vm.Comment, time.Now())
		}
	}
	return vmVerdict{VM: name, Why: "gone from the inventory"}
}

// verdict logs a VM's verdict when it changed.
func (m *Maintainer) verdict(vm, line string) {
	if m.last[vm] != line {
		m.last[vm] = line
		if err := appendLog(m.log, line); err != nil {
			slog.Error(fmt.Sprintf("maintenance: %v", err))
		}
	}
}

// listOnce records one reason a VM is listed, once, and says whether it is new.
func (m *Maintainer) listOnce(vm, why string) (bool, error) {
	raw, err := os.ReadFile(m.real)
	if err != nil {
		return false, err
	}
	if slices.Contains(listedVMs(string(raw))[vm], why) {
		return false, nil
	}
	return true, appendLog(m.real, "listed "+vm+" "+why)
}

func appendLog(path, line string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // The maintenance log path comes from operator configuration.
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = fmt.Fprintf(f, "%s %s\n", time.Now().In(ist).Format("2006-01-02 15:04 IST"), line)
	return err
}

// alertUnsure keeps one alert open while some VM is unmatched or held by something the coordinator should look at.
func (m *Maintainer) alertUnsure(ctx context.Context, unsure []string) {
	m.raiseUnsure(ctx, unsure, "maintenance-vms", m.log+".clean", 3000, "%d task VM(s) kept that need a look",
		"The hourly VM check keeps a VM it can't match to one finished task, that holds something, or that it can't read. Listed VMs wait for "+m.cfg.MainSession+"; a failed read is tried again next hour.")
}

// raiseUnsure raises the alert while anything is unsure. Its check passes while a clean run's marker is fresh, so it closes
// itself once a run comes back clean; an unsure run removes the marker first.
func (m *Maintainer) raiseUnsure(ctx context.Context, unsure []string, key, clean string, freshFor int, title, cause string) {
	if len(unsure) == 0 {
		if err := os.WriteFile(clean, []byte(time.Now().String()), 0o644); err != nil {
			slog.Error(fmt.Sprintf("maintenance: %v", err))
		}
		return
	}
	if err := os.Remove(clean); err != nil && !os.IsNotExist(err) {
		slog.Error(fmt.Sprintf("maintenance: %v", err)) // the raise below still happens; the check then closes it only once this file is old
	}
	sort.Strings(unsure)
	file := clean + ".unsure"
	if err := os.WriteFile(file, []byte(strings.Join(unsure, "\n")+"\n"), 0o644); err != nil {
		slog.Error(fmt.Sprintf("maintenance: %v", err))
		return
	}
	err := m.raise(ctx, factory.CheckedAlert{Key: key, LogFile: file, Title: fmt.Sprintf(title, len(unsure)), Cause: cause,
		CheckArgs: []string{"fresh", clean, strconv.Itoa(freshFor)}})
	if err != nil {
		slog.Error(fmt.Sprintf("maintenance: alert: %v", err))
	}
}

// VM is an entry in the exe.dev inventory; Status is exe.dev's, such as running or paused.
type VM struct{ Name, Comment, Status string }

// ListVMs reads the inventory through the configured exe.dev SSH host.
func ListVMs(ctx context.Context, sshHost string) ([]VM, error) {
	if sshHost == "" {
		return nil, errors.New("VM inventory SSH host is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ssh", sshHost, "ls --json").Output() //nolint:gosec // The SSH host is configured by the operator.
	if err != nil {
		return nil, err
	}
	var r struct {
		VMs []struct {
			Name    string `json:"vm_name"`
			Comment string `json:"comment"`
			Status  string `json:"status"`
		} `json:"vms"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return nil, err
	}
	vms := make([]VM, 0, len(r.VMs))
	for _, v := range r.VMs {
		vms = append(vms, VM{v.Name, v.Comment, v.Status})
	}
	return vms, nil
}

// SSHRetryWait is the pause before an ssh command is tried again after exe.dev refused the login: it now and then
// refuses a registered key ("None of the SSH keys offered is registered"), sometimes for several logins in a row over
// 10 s or more.
const SSHRetryWait = 30 * time.Second

var sshRetryWait = SSHRetryWait

// sshScan reads the VM within three minutes.
func (m *Maintainer) sshScan(ctx context.Context, vm string) (vmScan, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	out, stderr, err := SSHRetry(ctx, func() *exec.Cmd {
		cmd := exec.CommandContext(ctx, "ssh", "-o", "BatchMode=yes", m.cfg.HostName(vm), "bash -s") //nolint:gosec // The VM name comes from the operator VM inventory.
		cmd.Stdin = strings.NewReader(m.cfg.vmScanScript())
		return cmd
	}, sshRetryWait)
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return vmScan{}, fmt.Errorf("%w: %s", err, trimTo(strings.Join(strings.Fields(stderr), " "), 200))
	}
	if err != nil {
		return vmScan{}, err
	}
	return parseVMScan(string(out))
}

// SSHRetry runs the ssh command newCmd makes and returns its stdout and full stderr. When exe.dev refused the login,
// so the command never ran, it tries twice more within ctx; any other failure, a command that itself exits 255
// included, is returned at once.
func SSHRetry(ctx context.Context, newCmd func() *exec.Cmd, delay time.Duration) (out []byte, stderr string, err error) {
	for try := 1; ; try++ {
		var o, e bytes.Buffer
		cmd := newCmd()
		cmd.Stdout, cmd.Stderr = &o, &e
		err = cmd.Run()
		out, stderr = o.Bytes(), e.String()
		if err == nil || try == 3 || !sshRefused(out, stderr, err) {
			return out, stderr, err
		}
		select {
		case <-ctx.Done():
			return out, stderr, err
		case <-time.After(delay):
		}
	}
}

// sshRefused says exe.dev refused the login: exit 255, nothing printed, and in the full stderr either exe.dev's own
// refusal line or, under BatchMode, the denial ssh prints for exe.dev's login methods. Nothing our ssh commands run
// prints either.
func sshRefused(out []byte, stderr string, err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 255 && len(out) == 0 &&
		(strings.Contains(stderr, "None of the SSH keys offered is registered with exe.dev") ||
			strings.Contains(stderr, "Permission denied (publickey,keyboard-interactive)."))
}

// prCovers says whether a merged pull request holds the commit and its head is the commit or a descendant of it.
func prCovers(holding func(context.Context, string, string) ([]int, error)) func(context.Context, string, string) (bool, error) {
	return func(ctx context.Context, repo, sha string) (bool, error) {
		prs, err := holding(ctx, repo, sha)
		return len(prs) > 0, err
	}
}

// prsHolding lists the merged pull requests whose head is the commit or a descendant of it.
func prsHolding(get func(context.Context, string, any) error, unprocessable error) func(context.Context, string, string) ([]int, error) {
	return func(ctx context.Context, repo, sha string) ([]int, error) {
		var prs []struct {
			Number int        `json:"number"`
			Merged *time.Time `json:"merged_at"`
			Head   struct {
				Sha string `json:"sha"`
			} `json:"head"`
		}
		err := get(ctx, "/repos/"+repo+"/commits/"+sha+"/pulls", &prs)
		if errors.Is(err, unprocessable) {
			return nil, nil // GitHub does not have the commit, so no merged pull request holds it
		}
		if err != nil {
			return nil, err
		}
		var holding []int
		for _, p := range prs {
			if p.Merged == nil {
				continue
			}
			if p.Head.Sha == sha {
				holding = append(holding, p.Number)
				continue
			}
			var cmp struct {
				Status   string `json:"status"`
				BehindBy int    `json:"behind_by"`
			}
			if err := get(ctx, "/repos/"+repo+"/compare/"+sha+"..."+p.Head.Sha, &cmp); err != nil {
				return nil, err
			}
			if (cmp.Status == "ahead" || cmp.Status == "identical") && cmp.BehindBy == 0 {
				holding = append(holding, p.Number)
			}
		}
		return holding, nil
	}
}

// Run checks the VMs once an hour, a few minutes before the Maintenance session's check at :17, so their decisions can be compared.
func (m *Maintainer) Run(ctx context.Context) {
	if err := os.MkdirAll(filepath.Dir(m.log), 0o700); err != nil {
		slog.Error("maintenance: create log directory", "err", err)
		return
	}
	go m.runSweep(ctx)
	go m.runDisks(ctx)
	go m.runIssueLoad(ctx)
	for {
		now := time.Now()
		next := now.Truncate(time.Hour).Add(10 * time.Minute)
		if !next.After(now) {
			next = next.Add(time.Hour)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next.Sub(now)):
		}
		if err := m.SweepVMs(ctx); err != nil {
			slog.Error(fmt.Sprintf("maintenance: %v", err))
			if m.acting() {
				m.alertUnsure(ctx, []string{"the sweep stopped: " + err.Error()})
			}
		}
		m.SweepBuildTrees(ctx)
	}
}
