package exevms

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The shared build VM is the one build VM for every issue fix (skill vm-cleanup-rules, Shared build VM).
// Each task works in ~/wt/<task> with its own database and ports, and heavy jobs take ~/heavy.lock.
// The hourly check removes a finished task's worktree and database, never the VM, and the load check watches the VM.

const (
	// issueDiskMax is percent of the root disk, above the disk clean's diskQuickLimit: between them sit the build caches a burst of
	// builds refills faster than the clean can take them (it waits for heavy runs), our own activity with 12 GB or more still free.
	issueDiskMax  = 90
	issueMemMinKB = 2 << 20          // available memory, in KB
	issueMemFor   = 15 * time.Minute // how long memory stays low before the alert
	issueLockMax  = 20 * time.Minute
)

// issueTreeScript prints one WT line per linked git worktree in ~/wt, and skips the other files tasks keep there.
// A worktree is busy while a process of this user has its working folder or an open file at or under it.
const issueTreeScript = `set -euo pipefail
shopt -s inherit_errexit
export GIT_TERMINAL_PROMPT=0
cd ~
open=$(for p in /proc/[0-9]*; do readlink "$p/cwd"; for f in "$p"/fd/*; do readlink "$f"; done; done 2>/dev/null | sort -u || true)
inuse() {
  D=$1 awk 'BEGIN { d = ENVIRON["D"] } index($0, d) == 1 && (length($0) == length(d) || substr($0, length(d) + 1, 1) == "/") { f = 1 } END { exit !f }' <<<"$open"
}
for d in "$PWD"/wt/*; do
  [ -e "$d" ] || continue
  t=${d##*/}
  case "$t" in *[!A-Za-z0-9._-]* | .*) continue ;; esac
  if [ ! -d "$d" ] || [ ! -f "$d/.git" ]; then continue; fi
  main=$(git -C "$d" rev-parse --path-format=absolute --git-common-dir)
  main=${main%/.git}
  git -C "$main" fetch -q origin +refs/heads/main:refs/remotes/origin/main
  repo=$(git -C "$main" remote get-url origin | sed -E 's#^.*[:/]([^/]+/[^/]+)$#\1#; s#\.git$##')
  head=$(git -C "$d" rev-parse HEAD)
  branch=$(git -C "$d" symbolic-ref -q --short HEAD || echo '(no branch)')
  rc=0
  git -C "$main" merge-base --is-ancestor "$head" origin/main || rc=$?
  case $rc in 0) m=1 ;; 1) m=0 ;; *) exit "$rc" ;; esac
  dirty=$(git -C "$d" status --porcelain | wc -l)
  ignored=$(git -C "$d" status --porcelain --ignored=matching | sed -n 's/^!! //p' |
    grep -cvE '(^|/)(node_modules|\.next|dist|gocache|\.gocache|__pycache__|\.pytest_cache|coverage|test-results|playwright-report)(/|$)' || true)
  busy=0
  if inuse "$d"; then busy=1; fi
  printf 'WT\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$t" "$d" "$main" "$repo" "$branch" "$head" "$m" "$dirty" "$ignored" "$busy"
done`

// issueLoadScript prints disk percent, available memory in KB, the load averages and the longest wait for ~/heavy.lock in seconds.
// A heavy run (jobs/heavy/heavy) keeps heavy.lock open only while it queues for a slot, so each process with it open is a
// waiter and its age is its wait. While a run started by the old one-slot script lasts, it counts as a waiter too.
const issueLoadScript = `set -euo pipefail
disk=$(df --output=pcent / | tail -1 | tr -dc 0-9)
mem=$(awk '/^MemAvailable:/ { print $2 }' /proc/meminfo)
read -r l1 l5 l15 _ </proc/loadavg
wait=0
lock=$(printf '%s' "$HOME/heavy.lock" | sed 's/[][*?\\]/\\&/g') # find -lname takes a pattern
for fd in $(find /proc/[0-9]*/fd -lname "$lock" 2>/dev/null || true); do
  pid=${fd#/proc/}
  t=$(ps -o etimes= -p "${pid%%/*}" | tr -dc 0-9) || continue
  if [ "${t:-0}" -gt "$wait" ]; then wait=$t; fi
done
printf '%s\t%s\t%s %s %s\t%s\n' "$disk" "$mem" "$l1" "$l5" "$l15" "$wait"`

type issueTree struct {
	Task, Dir, Main, Repo, Branch, Head string
	InMain, Busy                        bool
	Dirty, Ignored                      int // Ignored counts ignored files outside the known build caches, which git worktree remove deletes
}

