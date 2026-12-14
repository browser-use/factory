package frontdesk

import (
	"slices"
	"time"
)

type Tasks struct {
	AsOf  time.Time `json:"as_of"`
	Tasks []Task    `json:"tasks"`
	// Done counts the finished tasks left out of an open list (?open=1), by who asked, so the page shows its Done count
	// without reading them
	Done []DoneCount `json:"done,omitzero"` // empty, not left out, when none finished: the page tells it from an older service
}

// DoneCount is how many finished tasks one desk asked for; Loop is that desk's loop name, as on its tasks.
type DoneCount struct {
	Asker string `json:"asker,omitempty"`
	Loop  string `json:"loop,omitempty"`
	N     int    `json:"n"`
}

type Task struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Owner   string `json:"owner"`
	Asker   string `json:"asker,omitempty"` // the desk id of who asked for it
	Loop    string `json:"loop,omitempty"`  // the name of the asking desk when it is a further desk; not stored
	Session string `json:"-"`               // the Claude session working on it, as `claude agents` names it
	// Step, State, Thread and closedAt are worked out on every read (see derive).
	Step    string      `json:"step"`
	State   string      `json:"state"`
	Why     string      `json:"why"`
	Updated time.Time   `json:"updated"`
	Events  []TaskEvent `json:"events"`
	// StatusLine is one short line on where the task stands; Thread is whether its session is working, waiting or finished.
	StatusLine string `json:"status_line,omitempty"`
	// About is what the task is for, in a sentence or two, written once; it lives in task_about, not in the tasks row.
	About  string `json:"about,omitempty"`
	Thread string `json:"thread,omitempty"`
	// Area is the part of the product the task works on, one of taskAreas; empty until known.
	Area string `json:"area,omitempty"`
	// Customer is whether the task is about a customer-facing issue, as Haiku judged from the brief.
	Customer bool `json:"customer,omitempty"`
	// Priority is P1 to P5, worked out from Area and Customer on every read; it is not stored.
	Priority string `json:"priority,omitempty"`
	// Timing is the time from the ask to the end by stage; absent while the ask time or the stages are not known.
	Timing *Timing `json:"timing,omitempty"`
	// Images are what ask posted for the task, newest first.
	Images []TaskImage `json:"images,omitempty"`
	// Versions group those images by the card they came with, newest first; the files no card came with are last, as version 0.
	Versions  []Version `json:"versions,omitempty"`
	closedAt  time.Time // when it was closed, zero while it is not
	closed    string    // done or cancelled while the task_closed view has it, else empty
	waitUntil time.Time
	waitWhat  string
	waitingCI bool
}

func (s Tasks) clone() Tasks {
	s.Done = slices.Clone(s.Done)
	s.Tasks = slices.Clone(s.Tasks)
	for i := range s.Tasks {
		s.Tasks[i] = s.Tasks[i].clone()
	}
	return s
}

func (t Task) clone() Task {
	t.Events = slices.Clone(t.Events)
	for i := range t.Events {
		if version := t.Events[i].issuesVersion; version != nil {
			copy := *version
			t.Events[i].issuesVersion = &copy
		}
	}
	t.Images = slices.Clone(t.Images)
	t.Versions = slices.Clone(t.Versions)
	for i := range t.Versions {
		t.Versions[i].Images = slices.Clone(t.Versions[i].Images)
	}
	if t.Timing != nil {
		timing := *t.Timing
		timing.Stages = slices.Clone(timing.Stages)
		if timing.DoneAt != nil {
			doneAt := *timing.DoneAt
			timing.DoneAt = &doneAt
		}
		t.Timing = &timing
	}
	return t
}

// The kinds of event that are not activity. An event of no kind is activity: it reopens a closed task.
const (
	eventDone      = "done"
	eventCancelled = "cancelled"
	eventNote      = "note" // a record of something that follows from the work, like a deploy, which leaves a closed task closed
	eventNoNote    = "no-note"
)

// An event's issue mark: an issue raised on the task, by anyone, holds the task's VM until an event marked resolved follows. The mark never
// changes what the event does to the task's state.
const (
	issueRaised   = 1
	issueResolved = 2
)

type TaskEvent struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
	URL  string    `json:"url"`
	Kind string    `json:"-"`
	ref  string
	// Issue is issueRaised, issueResolved or 0.
	Issue int `json:"-"`
	// issuesVersion, on a resolution, is the issues version its writer reviewed: the write is refused unless it is still current.
	issuesVersion *int64
}
