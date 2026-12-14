package frontdesk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var pluginTable = regexp.MustCompile(`^\[plugins\.(?:"([a-z]+/[a-z]+)"|'([a-z]+/[a-z]+)')\][\t ]*(?:#.*)?$`)
var pluginMode = regexp.MustCompile(`^mode[\t ]*=[\t ]*(?:"(in-process|process)"|'(in-process|process)')[\t ]*(?:#.*)?$`)

func factoryConfigPath(home string) string {
	if path := os.Getenv("FRONTDESK_FACTORY_CONFIG"); path != "" {
		return path
	}
	return filepath.Join(home, ".config", "frontdesk-service", "factory.toml")
}

func findModeRegistration(registrations []Registration, id string) (Registration, bool) {
	for _, registration := range registrations {
		if registration.descriptor.Name == id {
			return registration, true
		}
	}
	return Registration{}, false
}

func registeredProcessPolicy(registrations []Registration, id string) (ProcessPolicy, bool) {
	if registration, ok := findModeRegistration(registrations, id); ok {
		return registration.policy, true
	}
	return ProcessPolicy{Refusal: "process mode is unsupported"}, false
}

func knownFactoryPlugin(registrations []Registration, id string) bool {
	_, known := registeredProcessPolicy(registrations, id)
	return known
}

func loadFactoryModes(registrations []Registration, path string) (map[string]string, error) {
	file, err := os.DirFS(filepath.Dir(path)).Open(filepath.Base(path))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("factory switch: %w", err)
	}
	defer func() { _ = file.Close() }()
	return parseFactoryModes(registrations, path, file)
}

func loadDaemonFactoryModes(registrations []Registration, ctx context.Context, home string) (map[string]string, error) {
	modes, err := loadFactoryModes(registrations, factoryConfigPath(home))
	if err != nil {
		return nil, err
	}
	if err := admitFactoryProcesses(registrations, ctx, modes, requireQualifiedPluginLauncher); err != nil {
		return nil, err
	}
	return modes, nil
}

func parseFactoryModes(registrations []Registration, path string, file io.Reader) (map[string]string, error) {
	const limit = 16 << 10
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) > limit || !utf8.Valid(data) {
		return nil, fmt.Errorf("factory switch %s: expected UTF-8 config of at most %d bytes", path, limit)
	}
	modes := make(map[string]string)
	var id string
	for index, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		problem := func(reason string) (map[string]string, error) {
			return nil, fmt.Errorf("factory switch %s:%d: %s", path, index+1, reason)
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if match := pluginTable.FindStringSubmatch(line); match != nil {
			name := match[1] + match[2]
			if !knownFactoryPlugin(registrations, name) {
				return problem("unknown plugin " + name)
			}
			if _, exists := modes[name]; exists {
				return problem("duplicate plugin table " + name)
			}
			id = name
			modes[id] = "in-process"
			continue
		}
		match := pluginMode.FindStringSubmatch(line)
		if match == nil || id == "" {
			return problem(`expected [plugins."<id>"] table or mode = "in-process" / "process"`)
		}
		mode := match[1] + match[2]
		policy, _ := registeredProcessPolicy(registrations, id)
		if mode == "process" && !policy.ParseProcess {
			return problem("process mode is unsupported for " + id)
		}
		modes[id] = mode
		id = ""
	}
	return modes, nil
}

func pluginProcessRefusal(registrations []Registration, id string) string {
	policy, _ := registeredProcessPolicy(registrations, id)
	return policy.Refusal
}

func admitFactoryProcesses(registrations []Registration, ctx context.Context, modes map[string]string, preflight func(context.Context) error) error {
	var allowed []string
	var refused []error
	for _, id := range slices.Sorted(maps.Keys(modes)) {
		if modes[id] != "process" {
			continue
		}
		if reason := pluginProcessRefusal(registrations, id); reason != "" {
			refused = append(refused, fmt.Errorf("%s: process mode refused: %s", id, reason))
		} else {
			allowed = append(allowed, id)
		}
	}
	if len(allowed) != 0 && len(refused) == 0 {
		if err := preflight(ctx); err != nil {
			return fmt.Errorf("%s: process mode refused: launcher preflight failed: %w", strings.Join(allowed, ", "), err)
		}
	}
	return errors.Join(refused...)
}

var factoryCLIPreflight = requireQualifiedPluginLauncher

func factoryCLIPluginID(registrations []Registration, command string) string {
	for _, registration := range registrations {
		if slices.Contains(registration.descriptor.Commands, command) {
			return registration.descriptor.Name
		}
	}
	return ""
}

func factoryCLIProcessEnabled(registrations []Registration, ctx context.Context, home, id string) (bool, error) {
	if pluginProcessRefusal(registrations, id) != "" {
		return false, nil
	}
	modes, err := loadFactoryModes(registrations, factoryConfigPath(home))
	requested := err == nil && modes[id] == "process"
	if !requested {
		return false, nil
	}
	if err := factoryCLIPreflight(ctx); err != nil {
		return false, fmt.Errorf("%s: launcher preflight failed: %w", id, err)
	}
	return true, nil
}
