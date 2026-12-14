package frontdesk

import "testing"

func TestRegisteredWorkerProfiles(t *testing.T) {
	for _, tc := range []struct {
		args []string
		ok   bool
	}{
		{[]string{"plugins/slack", slackCLI}, true},
		{[]string{"plugins/slack", slackDaemon}, true},
		{nil, false},
		{[]string{"unknown"}, false},
	} {
		worker, profile, ok := registeredWorker(DefaultPlugins(), tc.args)
		if ok != tc.ok {
			t.Errorf("registeredWorker(DefaultPlugins(), %q) success = %v, want %v", tc.args, ok, tc.ok)
		}
		if ok && (worker == nil || worker.serve == nil || (len(tc.args) == 2 && profile != tc.args[1])) {
			t.Errorf("registeredWorker(DefaultPlugins(), %q) returned invalid handler or profile", tc.args)
		}
	}
}
