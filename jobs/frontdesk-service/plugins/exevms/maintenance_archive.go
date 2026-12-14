package exevms

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

// The archive copies loose and untracked files only below these sizes, and bundles and patches have no cap.
const (
	archiveFileCap  = 20 << 20
	archiveTotalCap = 200 << 20
)

// archiveExts are the loose files of the home directory worth keeping; an untracked file in a checkout is kept whatever its type.
var archiveExts = []string{".md", ".txt", ".sql", ".patch", ".py", ".sh", ".go", ".log", ".json", ".jsonl"}

// The exclusion list never lets a file through by its path relative to the home directory, whatever the file holds.
var (
	secretDirs     = []string{".ssh", ".aws", ".gnupg", ".kube", ".docker", ".azure", ".password-store", ".pki", "pip"}
	secretPrefixes = []string{".config/gh/", ".config/gcloud/", ".local/share/keyrings/", ".codex/auth.json", ".claude/.credentials.json"}
	secretNames    = []string{".netrc", ".npmrc", ".pypirc", ".pgpass", ".htpasswd", "auth.json", ".claude.json", "pip.conf", "rclone.conf", ".yarnrc",
		".yarnrc.yml", ".boto", ".s3cfg", ".terraformrc", ".dockercfg"}
	secretParts  = []string{"secret", "token", "credential", "creds", "password", "passwd", "key", "oauth"}
	secretStarts = []string{".env", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519"}
	secretEnds   = []string{".env", ".pem", ".p12", ".pfx", ".kdbx", ".jks", ".tfvars"}
)

// keyPatterns are the shapes of real keys and tokens, which alone count in unpushed commits, where words like token= are mostly code.
var keyPatterns = []string{
	`(AKIA|ASIA)[0-9A-Z]{16}`,
	`-----BEGIN [A-Z ]*PRIVATE KEY`,
	`gh[pousr]_[A-Za-z0-9]{20,}`,
	`github_pat_`,
	`(^|[^A-Za-z0-9])sk-[A-Za-z0-9_-]{20,}`, // not the end of a word like task- or disk-
	`xox[abprs]-`,
	`authorization:?[[:space:]]*"?(bearer|basic)[[:space:]]+[A-Za-z0-9._~+/=-]{16,}`,
	`eyJ[A-Za-z0-9_-]{10,}\.eyJ`,
	`AIza[0-9A-Za-z_-]{35}`,
}

// credentialPatterns are what grep looks for, case ignored, in every file and patch before it is copied: the key shapes and the words around a secret.
var credentialPatterns = append(slices.Clone(keyPatterns),
	`aws_(secret_access_key|session_token)`,
	`(api[_-]?key|secret|token|password|passwd|pwd)["']?[[:space:]]*[:=][[:space:]]*["']?[^[:space:]"']{8,}`,
	`"(access|refresh|id)_token"[[:space:]]*:`,
	`[a-z][a-z0-9+.-]*://[^/[:space:]:@]+:[^/[:space:]@]+@`,
	`(^|[[:space:]])pass[[:space:]]*=[[:space:]]*[^[:space:]]{8,}`,
)

// keyShapes are keyPatterns compiled for Go, case ignored as grep -i does.
var keyShapes = func() []*regexp.Regexp {
	var res []*regexp.Regexp
	for _, p := range keyPatterns {
		res = append(res, regexp.MustCompile("(?i)"+p))
	}
	return res
}()

// keyFreeName is a file name fit for a refusal: one that itself holds a key shape is replaced, so no key text leaves the VM in a message.
func keyFreeName(name string) string {
	if slices.ContainsFunc(keyShapes, func(re *regexp.Regexp) bool { return re.MatchString(name) }) {
		return "(a file whose name holds a key shape)"
	}
	return name
}

// commitSecretPath says whether a path in an unpushed commit is an unambiguous credential file; code whose name only holds a word like key or token is not one.
func commitSecretPath(rel string) bool {
	rel = strings.ToLower(rel)
	parts := strings.Split(rel, "/")
	for _, p := range parts[:len(parts)-1] {
		if p == ".ssh" || p == ".aws" || p == ".gnupg" {
			return true
		}
	}
	name := parts[len(parts)-1]
	ends := func(e string) bool { return strings.HasSuffix(name, e) }
	return strings.HasPrefix(name, ".env") || slices.ContainsFunc([]string{"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519"}, func(k string) bool { return strings.HasPrefix(name, k) }) ||
		slices.ContainsFunc([]string{".pem", ".p12", ".key"}, ends) ||
		slices.Contains([]string{".netrc", ".npmrc", ".pypirc", ".pgpass", ".git-credentials", "credentials.json", "auth.json", "kubeconfig"}, name)
}

// inHome is a checkout's file as a path below home, so the exclusion list also sees the folders the checkout sits in.
func inHome(home, dir, p string) string {
	return strings.TrimPrefix(dir+"/"+p, home+"/")
}

// secretPath says why a file, by its path relative to the home directory or its checkout, is never copied; empty means it may be.
func secretPath(rel string) string {
	rel = strings.ToLower(rel)
	parts := strings.Split(rel, "/")
	for _, p := range parts[:len(parts)-1] {
		if slices.Contains(secretDirs, p) {
			return "credential folder"
		}
	}
	for _, p := range secretPrefixes {
		if strings.Contains("/"+rel, "/"+p) { // anywhere, since a checkout below home has its own .config
			return "credential path"
		}
	}
	name := parts[len(parts)-1]
	has := func(list []string, match func(string, string) bool) bool {
		return slices.ContainsFunc(list, func(s string) bool { return match(name, s) })
	}
	if slices.Contains(secretNames, name) || has(secretParts, strings.Contains) || has(secretStarts, strings.HasPrefix) || has(secretEnds, strings.HasSuffix) {
		return "credential file name"
	}
	return ""
}

func grepCredentials() string { return grepAny("grep -aqiE", credentialPatterns) }

// grepAny is the grep command with each pattern as an -e argument.
func grepAny(grep string, patterns []string) string {
	var b strings.Builder
	b.WriteString(grep)
	for _, p := range patterns {
		b.WriteString(" -e " + shQuote(p))
	}
	return b.String()
}

// shWords is each item single-quoted for a shell, with a space before each.
func shWords(items []string) string {
	var b strings.Builder
	for _, it := range items {
		b.WriteString(" " + shQuote(it))
	}
	return b.String()
}

// archiveGit's g runs git -C <dir> with fsmonitor off and every configured filter replaced by cat, so no configured program runs and nothing is written.
const archiveGit = `unset $(git rev-parse --local-env-vars)
# GIT_ALLOW_PROTOCOL=none makes a partial clone fail on a missing object instead of fetching it, which would write on the VM
export GIT_OPTIONAL_LOCKS=0 GIT_TERMINAL_PROMPT=0 GIT_NO_REPLACE_OBJECTS=1 GIT_GRAFT_FILE=/dev/null GIT_ALLOW_PROTOCOL=none
g() {
  local f=() k v
  while read -r k v; do
    case $k in filter.*.clean | filter.*.smudge) f+=(-c "$k=cat") ;; filter.*.process) f+=(-c "$k=") ;; esac
  done < <(git -c advice.graftFileDeprecated=false -C "$2" config --get-regexp '^filter\.' 2>/dev/null)
  git -c core.fsmonitor=false -c advice.graftFileDeprecated=false "${f[@]}" "$@"
}
# tips prints ^<commit> for every commit a remote has, asked by URL over https or a local path only, since a remote-tracking ref may be stale and a remote setting could run a program
tips() {
  local r u s all=
  for r in $(g -C "$1" remote); do
    u=$(g -C "$1" remote get-url "$r") || return 1
    case $u in https://* | file://* | /*) ;; *) continue ;; esac # a URL git could read as a remote name is not asked; its commits count as on no remote
    s=$(GIT_ALLOW_PROTOCOL=https:file g -C "$1" -c protocol.allow=never -c protocol.https.allow=always -c protocol.file.allow=always -c credential.helper= ls-remote -- "$u") || return 1
    all+=$s$'\n'
  done
  [ -n "$all" ] || return 0
  # only tips the checkout has: asking git about any other object makes a partial clone fetch it, one at a time
  s=$(g -C "$1" rev-list --all --reflog) || return 1
  comm -12 <(cut -f1 <<<"$all" | sed '/^$/d' | sort -u) <(sort -u <<<"$s") | sed 's/^/^/'
  return 0
}
# work prints the checkout's own work beyond its branches: each worktree's HEAD, even one whose folder is gone, the stash, and every earlier state of those and of a branch
work() {
  local c r refs out
  c=$(g -C "$1" rev-parse --path-format=absolute --git-common-dir) || return 1
  refs=$(g -C "$1" for-each-ref --format='%(refname)' refs/heads refs/stash) || return 1
  out=$(for r in main-worktree/HEAD $(ls "$c/worktrees" 2>/dev/null | sed 's|.*|worktrees/&/HEAD|') $refs; do
    g -C "$1" rev-parse -q --verify "$r" 2>/dev/null # an unborn HEAD names no commit
    if g -C "$1" reflog exists "$r"; then g -C "$1" reflog show --format=%H "$r" -- || return 1; fi
  done) || return 1
  sort -u <<<"$out"
}
# names prints a checkout's remotes and branches, which an unreadable checkout gets too, so its open pull requests are looked up
names() {
  local r b out
  out=$(g -C "$1" remote) || return 1
  for r in $out; do printf 'REMOTE\t%s\0' "$(g -C "$1" remote get-url "$r")"; done
  out=$(g -C "$1" for-each-ref --format='%(refname:short)' refs/heads) || return 1
  [ -z "$out" ] || while IFS= read -r b; do printf 'BRANCH\t%s\0' "$b"; done <<<"$out"
}
# snap names a repository's commits on no remote, or a checkout's changed tracked paths, so a later step can tell they did not change
snap() { "$@" | sha256sum | cut -c1-64; }
`

// notPushed is the rev-list of the checkout $d's own commits on no remote once $t and $own hold its tips and work, read from stdin since a reflog can outgrow the argument limit, without what only a stale remote-tracking ref holds, whose diff a partial clone can't read.
const notPushed = `--branches $t --stdin <<<"$own"`

// withTips sets $t and $own for the checkout $d, failing the script when a remote can't be asked.
const withTips = `t=$(tips "$d") || exit 1
own=$(work "$d") || exit 1
`

// archiveListScript prints NUL-terminated records (HOME, PROC, BAD, DIRTY, CHANGED, REPO, PATH, REMOTE, BRANCH, STASH, UNTRACKED, LOOSE) and fails when the home directory can't be read whole.
// extRegex matches a path that ends in one of archiveExts, for grep -E.
func extRegex() string {
	var exts []string
	for _, e := range archiveExts {
		exts = append(exts, regexp.QuoteMeta(strings.TrimPrefix(e, ".")))
	}
	return `\.(` + strings.Join(exts, "|") + `)$`
}

func archiveListScript() string {
	var names []string
	for _, e := range archiveExts {
		names = append(names, "-name "+shQuote("*"+e))
	}
	return `set -uo pipefail
` + archiveGit + `cd ~
printf 'HOME\t%s\0' "$PWD"
ps -eo args= | tr '\t' ' ' | while IFS= read -r l; do printf 'PROC\t%s\0' "$l"; done
declare -A seen
checkout() {
  local d=$1 out common n s h t own log p l ln at k tok part wn w hits=
  if g -C "$d" rev-parse -q --verify HEAD >/dev/null; then
    out=$(g -C "$d" diff HEAD --name-only -z --no-ext-diff | tr '\0' '\n') || return 1
    if [ -n "$out" ]; then
      h=$(snap g -C "$d" diff HEAD --name-only -z --no-ext-diff) || return 1
      printf 'DIRTY\t%s\t%s\0' "$h" "$d"
      g -C "$d" diff HEAD --name-only -z --no-ext-diff | while IFS= read -r -d '' f; do printf 'CHANGED\t%s\0' "$f"; done || return 1
    fi
  fi
  # a checkout's top-level .rv is a Codex review's scratch (skill exe-dev, review template): a copy of the base and build caches, never work
  g -C "$d" ls-files -z -o --exclude-standard -- ':(exclude).rv' | while IFS= read -r -d '' f; do
    if [ -f "$d/$f" ] && [ ! -L "$d/$f" ]; then printf 'UNTRACKED\t%s\t%s\0' "$(stat -c %s -- "$d/$f")" "$d/$f"; fi
  done || return 1
  # ignored files are read like the loose notes of home, which tracked files of a checkout never are: the same kinds, at most four folders
  # below home, caches left out; one that matters but does not fit makes the archive refuse rather than vanish
  g -C "$d" ls-files -z -o -i --exclude-standard -- ':(exclude).rv' | { grep -z -E '` + extRegex() + `' || true; } |
    { grep -z -v -E '(^|/)(node_modules|\.cache)/' || true; } | while IFS= read -r -d '' f; do
    r=${d#"$PWD"/}/$f
    [ "$(tr -cd / <<<"$r" | wc -c)" -le 3 ] || continue
    if [ -f "$d/$f" ] && [ ! -L "$d/$f" ]; then printf 'UNTRACKED\t%s\t%s\0' "$(stat -c %s -- "$d/$f")" "$d/$f"; fi
  done || return 1
  printf 'CHECKOUT\t%s\0' "$d"
  common=$(g -C "$d" rev-parse --path-format=absolute --git-common-dir) || return 1
  [ -z "${seen[$common]:-}" ] || return 0
  seen[$common]=1
  t=$(tips "$d") || return 1
  own=$(work "$d") || return 1
  n=$(g -C "$d" rev-list --count ` + notPushed + `) || return 1
  s=clean
  if [ "$n" != 0 ]; then
    # the commits' text stays in this shell, never printed: only where a key shape is (commit, file, pattern) leaves the VM; messages and diffs
    # are read apart, and a diff line counts only as an added line inside a hunk, so no message or content can pose as a commit or a file name
    tok=archive-$RANDOM$RANDOM$RANDOM
    for part in msg diff; do
      if [ "$part" = msg ]; then
        log=$(g -C "$d" log --format="$tok %H%n%B" ` + notPushed + `) || return 1
      else
        log=$(g -C "$d" log -p --text --no-ext-diff --no-textconv --diff-merges=first-parent --format="$tok %H" ` + notPushed + `) || return 1
      fi
      out=$(` + grepAny("grep -aniE", keyPatterns) + ` <<<"$log" || true)
      [ -n "$out" ] || continue
      # a line origin/main already has, whole, is no new secret; a partial clone lacks main's text, so there every match counts
      p=$(g -C "$d" config --get-regexp '^(remote\..*\.promisor|extensions\.partialclone)$' | wc -l)
      # where each matching line is, for all of them in one pass over the log: added or message line, commit, file
      declare -A where=()
      while IFS=$'\t' read -r wn w; do where[$wn]=$w; done < <(awk -v want="$(cut -d: -f1 <<<"$out" | tr '\n' ' ')" -v tok="$tok " -v part="$part" '
        BEGIN { split(want, ws, " "); for (i in ws) wanted[ws[i]] = 1 }
        {
          if (index($0, tok) == 1) { c = substr($0, length(tok) + 1, 12); f = (part == "msg" ? "(commit message)" : ""); h = 0 }
          else if (part == "diff" && index($0, "diff --git ") == 1) { f = ""; h = 0 }
          else if (part == "diff" && h == 0 && index($0, "+++ b/") == 1) { f = substr($0, 7) }
          else if (part == "diff" && index($0, "@@") == 1) { h = 1 }
          if (NR in wanted) print NR "\t" (part == "msg" ? (index($0, tok) != 1) : (h == 1 && substr($0, 1, 1) == "+")) "\t" c "\t" f
        }' <<<"$log")
      while IFS= read -r l; do
        ln=${l%%:*}
        l=${l#*:}
        at=${where[$ln]:-0}
        [ "${at%%$'\t'*}" = 1 ] || continue
        at=${at#*$'\t'}
        [ "$part" = msg ] || l=${l#+}
        # AWS's documented example key alone is no match, but the line is compared with main as it is
        ` + grepAny("grep -qaiE", keyPatterns) + ` <<<"${l//AKIAIOSFODNN7EXAMPLE/}" || continue
        if [ "$p" = 0 ] && g -C "$d" grep -h -F -e "$l" origin/main -- 2>/dev/null | grep -qxF -e "$l"; then continue; fi # the whole line, not part of one
        for k in` + shWords(keyPatterns) + `; do
          if grep -qaiE -e "$k" <<<"${l//AKIAIOSFODNN7EXAMPLE/}"; then break; fi
        done
        hits+="${at%%$'\t'*}"$'\t'"$k"$'\t'"${at#*$'\t'}"$'\n'
        [ "$(grep -c . <<<"$hits")" -lt 20 ] || break # one refuses already, and the refusal names at most 20
      done <<<"$out"
    done
    [ -z "$hits" ] || s="$(grep -c . <<<"$hits") lines match a key shape"
  fi
  h=$(snap g -C "$d" rev-list ` + notPushed + `) || return 1
  printf 'REPO\t%s\t%s\t%s\t%s\0' "$n" "$s" "$h" "$d"
  [ -z "$hits" ] || while IFS= read -r l; do [ -z "$l" ] || printf 'KEYHIT\t%s\0' "$l"; done <<<"$hits"
  if [ "$n" != 0 ]; then
    g -C "$d" log -z --no-ext-diff --diff-merges=first-parent --name-only --format= ` + notPushed + ` | while IFS= read -r -d '' f; do
      f=${f#$'\n'}
      m=0
      if [ -n "$f" ] && [ -n "$(g -C "$d" ls-tree origin/main -- "$f" 2>/dev/null)" ]; then m=1; fi # ls-tree reads trees only, never a missing blob
      [ -z "$f" ] || printf 'PATH\t%s\t%s\0' "$m" "$f"
    done || return 1
  fi
  names "$d" || return 1
  out=$(g -C "$d" stash list --format='%H %gs') || return 1
  [ -z "$out" ] || while IFS= read -r s; do printf 'STASH\t%s\0' "$s"; done <<<"$out"
}
{
  find "$PWD" -path "$PWD/.cache/uv" -prune -o -name .git -prune -print0
  # checkouts behind a symlinked folder, which find does not follow, keep the link's path so the exclusion list sees where they sit
  find "$PWD" -path "$PWD/.cache/uv" -prune -o -type l -print0 | while IFS= read -r -d '' l; do
    if [ -d "$l" ]; then find "$l/" -maxdepth 4 -name .git -prune -print0 2>/dev/null; fi
  done
} | while IFS= read -r -d '' g; do
  d=${g%/.git}
  # Codex's plugin cache, exactly these checkouts, is vetted by the hourly check itself; a checkout nested inside it is read like any other
  case $d in "$PWD/.codex/.tmp/plugins" | "$PWD/.codex/.tmp/plugins-clone-"*) [[ ${d#"$PWD/.codex/.tmp/"} == */* ]] || continue ;; esac
  [ -z "${seen[dir:$d]:-}" ] || continue
  seen[dir:$d]=1
  checkout "$d" || { printf 'BAD\t%s\0' "$d"; names "$d" || true; }
done || exit 1
{
  find "$PWD" -maxdepth 4 \( -path "$PWD/.cache" -o -path "$PWD/.codex/.tmp/plugins" -o -path "$PWD/.codex/.tmp/plugins-clone-*" -o -name node_modules -o -name .git \) -prune -o -type f \( ` + strings.Join(names, " -o ") + ` \) -print0
  [ ! -d .codex/sessions ] || find "$PWD/.codex/sessions" -type f -name '*.jsonl' -print0
} 2>/dev/null | while IFS= read -r -d '' f; do printf 'LOOSE\t%s\t%s\0' "$(stat -c %s -- "$f")" "$f"; done
`
}

// archiveRepo is one repository of the VM, read once whichever of its worktrees came first.
type archiveRepo struct {
	Dir                      string
	Commits                  int      // on no remote
	Credentials              bool     // a key shape new to origin/main in the diffs or messages of those commits
	Match                    string   // how many lines match a key shape
	KeyHits                  []string // where each is: commit, pattern and file, tab separated, never the text
	Snap                     string   // what snap printed for those commits
	Paths, Remotes, Branches []string
	stashes                  []string
}

// archiveCheckout is a checkout with tracked changes, the paths they touch and what snap printed for that list.
type archiveCheckout struct {
	Dir, Snap string
	Paths     []string
}

// vmArchive is what one archive run saved and left out, and the live workers of related tasks a person should ask first.
type vmArchive struct {
	Dir            string
	Saved, LeftOut []string
	Related        []string
	files          []string // the chosen files, relative to the home directory
	repos          []archiveRepo
	dirty          []archiveCheckout
	checkouts      []string // every checkout and worktree, whose tracked files are on GitHub or in a bundle
	lost           []string // what is left out for a reason other than credentials: any of it refuses, since the VM's deletion would lose it
}

func (a vmArchive) relatedLine() string {
	if len(a.Related) == 0 {
		return "related live workers: none"
	}
	if len(a.Related) > 10 {
		return fmt.Sprintf("related live workers: %s and %d more", strings.Join(a.Related[:10], ", "), len(a.Related)-10)
	}
	return "related live workers: " + strings.Join(a.Related, ", ")
}

func (a vmArchive) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "archived to %s\n%s\n", a.Dir, a.relatedLine())
	for _, s := range a.Saved {
		b.WriteString("saved " + s + "\n")
	}
	for _, s := range a.LeftOut {
		b.WriteString("not archived " + s + "\n")
	}
	return b.String()
}

