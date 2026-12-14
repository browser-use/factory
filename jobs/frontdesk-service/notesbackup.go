package frontdesk

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Notes backup: at the start of every hour each file under the backup roots (factoryBackupRoots: ~/factory-notes,
// ~/.local/state, the state of each Claude background job, and a copy of review-worker's database) is hashed, the contents R2
// doesn't hold yet are copied there gzipped, one object per distinct content (notes-backup/blobs/<sha256> of the
// uncompressed bytes; older blobs are plain, and restore reads both), and a manifest names
// every file as it is that hour by its path under home (notes-backup/hours/<UTC hour>.json). Manifests older than
// notesKeep go, and so does every blob no remaining manifest names, so any hour of the last day can be rebuilt
// (notes-restore) into a new folder laid out like home. Symbolic links and files named like secrets are left out.
// Hashing every file each hour (about 500 MB) costs a few seconds of a niced process and catches every change, whatever
// the file's times say.

const (
	notesKeep  = 25 * time.Hour // a day of hours, plus the one being restored from
	notesBlobs = "notes-backup/blobs/"
	// notesUploads is how many blobs go to R2 at once: one at a time manages about 200 a minute, too few for the tens
	// of thousands of files a batch of VM archives adds in an hour.
	notesUploads = 8
	// notesGets is how many blobs a restore reads at once: one at a time manages about 5 a second, hours for a full home.
	notesGets = 16
)

// notesCutoff is the oldest hour (Unix) kept at now.
func notesCutoff(now time.Time) int64 { return now.Add(-notesKeep).Unix() }

func notesHourKey(hour time.Time) string {
	return "notes-backup/hours/" + hour.UTC().Format("2006-01-02T15") + ".json"
}

type notesEntry struct {
	SHA     string      `json:"sha"`
	Mode    fs.FileMode `json:"mode"`
	ModTime int64       `json:"mod_time"`
}

// notesState is saved before the manifest it describes is sent, so a manifest in R2 is always counted here: a run
// stopped in between keeps blobs longer, never shorter.
type notesState struct {
	Blobs map[string]int64 `json:"blobs"` // blob → the last hour (Unix) a manifest named it, or 0 if none has yet
	Hours []int64          `json:"hours"` // the manifests in R2
}

// backupRoot is one folder of the backup, named in the manifest by its path under home. keep, if set, says which files
// and folders under it go (rel is the path under the root); fetch, if set, refreshes a copy inside it first. A required
// root that is missing or holds no files fails the run, so an emptied folder alerts before its backups age out.
type backupRoot struct {
	name     string
	dir      string
	required bool
	keep     func(rel string, dir bool) bool
	fetch    func() error
}

// factoryBackupRoots are the folders the hourly backup covers. tasks.db is left out of ~/.local/state: Litestream
// streams it, and a copy of a live database file can be torn. So are locks, and the backup's own state, which changes
// while it runs and holds the copy of review-worker's database, its own root. A job's tmp folder is scratch and is skipped.
func factoryBackupRoots(home, state string) []backupRoot {
	reviewDB := filepath.Join(state, "review-worker", "state.db")
	roots := []backupRoot{
		{name: "factory-notes", dir: filepath.Join(home, "factory-notes"), required: true},
		{name: ".local/state", dir: filepath.Join(home, ".local", "state"), required: true, keep: func(rel string, _ bool) bool {
			name := filepath.Base(rel)
			switch {
			case rel == "notes-backup", strings.HasPrefix(rel, "front-desk/tasks.db"), rel == "front-desk/.tasks.db-litestream":
				return false
			case name == "lock", name == "locks", strings.HasSuffix(name, ".lock"), strings.HasSuffix(name, ".startlock"):
				return false
			}
			return true
		}},
		{name: ".claude/jobs", dir: filepath.Join(home, ".claude", "jobs"), keep: func(rel string, dir bool) bool {
			depth := strings.Count(rel, "/")
			if dir {
				return depth == 0 // a job's own folder, none under it
			}
			name := filepath.Base(rel)
			return depth == 1 && (name == "state.json" || name == "timeline.jsonl")
		}},
	}
	if os.Getenv("FRONTDESK_BACKUP_SSH") != "" {
		roots = append(roots, backupRoot{name: "review-worker", dir: filepath.Dir(reviewDB), fetch: func() error { return fetchReviewDB(reviewDB) }})
	}
	return roots
}

// fetchReviewDB copies review-worker's database through sqlite's own backup, so the copy is consistent while the
// orchestrator writes to it. A login exe.dev refused is tried again; a copy that fails keeps the last one.
func fetchReviewDB(dst string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	data, stderr, err := sshRetry(ctx, func() *exec.Cmd {
		host := os.Getenv("FRONTDESK_BACKUP_SSH")
		path := env("FRONTDESK_BACKUP_REMOTE_DB", "review-worker/state.db")
		return exec.CommandContext(ctx, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=20", "--", host, //nolint:gosec // SSH is fixed, the destination is operator-configured and follows --, and the remote DB path is shell-quoted.
			`set -e; db=`+shellQuote(path)+`; test -s "$db" || { echo "$db is missing" >&2; exit 1; }
			t=$(mktemp); trap 'rm -f "$t"' EXIT; sqlite3 -readonly "$db" ".backup '$t'"; cat "$t"`)
	})
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr))
	}
	if !bytes.HasPrefix(data, []byte("SQLite format 3\x00")) {
		return fmt.Errorf("not a database (%d bytes)", len(data))
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(dst, data)
}

