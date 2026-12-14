package frontdesk

import (
	"context"
	"log/slog"
	"regexp"
	"strings"
)

// A worker's thread waits on a person only while its task has an open card on that desk. The card takes precedence over the
// newest reply's [state: ...] tag; without a card, needs-you and waiting:<person with a desk> mean working. A conversation
// (conversation_close.go) keeps needs-you, and is done once it was closed after that reply and the person's newest message.
// Other tags still set the state until a person replies. An untagged thread falls back to the task's state.
//
//	needs-you        the person has to answer or decide
//	working          an agent is on it, including waiting on a release or a test the agent runs itself
//	waiting:<name>   waiting on something other than a person with a desk, e.g. waiting:Codex
//	loop             a recurring loop that keeps running
//	done             finished
//
// Only a recognized state is applied. The reply body parser strips any remaining opening control tags.

// leadingTags is the run of bracket tags a reply opens with, each on its own line or before the text.
var leadingTags = regexp.MustCompile(`^(?:[ \t]*\[[^\[\]\n]*\][ \t]*(?:\r?\n)?)+`)

var stateTag = regexp.MustCompile(`(?i)\[state:[ \t]*(needs-you|working|loop|done|waiting[ \t]*:[ \t]*([^\[\]\n:]*[^\[\]\n: \t]))[ \t]*\][ \t]*(?:\r?\n)?`)

// splitState takes a reply's [state: ...] tag out of its opening tags: the state it sets, and the words without it.
func splitState(text string) (state, rest string) {
	m := stateTag.FindStringSubmatchIndex(leadingTags.FindString(text))
	if m == nil {
		return "", text
	}
	state = strings.ToLower(text[m[2]:m[3]])
	if m[4] >= 0 {
		state = "waiting:" + strings.TrimSpace(text[m[4]:m[5]])
	}
	return state, text[:m[0]] + text[m[1]:]
}

// threadState is a thread's state: the one its newest tagged desk reply set (ThreadInfo.State, from mainChat), or, for a
// thread no reply has tagged, working while its task is open and done otherwise (a finished or unknown task).
func threadState(t *taskView, info *ThreadInfo) string {
	if info != nil && info.card {
		return "needs-you"
	}
	conversation := t != nil && t.Session == ""
	if conversation && info != nil && t.ClosedAt.After(info.taggedAt) && t.ClosedAt.After(info.personAt) {
		return "done"
	}
	if info != nil && info.State != "" {
		if conversation && info.State == "needs-you" {
			return info.State
		}
		if personWait(info.State, nil) {
			return "working"
		}
		return info.State
	}
	if t != nil && t.State != "done" && t.State != "cancelled" {
		return "working"
	}
	return "done"
}

func personWait(state string, people map[string]bool) bool {
	if state == "needs-you" {
		return true
	}
	name, ok := strings.CutPrefix(state, "waiting:")
	if !ok {
		return false
	}
	name = strings.ToLower(name)
	for _, login := range admins {
		id, _ := deskIDOf(login)
		if name == login || name == id {
			return true
		}
	}
	return people[name]
}

func (s *server) applyThreadCards(ctx context.Context, desk string, items []Item) {
	carded, err := s.cfg.store.openCardTasks(ctx, desk)
	if err != nil {
		slog.Error("read open card tasks", "desk", desk, "err", err) // no card known: a person tag shows working
	}
	people := map[string]bool{}
	for _, x := range s.desks.all() {
		owner := s.desks.ownerOf(x.id)
		people[owner] = true
		people[strings.ToLower(s.desks.emailOf(owner))] = true
	}
	for i := range items {
		items[i].openCard = carded[items[i].Task]
		if items[i].SetsState != "needs-you" && personWait(items[i].SetsState, people) {
			items[i].SetsState = "working"
		}
	}
}