// parseArchiveList reads archiveListScript's records into what to copy; a file whose name, path or size fails is left out here.
func parseArchiveList(out []byte) (a vmArchive, home string, procs, bad []string, err error) {
	var loose, untracked [][]string
	repo := func() *archiveRepo { return &a.repos[len(a.repos)-1] }
	for _, rec := range strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		tag, rest, _ := strings.Cut(rec, "\t")
		if slices.Contains([]string{"PATH", "REMOTE", "BRANCH", "STASH", "KEYHIT"}, tag) && len(a.repos) == 0 {
			return vmArchive{}, "", nil, nil, fmt.Errorf("record %q before its repository", rec)
		}
		switch tag {
		case "HOME":
			home = rest
		case "PROC":
			if w := workerIn(rest); w != "" {
				procs = append(procs, w)
			}
		case "BAD":
			bad = append(bad, rest)
			a.repos = append(a.repos, archiveRepo{Dir: rest}) // its REMOTE and BRANCH records follow, for the open pull request check
		case "CHECKOUT":
			a.checkouts = append(a.checkouts, rest)
		case "DIRTY":
			h, d, _ := strings.Cut(rest, "\t")
			a.dirty = append(a.dirty, archiveCheckout{Dir: d, Snap: h})
		case "CHANGED":
			if len(a.dirty) == 0 {
				return vmArchive{}, "", nil, nil, fmt.Errorf("record %q before its checkout", rec)
			}
			a.dirty[len(a.dirty)-1].Paths = append(a.dirty[len(a.dirty)-1].Paths, rest)
		case "REPO":
			f := strings.SplitN(rest, "\t", 4)
			if len(f) != 4 {
				return vmArchive{}, "", nil, nil, fmt.Errorf("unreadable record %q", rec)
			}
			n, err := strconv.Atoi(f[0])
			if err != nil {
				return vmArchive{}, "", nil, nil, fmt.Errorf("unreadable record %q", rec)
			}
			a.repos = append(a.repos, archiveRepo{Dir: f[3], Commits: n, Credentials: f[1] != "clean", Match: f[1], Snap: f[2]})
		case "PATH":
			repo().Paths = append(repo().Paths, rest)
		case "KEYHIT":
			repo().KeyHits = append(repo().KeyHits, rest)
		case "REMOTE":
			repo().Remotes = append(repo().Remotes, rest)
		case "BRANCH":
			repo().Branches = append(repo().Branches, rest)
		case "STASH":
			repo().stashes = append(repo().stashes, rest)
		case "UNTRACKED", "LOOSE":
			f := strings.SplitN(rest, "\t", 2)
			if len(f) != 2 {
				return vmArchive{}, "", nil, nil, fmt.Errorf("unreadable record %q", rec)
			}
			if tag == "UNTRACKED" {
				untracked = append(untracked, f)
			} else {
				loose = append(loose, f)
			}
		default:
			return vmArchive{}, "", nil, nil, fmt.Errorf("unreadable record %q", rec)
		}
	}
	if home == "" {
		return vmArchive{}, "", nil, nil, errors.New("the list did not report the VM's home")
	}
	var total int64
	keep := func(f []string, loose bool) {
		size, _ := strconv.ParseInt(f[0], 10, 64)
		if loose && slices.ContainsFunc(a.checkouts, func(d string) bool { return strings.HasPrefix(f[1], d+"/") }) {
			return // tracked files are on GitHub, and untracked ones came with their checkout
		}
		rel := strings.TrimPrefix(f[1], home+"/")
		why := secretPath(rel)
		switch {
		case !strings.HasPrefix(f[1], home+"/") || !filepath.IsLocal(rel):
			why = "outside the home directory"
		case why != "":
		case size > archiveFileCap:
			why = "over 20 MB"
		case total+size > archiveTotalCap:
			why = "over the archive's total cap"
		}
		if why != "" {
			a.LeftOut = append(a.LeftOut, "~/"+rel+": "+why)
			if secretPath(rel) == "" {
				a.lost = append(a.lost, "~/"+rel+": "+why)
			}
			return
		}
		total += size
		a.files = append(a.files, rel)
	}
	for _, f := range loose { // notes first, so a checkout full of untracked files can't crowd them out of the total cap
		keep(f, true)
	}
	for _, f := range untracked {
		keep(f, false)
	}
	return a, home, procs, bad, nil
}

