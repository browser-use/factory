package exevms

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The daily sweep (skill vm-cleanup-rules, retired into this file) removes rule-matched leftovers only: stray browsers, preview
// servers, merged worktrees and branches, dead session records, and VM archives quiet for 30 days. Everything else stays; what it can't decide raises one alert.

const deadRecordAt = 24 * time.Hour

// sweepScanScript prints PS, WT (with when HEAD last moved, Unix seconds) and BRANCH lines (tab separated) for every repository directly in ~, and UNREAD for one that
// can't fetch or has no origin/main: that repository is left alone and the others go on. Any other failure exits non-zero.
const sweepScanScript = `set -euo pipefail
shopt -s inherit_errexit
export GIT_TERMINAL_PROMPT=0
cd ~
inmain() {
  local rc=0
  git -C "$1" merge-base --is-ancestor "$2" origin/main || rc=$?
  case $rc in 0) echo 1 ;; 1) echo 0 ;; *) exit "$rc" ;; esac
}
ps -eo pid=,ppid=,args= | tr '\t' ' ' | while read -r pid ppid args; do
  cwd=$(readlink "/proc/$pid/cwd" || true)
  printf 'PS\t%s\t%s\t%s\t%s\n' "$pid" "$ppid" "$cwd" "$args"
done
for g in ~/*/.git; do
  [ -d "$g" ] || continue
  r=$(dirname "$g")
  if ! git -C "$r" fetch -q origin +refs/heads/main:refs/remotes/origin/main 2>/dev/null; then
    printf 'UNREAD\t%s\n' "$r"
    continue
  fi
  repo=$(git -C "$r" remote get-url origin | sed -E 's#^.*[:/]([^/]+/[^/]+)$#\1#; s#\.git$##')
  git -C "$r" worktree list --porcelain | awk 'function out() { if (p != "") printf "%s\t%s\t%s\t%s\n", p, h, (b == "" ? "-" : b), l; p = ""; h = ""; b = ""; l = 0 }
    /^worktree /{ out(); p = substr($0, 10) } /^HEAD /{ h = $2 } /^branch /{ b = substr($2, 12) } /^locked/{ l = 1 } END { out() }' |
    while IFS=$'\t' read -r p h b l; do
      dirty=-1 at=0
      if [ -d "$p" ]; then
        # a wholly untracked top-level .rv is a Codex review's scratch (skill exe-dev, review template), never work
        st=$(git -C "$p" status --porcelain -unormal)
        dirty=$(printf '%s' "$st" | grep -cvxF '?? .rv/' || true)
        at=$(stat -c %Y "$(git -C "$p" rev-parse --path-format=absolute --git-path logs/HEAD)" 2>/dev/null || date +%s) # no reflog: as if it just moved
      fi
      m=$(inmain "$r" "$h")
      printf 'WT\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$r" "$repo" "$p" "$h" "$b" "$l" "$dirty" "$m" "$at"
    done
  git -C "$r" for-each-ref --format='%(refname:short) %(objectname)' refs/heads | while read -r n s; do
    m=$(inmain "$r" "$s")
    printf 'BRANCH\t%s\t%s\t%s\t%s\t%s\n' "$r" "$repo" "$n" "$s" "$m"
  done
done`

type sweepProc struct {
	PID, PPID int
	Cwd, Args string
}

type sweepTree struct {
	Root, Repo, Path, Sha, Branch string
	Locked, InMain                bool
	Dirty                         int   // files changed; -1 when the directory is gone
	HeadAt                        int64 // when HEAD last moved (its reflog), Unix seconds; 0 when the directory is gone
}

type sweepBranch struct {
	Root, Repo, Name, Sha string
	InMain                bool
}

type hostScan struct {
	Unread   []string // repositories that can't fetch
	Procs    []sweepProc
	Trees    []sweepTree
	Branches []sweepBranch
}

