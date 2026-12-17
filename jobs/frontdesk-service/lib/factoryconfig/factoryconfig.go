// Package factoryconfig reads factory.config, the few hooks and connections an
// install declares: how it deploys, rolls back and checks health, and its Slack.
//
// The file is JSON at ~/.config/factory/factory.config (FACTORY_CONFIG overrides
// the path). Secrets are never written in it: a field ending in _file names a file
// that holds the secret, which only the install's user can read.
package factoryconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

var (
	channelID   = regexp.MustCompile(`^[CG][A-Z0-9]{6,}$`)
	datadogSite = regexp.MustCompile(`^([a-z0-9]+\.)?(datadoghq\.(com|eu)|ddog-gov\.com)$`)
	repoName    = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	branchName  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]*$`)
	// workflowFile starts with a letter or digit, so neither a flag nor . or ..
	workflowFile = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*\.ya?ml$`)
)

// Config is the whole file. Every section is optional; a missing one turns its feature off.
type Config struct {
	Release *Release `json:"release,omitempty"`
	Health  *Health  `json:"health,omitempty"`
	Slack   *Slack   `json:"slack,omitempty"`
}

// Release names the repository and the commands that ship and undo a revision.
type Release struct {
	Repo     string `json:"repo"`
	Branch   string `json:"branch"`
	Deploy   Hook   `json:"deploy"`
	Rollback *Hook  `json:"rollback,omitempty"`
	// AutoRollback, when false, leaves a confirmed regression to a person. Unset means true when Rollback is set.
	AutoRollback *bool `json:"auto_rollback,omitempty"`
}

// Hook is either a shell command, run with SHA (and PREVIOUS_SHA) in its environment, or a GitHub
// Actions workflow in release.repo, dispatched on release.branch with inputs in which $SHA and
// $PREVIOUS_SHA are replaced; the hook succeeds when that run does.
type Hook struct {
	Command  string            `json:"command,omitempty"`
	Workflow string            `json:"workflow,omitempty"`
	Inputs   map[string]string `json:"inputs,omitempty"`
}

// Health says where the release watcher reads production health: a URL it probes, or one adapter.
type Health struct {
	URL          string   `json:"url,omitempty"`
	Datadog      *Datadog `json:"datadog,omitempty"`
	WatchMinutes int      `json:"watch_minutes,omitempty"`
}

// Datadog reads health from three metric queries in the install's own Datadog account.
type Datadog struct {
	Site       string `json:"site"` // datadoghq.com, us5.datadoghq.com, datadoghq.eu, ...
	APIKeyFile string `json:"api_key_file"`
	AppKeyFile string `json:"app_key_file"`
	Requests   string `json:"requests"`       // a count of requests, e.g. sum:trace.http.request.hits{service:shop}.as_count()
	Errors     string `json:"errors"`         // a count of failed requests, e.g. sum:trace.http.request.errors{service:shop}.as_count()
	LatencyP95 string `json:"latency_p95_ms"` // p95 latency in milliseconds, e.g. p95:trace.http.request{service:shop} * 1000; optional
}

// Slack is the install's own Slack app: its bot token's file and the channel ids it posts to, by purpose.
type Slack struct {
	TokenFile string            `json:"token_file"`
	Channels  map[string]string `json:"channels,omitempty"`
}

// Path is where the file is read from.
func Path(home string) string {
	if p := os.Getenv("FACTORY_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(home, ".config", "factory", "factory.config")
}

// Load reads and checks the file. A missing file is an empty Config, not an error. The file
// names commands the factory runs, so only its owner may be able to change it.
func Load(home string) (Config, error) {
	raw, err := readTrusted(Path(home))
	if raw == nil || err != nil {
		return Config{}, err
	}
	return Parse(raw, home)
}

// readTrusted reads the file only if no one but its owner, the install's user, can have changed
// it; a missing file reads as nil.
func readTrusted(path string) ([]byte, error) {
	raw, err := readPrivate(path, 0o022)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if errors.Is(err, errNotPrivate) {
		return nil, fmt.Errorf("factory.config: %s must be a file, not a link, that only you can change (chmod 600), in a directory only you can change (chmod go-w on it)", path)
	}
	return raw, err
}

var errNotPrivate = errors.New("not private")

// readPrivate reads a regular file that is ours, with none of the mode bits in deny, in a directory
// only we can change; it checks and reads the same open file, so the file cannot be swapped between.
// A link is refused: what it leads to could be changed by whoever can change any directory on the way.
func readPrivate(path string, deny os.FileMode) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0) //nolint:gosec // the install's own config or a secret file it names
	if errors.Is(err, syscall.ELOOP) {
		return nil, errNotPrivate
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&deny != 0 || !ownedByUs(info) || !ourDir(filepath.Dir(path)) {
		return nil, errNotPrivate
	}
	return io.ReadAll(f)
}