// gitHubURL matches a remote on GitHub directly.
var gitHubURL = regexp.MustCompile(`(?i)^(https://|ssh://git@|git@)github\.com[:/]`)

func (c Config) gitHubProxyURL() *regexp.Regexp {
	if c.GitHubProxyHost == "" {
		return nil
	}
	return regexp.MustCompile(`(?i)^(https://|ssh://git@|git@)` + regexp.QuoteMeta(c.GitHubProxyHost) + `[:/]`)
}

// remoteRepo is the owner/name a remote URL points at, in lower case.
func remoteRepo(url string) string {
	url = strings.TrimSuffix(strings.ToLower(url), ".git")
	parts := strings.FieldsFunc(url, func(r rune) bool { return r == '/' || r == ':' })
	if len(parts) < 2 {
		return url
	}
	return parts[len(parts)-2] + "/" + parts[len(parts)-1]
}

// ghGet reads a GitHub API path through the exe.dev integration, and through the plain gh CLI when that fails, as for a repository the integration lacks.
func ghGet(get func(context.Context, string, any) error) func(context.Context, string, any) error {
	return func(ctx context.Context, path string, out any) error {
		err := get(ctx, path, out)
		if err == nil {
			return nil
		}
		cmd := exec.CommandContext(ctx, "gh", "api", strings.TrimPrefix(path, "/")) //nolint:gosec // The path is a GitHub API path built from a remote's owner/repo, run without a shell.
		cmd.Env = slices.DeleteFunc(os.Environ(), func(e string) bool { return strings.HasPrefix(e, "GH_HOST=") })
		raw, plainErr := cmd.Output()
		if plainErr != nil {
			return fmt.Errorf("%w; plain gh: %w", err, plainErr)
		}
		return json.Unmarshal(raw, out)
	}
}