func parseHostScan(out string) (hostScan, error) {
	var s hostScan
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		f := strings.Split(line, "\t")
		switch {
		case f[0] == "UNREAD" && len(f) == 2:
			s.Unread = append(s.Unread, f[1])
		case f[0] == "PS" && len(f) == 5:
			pid, err1 := strconv.Atoi(f[1])
			ppid, err2 := strconv.Atoi(f[2])
			if err := errors.Join(err1, err2); err != nil {
				return hostScan{}, err
			}
			s.Procs = append(s.Procs, sweepProc{pid, ppid, f[3], f[4]})
		case f[0] == "WT" && len(f) == 10:
			dirty, err1 := strconv.Atoi(f[7])
			at, err2 := strconv.ParseInt(f[9], 10, 64)
			if err := errors.Join(err1, err2); err != nil {
				return hostScan{}, err
			}
			s.Trees = append(s.Trees, sweepTree{Root: f[1], Repo: f[2], Path: f[3], Sha: f[4], Branch: f[5], Locked: f[6] == "1", Dirty: dirty, InMain: f[8] == "1", HeadAt: at})
		case f[0] == "BRANCH" && len(f) == 6:
			s.Branches = append(s.Branches, sweepBranch{f[1], f[2], f[3], f[4], f[5] == "1"})
		default:
			return hostScan{}, fmt.Errorf("unreadable scan line %q", line)
		}
	}
	return s, nil
}

// leftover is one thing to remove: Command is run on Host.
type leftover struct{ Host, What, Command string }

// sweepPlan is what one sweep decides.
type sweepPlan struct {
	Remove []leftover
	Unsure []string
}

func under(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+"/")
}

// merged says the commit is safe: in origin/main, or in a merged pull request with nothing local-only.
func (m *Maintainer) merged(ctx context.Context, repo, sha string, inMain bool) (bool, error) {
	if inMain {
		return true, nil
	}
	return m.covered(ctx, repo, sha)
}

// planHost applies the sweep's rules to one host. agents is every record of `claude agents --json --all`, which live on
// the configured local VM only.
func (m *Maintainer) planHost(ctx context.Context, host string, s hostScan, agents []Agent) sweepPlan {
	var p sweepPlan
	for _, r := range s.Unread {
		p.Unsure = append(p.Unsure, host+" "+r+": can't fetch, left alone")
	}
	trees := m.planTrees(ctx, host, s, agents)
	p.Remove, p.Unsure = trees.Remove, append(p.Unsure, trees.Unsure...)
	checkedOut := map[string]bool{}
	for _, t := range s.Trees {
		if t.Branch != "-" {
			checkedOut[t.Root+"\x00"+t.Branch] = true
		}
	}
	for _, b := range s.Branches {
		if b.Name == "main" || checkedOut[b.Root+"\x00"+b.Name] {
			continue
		}
		what := host + " branch " + b.Name + " in " + b.Root
		ok, err := m.merged(ctx, b.Repo, b.Sha, b.InMain)
		if err != nil {
			p.Unsure = append(p.Unsure, what+": can't tell if merged: "+err.Error())
			continue
		}
		if !ok {
			continue
		}
		open, err := m.branchOpen(ctx, b.Repo, b.Name)
		switch {
		case err != nil:
			p.Unsure = append(p.Unsure, what+": can't read its pull requests: "+err.Error())
		case !open:
			p.Remove = append(p.Remove, leftover{host, "branch " + b.Name + " in " + b.Root, "git -C " + shQuote(b.Root) + " rev-parse -q --verify " + shQuote("refs/heads/"+b.Name) + " | grep -qx " + b.Sha + " && git -C " + shQuote(b.Root) + " branch -D -- " + shQuote(b.Name)})
		}
	}

	return p
}

