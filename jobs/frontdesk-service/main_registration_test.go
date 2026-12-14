package frontdesk

import (
	"bytes"
	"strings"
	"testing"
)

func TestUsageUsesSuppliedRegistrations(t *testing.T) {
	registrations := DefaultPlugins()
	var full, reduced bytes.Buffer
	printUsage(&full, registrations)
	printUsage(&reduced, registrations[:1])
	if !strings.Contains(full.String(), "disk-clean") || strings.Contains(reduced.String(), "disk-clean") {
		t.Fatalf("usage does not reflect supplied registrations: full=%q reduced=%q", full.String(), reduced.String())
	}
}
