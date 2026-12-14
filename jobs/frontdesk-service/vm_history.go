package frontdesk

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

// History defines the host application's event vocabulary for task VM decisions.
type History struct {
	ParseStored                            func(string) (time.Time, error)
	NamesLegacyIssue, AllowedRecord        func(string) bool
	LegacyWaitCutoff                       time.Time
	EventDone, EventCancelled, EventNoNote string
	IssueRaised, IssueResolved             int
}

// deployRecord is the tracker's Deployed event: its parts, joined with " and ", always in this order.
const deployRecord = `Deployed: (production deployment|production release( and dashboard backend production deploy)?( and dashboard frontend Vercel production deploy)?|dashboard backend production deploy( and dashboard frontend Vercel production deploy)?|dashboard frontend Vercel production deploy)`

var (
	finishPrefixes = []string{"Deploy dashboard production", "Merged and deployed by frontdesk-deploy", "Merged and in the shared checkout"}
	finishExact    = regexp.MustCompile(`^(\S+#\d+ deployed, run \S+|` + deployRecord + `)$`)
	checksLine     = regexp.MustCompile(`^Checks (passed|failed) on (#\d+ \([0-9a-f]+\)|[0-9a-f]+)$`)
	waitLine       = regexp.MustCompile(`^Waiting until \d\d:\d\d IST \d{1,2} [A-Z][a-z]{2}: `) // setWait's record; a wait still ahead holds through task_waits
	repoMerged     = regexp.MustCompile(`^\S+#\d+ merged$|^\S+ #\d+ now has tested-in-staging$`)
	allowedExact   = map[string]bool{
		"Verified on staging (label tested-in-staging)": true,
		"Session ended; card closed":                    true,
		"Marked done":                                   true,
		"Marked cancelled":                              true,
	}
)

