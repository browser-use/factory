package exevms

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The disk check (skill vm-cleanup-rules, Disk check). On a permanent VM over diskLimit percent full it deletes only the
// fixed list, things that rebuild themselves, then measures again. Still over, it sends the VM's ten biggest other folders to
// the coordinator, which hands them to a worker. Nothing outside the list is ever deleted here.

const diskLimit = 70

// diskQuickLimit is the limit of the quarter-hour checks between the hourly ones, so caches a build has just refilled stay.
const diskQuickLimit = 80

const diskUseScript = `df --output=pcent / | tail -1 | tr -dc 0-9`

// holdPrior is a shell function for the incident hold (skill vm-cleanup-rules, Incident hold): with $held set to the hold's start (a find
// timestamp, @seconds.nanoseconds), prior succeeds for a path that existed before the hold began, which any part of it last modified or
// changed at or before the start shows, and for one find can't read all through. It crosses mount points, as the removals of
// node_modules and worktrees do. With $held empty it fails.
const holdPrior = `prior() {
  local p
  [ -n "$held" ] || return 1
  p=$(find "$1" \( ! -newermt "$held" -o ! -newerct "$held" \) -print -quit 2>/dev/null) || return 0
  [ -n "$p" ]
}
`

// diskCleanScript runs with the arguments mode (act or dry), the limit in percent, the KB the worktrees freed and, during an incident
// hold, the hold's start (holdPrior). It prints
// ITEM (what it deleted, or would), SKIP (on the list but in use), NOTE (a step that failed), AFTER (use in percent now; in a
// dry run the use once the items are gone) and, when AFTER is over the limit, BIG for the ten biggest folders at depth three
// that are not on the list. "In use" is a path that a process of this user has as its working directory or an open file, at
// or under it. A path with a newline in its name is never deleted: the in-use list and the output are one path per line.
// A file or folder at the top of /tmp goes whole once nothing in it changed for a day. During a hold the build caches go as ever,
// worktree node_modules and /tmp entries only when they came after the hold began, and Docker images stay. DISK_TMP replaces /tmp and
// DISK_TMP_SINCE the day's start in tests.
const diskCleanScript = `set -uo pipefail
mode=$1 limit=$2 freed=$3 held=${4:-}
` + holdPrior + `tmp=${DISK_TMP:-/tmp}
since=${DISK_TMP_SINCE:-@$(( $(date +%s) - 86400 ))}
snap() { for p in /proc/[0-9]*; do readlink "$p/cwd"; for f in "$p"/fd/*; do readlink "$f"; done; done 2>/dev/null | sort -u; }
open=$(snap)
# under succeeds when a line of its input is the path or a path under it
under() {
  D=$1 awk 'BEGIN { d = ENVIRON["D"] } index($0, d) == 1 && (length($0) == length(d) || substr($0, length(d) + 1, 1) == "/") { f = 1 } END { exit !f }'
}
inuse() { under "$1" <<<"$open"; }
kb() { du -sk "$1" 2>/dev/null | cut -f1; }
idle() { ! inuse "$1" && ! grep -qxF "$tmp" <<<"$open"; }
# mountinfo writes a space, tab, newline or backslash in a mount point as an octal escape, which printf %b decodes
mounts() { while read -r _ _ _ _ m _; do printf '%b\n' "$m"; done </proc/self/mountinfo; }
# unused fails while the /tmp entry is in use, holds a mount point, has a part changed since the cutoff (ctime, which writes also move),
# or existed before an incident hold began
unused() {
  local fresh
  idle "$1" && ! mounts | under "$1" && fresh=$(find "$1" -xdev -newerct "$since" -print -quit 2>/dev/null) && [ -z "$fresh" ] && ! prior "$1"
}
gocache=$( (command -v go >/dev/null && go env GOCACHE) 2>/dev/null || true)
uvcache=$( (command -v uv >/dev/null && uv cache dir) 2>/dev/null || true)
# /proc names a path in its canonical form, so the Node/Bun compile cache is named the same way for the in-use check
ncc=$(realpath -m -- "${NODE_COMPILE_CACHE:-$tmp/node-compile-cache}")
caches=(
  "go build cache|${gocache:-$HOME/.cache/go-build}"
  "npm cache|$HOME/.npm/_cacache"
  "pip cache|${PIP_CACHE_DIR:-$HOME/.cache/pip}"
  "uv cache|${uvcache:-$HOME/.cache/uv}"
  "node compile cache|$ncc"
)
# The Go temp folder each review keeps in its worktree (skill exe-dev, review-template.md: GOTMPDIR=$PWD/.rv/tmp), and the Go build
# cache older reviews kept there before they shared ~/.cache/go-build (GOCACHE=$PWD/.rv/gocache). They stay while the review runs
# (a process works in the worktree, or its .rv changed in the last hour: a review that starts after the in-use snapshot has a fresh
# .rv) and when any part of a path is a symlink.
for d in "$HOME"/*/.rv/gocache "$HOME"/*/.rv/tmp; do
  wt=${d%/.rv/*} name="review go build cache"
  [ "${d##*/}" = tmp ] && name="review go temp folder"
  case "$d" in *$'\t'*|*$'\n'*) continue ;; esac # the report is one tab-separated line per item
  [ -d "$d" ] && [ ! -L "$wt" ] && [ ! -L "$wt/.rv" ] && [ ! -L "$d" ] || continue
  if inuse "$wt" || [ -n "$(find "$wt/.rv" -maxdepth 2 -mmin -60 -print -quit 2>/dev/null)" ]; then
    printf 'SKIP\t%s\t%s\t%s, review in progress\n' "$name" "$(kb "$d")" "$d"
    continue
  fi
  caches+=("$name|$d")
done
# The node_modules of a linked worktree whose HEAD and node_modules stayed unchanged for a day (the sweep's idle rule), and that came
# after an incident hold began; an install makes them again. They go before the bun cache, so the cache entries only they linked go too.
declare -A tree
nmidle() { # worktree, node_modules; a worktree with no reflog counts as just moved
  local head
  [ ! -L "$1" ] && ! inuse "$1" || return 1
  head=$(git -C "$1" rev-parse --path-format=absolute --git-path logs/HEAD 2>/dev/null) || return 1
  [ -n "$(find "$head" -mmin +1440 2>/dev/null)" ] && [ -z "$(find "$2" -maxdepth 2 -mmin -1440 -print -quit 2>/dev/null)" ] && ! prior "$2"
}
for g in "$HOME"/*/.git; do
  [ -d "$g" ] || continue
  while IFS= read -r wt; do
    while IFS= read -r d; do
      nmidle "$wt" "$d" || continue
      tree[$d]=$wt
      caches+=("worktree node_modules|$d")
    done < <(find "$wt" -maxdepth 4 -name node_modules -type d -prune ! -path $'*[\t\n]*' -print 2>/dev/null)
  done < <(git -C "${g%/.git}" worktree list --porcelain 2>/dev/null | sed -n 's/^worktree //p' | tail -n +2)
done
# A task's private Go or golangci-lint build cache (its README at its top) in home, a worktree or /tmp goes as the shared one does, when no process
# has it open: a worker that set its own GOCACHE costs the disk no more than one that shares ~/.cache/go-build.
while IFS= read -r -d '' r; do
  d=${r%/README}
  [[ $d == *[$'\t\n']* || $d == */.rv/* ]] && continue # one tab-separated line per item; a review's cache, wherever it is, has its own rule
  case $(head -n 1 -- "$r" 2>/dev/null) in
  "This directory holds cached build artifacts from the Go build system." | "This directory holds cached build artifacts from golangci-lint.") ;;
  *) continue ;;
  esac
  for c in "${caches[@]}"; do [ "${c#*|}" = "$d" ] && continue 2; done
  caches+=("private go build cache|$d")
done < <(find "$HOME" "$tmp" -xdev -maxdepth 4 \( -name node_modules -o -name .git \) -prune -o -type f -name README -print0 2>/dev/null)
listed=()
lockfree=1
locks=()
# The build locks of a shared VM (one with heavy.lock), held only while the caches go: heavy.lock, where heavy runs (jobs/heavy/heavy)
# queue, and the slot each run holds. A missing slot is made, so a run cannot take it while the caches go.
if [ -e "$HOME/heavy.lock" ]; then
  for f in "$HOME/heavy.lock" "$HOME/heavy.slot.0" "$HOME/heavy.slot.1"; do
    exec {fd}>>"$f"
    locks+=("$fd")
    flock -n "$fd" || lockfree=0
  done
fi
open=$(snap) # a process that started while the items were picked keeps its folder
for c in "${caches[@]}"; do
  name=${c%%|*} d=${c#*|}
  listed+=("$d")
  [ -d "$d" ] || continue
  if [ "$lockfree" = 0 ]; then printf 'SKIP\t%s\t0\t%s, a heavy run holds the VM\n' "$name" "$d"; continue; fi
  case "$d" in *$'\n'*) printf 'NOTE\t%s: a newline in its path, left alone\n' "$name"; continue ;; esac
  n=$(kb "$d"); n=${n:-0}
  if inuse "$d"; then printf 'SKIP\t%s\t%s\t%s\n' "$name" "$n" "$d"; continue; fi
  # An idle folder is judged again on a fresh process list right before the delete, since a worker may have used it since.
  case "$name" in
  "worktree node_modules") open=$(snap); nmidle "${tree[$d]}" "$d" ;;
  "private go build cache" | "node compile cache") open=$(snap); ! inuse "$d" ;;
  esac || { printf 'SKIP\t%s\t%s\t%s, used since it was picked\n' "$name" "$n" "$d"; continue; }
  if [ "$mode" != dry ] && ! rm -rf -- "$d"; then printf 'NOTE\t%s: could not delete all of %s\n' "$name" "$d"; fi
  printf 'ITEM\t%s\t%s\t%s\n' "$name" "$n" "$d"
  freed=$((freed + n))
done
# Bun hard-links node_modules to its cache, so only cache entries that no install links to go; deleting the rest frees nothing and
# makes each later install a full copy.
bun=${BUN_INSTALL_CACHE_DIR:-$HOME/.bun/install/cache}
listed+=("$bun")
if [ -d "$bun" ] && [ ! -L "$bun" ]; then
  if [[ $bun == *[$'\t\n']* ]]; then printf 'NOTE\tbun cache: a tab or newline in its path, left alone\n'
  elif [ "$lockfree" = 0 ]; then printf 'SKIP\tbun cache\t0\t%s, a heavy run holds the VM\n' "$bun"
  elif inuse "$bun"; then printf 'SKIP\tbun cache\t0\t%s\n' "$bun"
  else
    n=0
    for e in "$bun"/*/; do
      e=${e%/}
      [[ -L $e || $e == *[$'\t\n']* ]] && continue # the report is one tab-separated line per item
      linked=$(find "$e" -type f -links +1 -print -quit 2>/dev/null) || continue # an entry it cannot read fully stays
      [ -n "$linked" ] && continue
      k=$(kb "$e"); k=${k:-0}
      if [ "$mode" != dry ] && ! rm -rf -- "$e"; then printf 'NOTE\tbun cache: could not delete all of %s\n' "$e"; continue; fi
      n=$((n + k))
    done
    printf 'ITEM\tbun cache entries no install uses\t%s\t%s\n' "$n" "$bun"
    freed=$((freed + n))
  fi
fi
for fd in "${locks[@]}"; do exec {fd}<&-; done # builds may start again while Docker, /tmp and du run
if [ -z "$held" ] && command -v docker >/dev/null && docker info >/dev/null 2>&1; then
  used=$(docker ps -aq | xargs -r docker inspect --format '{{.Image}}' | sort -u)
  for id in $(docker image ls -q --no-trunc | sort -u); do
    grep -qxF "$id" <<<"$used" && continue
    s=$(docker image inspect --format '{{.Size}}' "$id") || continue
    n=$((s / 1024))
    tags=$(docker image inspect --format '{{range .RepoTags}}{{.}} {{end}}' "$id")
    if [ "$mode" = act ] && ! docker image rm ${tags:-$id} >/dev/null 2>&1; then
      printf 'NOTE\tdocker image %s %s: could not delete\n' "$id" "$tags"
      continue
    fi
    printf 'ITEM\tdocker image %s\t%s\t\n' "${tags:-${id:7:12}}" "$n"
    freed=$((freed + n))
  done
fi
entries=0 n=0
# the list is read whole first, so the find that makes it holds no folder open during the second look
mapfile -d '' -t list < <(find "$tmp" -xdev -mindepth 1 -maxdepth 1 -user "$(id -u)" \( -type f -o -type d \) ! -name $'*\n*' -print0 2>/dev/null)
for f in "${list[@]}"; do
  unused "$f" || continue
  s=$(kb "$f") && [ -n "$s" ] || continue
  # the second look reads /proc last, right before the removal, as a task may have started to use the entry since the first
  if [ "$mode" = act ] && ! { unused "$f" && { open=$(snap); idle "$f"; }; }; then continue; fi
  if [ "$mode" = act ] && ! rm -rf --one-file-system -- "$f"; then printf 'NOTE\tcould not delete all of %s\n' "$f"; continue; fi
  entries=$((entries + 1)) n=$((n + s))
done
if [ "$entries" -gt 0 ]; then printf 'ITEM\t%s entries in %s unchanged for a day\t%s\t\n' "$entries" "$tmp" "$n"; freed=$((freed + n)); fi
read -r size usedkb < <(df -k --output=size,used / | tail -1)
if [ "$mode" != dry ]; then after=$(( (usedkb * 100 + size - 1) / size )); else after=$(( ((usedkb - freed) * 100 + size - 1) / size )); fi
printf 'AFTER\t%s\n' "$after"
[ "$after" -gt "$limit" ] || exit 0
set +o pipefail
sudo=; if sudo -n true 2>/dev/null; then sudo="sudo -n"; fi
$sudo du -xk -d 3 / 2>/dev/null | awk -F '\t' '{ p = $2; if (gsub("/", "/", p) == 3) print }' | sort -rn | while IFS=$'\t' read -r n d; do
  skip=0
  for l in "${listed[@]}"; do case "$d/" in "$l"/*) skip=1 ;; esac; done
  [ "$skip" = 1 ] && continue
  printf 'BIG\t%s\t%s\t%s\n' "$n" "$(stat -c %U "$d" 2>/dev/null || echo '?')" "$d"
done | head -10
exit 0`

