package alerts

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/lib/text"
)

// Alerts are shown and investigated by cause. raise puts each new alert in a group, the id of the group's first alert; alerts
// from before groups, and test alerts, have none and start nothing. The rest of a group's state is worked out on read.

const (
	GroupWindow              = time.Hour
	alertStatusWaiting       = "waiting"
	alertStatusInvestigating = "investigating"
	alertStatusStarting      = "starting"
	alertStatusFinished      = "finished"
	// heldForMemory begins the memory gate's error (memguard.go errMemoryHeld), which is the start error of a group whose
	// investigation waits for the factory VM's memory floor.
	heldForMemory = "held for memory"
)

var alertRoute = regexp.MustCompile(`[a-z0-9_.-]*(?:/[a-z0-9_.-]+)+`)

// alertCauseKey says which alerts share a cause: the same route, scheduled checks in one environment, or the same check
// failing the same way; otherwise only itself.
func (policy Policy) alertCauseKey(a Alert) string {
	if a.Source == policy.ReleaseSource && a.Task != "" { // the watcher's episode: its alerts share one task
		return "task " + a.Task
	}
	if strings.HasPrefix(a.Key, "scheduled:") {
		if strings.Contains(a.Title, "staging") {
			return "scheduled staging"
		}
		return "scheduled production"
	}
	if r := alertRoute.FindString(a.Title); r != "" {
		parts := strings.Split(strings.Trim(r, "/"), "/")
		return "route " + strings.Join(parts[max(0, len(parts)-2):], "/")
	}
	if check, _, ok := strings.Cut(a.Title, ": "); ok {
		return "check " + a.Source + " " + check + " " + a.Cause
	}
	return "key " + a.Key
}

// joinAlertGroup puts a new alert in the open group of its cause seen within the window, or starts a group.
func (policy Policy) joinAlertGroup(all []Alert, a *Alert, now time.Time) {
	if strings.HasPrefix(a.Key, "test:") {
		return
	}
	cause := policy.alertCauseKey(*a)
	for _, o := range all {
		if o.ClearedAt == nil && o.Group != "" && now.Sub(o.RaisedAt) <= GroupWindow && policy.alertCauseKey(o) == cause {
			a.Group, a.Investigation, a.Result = o.Group, o.Investigation, o.Result
			return
		}
	}
	a.Group = a.ID
}

func GroupID(a Alert) string {
	if a.Group != "" {
		return a.Group
	}
	return a.ID
}

// AlertGroup is one row of the alerts list: a cause, what is being done about it, and its alerts.
type AlertGroup struct {
	ID       string        `json:"id"`
	Title    string        `json:"title"`
	Status   string        `json:"status,omitempty"` // empty on an alert from before groups
	Line     string        `json:"line,omitempty"`
	Task     string        `json:"task,omitempty"` // the investigation the line opens
	Card     string        `json:"card,omitempty"` // the card it is waiting on
	RaisedAt time.Time     `json:"raised_at"`
	Alerts   []AlertMember `json:"alerts"`
}

// AlertMember is one alert in an opened row.
type AlertMember struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
}

// alertGroups is the rows for the open alerts, what needs a person first. tasks and cards are the current ones by task id.
func (policy Policy) Groups(all []Alert, tasks map[string]TaskState, cards map[string]Card) []AlertGroup {
	byID := map[string][]Alert{}
	var order []string
	for _, a := range Open(all) {
		id := GroupID(a)
		if byID[id] == nil {
			order = append(order, id)
		}
		byID[id] = append(byID[id], a)
	}
	rows := make([]AlertGroup, 0, len(order))
	for _, id := range order {
		rows = append(rows, policy.alertRow(id, byID[id], tasks, cards))
	}
	rank := []string{alertStatusWaiting, alertStatusInvestigating, alertStatusStarting, alertStatusFinished, ""}
	slices.SortStableFunc(rows, func(a, b AlertGroup) int { return slices.Index(rank, a.Status) - slices.Index(rank, b.Status) })
	return rows
}

