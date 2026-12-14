package usage

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

const (
	spendTopTasks = 10
	dayFormat     = "2006-01-02"
)

// spendRanges are the Stats page's ranges in local days, today included; zero means since the first recorded day.
var spendRanges = map[string]int{"7": 7, "30": 30, "all": 0}

// SpendRange resolves the requested range; an empty request defaults to 30 days.
func SpendRange(param string) (int, bool) {
	if param == "" {
		param = "30"
	}
	days, ok := spendRanges[param]
	return days, ok
}

type SpendLine struct {
	Name string  `json:"name"`
	Cost float64 `json:"cost"`
}

type spendDay struct {
	Day    string             `json:"day"`
	Models map[string]float64 `json:"models"`
}

type spendService struct {
	Name   string  `json:"name"`
	InTask float64 `json:"in_task"`
	NoTask float64 `json:"no_task"`
}

// SpendReport is GET /live/spend: what `frontdesk-service tokens` shows, shaped for the Stats page. Costs are estimates at list
// prices, not the bill. Today, Yesterday, Week and AllTime ignore the range; everything after them is within it.
type SpendReport struct {
	Today          float64        `json:"today"`
	Yesterday      float64        `json:"yesterday"`
	Week           float64        `json:"week"`
	WeekFrom       string         `json:"week_from"`
	AllTime        float64        `json:"all_time"`
	AllFrom        string         `json:"all_from"`
	ClaudeFrom     string         `json:"claude_from"` // the first day each provider's calls were recorded
	CodexFrom      string         `json:"codex_from"`
	InTask         float64        `json:"in_task"`
	NoTask         float64        `json:"no_task"`
	UnpricedTokens int64          `json:"unpriced_tokens"`
	Days           []spendDay     `json:"days"`
	Models         []SpendLine    `json:"models"`
	Tasks          []SpendLine    `json:"tasks"`
	Services       []spendService `json:"services"`
	// Now is today against the seven whole days before it, by service, task and area, whatever the range: the token band
	// at the bottom of the Stats page's main screen (task stats-renovate).
	Now SpendNow `json:"now"`
}

// SpendNow compares today with the seven days before it.
type SpendNow struct {
	Today  spendSplit `json:"today"`
	Prior7 spendSplit `json:"prior7"` // the seven whole days before today, summed: the page divides by seven
}

// spendSplit is one stretch's cost by service, task (the costliest ten) and area. Spend outside any task is the area
// spendNoTask; a task the tasks table no longer knows is spendOtherArea.
type spendSplit struct {
	Services []SpendLine `json:"services"`
	Tasks    []SpendLine `json:"tasks"`
	Areas    []SpendLine `json:"areas"`
}

const (
	spendNoTask    = "No task"
	spendOtherArea = "Other"
)

// SpendNowOf splits today and the seven days before it; areas maps a task to its area.
func (cfg Config) SpendNowOf(rows []Total, now time.Time, areas map[string]string) SpendNow {
	today := now.In(cfg.location())
	dayOf := func(back int) string { return today.AddDate(0, 0, -back).Format(dayFormat) }
	type split struct{ services, tasks, areas map[string]float64 }
	newSplit := func() split { return split{map[string]float64{}, map[string]float64{}, map[string]float64{}} }
	cur, prior := newSplit(), newSplit()
	for _, x := range rows {
		var into split
		switch d := x.Keys["day"]; {
		case d == dayOf(0):
			into = cur
		case d >= dayOf(7) && d <= dayOf(1):
			into = prior
		default:
			continue
		}
		into.services[x.Keys["service"]] += x.CostUSD
		area := spendNoTask
		if task := x.Keys["task"]; task != "" {
			into.tasks[task] += x.CostUSD
			area = cmp.Or(areas[task], spendOtherArea)
		}
		into.areas[area] += x.CostUSD
	}
	out := func(s split) spendSplit {
		tasks := spendLines(s.tasks)
		return spendSplit{Services: spendLines(s.services), Tasks: tasks[:min(len(tasks), spendTopTasks)], Areas: spendLines(s.areas)}
	}
	return SpendNow{Today: out(cur), Prior7: out(prior)}
}