type diskItem struct {
	What string
	KB   int
}

type bigDir struct {
	KB          int
	Owner, Path string
}

// diskReport is one host's check. After is the use once the items are gone: measured in act mode, estimated in a dry run.
type diskReport struct {
	Host          string
	Before, After int
	Act           bool
	Held          bool       // an incident hold kept what existed before it began, and Docker images
	Items         []diskItem // deleted, or would be in a dry run
	Skipped       []string   // on the list but in use
	Notes         []string   // what failed or could not be decided
	Big           []bigDir   // the ten biggest folders not on the list, when still over the limit
}

func (r diskReport) freedKB() int {
	n := 0
	for _, it := range r.Items {
		n += it.KB
	}
	return n
}

func gb(kb int) string { return fmt.Sprintf("%.1f GB", float64(kb)/(1<<20)) }

func parseDiskClean(out string, r *diskReport) error {
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		var err error
		switch {
		case f[0] == "ITEM" && len(f) == 4:
			var n int
			n, err = strconv.Atoi(f[2])
			r.Items = append(r.Items, diskItem{strings.TrimSpace(f[1] + " " + f[3]), n})
		case f[0] == "SKIP" && len(f) == 4:
			r.Skipped = append(r.Skipped, f[1]+" "+f[3]+" (in use)")
		case f[0] == "NOTE" && len(f) == 2:
			r.Notes = append(r.Notes, f[1])
		case f[0] == "AFTER" && len(f) == 2:
			r.After, err = strconv.Atoi(f[1])
		case f[0] == "BIG" && len(f) == 4:
			var n int
			n, err = strconv.Atoi(f[1])
			r.Big = append(r.Big, bigDir{n, f[2], f[3]})
		default:
			err = fmt.Errorf("unreadable line %q", line)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// cleanDisk checks one host: under the limit it does nothing. Over it, it removes the worktrees the daily sweep's rules call
// merged, clean and unused (skill vm-cleanup-rules, Each sweep), then the caches, old /tmp files and folders, and unused Docker images, and
// measures again. A dry run removes nothing and reports what it would.
func (m *Maintainer) cleanDisk(ctx context.Context, host string, limit int, act bool) (diskReport, error) {
	r := diskReport{Host: host, Act: act}
	out, err := m.sh(ctx, host, diskUseScript)
	if err != nil {
		return r, fmt.Errorf("measuring: %w", err)
	}
	if r.Before, err = strconv.Atoi(strings.TrimSpace(string(out))); err != nil {
		return r, fmt.Errorf("measuring: %w", err)
	}
	r.After = r.Before
	if r.Before <= limit {
		return r, nil
	}

	// Sizes are read first, so the second look sits right before the removals with nothing slow between them, as in the
	// nightly sweep; each removal also refuses a worktree a process works in or has a file open in (planHost), and git
	// refuses one with changes.
	plan, err := m.worktreePlan(ctx, host)
	size := map[string]int{}
	if err == nil {
		r.Notes = append(r.Notes, plan.Unsure...)
		for _, l := range plan.Remove {
			if out, err := m.sh(ctx, host, "du -sk "+shQuote(strings.TrimPrefix(l.What, "worktree "))+" | cut -f1"); err == nil {
				size[l.What], _ = strconv.Atoi(strings.TrimSpace(string(out)))
			}
		}
	}
	if err == nil && act && len(plan.Remove) > 0 {
		var again sweepPlan // a worker may have come back since the first look
		if again, err = m.worktreePlan(ctx, host); err == nil {
			for _, u := range again.Unsure {
				if !slices.Contains(r.Notes, u) {
					r.Notes = append(r.Notes, u)
				}
			}
			plan.Remove = slices.DeleteFunc(plan.Remove, func(l leftover) bool { return !slices.Contains(again.Remove, l) })
		}
	}
	if err == nil {
		for _, l := range plan.Remove {
			if why := m.keptForHold(ctx, host, strings.TrimPrefix(l.What, "worktree ")); why != "" { // read before each removal, since an incident hold can begin during the scans
				r.Notes = append(r.Notes, l.What+": "+why)
				continue
			}
			if act {
				if err := m.runOn(ctx, host, l.Command); err != nil {
					r.Notes = append(r.Notes, l.What+": not removed: "+err.Error())
					continue
				}
			}
			r.Items = append(r.Items, diskItem{l.What, size[l.What]})
		}
	}
	if err != nil {
		r.Notes = append(r.Notes, "worktrees not checked: "+err.Error())
	}

	r.Act = act
	mode := "dry"
	if act {
		mode = "act"
	}
	// build caches are never an incident's evidence, so they go even during a hold; other files go only when they came after it began
	start, held := m.holdStart()
	r.Held = held
	script := strings.TrimSpace(fmt.Sprintf("set -- %s %d %d %s", mode, limit, r.freedKB(), holdArg(start, held))) + "\n" + diskCleanScript
	if out, err = m.sh(ctx, host, script); err != nil {
		return r, fmt.Errorf("cleaning: %w", err)
	}
	return r, parseDiskClean(string(out), &r)
}

// notInUse is a shell test that fails while a process has its working folder, or any open file, at or under the path.
func notInUse(path string) string {
	// the path reaches awk through the environment: awk -v would read backslashes in it as escapes
	return "! for p in /proc/[0-9]*; do readlink \"$p/cwd\"; for f in \"$p\"/fd/*; do readlink \"$f\"; done; done 2>/dev/null | D=" + shQuote(path) +
		" awk 'BEGIN { d = ENVIRON[\"D\"] } index($0, d) == 1 && (length($0) == length(d) || substr($0, length(d) + 1, 1) == \"/\") { f = 1 } END { exit !f }'"
}

// worktreePlan is the sweep's worktree rule on one host (skill vm-cleanup-rules, Each sweep); branches are left to the sweep.
func (m *Maintainer) worktreePlan(ctx context.Context, host string) (sweepPlan, error) {
	agents, err := m.checkedAgents(ctx)
	if err != nil {
		return sweepPlan{}, err
	}
	s, err := m.hostScan(ctx, host)
	if err != nil {
		return sweepPlan{}, err
	}
	return m.planTrees(ctx, host, s, agents), nil
}

// summary is one line for the logs.
func (r diskReport) summary() string {
	verb := "freed"
	if !r.Act {
		verb = "would free"
	}
	parts := make([]string, 0, len(r.Items))
	for _, it := range r.Items {
		parts = append(parts, it.What+" "+gb(it.KB))
	}
	line := fmt.Sprintf("disk %s %d%% -> %d%%, %s %s", r.Host, r.Before, r.After, verb, gb(r.freedKB()))
	if len(parts) > 0 {
		line += ": " + strings.Join(parts, ", ")
	}
	if len(r.Skipped) > 0 {
		line += "; in use, kept: " + strings.Join(r.Skipped, ", ")
	}
	if len(r.Notes) > 0 {
		line += "; notes: " + strings.Join(r.Notes, "; ")
	}
	return line
}

// text is the report for a person.
func (r diskReport) text() string {
	verb := "Removed"
	if !r.Act {
		verb = "Would remove"
	}
	head := fmt.Sprintf("%s: %d%% used", r.Host, r.Before)
	if len(r.Items)+len(r.Skipped)+len(r.Notes) == 0 && r.Before == r.After {
		return head + ", nothing to do\n"
	}
	lines := []string{fmt.Sprintf("%s -> %d%%. %s %s:", head, r.After, verb, gb(r.freedKB()))}
	for _, it := range r.Items {
		lines = append(lines, fmt.Sprintf("  %8s  %s", gb(it.KB), it.What))
	}
	for _, s := range r.Skipped {
		lines = append(lines, "  kept      "+s)
	}
	for _, n := range r.Notes {
		lines = append(lines, "  note      "+n)
	}
	if len(r.Big) > 0 {
		lines = append(lines, "  Still over: the ten biggest other folders")
		for _, b := range r.Big {
			lines = append(lines, fmt.Sprintf("  %8s  %s  %s", gb(b.KB), b.Owner, b.Path))
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// diskMessage is what the coordinator is told about a VM still over the limit after the clean.
func diskMessage(r diskReport, contact string) string {
	lines := make([]string, 0, len(r.Big))
	for _, b := range r.Big {
		lines = append(lines, fmt.Sprintf("%s  %s  %s", gb(b.KB), b.Owner, b.Path))
	}
	return fmt.Sprintf("Maintenance (disk check): %s is still %d%% full after the fixed list was cleared (%s freed). Its ten biggest other folders are below; hand them to a worker, which deletes only what is clearly safe and asks %s about anything that might matter (skill vm-cleanup-rules, Disk check).\n- %s",
		r.Host, r.After, gb(r.freedKB()), contact, strings.Join(lines, "\n- "))
}

// checkDisks is one run over every permanent VM, cleaning those over limit. In act mode a VM still over diskLimit is sent to
// the coordinator once, until it drops under diskLimit again; a dry run only logs.
func (m *Maintainer) checkDisks(ctx context.Context, limit int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	act := modeSaysAct(m.mode) // cleanDisk reads the incident hold itself
	told, toldErr := m.diskTold()
	if toldErr != nil {
		slog.Error(fmt.Sprintf("maintenance: disk: %v; nobody is told this run", toldErr))
	}
	forget := func(host string) {
		if slices.Contains(told, host) {
			told = slices.DeleteFunc(told, func(h string) bool { return h == host })
			m.saveDiskTold(told)
		}
	}
	for _, host := range m.cfg.DiskVMs {
		r, err := m.cleanDisk(ctx, host, limit, act)
		if err != nil {
			slog.Error(fmt.Sprintf("maintenance: disk %s: %v", host, err))
			m.verdict("disk:"+host, "disk "+host+" unread: "+err.Error())
			continue
		}
		if r.Before <= limit {
			if r.Before <= diskLimit {
				forget(host)
			}
			continue
		}
		m.verdict("disk:"+host, r.summary())
		if !r.Act {
			continue
		}
		if err := appendLog(m.real, r.summary()); err != nil {
			slog.Error(fmt.Sprintf("maintenance: %v", err))
		}
		switch {
		case r.After <= diskLimit:
			forget(host)
		case r.After <= limit: // a quick check lists no folders, so the hourly one tells the coordinator
		case toldErr != nil, slices.Contains(told, host):
		case len(r.Big) == 0:
			slog.Error("maintenance: disk " + host + " still over the limit and no folders listed")
		default:
			// told only after the coordinator has the message: a duplicate after a crash is better than a lost alert
			msg := diskMessage(r, m.cfg.DiskEscalationContact)
			if r.Held { // a hold can last days, so the coordinator still hears and clears by hand
				msg += "\nAn incident hold was on during this clean, so it kept worktrees, node_modules and /tmp files from before the hold began, and Docker images; keep the incident evidence when clearing by hand."
			}
			if err := m.tell(ctx, msg); err != nil {
				slog.Error(fmt.Sprintf("maintenance: telling %s: %v", m.cfg.MainSession, err))
				continue
			}
			told = append(told, host)
			m.saveDiskTold(told)
		}
	}
}

// diskTold lists the VMs the coordinator has heard about since they went over the limit.
func (m *Maintainer) diskTold() ([]string, error) {
	raw, err := os.ReadFile(m.log + ".disk-told")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return strings.Fields(string(raw)), err
}

// saveDiskTold replaces the record whole (a temporary file renamed over it), so a failed write never leaves it cut short;
// when it can't be written it is removed, since a stale record would keep a VM's next alert from being sent.
func (m *Maintainer) saveDiskTold(told []string) {
	file := m.log + ".disk-told"
	err := os.WriteFile(file+".tmp", []byte(strings.Join(told, "\n")), 0o644)
	if err == nil {
		err = os.Rename(file+".tmp", file)
	}
	if err != nil { // with no record a VM may be told twice, never left untold
		slog.Error(fmt.Sprintf("maintenance: %v; dropping the record", err))
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Error(fmt.Sprintf("maintenance: %v", err))
		}
	}
}

// runDisks checks the disks at :05, :20, :35 and :50, away from the VM check at :10; one check an hour cleans from diskLimit.
func (m *Maintainer) runDisks(ctx context.Context) {
	var full time.Time
	for {
		now := time.Now()
		next := now.Truncate(15 * time.Minute).Add(5 * time.Minute)
		if !next.After(now) {
			next = next.Add(15 * time.Minute)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next.Sub(now)):
		}
		limit := diskQuickLimit
		if next.Sub(full) >= time.Hour { // a slow check that skips a slot never skips the hourly one
			limit, full = diskLimit, next
		}
		m.checkDisks(ctx, limit)
	}
}

// runDiskCommand is `frontdesk-service disk-clean [-act] [-limit N] [host...]`: one check now, printed. Without -act it is a
// dry run; -limit 0 lists what every host would free.
func (m *Maintainer) runDiskCommand(args []string, w, diagnostics io.Writer) error {
	fs := flag.NewFlagSet("disk-clean", flag.ContinueOnError)
	fs.SetOutput(diagnostics)
	act := fs.Bool("act", false, "delete; without it, only list")
	limit := fs.Int("limit", diskLimit, "act only on hosts over this percent")
	if err := fs.Parse(args); err != nil {
		return err
	}
	hosts := fs.Args()
	if len(hosts) == 0 {
		hosts = m.cfg.DiskVMs
	}
	var errs []error
	for _, h := range hosts {
		if !slices.Contains(m.cfg.DiskVMs, h) {
			errs = append(errs, fmt.Errorf("%s is not a permanent VM", h))
			continue
		}
		r, err := m.cleanDisk(context.Background(), h, *limit, *act)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", h, err))
			continue
		}
		if _, err := io.WriteString(w, r.text()); err != nil {
			return err
		}
		if *act && r.Before > *limit {
			if err := appendLog(m.real, r.summary()); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
