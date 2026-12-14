// Package jsonl appends records to line-oriented JSON state files.
package jsonl

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Append writes one JSON record, starting a fresh line even after a torn write.
func Append(path string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // The JSONL append path comes from configured operator state files.
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	raw = append(raw, '\n')
	// a torn earlier write must not swallow this line
	if fi, err := f.Stat(); err == nil && fi.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, fi.Size()-1); err == nil && last[0] != '\n' {
			raw = append([]byte{'\n'}, raw...)
		}
	}
	_, err = f.Write(raw)
	return err
}

func Marshal(v any) []byte {
	raw, _ := json.Marshal(v) //nolint:errchkjson // On failure nil bytes are returned for the alert change comparison, as before.
	return raw
}