// planTrees is the sweep's worktree rule on one host; the disk check uses it alone, since the branch rule reads GitHub once per
// local branch.
func (m *Maintainer) planTrees(ctx context.Context, host string, s hostScan, agents []Agent) sweepPlan {
	var p sweepPlan
	for _, t := range s.Trees {
		if t.Path == t.Root || t.Locked {
			continue // the main checkout, and a worktree someone locked
		}
		what := host + " worktree " + t.Path
		prs, err := m.mergedPRs(ctx, t.Repo, t.Sha)
		switch {
		case err != nil:
			p.Unsure = append(p.Unsure, what+": can't tell if merged: "+err.Error())
			continue
		case len(prs) == 0:
			continue // a merged pull request must hold it: a worktree only on main may be a worker's fresh one
		}
		if m.treeInUse(t.Path, host, s.Procs, agents) || time.Since(time.Unix(t.HeadAt, 0)) < worktreeIdle {
			continue
		}
		live, err := m.liveWorker(ctx, t, prs, agents)
		switch {
		case err != nil:
			p.Unsure = append(p.Unsure, what+": can't read its task: "+err.Error())
			continue
		case live:
			continue
		}
		open, err := m.branchOpen(ctx, t.Repo, t.Branch)
		switch {
		case err != nil:
			p.Unsure = append(p.Unsure, what+": can't read its pull requests: "+err.Error())
		case open:
		case t.Dirty != 0:
			p.Unsure = append(p.Unsure, fmt.Sprintf("%s: merged, but %d changed files or its directory is gone", what, t.Dirty))
		default:
			// checked again on the host at the moment of removal: a process with a file open there keeps it
			p.Remove = append(p.Remove, leftover{host, "worktree " + t.Path, notInUse(t.Path) + " && { [ \"$(git -C " + shQuote(t.Path) + " status --porcelain -unormal -- .rv)\" != '?? .rv/' ] || rm -rf -- " + shQuote(t.Path+"/.rv") + "; } && git -C " + shQuote(t.Root) + " worktree remove " + shQuote(t.Path)})
		}
	}
	return p
}

// treeInUse: a process in the worktree, or any session record there that isn't dead. A done or blocked record is how a
// stopped worker is reopened, so its worktree stays. The sweep never kills a process (AGENTS.md), so any process holds it.
func (m *Maintainer) treeInUse(path, host string, procs []sweepProc, agents []Agent) bool {
	for _, pr := range procs {
		if under(pr.Cwd, path) {
			return true
		}
	}
	if host != m.cfg.LocalVM {
		return false
	}
	for _, ag := range agents {
		if under(ag.Cwd, path) && ag.State != "stopped" && ag.State != "failed" {
			return true
		}
	}
	return false
}

// worktreeIdle is how long a worktree's HEAD must not have moved before it is removed: a worker working through ssh has
// no process there between commands.
const worktreeIdle = 24 * time.Hour

// liveWorker says whether a session that is not finished belongs to the worktree: the session of a task linked to one of
// the merged pull requests that hold its commit (or a follow-up of it, name-2), or a session named like its branch or
// directory. A worker still verifying a merged change keeps its worktree.
func (m *Maintainer) liveWorker(ctx context.Context, t sweepTree, prs []int, agents []Agent) (bool, error) {
	names := map[string]bool{filepath.Base(t.Path): true}
	if t.Branch != "-" {
		names[t.Branch] = true
	}
	for _, n := range prs {
		if m.host == nil {
			return false, errors.New("no task store")
		}
		id, session, err := m.host.TaskForPR(ctx, t.Repo, n)
		if err != nil {
			return false, err
		}
		for _, s := range []string{id, session} {
			if s != "" {
				names[s] = true
			}
		}
	}
	for _, ag := range agents {
		if !agentLive(ag) {
			continue
		}
		if names[ag.Name] || names[followUpSuffix.ReplaceAllString(ag.Name, "")] {
			return true, nil
		}
	}
	return false, nil
}

func (m *Maintainer) branchOpen(ctx context.Context, repo, branch string) (bool, error) {
	if branch == "-" {
		return false, nil
	}
	return m.openPR(ctx, repo, branch)
}

var followUpSuffix = regexp.MustCompile(`-\d+$`)