func parseIssueTrees(out string) (trees []issueTree, err error) {
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		f := strings.Split(line, "\t")
		switch {
		case line == "":
		case f[0] == "WT" && len(f) == 11:
			dirty, err1 := strconv.Atoi(f[8])
			ignored, err2 := strconv.Atoi(f[9])
			if err := errors.Join(err1, err2); err != nil {
				return nil, err
			}
			trees = append(trees, issueTree{Task: f[1], Dir: f[2], Main: f[3], Repo: f[4], Branch: f[5], Head: f[6],
				InMain: f[7] == "1", Dirty: dirty, Ignored: ignored, Busy: f[10] == "1"})
		default:
			return nil, fmt.Errorf("unreadable scan line %q", line)
		}
	}
	return trees, nil
}

// plainTaskID is a task id with no underscore, so that its database name can belong to no other task.
var plainTaskID = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// issueDB is the task's database name, as the tasks on the VM name it.
func issueDB(task string) string { return strings.ReplaceAll(task, "-", "_") }

// remove is the shell command that removes the worktree and then the database, only while HEAD is still the judged commit.
// Git refuses a dirty or locked worktree, and dropdb refuses a database in use; a stash stays in the shared clone.
func (t issueTree) remove() string {
	return notInUse(t.Dir) + " && [ \"$(git -C " + shQuote(t.Dir) + " rev-parse HEAD)\" = " + shQuote(t.Head) + " ]" +
		" && git -C " + shQuote(t.Main) + " worktree remove " + shQuote(t.Dir) +
		" && dropdb -h 127.0.0.1 -U postgres --if-exists " + shQuote(issueDB(t.Task))
}

// judgeTree applies the hourly check's task rules to one worktree, and also needs its commit on GitHub.
func (m *Maintainer) judgeTree(ctx context.Context, t issueTree, now time.Time) vmVerdict {
	v := vmVerdict{VM: m.cfg.BuildVM + ":" + t.Dir}
	facts, err := m.host.TaskHistory(context.WithoutCancel(ctx), t.Task, now)
	switch {
	case err != nil:
		v.Why, v.Unread = "read failed: "+err.Error(), true
		return v
	case !facts.Found:
		v.Why, v.Unsure = "matches no task", true
		return v
	}
	v.Task = facts.Task
	if !plainTaskID.MatchString(t.Task) || facts.Task != t.Task {
		v.Why, v.Unsure = "the folder name is not the plain id of its task "+facts.Task, true
		return v
	}
	if v.Why, v.Unsure, v.Unread = m.taskOver(ctx, facts, now); v.Why != "" {
		return v
	}
	// a follow-up of the task may work in the same folder, and another task may own the same database name
	refuse, err := m.archiveRefusals(ctx, &vmArchive{}, facts.Task)
	agents, err2 := m.checkedAgents(ctx)
	snap, err3 := m.host.ListTasks(ctx)
	if err := errors.Join(err, err2, err3); err != nil {
		v.Why, v.Unread = "family unreadable: "+err.Error(), true
		return v
	}
	for _, other := range snap {
		if other.ID != facts.Task && issueDB(other.ID) == issueDB(facts.Task) {
			v.Why, v.Unsure = "task "+other.ID+" has the same database name", true
			return v
		}
	}
	switch {
	case len(refuse) > 0:
		v.Why = strings.Join(refuse, "; ")
	case t.Busy:
		v.Why, v.Unsure = "a process works in it", true
	case t.Ignored > 0:
		v.Why, v.Unsure = fmt.Sprintf("%d ignored files outside the build caches", t.Ignored), true
	case t.Dirty > 0:
		v.Why, v.Unsure = fmt.Sprintf("%d uncommitted changes", t.Dirty), true
	case !t.InMain:
		ok, err := m.covered(ctx, t.Repo, t.Head)
		if err != nil {
			v.Why, v.Unread = "commit lookup failed: "+err.Error(), true
		} else if !ok {
			v.Why, v.Unsure = fmt.Sprintf("commits not on GitHub: %s %.9s", t.Branch, t.Head), true
		}
	}
	if v.Why == "" { // last, since it reads the transcripts of every unfinished session
		v.Why = m.sessionsIn(agents, snap, facts, t.Task)
		v.Unsure = v.Why != ""
	}
	return v
}