// ourDir says whether a directory is ours and no one else can add, remove or rename files in it.
func ourDir(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.IsDir() && info.Mode().Perm()&0o022 == 0 && ownedByUs(info)
}

// ownedByUs says whether the install's user owns the file, so nobody else can change its mode or contents.
func ownedByUs(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

// Parse decodes and checks the file's contents. Unknown fields are refused, so a typo is not silently ignored.
func Parse(raw []byte, home string) (Config, error) {
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return Config{}, errors.New("factory.config: must be a JSON object")
	}
	var c Config
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("factory.config: %w", err)
	}
	if dec.Decode(&struct{}{}) != io.EOF {
		return Config{}, errors.New("factory.config: more than one JSON value")
	}
	if err := c.check(home); err != nil {
		return Config{}, fmt.Errorf("factory.config: %w", err)
	}
	return c, nil
}

func (c *Config) check(home string) error {
	if r := c.Release; r != nil {
		if !repoName.MatchString(r.Repo) || !validBranch(r.Branch) {
			return errors.New("release needs repo (owner/name) and branch")
		}
		if err := r.Deploy.check("deploy"); err != nil {
			return err
		}
		if r.Rollback != nil {
			if err := r.Rollback.check("rollback"); err != nil {
				return err
			}
		}
		if r.AutoRollback != nil && *r.AutoRollback && r.Rollback == nil {
			return errors.New("release.auto_rollback needs release.rollback")
		}
	}
	if h := c.Health; h != nil {
		if (h.URL == "") == (h.Datadog == nil) {
			return errors.New("health needs exactly one of url and datadog")
		}
		if h.URL != "" {
			u, err := url.Parse(h.URL)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				return errors.New("health.url must be an http(s) URL")
			}
		}
		if d := h.Datadog; d != nil {
			if !datadogSite.MatchString(d.Site) {
				return errors.New("health.datadog.site must be a Datadog site such as datadoghq.com or us5.datadoghq.com")
			}
			if d.APIKeyFile == "" || d.AppKeyFile == "" || d.Requests == "" || d.Errors == "" {
				return errors.New("health.datadog needs api_key_file, app_key_file, requests and errors")
			}
			d.APIKeyFile, d.AppKeyFile = expandHome(d.APIKeyFile, home), expandHome(d.AppKeyFile, home)
		}
		if h.WatchMinutes != 0 && h.WatchMinutes < 15 {
			return errors.New("health.watch_minutes must be at least 15 (three 5-minute windows confirm a regression)")
		}
	}
	if s := c.Slack; s != nil {
		if s.TokenFile == "" {
			return errors.New("slack.token_file is required")
		}
		s.TokenFile = expandHome(s.TokenFile, home)
		for purpose, id := range s.Channels {
			if !channelID.MatchString(id) {
				return fmt.Errorf("slack.channels.%s must be a channel id (C or G then letters and digits), not %q", purpose, id)
			}
		}
	}
	return nil
}

func (h Hook) check(name string) error {
	switch {
	case (strings.TrimSpace(h.Command) == "") == (h.Workflow == ""):
		return fmt.Errorf("release.%s needs exactly one of command and workflow", name)
	case h.Workflow == "" && len(h.Inputs) > 0:
		return fmt.Errorf("release.%s.inputs go with a workflow", name)
	case h.Workflow != "" && !workflowFile.MatchString(h.Workflow):
		return fmt.Errorf("release.%s.workflow is a file name in .github/workflows, such as deploy.yml", name)
	}
	return nil
}

// AutoRollbackOn reports whether a confirmed regression runs the rollback hook without a person.
func (r Release) AutoRollbackOn() bool {
	return r.Rollback != nil && (r.AutoRollback == nil || *r.AutoRollback)
}

// Token reads the Slack bot token from its file, which must be private to the install's user.
func (s Slack) Token() (string, error) {
	token, err := Secret(s.TokenFile)
	if err != nil {
		return "", fmt.Errorf("slack token: %w", err)
	}
	return token, nil
}

// Secret reads a secret from a file that only its owner can read.
func Secret(path string) (string, error) {
	raw, err := readPrivate(path, 0o077)
	if errors.Is(err, errNotPrivate) {
		return "", fmt.Errorf("%s must be a file of yours, not a link, readable only by you (chmod 600), in a directory only you can change (chmod go-w on it)", path)
	}
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(raw))
	if value == "" {
		return "", fmt.Errorf("%s is empty", path)
	}
	return value, nil
}

func expandHome(p, home string) string {
	if p == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return p
}

// validBranch keeps to plain git branch names: safe characters, and no empty component, no
// component starting with "." or ending in ".lock", no ".." and no trailing ".".
func validBranch(b string) bool {
	if !branchName.MatchString(b) || strings.Contains(b, "..") || strings.HasSuffix(b, ".") {
		return false
	}
	for part := range strings.SplitSeq(b, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}
