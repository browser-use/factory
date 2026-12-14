package alerts

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/internal/atomicfile"
)

// The repeat-cause rule: once alertRepeatFalse alerts of one class closed false within
// alertRepeatWindow, the class's next cause starts one fix task, which stops it at its source, instead of another
// investigation. The alerts stay raised and shown: the fix task still answers each one.

const (
	alertRepeatWindow = 7 * 24 * time.Hour
	alertRepeatFalse  = 2
	alertDigestHour   = 21 // IST: the daily alert digest
	alertFixPrefix    = "alert-fix-"
)

// alertClassIDs are the parts of a title that differ between alerts of one class: run, task and key ids, ttys, counts.
var alertClassIDs = regexp.MustCompile(`\b[0-9a-f-]*[0-9][0-9a-f-]*\b`)

// alertClass is which alerts are the same false alarm when it repeats: one source and its title with the ids taken out.
func alertClass(a Alert) string {
	return a.Source + ": " + alertClassIDs.ReplaceAllString(a.Title, "#")
}

// repeatRuled says whether the rule covers an alert. A release watcher alert gates releases and rollbacks, and a test alert
// starts nothing, so both stay with their own handling.
func repeatRuled(a Alert, releaseSource string) bool {
	return (releaseSource == "" || a.Source != releaseSource) && !strings.HasPrefix(a.Key, "test:")
}

// falseRepeats is the alerts of class an investigation closed false within the window before now, oldest first.
func falseRepeats(all []Alert, class string, now time.Time) []Alert {
	var out []Alert
	for _, a := range all {
		if a.False && a.ClearedAt != nil && now.Sub(*a.ClearedAt) <= alertRepeatWindow && alertClass(a) == class {
			out = append(out, a)
		}
	}
	return out
}

// alertFixTaskID is the one fix task of a class.
func alertFixTaskID(class string) string {
	sum := sha256.Sum256([]byte(class))
	return alertFixPrefix + hex.EncodeToString(sum[:5])
}

// alertDigest summarizes alerts by class and lists the runs of digest-only scan notices: internal-scan by short id,
// metadata-output by full id, so its places can be read with factory_read.run_metadata_places.
func alertDigest(all []Alert, now time.Time, scanRuns map[string][]string) string {
	since := now.Add(-24 * time.Hour)
	raised, open, found, closedFalse := 0, 0, 0, 0
	byClass := map[string]int{}
	fixes := map[string]bool{}
	for _, a := range all {
		if a.RaisedAt.After(since) {
			raised++
			if a.ClearedAt == nil {
				open++
			}
		}
		if a.ClearedAt == nil || !a.ClearedAt.After(since) || a.Result == "" {
			continue
		}
		if a.False {
			closedFalse++
			byClass[alertClass(a)]++
		} else {
			found++
		}
		if strings.HasPrefix(a.Investigation, alertFixPrefix) {
			fixes[a.Investigation] = true
		}
	}
	classes := slices.Collect(maps.Keys(byClass))
	slices.SortFunc(classes, func(a, b string) int { return cmp.Or(byClass[b]-byClass[a], strings.Compare(a, b)) })
	var top []string
	for _, c := range classes[:min(len(classes), 5)] {
		top = append(top, fmt.Sprintf("%s ×%d", c, byClass[c]))
	}
	line := fmt.Sprintf("Alerts digest, 24 h: %d raised, %d still open; %d closed with a finding, %d closed false", raised, open, found, closedFalse)
	if len(top) > 0 {
		line += " (" + strings.Join(top, "; ") + ")"
	}
	if len(fixes) > 0 {
		line += fmt.Sprintf("; %d repeat-cause fix tasks", len(fixes))
	}
	if runs := scanRuns["internal-scan"]; len(runs) > 0 {
		short := make([]string, 0, 5)
		for _, run := range runs[:min(len(runs), 5)] {
			short = append(short, run[:min(len(run), 8)])
		}
		line += fmt.Sprintf("; internal-address scan notices from %d runs (digest only: runs %s)", len(runs), strings.Join(short, ", "))
	}
	if runs := scanRuns["metadata-output"]; len(runs) > 0 {
		line += fmt.Sprintf("; the metadata address only in tool output in %d runs (digest only: runs %s)", len(runs), strings.Join(runs[:min(len(runs), 10)], ", "))
	}
	return line
}

// digest sends the alert digest once a day from alertDigestHour IST; the marker file holds the last day told.
func (c *Checker) digest(ctx context.Context, all []Alert) error {
	now := c.Now().In(ist)
	day := now.Format("2006-01-02")
	if c.DigestMarker == "" || now.Hour() < alertDigestHour {
		return nil
	}
	marker := c.DigestMarker
	if raw, _ := os.ReadFile(marker); string(raw) == day { //nolint:gosec // The marker sits beside the configured inbox in the operator state directory.
		return nil
	}
	var scanRuns map[string][]string
	if c.DigestScanRuns != nil {
		var err error
		scanRuns, err = c.DigestScanRuns(ctx, now.Add(-24*time.Hour), now)
		if err != nil {
			return err
		}
	}
	if err := atomicfile.Write(marker, []byte(day)); err != nil { // first: a failed write must not repeat the line every minute
		return err
	}
	line, _ := json.Marshal(map[string]string{"kind": "alerts-digest", "text": alertDigest(all, now, scanRuns), "at": now.Format(time.RFC3339)}) //nolint:errchkjson // Strings only.
	if err := c.TellMain(line); err != nil {
		return errors.Join(err, os.Remove(marker)) // the next pass tries again
	}
	return nil
}
