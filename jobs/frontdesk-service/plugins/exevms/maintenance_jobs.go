package exevms

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The daily sweep's last step (skill vm-cleanup-rules, Each sweep): Claude Code clears a background job's scratch folder,
// ~/.claude/jobs/<id>/tmp, only when the job is deleted, and finished jobs never are. A finished job untouched for jobIdle
// loses its tmp folder; everything else in its folder stays.

const jobIdle = 7 * 24 * time.Hour

// jobDone are the job states of a session that has ended, jobLive of one running or waiting; any other can't be decided.
var (
	jobDone = map[string]bool{"done": true, "stopped": true, "failed": true}
	jobLive = map[string]bool{"working": true, "blocked": true}
)

type jobTmp struct {
	ID    string
	Bytes int64
}

type jobsReport struct {
	Act    bool
	Freed  []jobTmp // deleted, or would be in a dry run
	Kept   []string // idle and finished, but kept: in use, or holding commits that are on no remote
	Unsure []string // can't be decided
}

func (r jobsReport) bytes() int64 {
	var n int64
	for _, j := range r.Freed {
		n += j.Bytes
	}
	return n
}

func (r jobsReport) summary() string {
	verb := "freed"
	if !r.Act {
		verb = "would free"
	}
	return fmt.Sprintf("job tmp: %s %d folders, %d bytes (%s); kept %d, unsure %d", verb, len(r.Freed), r.bytes(), gb(int(r.bytes()>>10)), len(r.Kept), len(r.Unsure))
}

// sweepJobs judges every job folder and, in act mode, judges each candidate again from fresh reads of the records and /proc
// and deletes its tmp folder right after. A session resumed in between has written its state.json, so it is kept as recent.
func (m *Maintainer) sweepJobs(ctx context.Context, now time.Time, act bool) (r jobsReport) {
	r.Act = act
	if act {
		defer func() {
			if err := appendLog(m.real, r.summary()); err != nil {
				slog.Error(fmt.Sprintf("maintenance: %v", err))
			}
		}()
	}
	stop := func(err error) jobsReport {
		r.Unsure = append(r.Unsure, "job tmp: the sweep stopped: "+err.Error())
		return r
	}
	dir, err := filepath.EvalSymlinks(m.jobs) // /proc names real paths
	if err != nil {
		return stop(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return stop(err)
	}
	agents, err := m.checkedAgents(ctx)
	if err != nil {
		return stop(err)
	}
	open, err := openPaths()
	if err != nil {
		return stop(err)
	}
	var found []jobTmp
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		j, keep, err := m.judgeJob(ctx, filepath.Join(dir, e.Name()), agents, open, now)
		switch {
		case err != nil:
			r.Unsure = append(r.Unsure, "job tmp "+e.Name()+": "+err.Error())
		case keep != "":
			r.Kept = append(r.Kept, e.Name()+": "+keep)
		case j.ID != "":
			found = append(found, j)
		}
	}
	if !act {
		r.Freed = found
		return r
	}
	for _, j := range found {
		again, keep, err := m.freeJob(ctx, filepath.Join(dir, j.ID), now)
		switch {
		case err != nil:
			r.Unsure = append(r.Unsure, "job tmp "+j.ID+": "+err.Error())
		case keep != "":
			r.Kept = append(r.Kept, j.ID+": "+keep)
		case again.ID != "": // empty: the session came back
			r.Freed = append(r.Freed, again)
		}
	}
	return r
}