func notesSecret(name string) bool {
	n := strings.ToLower(name)
	for _, p := range []string{".env", "id_rsa", "id_ecdsa", "id_ed25519", ".netrc", "credentials", ".npmrc", ".pypirc", "connections."} {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return strings.HasSuffix(n, ".pem") || strings.HasSuffix(n, ".key") || strings.HasSuffix(n, ".p12")
}

// putNotesBlob writes one blob, trying once more after a 5xx: R2 answers an occasional PUT with a 500 that the next try
// clears, and a blob's key is the hash of its bytes, so a second PUT can't replace other bytes.
func putNotesBlob(blobs blobStore, key string, data []byte) error {
	err := blobs.put(key, data, "application/octet-stream")
	if pe := (*r2PutError)(nil); errors.As(err, &pe) && pe.code/100 == 5 {
		err = blobs.put(key, data, "application/octet-stream")
	}
	return err
}

// runNotesBackup uploads the blobs it hasn't sent, then this hour's manifest, then prunes. A run with any failure writes
// no manifest and doesn't mark last-ok; the blobs it sent are remembered for the next run. A failed fetch still lets the
// manifest go, with the last copy, but fails the run, so it alerts like any other failure.
func runNotesBackup(roots []backupRoot, state string, blobs blobStore, now time.Time, out io.Writer) error {
	lock, err := lockBackupState(state)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	statePath := filepath.Join(state, "state.json")
	var st notesState
	if raw, err := os.ReadFile(statePath); err == nil { //nolint:gosec // The state path comes from the operator state directory.
		if err := json.Unmarshal(raw, &st); err != nil {
			return fmt.Errorf("read %s: %w", statePath, err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if st.Blobs == nil {
		st.Blobs = map[string]int64{}
	}
	save := func() error {
		raw, err := json.Marshal(st)
		if err != nil {
			return err
		}
		return writeFileAtomic(statePath, raw)
	}

	files := map[string]notesEntry{}
	var sent, bytesSent int64
	var failed, fetchFailed []string
	// Uploads run notesUploads at a time; mu guards st, sent, bytesSent, putFailed and saveErr while they do.
	var (
		mu        sync.Mutex
		wg        sync.WaitGroup
		putFailed []string
		saveErr   error
		queued    = map[string]bool{}
		slots     = make(chan struct{}, notesUploads)
	)
	defer wg.Wait() // an early return still lets every upload finish before the state is dropped
	for _, root := range roots {
		if root.fetch != nil {
			if err := root.fetch(); err != nil {
				fetchFailed = append(fetchFailed, fmt.Sprintf("%s: %v", root.name, err))
			}
		}
		found := 0
		err := walkBackupRoot(root, &failed, func(rel string, data []byte, e notesEntry) error {
			found++
			files[rel] = e
			mu.Lock()
			if saveErr != nil { // the state can't be saved: stop, as uploads now would be sent again next hour
				mu.Unlock()
				return saveErr
			}
			_, have := st.Blobs[e.SHA]
			if have || queued[e.SHA] {
				mu.Unlock()
				return nil
			}
			queued[e.SHA] = true
			mu.Unlock()
			slots <- struct{}{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-slots }()
				gz, err := gzipBytes(data)
				if err == nil {
					err = putNotesBlob(blobs, notesBlobs+e.SHA, gz)
				}
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					putFailed = append(putFailed, fmt.Sprintf("%s: %v", rel, err))
					delete(queued, e.SHA) // a later file with the same content tries again
					return
				}
				st.Blobs[e.SHA] = 0
				sent++
				bytesSent += int64(len(gz))
				if sent%50 == 0 && saveErr == nil { // a run stopped part way keeps what it sent
					saveErr = save()
				}
			}()
			return nil
		})
		wg.Wait() // the root's uploads count before its checks below
		failed = append(failed, putFailed...)
		putFailed = nil
		if saveErr != nil {
			return saveErr
		}
		if err != nil && (root.required || !os.IsNotExist(err)) {
			return err
		}
		if root.required && found == 0 && len(failed) == 0 { // not a success: the alert must not stay quiet if it moved
			return fmt.Errorf("no files in %s", root.dir)
		}
	}
	summary := fmt.Sprintf("%d files, sent %d new, %d bytes", len(files), sent, bytesSent)
	if len(failed) > 0 {
		if err := save(); err != nil {
			return err
		}
		return fmt.Errorf("%s; %d failed: %s", summary, len(failed), strings.Join(failed, "; "))
	}

	hour := now.Truncate(time.Hour)
	manifest, err := json.Marshal(files)
	if err != nil {
		return err
	}
	if !slices.Contains(st.Hours, hour.Unix()) {
		st.Hours = append(st.Hours, hour.Unix())
	}
	for _, e := range files {
		st.Blobs[e.SHA] = hour.Unix()
	}
	if err := save(); err != nil {
		return err
	}
	if err := blobs.put(notesHourKey(hour), manifest, "application/json"); err != nil {
		return fmt.Errorf("%s; manifest: %w", summary, err)
	}
	// A manifest older than the cutoff goes, and so does a blob whose newest naming manifest is older: every manifest
	// restore may read keeps its blobs. Restore reads no manifest older than its own cutoff, so one whose delete failed is
	// never used. The state forgets them before they are deleted, so a stop in between leaves an unused object at worst,
	// and a blob it forgot is sent again if its content comes back.
	cutoff := notesCutoff(now)
	var oldHours []int64
	st.Hours = slices.DeleteFunc(st.Hours, func(h int64) bool {
		if h < cutoff {
			oldHours = append(oldHours, h)
		}
		return h < cutoff
	})
	var oldBlobs []string
	for sha, last := range st.Blobs {
		if last < cutoff {
			oldBlobs = append(oldBlobs, sha)
			delete(st.Blobs, sha)
		}
	}
	if err := save(); err != nil {
		return err
	}
	for _, h := range oldHours {
		blobs.remove(notesHourKey(time.Unix(h, 0)))
	}
	for _, sha := range oldBlobs {
		blobs.remove(notesBlobs + sha)
	}
	removed := len(oldHours) + len(oldBlobs)
	if len(fetchFailed) > 0 {
		return fmt.Errorf("%s; manifest sent with the last copies; fetch failed: %s", summary, strings.Join(fetchFailed, "; "))
	}
	if err := os.WriteFile(filepath.Join(state, "last-ok"), nil, 0o600); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "%s; manifest %s; removed %d old objects\n", summary, hour.In(ist).Format("2006-01-02 15:04 IST"), removed)
	return nil
}

// walkBackupRoot hands use each file of a root that goes, named by its path under home. A file it can't read is added to
// failed; a file deleted since the listing is simply not in this hour.
func walkBackupRoot(root backupRoot, failed *[]string, use func(rel string, data []byte, e notesEntry) error) error {
	return filepath.WalkDir(root.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root.dir {
				return err
			}
			*failed = append(*failed, err.Error())
			return nil
		}
		if p == root.dir {
			return nil
		}
		rel, err := filepath.Rel(root.dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if root.keep != nil && !root.keep(rel, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || notesSecret(d.Name()) {
			return nil // folders, links, sockets and secrets
		}
		fi, err := d.Info()
		if err != nil {
			if !os.IsNotExist(err) {
				*failed = append(*failed, err.Error())
			}
			return nil
		}
		e := notesEntry{Mode: fi.Mode().Perm(), ModTime: fi.ModTime().UnixNano()}
		data, err := os.ReadFile(p) //nolint:gosec // The path is under a configured backup root.
		if err != nil {
			if !os.IsNotExist(err) {
				*failed = append(*failed, err.Error())
			}
			return nil
		}
		sum := sha256.Sum256(data)
		e.SHA = hex.EncodeToString(sum[:])
		return use(root.name+"/"+rel, data, e)
	})
}

// runNotesRestore rebuilds the backup as of the newest manifest at or before -at into the new folder -o, laid out like
// home (factory-notes, .local/state, .claude/jobs, review-worker/state.db).
func runNotesRestore(blobs blobStore, args []string, now time.Time, out io.Writer) error {
	fl := flag.NewFlagSet("notes-restore", flag.ContinueOnError)
	at := fl.String("at", "", `the time to restore, RFC 3339 or "2006-01-02 15:04" in IST (default: now)`)
	dir := fl.String("o", "", "a new folder to restore into")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *dir == "" || fl.NArg() > 0 {
		return errors.New("usage: notes-restore -o <new folder> [-at <time>]")
	}
	when := now
	if *at != "" {
		t, err := time.Parse(time.RFC3339, *at)
		if err != nil {
			if t, err = time.ParseInLocation("2006-01-02 15:04", *at, ist); err != nil {
				return fmt.Errorf("-at %q: want RFC 3339 or \"2006-01-02 15:04\" (IST)", *at)
			}
		}
		when = t
	}
	if _, err := os.Lstat(*dir); !os.IsNotExist(err) {
		return fmt.Errorf("%s exists; restore only into a new folder", *dir)
	}
	var manifest []byte
	hour := when.Truncate(time.Hour)
	for ; hour.Unix() >= notesCutoff(now); hour = hour.Add(-time.Hour) {
		data, err := getNotesBlob(blobs, notesHourKey(hour))
		if err == nil {
			manifest = data
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if manifest == nil {
		return fmt.Errorf("no backup at or before %s in the last day", when.In(ist).Format("2006-01-02 15:04 IST"))
	}
	var files map[string]notesEntry
	if err := json.Unmarshal(manifest, &files); err != nil {
		return fmt.Errorf("manifest %s: %w", notesHourKey(hour), err)
	}
	for rel := range files {
		if !filepath.IsLocal(rel) {
			return fmt.Errorf("manifest %s: bad path %q", notesHourKey(hour), rel)
		}
	}
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		return err
	}
	// Files restore notesGets at a time; the first error stops new ones and is returned once the rest finish.
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		firstErr error
		slots    = make(chan struct{}, notesGets)
	)
	for rel, e := range files {
		slots <- struct{}{}
		mu.Lock()
		failed := firstErr != nil
		mu.Unlock()
		if failed {
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			if err := restoreNotesFile(blobs, *dir, rel, e); err != nil {
				mu.Lock()
				firstErr = cmp.Or(firstErr, err)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	_, _ = fmt.Fprintf(out, "restored %d files as of %s into %s\n", len(files), hour.In(ist).Format("2006-01-02 15:04 IST"), *dir)
	return nil
}

// restoreNotesFile writes one file of a manifest under dir, with its mode and modification time.
func restoreNotesFile(blobs blobStore, dir, rel string, e notesEntry) error {
	blob, err := getNotesBlob(blobs, notesBlobs+e.SHA)
	if err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	data, ok := notesBlobContent(blob, e.SHA)
	if !ok {
		return fmt.Errorf("%s: content does not match its hash", rel)
	}
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, e.Mode); err != nil {
		return err
	}
	mt := time.Unix(0, e.ModTime)
	return os.Chtimes(path, mt, mt)
}

// getNotesBlob reads one object, trying twice more after an error other than a missing object: R2 answers an occasional
// GET with a 500 that the next try clears.
func getNotesBlob(blobs blobStore, key string) ([]byte, error) {
	data, err := blobs.get(key)
	for try := 1; try < 3 && err != nil && !errors.Is(err, os.ErrNotExist); try++ {
		data, err = blobs.get(key)
	}
	return data, err
}

func gzipBytes(data []byte) ([]byte, error) {
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	if _, err := gz.Write(data); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// notesBlobContent is a blob's file content: the blob itself if it hashes to sha (sent plain, before blobs were gzipped),
// else the blob gunzipped if that does.
func notesBlobContent(blob []byte, sha string) ([]byte, bool) {
	match := func(b []byte) bool { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) == sha }
	if match(blob) {
		return blob, true
	}
	r, err := gzip.NewReader(bytes.NewReader(blob))
	if err != nil {
		return nil, false
	}
	data, err := io.ReadAll(r)
	if err != nil || !match(data) {
		return nil, false
	}
	return data, true
}

func newNotesBackupLoop(home string) *backupLoop {
	return newBackupLoop(home, "notes-backup", 2, 2*time.Hour+15*time.Minute, "Hourly backup of the factory notes and state to R2 failed twice in a row",
		"The changed files in ~/factory-notes, ~/.local/state, the Claude job state or review-worker's database are not reaching R2; nothing else is affected. The service retries every hour and this closes after a good run.")
}