// FinishRecord is rule step 4's list of events that record a finished deploy.
func FinishRecord(text string) bool {
	for _, p := range finishPrefixes {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	return finishExact.MatchString(text)
}

// allowedAfterFinish is rule step 5's list of events that may follow a finish without holding the VM.
func (h History) allowedAfterFinish(text string) bool {
	return FinishRecord(text) || strings.HasPrefix(text, "PR merged:") || strings.HasPrefix(text, "PR opened:") || waitLine.MatchString(text) ||
		checksLine.MatchString(text) || strings.HasSuffix(strings.ToLower(text), "closed by front desk") ||
		allowedExact[text] || h.AllowedRecord(text) || repoMerged.MatchString(text)
}

// oldWaitMark is migrateIssues' issue mark on a setWait record written before -issue existed (#248), which counts as no mark.
func (h History) oldWaitMark(issue int, text string, at time.Time) bool {
	return issue == h.IssueRaised && waitLine.MatchString(text) && at.Before(h.LegacyWaitCutoff)
}

// readFacts judges the task history in the transaction that supplied the initial facts.
func (h History) readFacts(ctx context.Context, tx dbReader, f vmFacts, allDeployed bool, now time.Time) (vmFacts, error) {
	id := f.Task
	var wait sql.NullString
	switch err := tx.QueryRowContext(ctx, "SELECT until FROM task_waits WHERE task_id = ?", id).Scan(&wait); {
	case err == sql.ErrNoRows:
	case err != nil:
		return vmFacts{}, err
	default:
		until, perr := time.Parse(time.RFC3339, wait.String)
		if perr != nil {
			return vmFacts{}, fmt.Errorf("wait time %q: %w", wait.String, perr)
		}
		if until.After(now) {
			f.Holds = append(f.Holds, factory.TaskHold{Kind: factory.HoldDeclaredWait, Until: wait.String})
		}
	}

	type event struct {
		id         int64
		at         time.Time
		text, kind string
		issue      int
	}
	var events []event
	rows, err := tx.QueryContext(ctx, "SELECT id, at, text, kind, issue FROM events WHERE task_id = ? ORDER BY at, id", id)
	if err != nil {
		return vmFacts{}, err
	}
	defer func(r *sql.Rows) { _ = r.Close() }(rows) // rows is reused for the next query
	for rows.Next() {
		var raw string
		var e event
		if err := rows.Scan(&e.id, &raw, &e.text, &e.kind, &e.issue); err != nil {
			return vmFacts{}, err
		}
		if e.at, err = h.ParseStored(raw); err != nil {
			return vmFacts{}, fmt.Errorf("event time %q: %w", raw, err)
		}
		if h.oldWaitMark(e.issue, e.text, e.at) {
			e.issue = 0
		}
		events = append(events, e)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return vmFacts{}, err
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].at.Before(events[j].at) }) // by time, not by stored text
	// an open issue holds at any time until a resolution follows it
	var issues []string // the issues since the last resolution, each in full, so whoever releases them sees all of them
	// in the order they were written (event id), not their times: a resolution clears only what was written before it, so an
	// event recorded later with an earlier time, like a PR closed while the tracker was behind, stays open
	byWrite := append([]event(nil), events...)
	sort.Slice(byWrite, func(i, j int) bool { return byWrite[i].id < byWrite[j].id })
	for _, e := range byWrite {
		// the version comes from this same read as the list, so an answer never pairs a list with a newer version
		if (e.issue != 0 || h.NamesLegacyIssue(e.text)) && e.id > f.IssuesVersion {
			f.IssuesVersion = e.id
		}
		switch {
		case e.issue == h.IssueResolved:
			issues = nil
		case e.issue == h.IssueRaised || h.NamesLegacyIssue(e.text):
			issues = append(issues, e.text)
		}
	}
	f.OpenIssues = len(issues)
	for _, text := range issues {
		f.Holds = append(f.Holds, factory.TaskHold{Kind: factory.HoldOpenIssue, Text: text})
	}

	// finish signals, rule step 4
	var signals []time.Time
	var done sql.NullString
	if err := tx.QueryRowContext(ctx, "SELECT done_at FROM task_timing WHERE task_id = ?", id).Scan(&done); err != nil && err != sql.ErrNoRows {
		return vmFacts{}, err
	}
	if done.String != "" {
		at, err := h.ParseStored(done.String)
		if err != nil {
			return vmFacts{}, err
		}
		signals = append(signals, at)
	}
	type stage struct {
		at   time.Time
		name string
	}
	var stages []stage
	if rows, err = tx.QueryContext(ctx, "SELECT at, stage FROM stage_changes WHERE task_id = ?", id); err != nil {
		return vmFacts{}, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var raw string
		var st stage
		if err := rows.Scan(&raw, &st.name); err != nil {
			return vmFacts{}, err
		}
		if st.at, err = h.ParseStored(raw); err != nil {
			return vmFacts{}, fmt.Errorf("stage time %q: %w", raw, err)
		}
		stages = append(stages, st)
		if st.name == "deployed" || st.name == "done" || st.name == "cancelled" {
			signals = append(signals, st.at)
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return vmFacts{}, err
	}
	for _, e := range events {
		if FinishRecord(e.text) || e.kind == h.EventDone || e.kind == h.EventCancelled {
			signals = append(signals, e.at)
		}
	}

	// finished, rule step 3: closed, or every pull request not closed is merged and deployed
	if !f.Closed && !allDeployed {
		f.Holds = append(f.Holds, factory.TaskHold{Kind: factory.HoldNotFinished})
		return f, nil
	}
	if len(signals) == 0 {
		f.Holds = append(f.Holds, factory.TaskHold{Kind: factory.HoldNoFinishTime})
		return f, nil
	}
	sort.Slice(signals, func(i, j int) bool { return signals[i].Before(signals[j]) })
	newest := signals[len(signals)-1]
	f.FinishedAt = &newest
	// rule step 5: after the newest finish only known records and no new work, since a later finish settles what came before it
	for _, e := range events {
		if e.kind == h.EventNoNote || !e.at.After(newest) {
			continue
		}
		// an issue is weighed by the issue rule above, and a resolution is the coordinator's release of it, as the rule has it
		issue := e.issue == h.IssueRaised || e.issue == 0 && h.NamesLegacyIssue(e.text)
		if !issue && e.issue != h.IssueResolved && !h.allowedAfterFinish(e.text) {
			f.Holds = append(f.Holds, factory.TaskHold{Kind: factory.HoldLaterEvent, Text: e.text})
		}
		if strings.HasPrefix(e.text, "PR opened:") || strings.HasPrefix(e.text, "Checks failed on") {
			f.Holds = append(f.Holds, factory.TaskHold{Kind: factory.HoldNewWork, Text: e.text})
		}
	}
	for _, st := range stages {
		if st.at.After(newest) && (st.name == "building" || st.name == "testing") {
			f.Holds = append(f.Holds, factory.TaskHold{Kind: factory.HoldLaterStage, Stage: st.name})
		}
	}
	return f, nil
}

// issuesVersion is the id of the task's newest event that raises or resolves an issue (0 for none). Event ids only grow, so
// any new issue or resolution changes it.
func issuesVersion(tx querier, id string) (int64, error) {
	rows, err := tx.Query("SELECT id, at, text, issue FROM events WHERE task_id = ?", id)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	var version int64
	for rows.Next() {
		var n int64
		var raw, text string
		var issue int
		if err := rows.Scan(&n, &raw, &text, &issue); err != nil {
			return 0, err
		}
		at, err := vmHistory.ParseStored(raw)
		if err != nil {
			return 0, fmt.Errorf("event time %q: %w", raw, err)
		}
		if vmHistory.oldWaitMark(issue, text, at) {
			issue = 0
		}
		if (issue != 0 || vmHistory.NamesLegacyIssue(text)) && n > version {
			version = n
		}
	}
	return version, rows.Err()
}
