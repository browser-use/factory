package frontdesk

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	fileBriefMax = 3500
	issueCtxMax  = 600
	issueTTL     = 10 * time.Minute
)

// briefRef finds a brief file in factory-notes named in a worker's first message, like "Read ~/factory-notes/brief-x.md".
var briefRef = regexp.MustCompile(`~/factory-notes/([A-Za-z0-9._-]+\.md)`)

// issueRef finds a Factory Issue id in a brief: m:347, M347 or f:<finding id>.
var issueRef = regexp.MustCompile(`(?i)\b(m:\d{1,6}|m\d{2,6}|f:[0-9a-f]{6,})\b`)

// vagueAbout: an About that only points at instructions, or leaves a bare issue id unexplained.
var vagueAbout = regexp.MustCompile(`(?i)\b(instruction|markdown)[a-z ]* (note|file)\b|\bm:?\d{2,6}\b`)

// briefs reads what a worker was asked: its first message, and the brief file in factory-notes that message points to,
// with a plain description of every Factory Issue the brief names.
type briefs struct {
	notes    string // ~/factory-notes
	projects string // ~/.claude/projects
	issue    func(ctx context.Context, id string) (title, summary string, ok bool)

	mu     sync.Mutex
	loaded map[string]loadedBrief // session id -> brief, once its first message exists
}

type loadedBrief struct {
	text     string
	fromFile bool
}

func newBriefs(notes, projects string, issue func(context.Context, string) (string, string, bool)) *briefs {
	return &briefs{notes: notes, projects: projects, issue: issue, loaded: map[string]loadedBrief{}}
}

// load returns the worker's brief, and whether it was started from a brief file in factory-notes. A worker with no first
// message yet returns "" and is read again on the next call.
func (b *briefs) load(ctx context.Context, sessionID string) (string, bool) {
	if sessionID == "" {
		return "", false
	}
	b.mu.Lock()
	got, ok := b.loaded[sessionID]
	b.mu.Unlock()
	if ok {
		return got.text, got.fromFile
	}
	raw := firstMessage(b.projects, sessionID)
	first := trimTo(redact(raw), briefMax)
	if first == "" {
		return "", false
	}
	got = loadedBrief{text: first}
	settled := true // a missing brief file or a failed issue lookup is tried again on the next call
	if m := briefRef.FindStringSubmatch(raw); m != nil {
		if file, err := os.ReadFile(filepath.Join(b.notes, m[1])); err == nil {
			got = loadedBrief{text: trimTo(redact(string(file)), fileBriefMax), fromFile: true}
		} else {
			settled = false
		}
	}
	var issuesOK bool
	got.text, issuesOK = b.withIssues(ctx, got.text)
	if settled && issuesOK {
		b.mu.Lock()
		b.loaded[sessionID] = got
		b.mu.Unlock()
	}
	return got.text, got.fromFile
}

// withIssues appends what each Factory Issue named in the text is, so the model can explain it in plain words; ok is false
// when a lookup failed.
func (b *briefs) withIssues(ctx context.Context, text string) (out string, ok bool) {
	if b.issue == nil {
		return text, true
	}
	ok = true
	seen := map[string]bool{}
	for _, ref := range issueRef.FindAllString(text, -1) {
		id := strings.ToLower(ref)
		if !strings.Contains(id, ":") {
			id = "m:" + id[1:]
		}
		if seen[id] || len(seen) == 3 {
			continue
		}
		seen[id] = true
		if title, summary, found := b.issue(ctx, id); found {
			text += fmt.Sprintf("\n\nFactory issue %s: %s. %s", id, title, trimTo(summary, issueCtxMax))
		} else {
			ok = false
		}
	}
	return text, ok
}

// factoryIssues looks up Factory Issues with `factory issues list`, keeping the list for a few minutes.
func factoryIssues(bin string) func(context.Context, string) (string, string, bool) {
	var (
		mu      sync.Mutex
		fetched time.Time
		byID    map[string][2]string
	)
	return func(ctx context.Context, id string) (string, string, bool) {
		mu.Lock()
		defer mu.Unlock()
		if byID == nil || time.Since(fetched) > issueTTL {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, bin, "issues", "list", "--status", "all", "--limit", "500", "--json").Output()
			var list struct {
				Issues []struct{ ID, Title, Summary string } `json:"issues"`
			}
			if err != nil || json.Unmarshal(out, &list) != nil {
				return "", "", false // asked again on the next call
			}
			byID, fetched = map[string][2]string{}, time.Now()
			for _, i := range list.Issues {
				byID[strings.ToLower(i.ID)] = [2]string{i.Title, i.Summary}
			}
		}
		v, ok := byID[id]
		return v[0], v[1], ok
	}
}