func (policy Policy) alertRow(id string, members []Alert, tasks map[string]TaskState, cards map[string]Card) AlertGroup {
	first := members[0]
	row := AlertGroup{ID: id, Title: policy.alertGroupTitle(members), RaisedAt: first.RaisedAt, Alerts: alertMembers(members)}
	if first.Group == "" {
		return row
	}
	var investigation, result, startError string
	for _, a := range members {
		investigation, result, startError = cmp.Or(investigation, a.Investigation), cmp.Or(result, a.Result), cmp.Or(startError, a.StartError)
	}
	t, known := tasks[investigation]
	card, carded := cards[investigation]
	switch {
	case !known && !slices.ContainsFunc(members, func(a Alert) bool { return a.Source != policy.HumanSource }):
		row.Status, row.Line = alertStatusWaiting, "For a person to decide" // a customer's alert starts no investigation
	case !known:
		row.Status, row.Line = alertStatusStarting, "Starting"
		if heldStart(startError) {
			row.Line = "Waiting for memory on the factory VM"
		} else if startError != "" {
			row.Line = "Could not start, trying again"
		}
	case carded:
		row.Status, row.Task, row.Card = alertStatusWaiting, investigation, card.ID
		row.Line = "Waiting on you: " + cmp.Or(card.Title, text.FirstRunes(card.Note, 80))
	case result != "":
		row.Status, row.Task, row.Line = alertStatusFinished, investigation, result
	case t.Running:
		row.Status, row.Task, row.Line = alertStatusInvestigating, investigation, "Investigating"
	default:
		row.Status, row.Task, row.Line = alertStatusFinished, investigation, "Investigation finished"
	}
	return row
}

func heldStart(startError string) bool {
	return strings.HasPrefix(startError, heldForMemory)
}

// alertGroupTitle names a row: the alert's own title, the route they share, or the check they share with what failed.
func (policy Policy) alertGroupTitle(members []Alert) string {
	first := members[0]
	if len(members) == 1 {
		return first.Title
	}
	if strings.HasPrefix(policy.alertCauseKey(first), "route ") {
		longest := ""
		for _, a := range members {
			if r := alertRoute.FindString(a.Title); len(r) > len(longest) {
				longest = r
			}
		}
		return "Errors on " + longest
	}
	check, _, ok := strings.Cut(first.Title, ": ")
	if !ok {
		return first.Title
	}
	what := make([]string, 0, len(members))
	for _, a := range members {
		c, rest, ok := strings.Cut(a.Title, ": ")
		if !ok || c != check {
			return first.Title
		}
		what = append(what, rest)
	}
	return check + ": " + strings.Join(what, ", ")
}

func alertMembers(members []Alert) []AlertMember {
	sources := map[string]bool{}
	for _, a := range members {
		sources[a.Source] = true
	}
	out := make([]AlertMember, 0, len(members))
	for _, a := range members {
		label := a.Title
		if _, rest, ok := strings.Cut(label, ": "); ok {
			label = rest
		}
		if r := alertRoute.FindString(label); r != "" && strings.HasSuffix(label, " "+r) { // the row's title has the route
			label = strings.TrimSuffix(label, " "+r)
		}
		detail, _, _ := strings.Cut(a.Cause, ";")
		var parts []string
		if a.Covered {
			parts = append(parts, "Covered by this investigation")
		}
		if detail = strings.TrimSpace(detail); detail != "" {
			parts = append(parts, detail)
		}
		if len(sources) > 1 {
			parts = append(parts, a.Source)
		}
		out = append(out, AlertMember{ID: a.ID, Label: label, Detail: strings.Join(parts, " · ")})
	}
	return out
}

type TaskState = factory.TaskSummary

type Card = factory.OpenTaskCard

type Policy struct {
	ReleaseSource, ReleaseArea, HumanSource string
	BeforeResult                            func(ctx context.Context, task string) error // refuses an `alert result` while its alerts leave a promotion unjudged
}
