package frontdesk

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// A skill's header says how a session that runs it starts: `model:` (opus, sonnet, or inherit for skills that are only loaded
// by other sessions) and `connectors:`, a flow list of what it uses. Launch denies every MCP connector the list leaves out, so a
// session starts without the tool descriptions it never calls. Connectors with no MCP server (github, aws, ...) only document.

var launchModels = map[string]string{"opus": "claude-opus-5-5", "sonnet": "claude-sonnet-5-5", "inherit": ""}

// connectorServers maps a header connector to the MCP servers it allows.
var connectorServers = map[string][]string{
	"datadog":              {"datadog"},
	"grafana":              {"grafana"},
	"work-access-gmail":    {"work-access"},
	"work-access-social":   {"work-access"},
	"work-access-pipeline": {"work-access"},
	"cloud-api":            {"product-api", "product-api-production"},
}

// documentedConnectors are valid header connectors that launch does not gate.
var documentedConnectors = []string{"github", "aws", "aws-read", "slack", "slack-bot", "prod-db-read", "crosstalk", "hosted-browser", "discord-bot"}

type skillHeader struct {
	model      string
	connectors []string
}

// readSkillHeader reads model: and connectors: from a SKILL.md front matter.
func readSkillHeader(path string) (skillHeader, error) {
	f, err := os.Open(path) //nolint:gosec // Skill paths come from the factory's own skills folder.
	if err != nil {
		return skillHeader{}, err
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	var h skillHeader
	var hasModel, hasConnectors, closed bool
	for n := 0; sc.Scan(); n++ {
		line := sc.Text()
		if n == 0 {
			if line != "---" {
				return h, errors.New("no front matter")
			}
			continue
		}
		if line == "---" {
			closed = true
			break
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch key {
		case "model":
			h.model, hasModel = val, true
		case "connectors":
			hasConnectors = true
			if !strings.HasPrefix(val, "[") || !strings.HasSuffix(val, "]") {
				return h, fmt.Errorf("connectors must be a flow list like [datadog, grafana], got %q", val)
			}
			if inner := strings.TrimSpace(val[1 : len(val)-1]); inner != "" {
				for c := range strings.SplitSeq(inner, ",") {
					if c = strings.TrimSpace(c); c == "" {
						return h, fmt.Errorf("connectors has an empty entry: %q", val)
					}
					h.connectors = append(h.connectors, c)
				}
			}
		}
	}
	if err := sc.Err(); err != nil {
		return h, err
	}
	if !closed {
		return h, errors.New("front matter has no closing ---")
	}
	if !hasModel || !hasConnectors {
		return h, errors.New("front matter needs model: and connectors:")
	}
	if _, ok := launchModels[h.model]; !ok {
		return h, fmt.Errorf("model %q is not opus, sonnet or inherit", h.model)
	}
	for _, c := range h.connectors {
		if _, ok := connectorServers[c]; !ok && !slices.Contains(documentedConnectors, c) {
			return h, fmt.Errorf("unknown connector %q", c)
		}
	}
	return h, nil
}

// deniedServers is every mapped MCP server the header does not allow, sorted.
func (h skillHeader) deniedServers() []string {
	allowed := map[string]bool{}
	for _, c := range h.connectors {
		for _, s := range connectorServers[c] {
			allowed[s] = true
		}
	}
	var denied []string
	for _, servers := range connectorServers {
		for _, s := range servers {
			if !allowed[s] && !slices.Contains(denied, s) {
				denied = append(denied, s)
			}
		}
	}
	slices.Sort(denied)
	return denied
}

// launchArgs is the model and settings flags for a session of skill: the base settings file (optional) plus the denied
// connectors, written to ~/.local/state/frontdesk-service/launch/<skill>.json so the command line stays stable across starts.
// A desk (its id; empty for any other session) that has its own account router key (desk_accounts.go) also gets the proxy
// environment that carries it, in its own file, <skill>+desk-<id>.json, whose path stays the same once it exists.
func launchArgs(home, skill, base, desk string) ([]string, error) {
	h, err := readSkillHeader(filepath.Join(home, "factory-live", "skills", skill, "SKILL.md"))
	if err != nil {
		return nil, fmt.Errorf("skill %s: %w", skill, err)
	}
	settings := map[string]any{}
	if base != "" {
		raw, err := os.ReadFile(base) //nolint:gosec // The base settings path comes from the operator.
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &settings); err != nil {
			return nil, fmt.Errorf("%s: %w", base, err)
		}
	}
	var deny []map[string]string
	for _, s := range h.deniedServers() {
		deny = append(deny, map[string]string{"serverName": s})
	}
	if len(deny) > 0 {
		settings["deniedMcpServers"] = deny
	}
	deskFile := false
	if desk != "" {
		env, err := deskProxyEnv(home, desk)
		if err != nil {
			// the shared settings still start the desk, on the shared order
			_, _ = fmt.Fprintf(os.Stderr, "launch-args: desk %s keeps the shared account order: %v\n", desk, err)
		} else if env != nil {
			if old, ok := settings["env"].(map[string]any); ok {
				for k, v := range old {
					if _, set := env[k]; !set {
						env[k] = v
					}
				}
			}
			settings["env"], deskFile = env, true
		}
	}
	var args []string
	if m := launchModels[h.model]; m != "" {
		args = append(args, "--model", m)
	}
	if len(settings) == 0 {
		return args, nil
	}
	dir := filepath.Join(home, ".local", "state", "frontdesk-service", "launch")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	name := skill
	if base != "" {
		name += "+" + strings.TrimSuffix(filepath.Base(base), ".json")
	}
	if deskFile {
		name += "+desk-" + desk
	}
	path := filepath.Join(dir, name+".json")
	raw, _ := json.Marshal(settings)                                             //nolint:errchkjson // Settings decoded from JSON plus string maps.
	if old, err := os.ReadFile(path); err != nil || string(old) != string(raw) { //nolint:gosec // Path built above.
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			return nil, err
		}
	}
	return append(args, "--settings", path), nil
}

// runLaunchArgsCommand is `frontdesk-service launch-args <skill> [base settings file]`: prints the flags one per line, for the
// watchdog.
func runLaunchArgsCommand(home string, args []string, out io.Writer) error {
	desk := ""
	if len(args) >= 2 && args[0] == "--desk" {
		id, ok := deskOfSession(args[1])
		if !ok {
			return fmt.Errorf("%q is not a desk session", args[1])
		}
		desk, args = id, args[2:]
	}
	if len(args) < 1 || len(args) > 2 {
		return errors.New("usage: frontdesk-service launch-args [--desk <desk session name>] <skill> [base settings file]")
	}
	base := ""
	if len(args) == 2 {
		base = args[1]
	}
	flags, err := launchArgs(home, args[0], base, desk)
	if err != nil {
		return err
	}
	for _, f := range flags {
		_, _ = fmt.Fprintln(out, f)
	}
	return nil
}