// onMain says whether the default branch of any of the repositories has the path on GitHub now, reading each repository's tree once.
func (m *Maintainer) onMain(ctx context.Context, slugs []string, path string, trees map[string]map[string]bool) (bool, error) {
	for _, slug := range slugs {
		if _, ok := trees[slug]; !ok {
			t, err := m.mainTree(ctx, slug)
			if err != nil {
				return false, err
			}
			trees[slug] = t
		}
		if trees[slug][path] {
			return true, nil
		}
	}
	return false, nil
}

// mainFiles lists every path on a repository's default branch on GitHub; a tree GitHub cuts short is an error, since a missing path would count as new.
func mainFiles(get func(context.Context, string, any) error) func(context.Context, string) (map[string]bool, error) {
	return func(ctx context.Context, repo string) (map[string]bool, error) {
		var r struct {
			DefaultBranch string `json:"default_branch"`
		}
		if err := get(ctx, "/repos/"+repo, &r); err != nil {
			return nil, err
		}
		var tree struct {
			Truncated bool `json:"truncated"`
			Tree      []struct {
				Path string `json:"path"`
			} `json:"tree"`
		}
		if err := get(ctx, "/repos/"+repo+"/git/trees/"+url.PathEscape(r.DefaultBranch)+"?recursive=1", &tree); err != nil {
			return nil, err
		}
		if tree.Truncated {
			return nil, fmt.Errorf("GitHub cut the tree of %s short", repo)
		}
		paths := make(map[string]bool, len(tree.Tree))
		for _, e := range tree.Tree {
			paths[e.Path] = true
		}
		return paths, nil
	}
}