// planRecords judges the stopped and failed records, and only those: never a done or blocked one, and never the front desk's.
// `claude rm` also deletes a session's worktree, so it runs only on a record started in a main checkout, which has none.
func (m *Maintainer) planRecords(ctx context.Context, agents []Agent, trees []sweepTree, now time.Time) sweepPlan {
	var p sweepPlan
	mains := map[string]bool{}
	for _, t := range trees {
		if t.Path == t.Root {
			mains[t.Path] = true
		}
	}
	alive := map[string]bool{}
	for _, ag := range agents {
		if ag.PID > 0 {
			alive[ag.Name] = true
		}
	}
	for _, ag := range agents {
		if ag.PID > 0 || (ag.State != "stopped" && ag.State != "failed") || ag.Name == "" || strings.HasPrefix(ag.Name, m.cfg.DeskPrefix) {
			continue
		}
		if now.Sub(time.UnixMilli(ag.StartedAt)) < deadRecordAt || !mains[ag.Cwd] {
			continue
		}
		what := "record " + ag.Name + " (" + ag.State + ")"
		remove := leftover{m.cfg.LocalVM, what, "claude rm " + shQuote(ag.ID)}
		f, err := m.host.TaskHistory(ctx, ag.Name, now)
		if err == nil && !f.Found { // a follow-up session, name-2, belongs to the task name
			f, err = m.host.TaskHistory(ctx, followUpSuffix.ReplaceAllString(ag.Name, ""), now)
		}
		switch {
		case err != nil:
			p.Unsure = append(p.Unsure, what+": "+err.Error())
		case f.Found && f.Closed:
			p.Remove = append(p.Remove, remove)
		case f.Found: // its task is still open
		case alive[ag.Name]:
			p.Remove = append(p.Remove, remove) // a permanent session, restarted since
		default:
			p.Unsure = append(p.Unsure, what+": matches no task")
		}
	}
	return p
}

// planFor reads everything about one host and decides. Without the records nothing can be told to be unused, and records
// are judged only when this machine's scan worked.
func (m *Maintainer) planFor(ctx context.Context, host string, now time.Time) sweepPlan {
	agents, err := m.checkedAgents(ctx)
	if err != nil {
		return sweepPlan{Unsure: []string{host + ": the sweep did not run: agents unreadable: " + err.Error()}}
	}
	s, err := m.hostScan(ctx, host)
	if err != nil {
		return sweepPlan{Unsure: []string{host + ": scan failed: " + err.Error()}}
	}
	p := m.planHost(ctx, host, s, agents)
	if host == m.cfg.LocalVM {
		r := m.planRecords(context.WithoutCancel(ctx), agents, s.Trees, now)
		p.Remove, p.Unsure = append(p.Remove, r.Remove...), append(p.Unsure, r.Unsure...)
	}
	return p
}

// SweepLeftovers plans each host and, in act mode, plans it again and removes only what both plans name, so what is removed
// was checked just before. A dry run only logs. During an incident hold it removes only worktrees made after the hold began.
func (m *Maintainer) SweepLeftovers(ctx context.Context, now time.Time) {
	jobs := m.sweepJobs(ctx, now, m.acting()) // can take minutes, and shares nothing with the checks the lock guards
	m.mu.Lock()
	defer m.mu.Unlock()
	act := modeSaysAct(m.mode)
	var unsure []string
	for _, host := range []string{m.cfg.SweepVM, m.cfg.LocalVM} {
		plan := m.planFor(ctx, host, now)
		unsure = append(unsure, plan.Unsure...)
		if !act {
			for _, l := range plan.Remove {
				m.verdict("sweep:"+l.Host+l.What, "sweep would remove "+l.Host+" "+l.What)
			}
			continue
		}
		again := m.planFor(ctx, host, time.Now())
		for _, u := range again.Unsure {
			if !slices.Contains(unsure, u) {
				unsure = append(unsure, u)
			}
		}
		for _, l := range plan.Remove {
			if !slices.Contains(again.Remove, l) || !modeSaysAct(m.mode) {
				continue
			}
			// the hold is read again before each removal, since an incident can begin during the sweep
			path, tree := strings.CutPrefix(l.What, "worktree ")
			if !tree && m.held() {
				m.verdict("sweep:"+l.Host+l.What, "sweep kept "+l.Host+" "+l.What+", incident hold")
				continue
			}
			if why := m.keptForHold(ctx, l.Host, path); tree && why != "" {
				m.verdict("sweep:"+l.Host+l.What, "sweep kept "+l.Host+" "+l.What+", "+why)
				continue
			}
			if err := m.runOn(ctx, l.Host, l.Command); err != nil {
				unsure = append(unsure, l.Host+" "+l.What+": remove failed: "+err.Error())
				continue
			}
			if err := appendLog(m.real, "removed "+l.Host+" "+l.What); err != nil {
				slog.Error(fmt.Sprintf("maintenance: %v", err))
			}
		}
	}
	m.verdict("sweep:jobs", jobs.summary())
	unsure = append(unsure, jobs.Unsure...)
	pruned, prunedUnsure := m.pruneArchives(ctx, now, m.acting())
	m.verdict("sweep:vm-archives", fmt.Sprintf("sweep vm archives over 30 days (act %v): %v", m.acting(), pruned))
	unsure = append(unsure, prunedUnsure...)
	for _, u := range unsure {
		m.verdict("sweep:"+u, "sweep unsure "+u)
	}
	if act {
		m.alertSweep(ctx, unsure)
	}
}

