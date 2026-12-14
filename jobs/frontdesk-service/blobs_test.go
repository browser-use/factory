package frontdesk

import (
	"net/http"
	"os"
	"path/filepath"
	"time"
)

type dirBlobs string

func (d dirBlobs) put(key string, data []byte, _ string) error {
	path := filepath.Join(string(d), key)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func (d dirBlobs) serve(w http.ResponseWriter, r *http.Request, key string) bool {
	f, err := os.Open(filepath.Join(string(d), key))
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	http.ServeContent(w, r, "", time.Time{}, f)
	return true
}

func (d dirBlobs) get(key string) ([]byte, error) { return os.ReadFile(filepath.Join(string(d), key)) }

func (d dirBlobs) remove(key string) { _ = os.Remove(filepath.Join(string(d), key)) }