// freeJob judges one job again and deletes its tmp folder. The folder is held open from before the judging, so what is
// deleted is inside it even if its path now leads elsewhere.
func (m *Maintainer) freeJob(ctx context.Context, dir string, now time.Time) (jobTmp, string, error) {
	agents, err := m.checkedAgents(ctx)
	if err != nil {
		return jobTmp{}, "", err
	}
	open, err := openPaths() // before root is opened, or it would count as a use
	if err != nil {
		return jobTmp{}, "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return jobTmp{}, "", err
	}
	defer func() { _ = root.Close() }()
	j, keep, err := m.judgeJob(ctx, dir, agents, open, now)
	if err != nil || keep != "" || j.ID == "" {
		return jobTmp{}, keep, err
	}
	held, err1 := root.Stat(".")
	named, err2 := os.Lstat(dir)
	if err := errors.Join(err1, err2); err != nil {
		return jobTmp{}, "", err
	}
	if !os.SameFile(held, named) {
		return jobTmp{}, "", errors.New("its folder was replaced")
	}
	// the git checks take a moment; a session resumed meanwhile has written its state
	if st, err := root.Stat("state.json"); err != nil || now.Sub(st.ModTime()) < jobIdle {
		return jobTmp{}, "", err
	}
	if m.held() {
		return jobTmp{}, "incident hold", nil
	}
	if err := removeTree(root, "tmp"); err != nil {
		return jobTmp{}, "", fmt.Errorf("not fully deleted: %w", err)
	}
	return j, "", nil
}