// sessionsIn keeps the worktree while an unfinished session may work in it: one of the task's family, or one whose transcript names the folder.
// the coordinator and the the front desks only coordinate (AGENTS.md, Setup), so their transcripts name folders without working in them.
func (m *Maintainer) sessionsIn(agents []Agent, tasks []Task, facts Facts, folder string) string {
	strip := func(name string) string { return followUpSuffix.ReplaceAllString(name, "") }
	base := strip(facts.Task)
	known := slices.ContainsFunc(tasks, func(t Task) bool { return t.ID == base }) || slices.ContainsFunc(agents, func(ag Agent) bool { return ag.Name == base })
	// the task, a follow-up of it, or the parent and siblings when the task is a follow-up of a known task or session
	kin := func(id string) bool {
		return id == facts.Task || strip(id) == facts.Task || (base != facts.Task && known && (id == base || strip(id) == base))
	}
	family := map[string]bool{facts.Session: true}
	for _, t := range tasks {
		if kin(t.ID) && t.Session != "" {
			family[t.Session] = true
		}
	}
	for _, ag := range agents {
		if ag.Name == "" || ag.Name == m.cfg.MainSession || strings.HasPrefix(ag.Name, m.cfg.DeskPrefix) || !agentLive(ag) && ag.PID <= 0 {
			continue
		}
		if kin(ag.Name) || family[ag.Name] {
			return "session " + ag.Name + " of the task's family is unfinished"
		}
		named, err := m.transcriptNames(ag.SessionID, folder)
		if err != nil {
			return "session " + ag.Name + ": " + err.Error()
		}
		if named {
			return "unfinished session " + ag.Name + " worked in wt/" + folder
		}
	}
	return ""
}

// transcriptNames says whether the session's transcript names ~/wt/<folder> exactly, reading it in chunks to keep a large transcript out of memory.
func (m *Maintainer) transcriptNames(sessionID, folder string) (bool, error) {
	paths, _ := filepath.Glob(filepath.Join(m.projects, "*", sessionID+".jsonl"))
	if sessionID == "" || len(paths) == 0 {
		return false, errors.New("no transcript to read")
	}
	needle := []byte("wt/" + folder)
	inName := func(b byte) bool {
		return b == '-' || b == '_' || b == '.' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
	}
	for _, p := range paths {
		f, err := os.Open(p) //nolint:gosec // The path is a transcript of a listed session.
		if err != nil {
			return false, err
		}
		buf, keep := make([]byte, 1<<20), 0
		for {
			n, rerr := f.Read(buf[keep:])
			data := buf[:keep+n]
			for i := 0; ; {
				j := bytes.Index(data[i:], needle)
				if j < 0 {
					break
				}
				end := i + j + len(needle)
				if end < len(data) && !inName(data[end]) || end == len(data) && rerr == io.EOF {
					_ = f.Close()
					return true, nil
				}
				i += j + 1
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				_ = f.Close()
				return false, rerr
			}
			// the tail carries over, so a name split between reads is still found with the byte after it
			keep = min(len(data), len(needle))
			copy(buf, data[len(data)-keep:])
		}
		if err := f.Close(); err != nil {
			return false, err
		}
	}
	return false, nil
}

func (m *Maintainer) issueTrees(ctx context.Context) ([]issueTree, error) {
	out, err := m.sh(ctx, m.cfg.BuildVM, issueTreeScript)
	if err != nil {
		return nil, err
	}
	return parseIssueTrees(string(out))
}

func (m *Maintainer) issueActing() bool { return m.modeActs(m.issueMode) }

// SweepBuildTrees judges every worktree on the shared build VM and, in act mode, removes those that pass a second scan.
func (m *Maintainer) SweepBuildTrees(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	act := m.issueActing()
	trees, err := m.issueTrees(ctx)
	if err != nil {
		m.verdict(m.cfg.BuildVM+":wt", m.cfg.BuildVM+" worktrees unread: "+err.Error())
		return
	}
	var unsure []string
	for _, t := range trees {
		v := m.judgeTree(ctx, t, time.Now())
		if v.delete() && act {
			v, t = m.judgeTreeAgain(ctx, t)
		}
		what := fmt.Sprintf("worktree %s task %s database %s", t.Dir, v.Task, issueDB(t.Task))
		switch {
		case v.delete() && act && m.issueActing():
			if _, err := m.sh(ctx, m.cfg.BuildVM, t.remove()); err != nil {
				unsure = append(unsure, t.Dir+": not removed: "+err.Error())
				m.verdict(v.VM, "remove failed "+what+": "+err.Error())
				continue
			}
			m.verdict(v.VM, "removed "+m.cfg.BuildVM+" "+what)
			if err := appendLog(m.real, "removed "+m.cfg.BuildVM+" "+what); err != nil {
				slog.Error(fmt.Sprintf("maintenance: %v", err))
			}
		case v.delete():
			m.verdict(v.VM, "would remove "+m.cfg.BuildVM+" "+what)
		default:
			if v.Unsure || v.Unread {
				unsure = append(unsure, t.Dir+": "+v.Why)
			}
			m.verdict(v.VM, "keep "+m.cfg.BuildVM+" "+t.Dir+": "+v.Why)
		}
	}
	if act {
		m.raiseUnsure(ctx, unsure, "maintenance-"+m.cfg.BuildVM, m.log+".issue-clean", 3000, "%d "+m.cfg.BuildVM+" worktree(s) kept that need a look",
			"The hourly check keeps a worktree on the "+m.cfg.BuildVM+" VM that matches no task, is held, or still has a process, changes or commits not on GitHub after its task finished. "+m.cfg.MainSession+" decides.")
	}
}

