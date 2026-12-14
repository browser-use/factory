package alerts

import (
	"slices"
	"testing"
	"time"
)

func TestAlertDigestInternalScanNotices(t *testing.T) {
	now := time.Now()
	base := "Alerts digest, 24 h: 0 raised, 0 still open; 0 closed with a finding, 0 closed false"
	if got := alertDigest(nil, now, nil); got != base {
		t.Fatalf("digest with no notices = %q", got)
	}
	runs := map[string][]string{"internal-scan": {"ab12cd34-0000-4000-8000-00000000000a", "00000001", "00000002", "00000003", "00000004", "00000005"}}
	want := base + "; internal-address scan notices from 6 runs (digest only: runs ab12cd34, 00000001, 00000002, 00000003, 00000004)"
	if got := alertDigest(nil, now, runs); got != want {
		t.Fatalf("digest with notices = %q, want %q", got, want)
	}
	runs["metadata-output"] = []string{"00000007-0000-4000-8000-abcde0000001"}
	want += "; the metadata address only in tool output in 1 runs (digest only: runs 00000007-0000-4000-8000-abcde0000001)"
	if got := alertDigest(nil, now, runs); got != want {
		t.Fatalf("digest with metadata-output = %q, want %q", got, want)
	}
}

func TestAlertClassDropsIDs(t *testing.T) {
	same := [][2]Alert{
		{{Source: "Security watch", Title: "Sandbox events showed the AWS metadata address: run 00000008-0000-4000-8000-abcde0000002"},
			{Source: "Security watch", Title: "Sandbox events showed the AWS metadata address: run 00000009-0000-4000-8000-abcde0000003"}},
		{{Source: "Security watch", Title: "Interactive shell on example-vm: pts/1"}, {Source: "Security watch", Title: "Interactive shell on example-vm: pts/2"}},
		{{Source: "Security watch", Title: "GuardDuty finding, severity 8.0: UnauthorizedAccess:Runtime/MetadataDNSRebind"},
			{Source: "Security watch", Title: "GuardDuty finding, severity 5.0: UnauthorizedAccess:Runtime/MetadataDNSRebind"}},
	}
	for _, p := range same {
		if alertClass(p[0]) != alertClass(p[1]) {
			t.Errorf("%q and %q differ", alertClass(p[0]), alertClass(p[1]))
		}
	}
	differ := [][2]Alert{
		{{Source: "Security watch", Title: "Sandbox events showed the AWS metadata address: run 1"}, {Source: "Security watch", Title: "Sandbox events showed an AWS access key id: run 1"}},
		{{Source: "Security watch", Title: "GuardDuty finding, severity 8.0: UnauthorizedAccess:Runtime/MetadataDNSRebind"},
			{Source: "Security watch", Title: "GuardDuty finding, severity 2.0: Discovery:IAMUser/AnomalousBehavior"}},
		{{Source: "Alerts", Title: "x"}, {Source: "Security watch", Title: "x"}},
	}
	for _, p := range differ {
		if alertClass(p[0]) == alertClass(p[1]) {
			t.Errorf("%q: one class", alertClass(p[0]))
		}
	}
}

func TestFalseRepeatsUseRecentClosedFalseAlertsOfTheSameClass(t *testing.T) {
	now := time.Now()
	weekAgo, tooOld := now.Add(-7*24*time.Hour), now.Add(-8*24*time.Hour)
	all := []Alert{
		{ID: "boundary", Source: "checks", Title: "Check 1", False: true, ClearedAt: &weekAgo},
		{ID: "old", Source: "checks", Title: "Check 2", False: true, ClearedAt: &tooOld},
		{ID: "open", Source: "checks", Title: "Check 3", False: true},
		{ID: "real", Source: "checks", Title: "Check 4", ClearedAt: &now},
		{ID: "different", Source: "other", Title: "Check 5", False: true, ClearedAt: &now},
		{ID: "recent", Source: "checks", Title: "Check 6", False: true, ClearedAt: &now},
	}
	var ids []string
	for _, alert := range falseRepeats(all, "checks: Check #", now) {
		ids = append(ids, alert.ID)
	}
	if !slices.Equal(ids, []string{"boundary", "recent"}) {
		t.Fatalf("false repeats = %v", ids)
	}
}

func TestRepeatRuleExcludesTestAlerts(t *testing.T) {
	if repeatRuled(Alert{Source: "checks", Key: "test:sample"}, "release") {
		t.Fatal("a test alert is repeat-ruled")
	}
}