// openPRHeads lists the heads (owner/repo:branch, lower case) of every open pull request into the repository and into its fork parent, all pages.
func openPRHeads(get func(context.Context, string, any) error) func(context.Context, string) ([]string, error) {
	return func(ctx context.Context, repo string) ([]string, error) {
		var r struct {
			Parent *struct {
				FullName string `json:"full_name"`
			} `json:"parent"`
		}
		if err := get(ctx, "/repos/"+repo, &r); err != nil {
			return nil, err
		}
		bases := []string{repo}
		if r.Parent != nil {
			bases = append(bases, r.Parent.FullName)
		}
		var heads []string
		for _, base := range bases {
			for page := 1; ; page++ {
				var prs []struct {
					Head struct {
						Ref  string `json:"ref"`
						Repo *struct {
							FullName string `json:"full_name"`
						} `json:"repo"`
					} `json:"head"`
				}
				if err := get(ctx, fmt.Sprintf("/repos/%s/pulls?state=open&per_page=100&page=%d", base, page), &prs); err != nil {
					return nil, err
				}
				for _, p := range prs {
					if p.Head.Repo != nil {
						heads = append(heads, strings.ToLower(p.Head.Repo.FullName+":"+p.Head.Ref))
					}
				}
				if len(prs) < 100 {
					break
				}
			}
		}
		return heads, nil
	}
}