// judgeJob decides one job folder. A job whose tmp may go comes back with its id; a running, waiting, recent or tmp-less one
// comes back empty; keep says why a finished, idle one stays. Claude Code's state.json and its own records must both say the
// session has ended, and a session named the front desk is never judged.
func (m *Maintainer) judgeJob(ctx context.Context, dir string, agents []Agent, open []string, now time.Time) (j jobTmp, keep string, err error) {
	id := filepath.Base(dir)
	tmp := filepath.Join(dir, "tmp")
	st, err := os.Lstat(tmp)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return jobTmp{}, "", nil
	case err != nil:
		return jobTmp{}, "", err
	case !st.IsDir():
		return jobTmp{}, "", errors.New("tmp is not a folder")
	}
	if inside, err := os.ReadDir(tmp); err != nil || len(inside) == 0 {
		return jobTmp{}, "", err // nothing to free
	}
	var known bool
	var names []string
	for _, ag := range agents {
		if ag.ID != id {
			continue
		}
		known, names = true, append(names, ag.Name)
		switch {
		case ag.PID != 0 || jobLive[ag.State]:
			return jobTmp{}, "", nil
		case !jobDone[ag.State]:
			return jobTmp{}, "", fmt.Errorf("session record in unknown state %q", ag.State)
		}
	}
	// the cheap test first: a recent folder needs no state
	newest, size, repos, err := readJobDir(dir, tmp)
	if err != nil {
		return jobTmp{}, "", err
	}
	if now.Sub(newest) < jobIdle {
		return jobTmp{}, "", nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, "state.json")) //nolint:gosec // A job folder of this user.
	if err != nil {
		return jobTmp{}, "", err
	}
	var state struct {
		State string `json:"state"`
		Name  string `json:"name"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		return jobTmp{}, "", fmt.Errorf("state.json: %w", err)
	}
	switch {
	case jobLive[state.State]:
		return jobTmp{}, "", nil
	case !jobDone[state.State]:
		return jobTmp{}, "", fmt.Errorf("state.json in unknown state %q", state.State)
	case !known:
		return jobTmp{}, "", errors.New("no session record")
	}
	named := false
	for _, n := range append(names, state.Name) {
		if strings.HasPrefix(n, m.cfg.DeskPrefix) {
			return jobTmp{}, "", nil
		}
		named = named || n != ""
	}
	if !named {
		return jobTmp{}, "", errors.New("no session name")
	}
	for _, p := range open {
		if under(p, dir) {
			return jobTmp{}, "in use: " + p, nil
		}
	}
	for _, repo := range repos {
		if why := unpushed(ctx, repo); why != "" {
			return jobTmp{}, repo + ": " + why, nil
		}
	}
	return jobTmp{id, size}, "", nil
}

// readJobDir reads when anything under dir last changed, the disk space under tmp, and the git checkouts in tmp.
func readJobDir(dir, tmp string) (newest time.Time, size int64, repos []string, err error) {
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		if under(p, tmp) {
			size += info.Sys().(*syscall.Stat_t).Blocks * 512 //nolint:forcetypeassert // Always this type on Linux.
			if d.Name() == ".git" {
				repos = append(repos, filepath.Dir(p))
			}
		}
		return nil
	})
	return newest, size, repos, err
}

// unpushed says why a checkout must stay: it holds commits on no remote or a stash, or can't be read. Uncommitted files are
// scratch and don't count, as on a task VM.
func unpushed(ctx context.Context, repo string) string {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for _, args := range [][]string{{"rev-list", "-n1", "HEAD", "--branches", "--tags", "--not", "--remotes"}, {"stash", "list"}} {
		out, err := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...).Output() //nolint:gosec // Fixed arguments on a local checkout.
		if err != nil {
			return "git can't read it"
		}
		if len(strings.TrimSpace(string(out))) > 0 {
			return "commits on no remote"
		}
	}
	return ""
}

// openPaths is every path a process has as its working folder, program, open file or mapped file. A process this user may
// not read and one that exits meanwhile are skipped; any other failed read, or not reading this process, is an error.
func openPaths() ([]string, error) {
	procs, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	self, ok := strconv.Itoa(os.Getpid()), false
	seen := map[string]bool{}
	for _, p := range procs {
		if _, err := strconv.Atoi(p.Name()); err != nil {
			continue
		}
		dir := filepath.Join("/proc", p.Name())
		fds, err := os.ReadDir(filepath.Join(dir, "fd"))
		if p.Name() == self && err == nil {
			ok = true
		}
		if unreadable(err) {
			return nil, err
		}
		links := []string{"cwd", "exe"}
		for _, f := range fds {
			links = append(links, filepath.Join("fd", f.Name()))
		}
		for _, l := range links {
			to, err := os.Readlink(filepath.Join(dir, l))
			if unreadable(err) {
				return nil, err
			}
			seen[to] = true
		}
		maps, err := os.ReadFile(filepath.Join(dir, "maps")) //nolint:gosec // A path under /proc.
		if unreadable(err) {
			return nil, err
		}
		for _, line := range strings.Split(string(maps), "\n") {
			if i := strings.Index(line, " /"); i >= 0 {
				seen[line[i+1:]] = true
			}
		}
	}
	if !ok {
		return nil, errors.New("/proc: this process is not readable")
	}
	paths := make([]string, 0, len(seen))
	for p := range seen {
		if strings.HasPrefix(p, "/") {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// unreadable says whether a /proc read failed for a reason other than the process being another user's or gone.
func unreadable(err error) bool {
	return err != nil && !errors.Is(err, fs.ErrPermission) && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ESRCH)
}

// removeTree deletes a folder in root, never following a link; a Go module cache's read-only folders are made writable first.
func removeTree(root *os.Root, name string) error {
	err := fs.WalkDir(root.FS(), name, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil || info.Mode().Perm()&0o700 == 0o700 {
			return err
		}
		return root.Chmod(p, info.Mode().Perm()|0o700)
	})
	if err != nil {
		return err
	}
	return root.RemoveAll(name)
}

// runJobsCommand is `frontdesk-service job-tmp [-act]`: one sweep of the job folders now, printed. Without -act it only lists.
func (m *Maintainer) runJobsCommand(args []string, w, diagnostics io.Writer) error {
	fl := flag.NewFlagSet("job-tmp", flag.ContinueOnError)
	fl.SetOutput(diagnostics)
	act := fl.Bool("act", false, "delete; without it, only list")
	if err := fl.Parse(args); err != nil {
		return err
	}
	r := m.sweepJobs(context.Background(), time.Now(), *act)
	lines := []string{r.summary()}
	for _, j := range r.Freed {
		lines = append(lines, fmt.Sprintf("  tmp     %s %d bytes", j.ID, j.Bytes))
	}
	for _, k := range r.Kept {
		lines = append(lines, "  kept    "+k)
	}
	for _, u := range r.Unsure {
		lines = append(lines, "  unsure  "+u)
	}
	_, err := io.WriteString(w, strings.Join(lines, "\n")+"\n")
	return err
}