// judgeTreeAgain scans the VM again and judges the same worktree as it now is, which the removal then uses.
func (m *Maintainer) judgeTreeAgain(ctx context.Context, t issueTree) (vmVerdict, issueTree) {
	trees, err := m.issueTrees(ctx)
	if err != nil {
		return vmVerdict{VM: m.cfg.BuildVM + ":" + t.Dir, Why: "scan failed: " + err.Error(), Unread: true}, t
	}
	for _, again := range trees {
		if again.Dir == t.Dir {
			return m.judgeTree(ctx, again, time.Now()), again
		}
	}
	return vmVerdict{VM: m.cfg.BuildVM + ":" + t.Dir, Why: "gone from the VM"}, t
}

type issueLoad struct {
	Disk, MemKB int
	Load        string
	LockWait    time.Duration
}

func parseIssueLoad(out string) (issueLoad, error) {
	f := strings.Split(strings.TrimSpace(out), "\t")
	if len(f) != 4 {
		return issueLoad{}, fmt.Errorf("unreadable load line %q", out)
	}
	disk, err1 := strconv.Atoi(f[0])
	mem, err2 := strconv.Atoi(f[1])
	wait, err3 := strconv.Atoi(f[3])
	return issueLoad{disk, mem, f[2], time.Duration(wait) * time.Second}, errors.Join(err1, err2, err3)
}

func (l issueLoad) line(host string) string {
	return fmt.Sprintf("load %s: disk %d%%, memory available %s, load %s, heavy.lock wait %s", host, l.Disk, gb(l.MemKB), l.Load, l.LockWait)
}

// alarms names each limit the load is over; memLow is when available memory went under the floor, zero while it is above.
func (l issueLoad) alarms(memLow, now time.Time) []string {
	var over []string
	if l.Disk > issueDiskMax {
		over = append(over, fmt.Sprintf("disk %d%% full, over %d%%", l.Disk, issueDiskMax))
	}
	if !memLow.IsZero() && now.Sub(memLow) >= issueMemFor {
		over = append(over, fmt.Sprintf("memory available %s, under %s since %s", gb(l.MemKB), gb(issueMemMinKB), memLow.In(ist).Format("15:04 IST")))
	}
	if l.LockWait > issueLockMax {
		over = append(over, fmt.Sprintf("a task waits %s for heavy.lock, over %s", l.LockWait, issueLockMax))
	}
	return over
}

// checkIssueLoad samples the VM, logs one line each hour, and keeps the load alert open while a limit is over.
func (m *Maintainer) checkIssueLoad(ctx context.Context, now time.Time) {
	out, err := m.sh(ctx, m.cfg.BuildVM, issueLoadScript)
	var l issueLoad
	if err == nil {
		l, err = parseIssueLoad(string(out))
	}
	if err != nil {
		slog.Error(fmt.Sprintf("maintenance: load %s unread: %v", m.cfg.BuildVM, err)) // not m.verdict: its map belongs to the locked checks
		return
	}
	if l.MemKB >= issueMemMinKB {
		m.memLow = time.Time{}
	} else if m.memLow.IsZero() {
		m.memLow = now
	}
	if hour := now.Truncate(time.Hour); !hour.Equal(m.loadLogged) {
		m.loadLogged = hour
		if err := appendLog(m.log, l.line(m.cfg.BuildVM)); err != nil {
			slog.Error(fmt.Sprintf("maintenance: %v", err))
		}
	}
	m.raiseUnsure(ctx, l.alarms(m.memLow, now), m.cfg.BuildVM+"-load", m.log+".issue-load-clean", 900, m.cfg.BuildVM+" VM over %d load limit(s)",
		"The "+m.cfg.BuildVM+" VM, the one build VM for every issue fix, is over a load limit; "+m.cfg.MainSession+" tells "+m.cfg.DeskPrefix+" the first time it is the bottleneck. The heavy.lock wait is the age of the blocked process, so it overstates a process that ran long before it began to wait. "+l.line(m.cfg.BuildVM))
}

// runIssueLoad samples the load every five minutes, so low memory is seen for 15 minutes before it raises the alert.
func (m *Maintainer) runIssueLoad(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Minute):
		}
		m.checkIssueLoad(ctx, time.Now())
	}
}