// archiveVM copies a task VM's work before its deletion without changing the VM, and refuses on a worker, an unreadable checkout, an open pull request, or a live session or declared wait in the task's family (name, name-2).
func (m *Maintainer) archiveVM(ctx context.Context, vm, task string) (vmArchive, error) {
	if m.cfg.IsPermanent(vm) {
		return vmArchive{}, errors.New("a permanent VM is never archived or deleted")
	}
	out, err := m.vmScript(ctx, vm, archiveListScript())
	if err != nil {
		return vmArchive{}, fmt.Errorf("listing: %w", err)
	}
	a, home, procs, bad, err := parseArchiveList(out)
	if err != nil {
		return vmArchive{}, err
	}
	refuse, err := m.archiveRefusals(ctx, &a, task)
	if err != nil {
		return vmArchive{}, err
	}
	if len(procs) > 0 {
		refuse = append(refuse, "running: "+procs[0])
	}
	for _, d := range bad {
		refuse = append(refuse, "unreadable repo "+d)
	}
	heads := map[string][]string{}
	trees := map[string]map[string]bool{}
	proxy := m.cfg.gitHubProxyURL()
	for _, r := range a.repos {
		if r.Credentials {
			var where []string
			for _, h := range r.KeyHits {
				if f := strings.SplitN(h, "\t", 3); len(f) == 3 && len(where) < 20 {
					where = append(where, fmt.Sprintf("%s in %s (%s)", keyFreeName(f[2]), f[0], f[1]))
				}
			}
			refuse = append(refuse, fmt.Sprintf("commits on no remote in %s hold credentials: %s: %s", r.Dir, r.Match, strings.Join(where, ", ")))
		}
		var slugs []string
		for _, url := range r.Remotes {
			if gitHubURL.MatchString(url) || proxy != nil && proxy.MatchString(url) {
				slugs = append(slugs, remoteRepo(url))
			}
		}
		var secret []string
		for _, p := range r.Paths {
			inMain, path, _ := strings.Cut(p, "\t")
			if !commitSecretPath(inHome(home, r.Dir, path)) || inMain == "1" { // a path origin/main already has is code, not a secret file
				continue
			}
			onGitHub, err := m.onMain(ctx, slugs, path, trees)
			if err != nil {
				return vmArchive{}, fmt.Errorf("main's files on GitHub: %w; %s", err, a.relatedLine())
			}
			if !onGitHub { // the VM's origin/main may predate the merge that brought the path to main
				secret = append(secret, keyFreeName(path)+" (credential file)")
			}
		}
		if len(secret) > 0 {
			refuse = append(refuse, fmt.Sprintf("commits on no remote in %s touch %s and %d more", r.Dir, secret[0], len(secret)-1))
		}
		for _, slug := range slugs { // a remote that is no GitHub repository has no pull requests to look up; its commits are bundled
			if _, ok := heads[slug]; !ok {
				if heads[slug], err = m.openHeads(ctx, slug); err != nil {
					return vmArchive{}, fmt.Errorf("open pull requests of %s: %w; %s", slug, err, a.relatedLine())
				}
			}
			for _, b := range r.Branches {
				for _, h := range heads[slug] {
					from, _, _ := strings.Cut(h, ":")
					if (b == "main" || b == "master") && !slices.Contains(slugs, from) {
						continue // a stranger's fork pull request from its own main is no work of this checkout
					}
					if strings.HasSuffix(h, ":"+strings.ToLower(b)) { // any owner: the branch may have gone to a fork that is no remote here
						refuse = append(refuse, "open pull request from "+h+" for branch "+b+" in "+r.Dir)
					}
				}
			}
		}
	}
	if len(a.lost) > 0 {
		refuse = append(refuse, lostLine(a.lost))
	}
	if len(refuse) > 0 {
		return vmArchive{}, fmt.Errorf("refused: %s; %s", strings.Join(refuse, "; "), a.relatedLine())
	}

	// bundles and patches are read before anything is written, so a refusal they raise copies nothing
	changed := func(err error) bool {
		var exit *exec.ExitError
		return errors.As(err, &exit) && exit.ExitCode() == 4
	}
	bundles := map[int][]byte{}
	for i, r := range a.repos {
		if r.Commits == 0 {
			continue
		}
		same := sameCommits(r)
		b, err := m.vmScript(ctx, vm, archiveGit+"cd ~\n"+same+bundleScript+same)
		if changed(err) {
			return vmArchive{}, fmt.Errorf("refused: commits in %s changed during the archive; %s", r.Dir, a.relatedLine())
		}
		if err != nil {
			return vmArchive{}, fmt.Errorf("bundle of %s: %w", r.Dir, err)
		}
		if !strings.HasPrefix(string(b), "# v2 git bundle") && !strings.HasPrefix(string(b), "# v3 git bundle") {
			return vmArchive{}, fmt.Errorf("bundle of %s is not a git bundle", r.Dir)
		}
		bundles[i] = b
	}
	patches := map[int][]byte{}
	for i, c := range a.dirty {
		if p := slices.IndexFunc(c.Paths, func(p string) bool { return secretPath(inHome(home, c.Dir, p)) != "" }); p >= 0 {
			a.LeftOut = append(a.LeftOut, "patch of "+c.Dir+": changes "+c.Paths[p]+" ("+secretPath(inHome(home, c.Dir, c.Paths[p]))+")")
			continue
		}
		d := shQuote(c.Dir)
		same := `[ "$(snap g -C ` + d + ` diff HEAD --name-only -z --no-ext-diff)" = ` + shQuote(c.Snap) + ` ] || exit 4`
		// the patch is scanned and sent as the same bytes, and a binary hunk, which grep can't read, leaves it out
		p, err := m.vmScript(ctx, vm, archiveGit+same+"\np=$(g -C "+d+" diff HEAD --binary --no-ext-diff --no-textconv) || exit 1\n"+
			"if "+grepCredentials()+" <<<\"$p\"; then exit 3; fi\ncase $p in *'GIT binary patch'*) exit 5 ;; esac\n"+same+"\nprintf '%s\\n' \"$p\"")
		var exit *exec.ExitError
		switch {
		case errors.As(err, &exit) && exit.ExitCode() == 3:
			a.LeftOut = append(a.LeftOut, "patch of "+c.Dir+": holds credentials")
		case errors.As(err, &exit) && exit.ExitCode() == 5:
			a.LeftOut = append(a.LeftOut, "patch of "+c.Dir+": changes binary files")
			a.lost = append(a.lost, "patch of "+c.Dir+": changes binary files")
		case changed(err):
			a.LeftOut = append(a.LeftOut, "patch of "+c.Dir+": changed during the archive")
			a.lost = append(a.lost, "patch of "+c.Dir+": changed during the archive")
		case err != nil:
			return vmArchive{}, fmt.Errorf("patch of %s: %w", c.Dir, err)
		default:
			patches[i] = p
		}
	}

	if len(a.lost) > 0 { // a patch that can't be taken
		return vmArchive{}, fmt.Errorf("refused: %s; %s", lostLine(a.lost), a.relatedLine())
	}
	var all strings.Builder
	for _, r := range a.repos {
		all.WriteString(sameCommits(r))
	}
	if _, err := m.vmScript(ctx, vm, archiveGit+all.String()); changed(err) {
		return vmArchive{}, fmt.Errorf("refused: commits changed during the archive; %s", a.relatedLine())
	} else if err != nil {
		return vmArchive{}, fmt.Errorf("checking the commits again: %w", err)
	}

	a.Dir = filepath.Join(m.archives, vm, time.Now().In(ist).Format("2006-01-02-150405"))
	if err := os.MkdirAll(a.Dir, 0o700); err != nil {
		return vmArchive{}, err
	}
	save := func(name string, data []byte) error {
		p := filepath.Join(a.Dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		return os.WriteFile(p, data, 0o600)
	}
	for i, r := range a.repos {
		if bundles[i] == nil {
			continue
		}
		name := fmt.Sprintf("repo-%d.bundle", i+1)
		if err := save(name, bundles[i]); err != nil {
			return a, err
		}
		a.Saved = append(a.Saved, "bundle "+r.Dir+" as "+name)
		for _, s := range r.stashes {
			a.Saved = append(a.Saved, "stash "+s+" in "+r.Dir+" (inside "+name+")")
		}
	}
	for i, c := range a.dirty {
		if patches[i] == nil {
			continue
		}
		name := fmt.Sprintf("checkout-%d.patch", i+1)
		if err := save(name, patches[i]); err != nil {
			return a, err
		}
		a.Saved = append(a.Saved, "patch "+c.Dir+" as "+name)
	}
	if err := m.copyFiles(ctx, vm, &a, save); err != nil {
		return a, err
	}
	if len(a.lost) > 0 && !m.held() { // a file that changed or grew since the list: the archive is incomplete, so it is no archive
		// removed through the opened archive folder, as the clean-up does, so a link put in its place leads nowhere else
		root, err := os.OpenRoot(m.archives)
		if err != nil {
			return vmArchive{}, err
		}
		rel, err := filepath.Rel(m.archives, a.Dir)
		if err == nil {
			err = root.RemoveAll(rel)
		}
		_ = root.Close()
		if err != nil {
			return vmArchive{}, err
		}
	}
	if len(a.lost) > 0 {
		return vmArchive{}, fmt.Errorf("refused: %s; %s", lostLine(a.lost), a.relatedLine())
	}
	return a, save("manifest.txt", []byte(a.text()))
}

// lostLine says what an archive would leave out for a reason other than credentials, which refuses: passing must mean all the VM's work is in it.
func lostLine(lost []string) string {
	if len(lost) > 5 {
		return fmt.Sprintf("the archive would leave out %d files or patches, among them %s", len(lost), strings.Join(lost[:5], ", "))
	}
	return "the archive would leave out " + strings.Join(lost, ", ")
}

// archiveScriptLimit is how many seconds an archive script may run on the VM, below the five minutes ssh waits for it.
var archiveScriptLimit = 280

// vmScript runs an archive script in a session of its own on the VM and kills its whole process group after archiveScriptLimit, so no shell or
// git it started outlives the run, as the old ones did when ssh gave up.
func (m *Maintainer) vmScript(ctx context.Context, vm, script string) ([]byte, error) {
	session := strconv.FormatUint(rand.Uint64(), 36) // a value the VM can't have set, so the wrapper always runs
	// the timer is a session of its own that kills this script's whole group, and the script kills the timer, by its pid in case it has not
	// made its session yet and by its group for its sleep, when it ends; timeout alone
	// was not enough, since on some systems its final SIGKILL reaches only its child and a child holding stdout keeps ssh waiting
	return m.sh(ctx, vm, `[ "${ARCHIVE_SESSION:-}" = `+session+` ] || ARCHIVE_SESSION=`+session+` exec setsid -w bash -s
setsid bash -c 'sleep `+strconv.Itoa(archiveScriptLimit)+`; kill -KILL -- -'"$$" </dev/null >/dev/null 2>&1 &
trap 'kill -KILL -- '"$! -$!"' 2>/dev/null' EXIT
`+script)
}

// bundleScript bundles the checkout $d's commits on no remote from a scratch repository that borrows its objects and names each commit of its work, since git bundles only what refs name.
const bundleScript = `heads=$(g -C "$d" for-each-ref --format='create %(refname) %(objectname)' refs/heads) || exit 1
s=$(mktemp -d) || exit 1
git init -q --bare --object-format="$(g -C "$d" rev-parse --show-object-format)" "$s" && echo "$(g -C "$d" rev-parse --path-format=absolute --git-common-dir)/objects" >"$s/objects/info/alternates" &&
  { [ -z "$heads" ] || printf '%s\n' "$heads"; for c in $own; do echo "create refs/archive/$c $c"; done; } |
  git -C "$s" -c core.hooksPath=/dev/null update-ref --stdin &&
  git -C "$s" bundle create - --branches --glob='refs/archive/*' $t
rc=$?
rm -rf "$s"
[ "$rc" = 0 ] || exit 1
`

// sameCommits is a script step that exits 4 unless the repository's commits on no remote are still the ones the list read.
func sameCommits(r archiveRepo) string {
	return "d=" + shQuote(r.Dir) + "\n" + withTips + `[ "$(snap g -C "$d" rev-list ` + notPushed + `)" = ` + shQuote(r.Snap) + ` ] || exit 4
`
}

// copyFiles reads each chosen file once on the VM and checks those same bytes for size and credentials, so a file changed after the list never goes out with them.
func (m *Maintainer) copyFiles(ctx context.Context, vm string, a *vmArchive, save func(string, []byte) error) error {
	if len(a.files) == 0 {
		return nil
	}
	var list strings.Builder
	for _, f := range a.files {
		list.WriteString(" " + shQuote(f))
	}
	var pats strings.Builder
	for _, p := range credentialPatterns {
		pats.WriteString(" " + shQuote(p))
	}
	out, err := m.vmScript(ctx, vm, `set -u
cd ~
h=$(pwd -P)
# matched names the first pattern a left-out file matches and how many of its lines do, never the text, so a fixture can be told from a leak
matched() {
  local p c
  for p in`+pats.String()+`; do
    c=$(base64 -d <<<"$1" | grep -caiE -e "$p")
    if [ "$c" -gt 0 ]; then printf 'holds credentials: %s lines match %s' "$c" "$p"; return; fi
  done
  printf 'holds credentials'
}
for f in`+list.String()+`; do
  if [ ! -f "$f" ] || [ "$(realpath -e -- "$f" 2>/dev/null)" != "$h/$f" ] || ! b=$(base64 -w0 -- "$f"); then printf 'L\tunreadable\t%s\0' "$f"; continue; fi
  if [ $(( ${#b} / 4 * 3 )) -gt `+strconv.Itoa(archiveFileCap+3)+` ]; then printf 'L\tover 20 MB\t%s\0' "$f"; continue; fi
  rc=0; base64 -d <<<"$b" | `+grepCredentials()+` || rc=$?
  case $rc in 1) printf 'F\t%s\t%s\0' "$b" "$f" ;; 0) printf 'L\t%s\t%s\0' "$(matched "$b")" "$f" ;; *) printf 'L\tunreadable\t%s\0' "$f" ;; esac
done`)
	if err != nil {
		return fmt.Errorf("files: %w", err)
	}
	n, total := 0, 0
	for _, rec := range strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		f := strings.SplitN(rec, "\t", 3)
		if len(f) != 3 || !slices.Contains(a.files, f[2]) {
			return fmt.Errorf("files: unreadable record %.100q", rec)
		}
		if f[0] == "L" {
			a.LeftOut = append(a.LeftOut, "~/"+f[2]+": "+f[1])
			if !strings.HasPrefix(f[1], "holds credentials") {
				a.lost = append(a.lost, "~/"+f[2]+": "+f[1])
			}
			continue
		}
		data, err := base64.StdEncoding.DecodeString(f[1])
		if err == nil && len(data) > archiveFileCap {
			err = errors.New("over 20 MB")
		}
		if err != nil {
			return fmt.Errorf("files: %s: %w", f[2], err)
		}
		if total += len(data); total > archiveTotalCap {
			a.LeftOut = append(a.LeftOut, "~/"+f[2]+": over the archive's total cap")
			a.lost = append(a.lost, "~/"+f[2]+": over the archive's total cap")
			continue
		}
		if err := save(filepath.Join("files", f[2]), data); err != nil {
			return err
		}
		n++
	}
	a.Saved = append(a.Saved, fmt.Sprintf("files/ (%d files)", n))
	return nil
}

