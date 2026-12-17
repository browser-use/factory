package frontdesk

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// Expectations are from origin/main's plugin_switch.go.
func TestRegisteredProcessPolicyParity(t *testing.T) {
	cases := []struct {
		id           string
		parseProcess bool
		refusal      string
	}{
		{"plugins/crosstalk", false, "process mode is unsupported"},
		{"plugins/slack", true, ""},
		{"plugins/usage", false, "process mode is unsupported"},
		{"plugins/exevms", false, "process mode is unsupported"},
		{"plugins/github", false, "process mode is unsupported"},
		{"plugins/alerts", false, "process mode is unsupported"},
		{"plugins/release", false, "process mode is unsupported"},
	}
	var ids, registered []string
	for _, tc := range cases {
		ids = append(ids, tc.id)
	}
	for _, registration := range DefaultPlugins() {
		registered = append(registered, registration.descriptor.Name)
	}
	sort.Strings(ids)
	sort.Strings(registered)
	if !reflect.DeepEqual(ids, registered) {
		t.Fatalf("registered IDs = %v, want %v", registered, ids)
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			for _, mode := range []string{"in-process", "process"} {
				config := fmt.Sprintf("[plugins.%q]\nmode = %q\n", tc.id, mode)
				got, err := parseFactoryModes(DefaultPlugins(), "fixture", strings.NewReader(config))
				wantErr := ""
				if mode == "process" && !tc.parseProcess {
					wantErr = "factory switch fixture:2: process mode is unsupported for " + tc.id
				}
				if errorText(err) != wantErr {
					t.Errorf("parse %s error = %q, want %q", mode, errorText(err), wantErr)
				}
				if wantErr == "" && !reflect.DeepEqual(got, map[string]string{tc.id: mode}) {
					t.Errorf("parse %s = %v", mode, got)
				}
				calls := 0
				err = admitFactoryProcesses(DefaultPlugins(), context.Background(), map[string]string{tc.id: mode}, func(context.Context) error { calls++; return nil })
				wantErr = ""
				wantCalls := 0
				if mode == "process" {
					if tc.refusal != "" {
						wantErr = tc.id + ": process mode refused: " + tc.refusal
					} else {
						wantCalls = 1
					}
				}
				if errorText(err) != wantErr || calls != wantCalls {
					t.Errorf("admit %s error = %q, preflights = %d; want %q, %d", mode, errorText(err), calls, wantErr, wantCalls)
				}
			}
		})
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestModeWorkerAndCommandUseSelectedRegistrations(t *testing.T) {
	all := DefaultPlugins()
	selected := all[:1]
	if _, err := parseFactoryModes(selected, "fixture", strings.NewReader("[plugins.\"plugins/exevms\"]\n")); err == nil {
		t.Fatal("unselected plugin accepted")
	}
	if _, _, ok := registeredWorker(selected, []string{"plugins/exevms"}); ok {
		t.Fatal("unselected worker accepted")
	}
	if got := factoryCLIPluginID(selected, "slack"); got != "plugins/slack" {
		t.Fatalf("slack owner = %q", got)
	}
	if got := factoryCLIPluginID(selected, "disk-clean"); got != "" {
		t.Fatalf("unselected owner = %q", got)
	}
	selected[0].policy = ProcessPolicy{Refusal: "selected policy"}
	if got := pluginProcessRefusal(selected, "plugins/slack"); got != "selected policy" {
		t.Fatalf("refusal = %q", got)
	}
	selected[0].worker = nil
	if _, _, ok := registeredWorker(selected, []string{"plugins/slack", slackCLI}); ok {
		t.Fatal("removed worker accepted")
	}
}