// SpendOf works out the report for a range of days (zero for all of them) from rows grouped by day, model, service and task.
func (cfg Config) SpendOf(rows []Total, days int, now time.Time) SpendReport {
	dayLocation := cfg.location()
	today := now.In(dayLocation)
	dayOf := func(back int) string { return today.AddDate(0, 0, -back).Format(dayFormat) }
	r := SpendReport{WeekFrom: dayOf(6), Days: []spendDay{}, Models: []SpendLine{}, Tasks: []SpendLine{}, Services: []spendService{}}
	earliest := func(day *string, d string) {
		if *day == "" || d < *day {
			*day = d
		}
	}
	for _, x := range rows {
		d := x.Keys["day"]
		earliest(&r.AllFrom, d)
		switch {
		case strings.HasPrefix(x.Keys["model"], "claude-"):
			earliest(&r.ClaudeFrom, d)
		case strings.HasPrefix(x.Keys["model"], "gpt-"):
			earliest(&r.CodexFrom, d)
		}
		r.AllTime += x.CostUSD
		if d >= r.WeekFrom {
			r.Week += x.CostUSD
		}
		switch d {
		case dayOf(0):
			r.Today += x.CostUSD
		case dayOf(1):
			r.Yesterday += x.CostUSD
		}
	}
	if r.AllFrom == "" {
		return r
	}
	from := r.AllFrom
	if start := dayOf(days - 1); days > 0 && start > from {
		from = start
	}
	// a source whose clock runs ahead can record a call after today; the days run to it, so no cost goes missing
	last := today
	for _, x := range rows {
		if d, err := time.ParseInLocation(dayFormat, x.Keys["day"], dayLocation); err == nil && d.After(last) {
			last = d
		}
	}
	for at := last; at.Format(dayFormat) >= from; at = at.AddDate(0, 0, -1) {
		r.Days = append(r.Days, spendDay{Day: at.Format(dayFormat), Models: map[string]float64{}})
	}
	slices.Reverse(r.Days)
	index := make(map[string]int, len(r.Days))
	for i, d := range r.Days {
		index[d.Day] = i
	}
	models, tasks := map[string]float64{}, map[string]float64{}
	services := map[string]*spendService{}
	for _, x := range rows {
		i, ok := index[x.Keys["day"]]
		if !ok {
			continue
		}
		model, service, task := x.Keys["model"], x.Keys["service"], x.Keys["task"]
		r.Days[i].Models[model] += x.CostUSD
		models[model] += x.CostUSD
		r.UnpricedTokens += x.UnpricedTokens
		sv := services[service]
		if sv == nil {
			sv = &spendService{Name: service}
			services[service] = sv
		}
		if task == "" {
			r.NoTask += x.CostUSD
			sv.NoTask += x.CostUSD
		} else {
			r.InTask += x.CostUSD
			sv.InTask += x.CostUSD
			tasks[task] += x.CostUSD
		}
	}
	r.Models = spendLines(models)
	r.Tasks = spendLines(tasks)
	r.Tasks = r.Tasks[:min(len(r.Tasks), spendTopTasks)]
	for _, sv := range services {
		r.Services = append(r.Services, *sv)
	}
	slices.SortFunc(r.Services, func(a, b spendService) int {
		return cmp.Or(cmp.Compare(b.InTask+b.NoTask, a.InTask+a.NoTask), cmp.Compare(a.Name, b.Name))
	})
	return r
}

// spendLines lists costs, costliest first.
func spendLines(costs map[string]float64) []SpendLine {
	lines := make([]SpendLine, 0, len(costs))
	for name, cost := range costs {
		lines = append(lines, SpendLine{name, cost})
	}
	slices.SortFunc(lines, func(a, b SpendLine) int {
		return cmp.Or(cmp.Compare(b.Cost, a.Cost), cmp.Compare(a.Name, b.Name))
	})
	return lines
}

type SpendKey struct {
	Days    int
	Segment string
}

// SpendData is what every range and segment of the report is made from, so one scan of llm_usage serves them all.
type SpendData struct {
	cfg        Config
	at         time.Time
	rows       []Total
	areas      map[string]string
	sides      map[string]string
	noTaskSide string
	tasksErr   error // the tasks or their PRs could not be read, so a segment can't be told apart
}

// BuildSpend reads the dataset once, regardless of how many reports use it. Task
// metadata is optional for unsegmented reports.
func (s Ledger) BuildSpend(ctx context.Context, noTaskSide string, host factory.Host) (SpendData, error) {
	d := SpendData{cfg: s.Config, at: time.Now(), noTaskSide: noTaskSide}
	var err error
	if d.rows, err = s.Totals(ctx, url.Values{"by": {"day,model,service,task"}}); err != nil {
		return d, err
	}
	if d.areas, d.tasksErr = host.TaskAreas(ctx); d.tasksErr != nil {
		slog.Error(fmt.Sprintf("spend: task areas: %v", d.tasksErr))
	} else {
		d.sides, d.tasksErr = host.TaskSegments(ctx, d.areas)
	}
	return d, nil
}

// Report shapes a range and optional segment from the shared dataset.
func (d SpendData) Report(k SpendKey) (SpendReport, error) {
	rows := d.rows
	// without the tasks a segment can't be told apart; both sides together still show, their areas as Other
	if k.Segment != "" {
		if d.tasksErr != nil {
			return SpendReport{}, d.tasksErr
		}
		rows = spendIn(rows, k.Segment, d.noTaskSide, d.sides)
	}
	r := d.cfg.SpendOf(rows, k.Days, d.at)
	r.Now = d.cfg.SpendNowOf(rows, d.at, d.areas)
	return r, nil
}

// spendIn keeps one segment's rows, including spend outside any task if the host assigns it to that segment.
func spendIn(rows []Total, segment, noTaskSide string, sides map[string]string) []Total {
	var out []Total
	for _, x := range rows {
		side := noTaskSide
		if task := x.Keys["task"]; task != "" {
			var known bool
			if side, known = sides[task]; !known {
				side = sides[""]
			}
		}
		if side == segment {
			out = append(out, x)
		}
	}
	return out
}