// archiveRefusals fills in the live workers of the task's family and area, and returns what in the family refuses the archive.
func (m *Maintainer) archiveRefusals(ctx context.Context, a *vmArchive, task string) ([]string, error) {
	if task == "" {
		return nil, nil
	}
	agents, err := m.checkedAgents(ctx)
	if err != nil {
		return nil, err
	}
	snap, err := m.host.ListTasks(ctx)
	if err != nil {
		return nil, err
	}
	// a follow-up is name-2 of a task called name, so issue-m-794 is its own family, not one with every issue-m-* task
	family := func(id string) string {
		base := followUpSuffix.ReplaceAllString(id, "")
		if base != id && slices.ContainsFunc(snap, func(t Task) bool { return t.ID == base }) {
			return base
		}
		return id
	}
	area := ""
	for _, t := range snap {
		if t.ID == task {
			area = t.Area
		}
	}
	var refuse []string
	for _, t := range snap {
		kin := family(t.ID) == family(task)
		if !kin && (area == "" || t.Area != area) {
			continue
		}
		for _, ag := range agents {
			if ag.Name != "" && (ag.Name == t.ID || ag.Name == t.Session) && agentLive(ag) {
				if !slices.ContainsFunc(a.Related, func(r string) bool { return strings.HasPrefix(r, ag.Name+" (") }) {
					a.Related = append(a.Related, ag.Name+" ("+t.ID+")")
				}
				if kin {
					refuse = append(refuse, "live session "+ag.Name+" of "+t.ID)
				}
			}
		}
		if !kin {
			continue
		}
		f, err := m.host.TaskHistory(ctx, t.ID, time.Now())
		if err != nil {
			return nil, err
		}
		if !f.Found {
			return nil, errors.New(taskNotFound)
		}
		for _, h := range f.Holds {
			if h.Kind == factory.HoldDeclaredWait {
				refuse = append(refuse, holdText(h)+" on "+t.ID)
			}
		}
	}
	return refuse, nil
}

