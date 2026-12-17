package factoryconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

var (
	keyPart    = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	secretName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
)

// Set applies assignments to factory.config: key=value sets a string, key:=value any JSON value.
// Keys are dotted paths such as release.deploy.command. The result is checked as Load checks it
// and replaces the file only if it passes, so a section is set in one call; setting a value it
// already has changes nothing.
func Set(home string, assignments []string) error {
	return edit(home, func(doc map[string]any) error {
		for _, a := range assignments {
			key, value, ok := strings.Cut(a, "=")
			if !ok {
				return fmt.Errorf("%q: want key=value or key:=json", a)
			}
			var v any = value
			if k, raw := strings.CutSuffix(key, ":"); raw {
				key = k
				if err := json.Unmarshal([]byte(value), &v); err != nil {
					return fmt.Errorf("%s: not JSON: %w", key, err)
				}
			}
			if err := put(doc, key, v); err != nil {
				return err
			}
		}
		return nil
	})
}

// Unset removes keys (a whole section, or one field) from factory.config, checked like Set.
func Unset(home string, keys []string) error {
	return edit(home, func(doc map[string]any) error {
		for _, key := range keys {
			if err := put(doc, key, nil); err != nil {
				return err
			}
		}
		return nil
	})
}

func edit(home string, change func(map[string]any) error) error {
	path := Path(home)
	// edit the file a link points to, and keep the link
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	} else if info, lerr := os.Lstat(path); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s links to a file that does not exist: create it, or remove the link", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// one edit at a time, so two steps run together cannot drop each other's fields
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // beside the install's own config
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	raw, err := readTrusted(path)
	if err != nil {
		return err
	}
	doc := map[string]any{}
	if raw != nil && (json.Unmarshal(raw, &doc) != nil || doc == nil) {
		return fmt.Errorf("%s is not a JSON object: fix or remove it first", path)
	}
	if err := change(doc); err != nil {
		return err
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if _, err := Parse(out, home); err != nil {
		return err
	}
	return writePrivate(path, append(out, '\n'))
}

// put sets or, for a nil value, deletes the value at a dotted key, making the maps on the way.
func put(doc map[string]any, key string, v any) error {
	parts := strings.Split(key, ".")
	for _, p := range parts {
		if !keyPart.MatchString(p) {
			return fmt.Errorf("%q is not a key", key)
		}
	}
	m := doc
	for _, p := range parts[:len(parts)-1] {
		next, ok := m[p].(map[string]any)
		switch {
		case ok:
		case v == nil:
			return nil // nothing there to remove
		case m[p] != nil:
			return fmt.Errorf("%s: %s is not a section", key, p)
		default:
			next = map[string]any{}
			m[p] = next
		}
		m = next
	}
	last := parts[len(parts)-1]
	if v == nil {
		delete(m, last)
	} else {
		m[last] = v
	}
	return nil
}

// WriteSecret stores a secret read from r (a token or key, pasted on stdin) in a file only the
// install's user can read, for a *_file field, and returns the file's path.
func WriteSecret(home, name string, r io.Reader) (string, error) {
	if !secretName.MatchString(name) {
		return "", fmt.Errorf("%q: a secret's name is lower-case letters, digits, - and _", name)
	}
	raw, err := io.ReadAll(io.LimitReader(r, 64<<10))
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(raw))
	if value == "" {
		return "", errors.New("no secret on stdin")
	}
	dir := filepath.Join(home, ".config", "factory", "secrets")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// a directory someone else can change, a link to one, or one inside one would let them swap the file
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 || !ownedByUs(info) || !ourDir(filepath.Dir(dir)) {
		return "", fmt.Errorf("%s must be your own directory, not a link, that only you can use (chmod 700), inside one only you can change", dir)
	}
	path := filepath.Join(dir, name)
	return path, writePrivate(path, []byte(value+"\n"))
}

// writePrivate replaces path with a new owner-only file, so nobody holding the old one can change it.
func writePrivate(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}
