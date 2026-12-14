package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

// Linker ties a worker's pull requests to its task. A pull request counts only when the worker's own transcript shows a
// `gh pr create` call whose result prints exactly one pull request URL, so a command that also shows another pull request links nothing; nothing is matched by name or guessed.
type Linker struct {
	cfg     LinkerConfig
	host    factory.Host
	pullURL *regexp.Regexp

	mu    sync.Mutex
	scans map[string]*prScan  // by transcript path
	found map[string]searched // a session's transcripts, by session id
}

// searched is the result of one search for a session's transcripts.
type searched struct {
	paths []string
	at    time.Time
}

type LinkerConfig struct {
	AlternatePullHost string
	Flatten           func(json.RawMessage) string
}

func NewLinker(cfg LinkerConfig, host factory.Host) *Linker {
	hosts := `github\.com`
	if cfg.AlternatePullHost != "" {
		hosts += "|" + regexp.QuoteMeta(cfg.AlternatePullHost)
	}
	return &Linker{cfg: cfg, host: host, scans: map[string]*prScan{}, found: map[string]searched{},
		pullURL: regexp.MustCompile(`https?://(?:` + hosts + `)/([A-Za-z0-9_-][A-Za-z0-9_.-]*/[A-Za-z0-9_-][A-Za-z0-9_.-]*)/pull/(\d+)\b`)}
}

// A search lists every project folder and the session list is read every few seconds, so a search is kept: a session
// with no transcript yet is looked for again after missingAgain, well before it can open a pull request; one with
// transcripts after foundAgain, in case another appears.
const (
	missingAgain = 15 * time.Second
	foundAgain   = 10 * time.Minute
)