// runArchiveCommand handles vm-archive for the coordinator before it deletes a VM by hand.
func (m *Maintainer) runArchiveCommand(args []string, w, diagnostics io.Writer) error {
	fs := flag.NewFlagSet("vm-archive", flag.ContinueOnError)
	fs.SetOutput(diagnostics)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: frontdesk-service vm-archive <vm>")
	}
	vm := fs.Arg(0)
	vms, err := m.list(context.Background())
	if err != nil {
		return err
	}
	i := slices.IndexFunc(vms, func(v VM) bool { return v.Name == vm })
	if i < 0 {
		return fmt.Errorf("%s is not in the VM inventory", vm)
	}
	task := ""
	for _, name := range TaskNames(vm, vms[i].Comment) {
		f, err := m.host.TaskHistory(context.Background(), name, time.Now())
		if err != nil {
			return err
		}
		if !f.Found {
			continue
		}
		task = f.Task
		break
	}
	a, err := m.archiveVM(context.Background(), vm, task)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, a.text())
	return err
}

// archiveKeep is how long a VM's archive folder stays once nothing in it has changed.
const archiveKeep = 30 * 24 * time.Hour

// pruneArchives removes, in act mode, each VM's archive folder in which nothing changed for archiveKeep and whose VM no open task's notes or brief name, hand-made ones included, and returns what it removed or would.
func (m *Maintainer) pruneArchives(ctx context.Context, now time.Time, act bool) (removed, unsure []string) {
	info, err := os.Lstat(m.archives)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err == nil && !info.IsDir() {
		err = fmt.Errorf("%s is not a plain folder", m.archives) // a link could point anywhere
	}
	var root *os.Root
	if err == nil {
		root, err = os.OpenRoot(m.archives)
	}
	if err == nil {
		defer func() { _ = root.Close() }()
		// every read and removal goes through the opened folder, so a link put in its place later leads nowhere else
		var opened os.FileInfo
		if opened, err = root.Stat("."); err == nil && !os.SameFile(opened, info) {
			err = fmt.Errorf("%s changed while it was opened", m.archives)
		}
	}
	var entries []fs.DirEntry
	if err == nil {
		entries, err = fs.ReadDir(root.FS(), ".")
	}
	var named func(string) bool
	if err == nil {
		named, err = m.openTaskNotes(ctx)
	}
	if err != nil {
		return nil, []string{"vm archives: " + err.Error()}
	}
	for _, e := range entries {
		if !e.IsDir() { // ReadDir does not follow links, so a linked folder is never entered or removed
			continue
		}
		quiet := func() (bool, error) {
			var newest time.Time
			err := fs.WalkDir(root.FS(), e.Name(), func(_ string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				info, err := d.Info()
				if err == nil && info.ModTime().After(newest) {
					newest = info.ModTime()
				}
				return err
			})
			return err == nil && time.Since(newest) >= archiveKeep && now.Sub(newest) >= archiveKeep, err
		}
		ok, err := quiet()
		switch {
		case err != nil:
			unsure = append(unsure, "vm archive "+e.Name()+": "+err.Error())
			continue
		case !ok, named(e.Name()):
			continue
		}
		if act {
			// notes and age are read again just before the removal, so a change during the sweep still keeps the folder
			again, err := m.openTaskNotes(ctx)
			if err != nil {
				return removed, append(unsure, "vm archives: "+err.Error())
			}
			if ok, err := quiet(); err != nil || !ok || again(e.Name()) || m.held() {
				continue
			}
			if err := root.RemoveAll(e.Name()); err != nil {
				unsure = append(unsure, "vm archive "+e.Name()+": "+err.Error())
				continue
			}
			if err := appendLog(m.real, "removed vm archive "+e.Name()); err != nil {
				slog.Error(fmt.Sprintf("maintenance: %v", err))
			}
		}
		removed = append(removed, e.Name())
	}
	return removed, unsure
}

// openTaskNotes reads every open task's notes and brief and says whether any of them names a VM; a note that exists but can't be read fails it.
func (m *Maintainer) openTaskNotes(ctx context.Context) (func(vm string) bool, error) {
	snap, err := m.host.ListTasks(ctx)
	if err != nil {
		return nil, err
	}
	notes := filepath.Dir(m.archives)
	var open []string
	for _, t := range snap {
		if t.Closed {
			continue
		}
		for _, p := range []string{filepath.Join(notes, t.ID, "notes.md"), filepath.Join(notes, "brief-"+t.ID+".md")} {
			raw, err := os.ReadFile(p) //nolint:gosec // The path is an open task's notes or brief under the configured notes directory.
			if errors.Is(err, fs.ErrNotExist) {
				if _, lerr := os.Lstat(p); lerr != nil {
					continue // no note at all
				}
				// a link to nothing is a note that can't be read
			}
			if err != nil {
				return nil, err
			}
			open = append(open, string(raw))
		}
	}
	return func(vm string) bool {
		return slices.ContainsFunc(open, func(n string) bool { return strings.Contains(n, vm) })
	}, nil
}
