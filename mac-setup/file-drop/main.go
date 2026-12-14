// Command file-drop serves a dedicated directory over HTTP on IPv4 loopback.
// GET (and HEAD), PUT, and DELETE /files/<key> operate on keys under the
// configured prefixes. The health endpoint is GET /health.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// maxPut bounds one upload; a build's results zip is well under it.
const maxPut = 4 << 30

var keyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)*$`)

func cleanKey(key string) bool {
	return keyPattern.MatchString(key) && !strings.Contains(key, ".part") && path.Clean(key) == key
}

type spool struct {
	root     *os.Root
	prefixes []string
}

func (s spool) allowed(key string) bool {
	for _, prefix := range s.prefixes {
		if strings.HasPrefix(key, prefix+"/") {
			return true
		}
	}
	return false
}

func (s spool) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	mux.HandleFunc("GET /files/{key...}", s.get)
	mux.HandleFunc("PUT /files/{key...}", s.put)
	mux.HandleFunc("DELETE /files/{key...}", s.del)
	return mux
}

func (s spool) key(w http.ResponseWriter, r *http.Request) (string, bool) {
	k := r.PathValue("key")
	if !cleanKey(k) || !s.allowed(k) {
		http.Error(w, "bad key", http.StatusBadRequest)
		return "", false
	}
	if s.hasSymlink(k) {
		if r.Method == http.MethodPut {
			http.Error(w, "bad key", http.StatusBadRequest)
		} else {
			http.Error(w, "not found", http.StatusNotFound)
		}
		return "", false
	}
	return k, true
}

func (s spool) hasSymlink(key string) bool {
	// A process that can write the spool (the same user, who can already read
	// its contents) can race this check. This guards against stray links.
	prefix := ""
	for _, part := range strings.Split(key, "/") {
		prefix = path.Join(prefix, part)
		info, err := s.root.Lstat(prefix)
		if err != nil {
			return false
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

func (s spool) get(w http.ResponseWriter, r *http.Request) {
	k, ok := s.key(w, r)
	if !ok {
		return
	}
	f, err := s.root.Open(k)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, "", info.ModTime(), f)
}

func (s spool) put(w http.ResponseWriter, r *http.Request) {
	k, ok := s.key(w, r)
	if !ok {
		return
	}
	if err := s.root.MkdirAll(path.Dir(k), 0o700); err != nil {
		http.Error(w, "cannot write", http.StatusInternalServerError)
		return
	}
	// each upload has its own temporary file: two PUTs of one key never write into the same file, and the last rename wins
	suffix := make([]byte, 8)
	_, _ = rand.Read(suffix)
	tmp := k + ".part-" + hex.EncodeToString(suffix)
	f, err := s.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		http.Error(w, "cannot write", http.StatusInternalServerError)
		return
	}
	_, err = io.Copy(f, http.MaxBytesReader(w, r.Body, maxPut))
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = s.root.Rename(tmp, k)
	}
	if err != nil {
		_ = s.root.Remove(tmp)
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "cannot write", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s spool) del(w http.ResponseWriter, r *http.Request) {
	k, ok := s.key(w, r)
	if !ok {
		return
	}
	// files only: a folder is never deleted through the API (prune removes empty ones)
	if info, err := s.root.Lstat(k); err == nil && !info.Mode().IsRegular() {
		http.Error(w, "not a file", http.StatusBadRequest)
		return
	}
	if err := s.root.Remove(k); err != nil && !errors.Is(err, fs.ErrNotExist) {
		http.Error(w, "cannot delete", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// prune removes expired files and empty directories beneath the configured prefixes.
func (s spool) prune(cutoff time.Time) {
	var dirs []string
	_ = fs.WalkDir(s.root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // a part it cannot read is left alone; the rest is still pruned
		}
		if !s.allowed(p) {
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		if info, err := d.Info(); err == nil && info.Mode().IsRegular() && info.ModTime().Before(cutoff) {
			_ = s.root.Remove(p)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = s.root.Remove(dirs[i]) // fails, as it should, while the folder holds anything
	}
}

func openSpoolDir(dir string) (*os.Root, error) {
	dir = filepath.Clean(dir)
	if dir == "/" || dir == "." {
		return nil, errors.New("-dir must be a dedicated directory")
	}
	info, err := os.Lstat(dir)
	if err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return nil, errors.New("-dir must not be a symlink")
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	if err := root.Chmod(".", 0o700); err != nil {
		_ = root.Close()
		return nil, err
	}
	return root, nil
}

func main() {
	dir := flag.String("dir", "", "absolute path to a dedicated file-drop directory")
	listen := flag.String("listen", "", "IPv4 loopback address (127.0.0.1:PORT)")
	allowed := flag.String("prefixes", "", "comma-separated key prefixes")
	keep := flag.Duration("keep", 7*24*time.Hour, "how long a file stays")
	flag.Parse()

	if !filepath.IsAbs(*dir) || *keep <= 0 {
		log.Fatal("-dir must be absolute and -keep must be positive")
	}
	host, port, err := net.SplitHostPort(*listen)
	portNumber, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || host != "127.0.0.1" || portErr != nil || portNumber == 0 {
		log.Fatal("-listen must be 127.0.0.1:PORT with a port from 1 to 65535")
	}
	prefixes := strings.Split(*allowed, ",")
	for _, prefix := range prefixes {
		if !cleanKey(prefix) {
			log.Fatal("-prefixes must contain comma-separated key prefixes")
		}
	}
	root, err := openSpoolDir(*dir)
	if err != nil {
		log.Fatal(err)
	}
	s := spool{root: root, prefixes: prefixes}
	go func() {
		for {
			s.prune(time.Now().Add(-*keep))
			time.Sleep(time.Hour)
		}
	}()
	srv := &http.Server{Addr: *listen, Handler: s.routes(), ReadHeaderTimeout: 30 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