// forget drops what is remembered about sessions no longer listed.
func (k *Linker) forget(agents []factory.WorkerSession) {
	listed := map[string]bool{}
	for _, ag := range agents {
		listed[ag.SessionID] = true
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for id := range k.found {
		if !listed[id] {
			delete(k.found, id)
		}
	}
}

// transcripts is a session's transcripts, from the last search while it is recent enough: searching on every read of
// the session list was most of the service's CPU.
func (k *Linker) transcripts(ctx context.Context, sessionID string) []string {
	k.mu.Lock()
	last, ok := k.found[sessionID]
	k.mu.Unlock()
	again := missingAgain
	if len(last.paths) > 0 {
		again = foundAgain
	}
	if ok && time.Since(last.at) < again {
		return last.paths
	}
	var paths []string
	cursor := ""
	for {
		page, next, err := k.host.GitHubTranscriptSessions(ctx, sessionID, cursor)
		if err != nil {
			return nil
		}
		paths = append(paths, page...)
		if next == "" {
			break
		}
		cursor = next
	}
	k.mu.Lock()
	k.found[sessionID] = searched{paths, time.Now()}
	k.mu.Unlock()
	return paths
}

var (
	ghPRCreate = regexp.MustCompile(`\bgh\b.*?\bpr\s+create\b`) // also gh -R owner/repo pr create
)

// prScan reads one transcript incrementally, so a long session is not parsed again on every append.
type prKey struct {
	repo string
	n    int
}

type prScan struct {
	pullURL *regexp.Regexp
	flatten func(json.RawMessage) string
	pending []prKey // found but not linked yet, kept until the write succeeds
	offset  int64
	creates map[string]bool // tool_use ids of gh pr create calls still waiting for their result
}

// read returns the pull requests that gh pr create calls printed and that are not linked yet.
func (s *prScan) read(ctx context.Context, host factory.Host, session, id string) ([]prKey, error) {
	var raw []byte
	offset := s.offset
	for {
		chunk, size, err := host.GitHubTranscriptChunk(ctx, session, id, offset)
		if err != nil {
			return nil, err
		}
		if size < offset {
			s.offset = 0
			offset = 0
			raw = nil
			continue
		}
		raw = append(raw, chunk...)
		offset += int64(len(chunk))
		if len(chunk) == 0 || offset >= size {
			break
		}
	}
	end := bytes.LastIndexByte(raw, '\n') + 1
	s.offset += int64(end)
	s.pending = append(s.pending, s.scan(raw[:end])...)
	return s.pending, nil
}

func (s *prScan) scan(raw []byte) []prKey {
	var out []prKey
	for _, ln := range bytes.Split(raw, []byte("\n")) {
		var l struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(ln, &l) != nil {
			continue
		}
		var blocks []struct {
			Type      string          `json:"type"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			ToolUseID string          `json:"tool_use_id"`
			IsError   bool            `json:"is_error"`
			Content   json.RawMessage `json:"content"`
		}
		if json.Unmarshal(l.Message.Content, &blocks) != nil {
			continue
		}
		for _, b := range blocks {
			switch b.Type {
			case "tool_use":
				var in struct {
					Command string `json:"command"`
				}
				if b.Name == "Bash" && json.Unmarshal(b.Input, &in) == nil && ghPRCreate.MatchString(in.Command) {
					s.creates[b.ID] = true
				}
			case "tool_result":
				if !s.creates[b.ToolUseID] {
					continue
				}
				delete(s.creates, b.ToolUseID)
				if b.IsError {
					continue
				}
				urls := map[prKey]bool{}
				for _, m := range s.pullURL.FindAllStringSubmatch(s.flatten(b.Content), -1) {
					if n, err := strconv.Atoi(m[2]); err == nil {
						urls[prKey{m[1], n}] = true
					}
				}
				if len(urls) == 1 { // more than one is ambiguous
					for k := range urls {
						out = append(out, k)
					}
				}
			}
		}
	}
	return out
}

// sync links the pull requests each worker opened to its task. Permanent sessions open pull requests for many tasks, and a
// session that has been on several tasks (finished ones count) cannot say which one a pull request is for, so neither is linked.
func (k *Linker) sync(ctx context.Context, agents []factory.WorkerSession) error {
	permanent, err := k.host.PermanentSessions()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	all, err := k.host.ListTasks(context.WithoutCancel(ctx))
	if err != nil {
		return err
	}
	bySession := map[string][]factory.TaskSummary{}
	for _, t := range all {
		if t.Session != "" {
			bySession[t.Session] = append(bySession[t.Session], t)
		}
	}
	latest := map[string]factory.WorkerSession{}
	for _, ag := range agents {
		if old, ok := latest[ag.Name]; !ok || ag.StartedAt >= old.StartedAt {
			latest[ag.Name] = ag
		}
	}
	k.forget(agents)
	for name, ag := range latest {
		tasks := bySession[name]
		if len(tasks) != 1 || permanent[name] || ag.SessionID == "" {
			continue
		}
		for _, p := range k.transcripts(ctx, ag.SessionID) {
			k.mu.Lock()
			scanID := ag.SessionID + ":" + p
			sc := k.scans[scanID]
			if sc == nil {
				sc = &prScan{pullURL: k.pullURL, flatten: k.cfg.Flatten, creates: map[string]bool{}}
				k.scans[scanID] = sc
			}
			opened, err := sc.read(ctx, k.host, ag.SessionID, p)
			if errors.Is(err, os.ErrNotExist) {
				delete(k.found, ag.SessionID) // moved: the next read searches again
			}
			k.mu.Unlock()
			if err != nil {
				continue
			}
			for _, key := range opened {
				if err := k.host.LinkWorkerPullRequest(context.WithoutCancel(ctx), tasks[0].ID, name, factory.PullRequest{Repo: key.repo, Number: key.n}); err != nil {
					return err
				}
				k.mu.Lock()
				sc.pending = slices.DeleteFunc(sc.pending, func(p prKey) bool { return p == key })
				k.mu.Unlock()
			}
		}
	}
	return nil
}

func (k *Linker) Follow(ctx context.Context, agents []factory.WorkerSession) {
	if err := k.sync(ctx, agents); err != nil && ctx.Err() == nil {
		slog.Error(fmt.Sprintf("link worker PRs: %v", err))
	}
}
