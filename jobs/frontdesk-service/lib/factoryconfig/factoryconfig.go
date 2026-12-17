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
)

var (
	channelID = regexp.MustCompile(`^[CG][A-Z0-9]{6,}$`)
	repoName  = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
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

// Hook is a shell command. It runs with SHA (and, for a rollback, PREVIOUS_SHA) in its environment.
type Hook struct {
	Command string `json:"command"`
}

// Health says where the release watcher reads production health. URL is the default signal.
type Health struct {
	URL          string `json:"url,omitempty"`
	WatchMinutes int    `json:"watch_minutes,omitempty"`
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
	path := Path(home)
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, err
	}
	if info.Mode().Perm()&0o022 != 0 {
		return Config{}, fmt.Errorf("factory.config: %s must be writable only by its owner (chmod 600)", path)
	}
	raw, err := os.ReadFile(path) //nolint:gosec // the install's own config path
	if err != nil {
		return Config{}, err
	}
	return Parse(raw, home)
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
		if !repoName.MatchString(r.Repo) || r.Branch == "" {
			return errors.New("release needs repo (owner/name) and branch")
		}
		if strings.TrimSpace(r.Deploy.Command) == "" {
			return errors.New("release.deploy.command is required")
		}
		if r.Rollback != nil && strings.TrimSpace(r.Rollback.Command) == "" {
			return errors.New("release.rollback.command is empty")
		}
		if r.AutoRollback != nil && *r.AutoRollback && r.Rollback == nil {
			return errors.New("release.auto_rollback needs release.rollback")
		}
	}
	if h := c.Health; h != nil {
		u, err := url.Parse(h.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return errors.New("health.url must be an http(s) URL")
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

// AutoRollbackOn reports whether a confirmed regression runs the rollback hook without a person.
func (r Release) AutoRollbackOn() bool {
	return r.Rollback != nil && (r.AutoRollback == nil || *r.AutoRollback)
}

// Token reads the Slack bot token from its file, which must be private to the install's user.
func (s Slack) Token() (string, error) {
	info, err := os.Stat(s.TokenFile)
	if err != nil {
		return "", fmt.Errorf("slack token: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("slack token: %s is not a regular file", s.TokenFile)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("slack token: %s must be readable only by its owner (chmod 600)", s.TokenFile)
	}
	raw, err := os.ReadFile(s.TokenFile)
	if err != nil {
		return "", fmt.Errorf("slack token: %w", err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return "", fmt.Errorf("slack token: %s is empty", s.TokenFile)
	}
	return token, nil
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