// alertSweep is the sweep's one alert; its check passes while a clean sweep ran within the day.
func (m *Maintainer) alertSweep(ctx context.Context, unsure []string) {
	m.raiseUnsure(ctx, unsure, "maintenance-sweep", m.log+".sweep-clean", 90000, "%d leftover(s) the daily sweep could not decide",
		"The daily sweep removes rule-matched leftovers and old VM archives only, and leaves these in place. "+m.cfg.MainSession+" decides; the alert closes after a clean sweep.")
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// sshOrLocal runs a shell script on the host, this machine when it is the configured local VM.
func (m *Maintainer) sshOrLocal(ctx context.Context, host, script string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "-s")
	if host != m.cfg.LocalVM {
		cmd = exec.CommandContext(ctx, "ssh", "-o", "BatchMode=yes", m.cfg.HostName(host), "bash -s") //nolint:gosec // The SSH host comes from the maintenance host inventory.
	}
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil, fmt.Errorf("%w: %s", err, trimTo(strings.Join(strings.Fields(string(exit.Stderr)), " "), 200))
	}
	return out, err
}

// openPRLookup says whether the branch has an open pull request.
func openPRLookup(get func(context.Context, string, any) error) func(context.Context, string, string) (bool, error) {
	return func(ctx context.Context, repo, branch string) (bool, error) {
		owner, _, _ := strings.Cut(repo, "/")
		var prs []struct {
			Number int `json:"number"`
		}
		err := get(ctx, "/repos/"+repo+"/pulls?state=open&head="+url.QueryEscape(owner+":"+branch), &prs)
		return len(prs) > 0, err
	}
}

// runSweep sweeps daily at 02:50 IST, ten minutes before the Maintenance session's sweep; while a dry run is on, also once at
// every service start, since it only logs. Each daily run first folds old llm usage (rollUpUsage), in either mode.
func (m *Maintainer) runSweep(ctx context.Context) {
	if !modeSaysAct(m.mode) {
		m.SweepLeftovers(ctx, time.Now())
	}
	for {
		now := time.Now().UTC()
		next := time.Date(now.Year(), now.Month(), now.Day(), 21, 20, 0, 0, time.UTC)
		if !next.After(now) {
			next = next.AddDate(0, 0, 1)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next.Sub(now)):
		}
		if n, err := m.cfg.RollUpUsage(ctx, time.Now()); err != nil {
			slog.Error(fmt.Sprintf("maintenance: llm usage rollup: %v", err))
		} else if n > 0 {
			slog.Info(fmt.Sprintf("maintenance: folded %d llm calls into their days", n))
		}
		m.SweepLeftovers(ctx, time.Now())
	}
}
