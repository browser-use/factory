package frontdesk

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const transcriptPageSize = 100
const transcriptChunkSize = 1 << 20

func validTranscriptSession(s string) bool {
	if len(s) == 0 || len(s) > 249 {
		return false
	}
	for _, c := range s {
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if !letter && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func transcriptProject(id string) (string, error) {
	if len(id) == 0 || len(id) > 340 {
		return "", errors.New("invalid transcript ID")
	}
	b, err := base64.RawURLEncoding.DecodeString(id)
	s := string(b)
	if err != nil || len(s) == 0 || len(s) > 255 || s == "." || s == ".." || strings.ContainsAny(s, "/\\\x00") || base64.RawURLEncoding.EncodeToString(b) != id {
		return "", errors.New("invalid transcript ID")
	}
	return s, nil
}

func (host pluginHost) GitHubTranscriptSessions(ctx context.Context, session, cursor string) ([]string, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if host.githubProjects == "" {
		return nil, "", errors.New("GitHub transcripts unavailable")
	}
	if !validTranscriptSession(session) {
		return nil, "", errors.New("invalid transcript session")
	}
	after := ""
	if cursor != "" {
		var err error
		after, err = transcriptProject(cursor)
		if err != nil {
			return nil, "", err
		}
	}
	root, err := os.OpenRoot(host.githubProjects)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = root.Close() }()
	dir, err := root.Open(".")
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = dir.Close() }()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, "", err
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	ids := make([]string, 0, transcriptPageSize)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		name := entry.Name()
		if name <= after {
			continue
		}
		id := base64.RawURLEncoding.EncodeToString([]byte(name))
		if _, err := transcriptProject(id); err != nil {
			return nil, "", fmt.Errorf("invalid project name: %w", err)
		}
		_, err := root.Stat(filepath.Join(name, session+".jsonl"))
		if err != nil {
			continue
		}
		if len(ids) == transcriptPageSize {
			return ids, ids[len(ids)-1], nil
		}
		ids = append(ids, id)
	}
	return ids, "", nil
}

func (host pluginHost) GitHubTranscriptChunk(ctx context.Context, session, id string, offset int64) ([]byte, int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if host.githubProjects == "" {
		return nil, 0, errors.New("GitHub transcripts unavailable")
	}
	if !validTranscriptSession(session) || offset < 0 {
		return nil, 0, errors.New("invalid transcript session or offset")
	}
	project, err := transcriptProject(id)
	if err != nil {
		return nil, 0, err
	}
	root, err := os.OpenRoot(host.githubProjects)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(filepath.Join(project, session+".jsonl"))
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if offset > info.Size() {
		return nil, info.Size(), nil
	}
	data := make([]byte, transcriptChunkSize)
	n, err := f.ReadAt(data, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, 0, err
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	return data[:n], info.Size(), nil
}
