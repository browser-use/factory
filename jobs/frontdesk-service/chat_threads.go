package frontdesk

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Threads: every task is one thread in the chat of the desk that asked
// for it. A desk reply joins a task's thread by a first line [task: <id>], or [card: <task or card>] for a card's task; a
// card or file line of the service names its task itself; a person's reply typed in a thread or a card's chat carries the
// task, and the desk's reply to such messages joins it too. The main chat keeps every other item and, for each task, only the thread's first message, which gets a
// summary of its replies. The thread id is the task id: nothing new is stored.

// ThreadInfo sums up a thread on its first message in the main chat.
type ThreadInfo struct {
	Replies int       `json:"replies"`
	LastAt  time.Time `json:"last_at,omitzero"`
	// People are who wrote the replies, newest first, each once, at most threadPeople.
	People []string `json:"people"`
	// State is the thread's state (thread_state.go). The page colours, hides and counts from it.
	State string `json:"state,omitempty"`
	// Result is the thread's newest posted result that carries files: the main chat shows its files under the thread's row so the reader sees them without opening the thread.
	Result *ThreadResult `json:"result,omitempty"`
	// taggedAt is when the newest tagged desk reply came, personAt the person's newest message (mainChat)
	taggedAt, personAt time.Time
	card               bool
}

// ThreadResult is the first line of a thread's report or files line ("report posted · <task> · <title> · <id>/<media>
// ...", desklines.go), which the page reads as it reads that line in the thread; the report's words stay in the thread.
type ThreadResult struct {
	ID   string    `json:"id"`
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// postedFileRef is one "<id>/<media>" of a report or files line, as the page reads it (lib/posted-files.ts).
var postedFileRef = regexp.MustCompile(`^[\w-][\w.-]{0,63}/\w+$`)

// keptMedia says whether a media name is one a kept file shows as (images.go imageTypes).
func keptMedia(media string) bool {
	for _, m := range imageTypes {
		if m == media {
			return true
		}
	}
	return false
}

// postedHeader is an item's first line when it is the service's report or files line naming at least one file the page
// can show: the fourth field lists the files, each "<id>/<media>" of a kept kind, read exactly as the page reads it
// (lib/posted-files.ts), so a header the page finds no file in never counts.
func postedHeader(it Item) (string, bool) {
	if it.Sender != deskLinesSender || isUpdate(it) {
		return "", false
	}
	header, _, _ := strings.Cut(it.Text, "\n")
	parts := strings.Split(header, " · ") // the page takes the fourth field alone
	if len(parts) < 4 {
		return "", false
	}
	for _, f := range strings.Fields(parts[3]) {
		if _, media, ok := strings.Cut(f, "/"); ok && postedFileRef.MatchString(f) && keptMedia(media) {
			return header, true
		}
	}
	return "", false
}

// openingTags is the run of control tags a desk reply opens with, each on its own line or before the text, as desks
// write them: "[task: x] [notify] Done." A [notify] among them says the reply is for the person: a result, a question or
// anything they should read. Progress goes without it and stays silent. The page reads the same run (lib/quick-actions.ts).
var openingTags = regexp.MustCompile(`^(?:[ \t]*\[(?:quiet|notify|(?:task|card|area):[^\[\]\n]*)\][ \t]*(?:\r?\n)?)+`)

const threadPeople = 3

var (
	// the tag may end its line or start it: "[card: x] No, ..." is how desks often write it
	taskTag = regexp.MustCompile(`^\[(task|card):\s*([a-z0-9][a-z0-9._-]{0,63})\s*\][ \t]*(?:\r?\n)?`)
	// the service's own desk lines name the task second: "card posted · <task> · ..." (desklines.go)
	deskLineTask = regexp.MustCompile(`^(?:card posted|card answered|cards left open|files posted|report posted|worker waiting|change late) · ([a-z0-9][a-z0-9._-]{0,63}) · `)
)

// splitTask takes a reply's first-line tag off its text: [task: <id>] names the task, [card: <task or card>] the card,
// whose task resolveCardTags finds. A reply with nothing after the tag keeps it.
func splitTask(text string) (task, card, rest string) {
	m := taskTag.FindStringSubmatchIndex(text)
	if m == nil || strings.TrimSpace(text[m[1]:]) == "" {
		return "", "", text
	}
	if text[m[2]:m[3]] == "card" {
		return "", text[m[4]:m[5]], text[m[1]:]
	}
	return text[m[4]:m[5]], "", text[m[1]:]
}

// unfinishedTaskTag says whether a reply still being written is only a task, card, state or area tag so far: it may yet
// join a thread, keep its turn in General, or be a quiet reply.
func unfinishedTaskTag(text string) bool {
	first, rest, _ := strings.Cut(text, "\n")
	first = strings.TrimSpace(first)
	if strings.TrimSpace(rest) != "" || first == "" {
		return false
	}
	for _, open := range []string{"[task:", "[card:", "[state:", "[area:"} {
		if strings.HasPrefix(open, first) ||
			strings.HasPrefix(first, open) && (!strings.Contains(first, "]") || strings.HasSuffix(first, "]")) {
			return true
		}
	}
	return false
}

// threadPeopleOf is who wrote an item, as a thread's summary names them: the workers whose messages a desk reply
// relays, or else its sender.
func threadPeopleOf(it Item) []string {
	var names []string
	for _, r := range it.Received {
		if r.Kind == "message" {
			names = append(names, r.Name)
		}
	}
	if len(names) == 0 {
		names = []string{it.Sender}
	}
	return names
}

// mainChat is the chat without the threads: each task's items (newest first, as built) become one, its first message,
// with its thread's summary, placed where the thread's newest item is, so a new reply brings its thread back to the bottom
// of the chat however long ago it started. The service's own lines (card posted, worker waiting, ...) are updates, not
// messages: they neither start a thread that has a message nor count as its replies.
func mainChat(items []Item) []Item {
	first := map[string]Item{} // the oldest message of each task, or its oldest update when it has no message
	for _, it := range items {
		if it.Task == "" {
			continue
		}
		if f, ok := first[it.Task]; !ok || !isUpdate(it) || isUpdate(f) { // newest first, so an older one replaces
			first[it.Task] = it
		}
	}
	info := map[string]*ThreadInfo{}
	out := make([]Item, 0, len(items))
	for _, it := range items {
		if it.Task == "" {
			out = append(out, it)
			continue
		}
		t := info[it.Task]
		if t == nil {
			t = &ThreadInfo{People: []string{}}
			info[it.Task] = t
			f := first[it.Task]
			f.Thread = t
			out = append(out, f)
		}
		t.card = t.card || it.openCard
		if header, ok := postedHeader(it); ok && t.Result == nil { // newest first, so the first one seen is the newest
			t.Result = &ThreadResult{ID: it.ID, At: it.At, Text: header}
		}
		if isUpdate(it) && it.ID != first[it.Task].ID {
			continue
		}
		// the newest desk reply that set a state sets the thread's; the first message counts too. A person's message after it
		// makes the thread Working at once, until the desk's next tagged reply. By time, not place: a queued message stays last.
		switch {
		case it.Role == "front-desk" && it.SetsState != "" && (t.taggedAt.IsZero() || it.At.After(t.taggedAt)):
			t.State, t.taggedAt = it.SetsState, it.At
		case isPerson(it) && it.At.After(t.personAt):
			t.personAt = it.At
		}
		if it.ID == first[it.Task].ID {
			continue
		}
		if t.Replies == 0 {
			t.LastAt = it.At
		}
		t.Replies++
		for _, p := range threadPeopleOf(it) {
			if len(t.People) < threadPeople && !slices.Contains(t.People, p) {
				t.People = append(t.People, p)
			}
		}
	}
	for _, t := range info {
		if t.card {
			t.State = "needs-you"
		} else if t.State != "" && t.personAt.After(t.taggedAt) {
			t.State = "working"
		}
	}
	return out
}

// isUpdate says whether an item is one of the service's own lines about a task, which a thread shows folded; a files
// line stays a message, as it carries what the worker posted.
func isUpdate(it Item) bool {
	return it.Sender == deskLinesSender && !strings.HasPrefix(it.Text, "files posted · ") && !strings.HasPrefix(it.Text, "report posted · ")
}

// joinWorkerTurns puts an untagged desk reply into the thread of the task whose worker started its turn: every session
// message that reached the turn is from that one worker, and taskOf names the worker's task on this desk. A worker's
// result and the desk's words on it then sit in their thread, whether or not the desk tagged the reply.
// A turn a page message started is answered where that message was said (joinAskedTurns), however many workers reached
// it: the reply goes where the person's message went (chat_force.go files an answered main-chat message into a thread).
func joinWorkerTurns(items []Item, taskOf func(session string) string) {
	for i, it := range items {
		if it.Role != "front-desk" || it.Task != "" || it.tagged || len(it.asked) > 0 || len(it.Received) == 0 || it.Received[0].Kind != "message" {
			continue
		}
		worker := it.Received[0].Name
		one := true
		for _, r := range it.Received {
			one = one && (r.Kind != "message" || r.Name == worker)
		}
		if one {
			items[i].Task = taskOf(worker)
		}
	}
}

// joinAskedTurns puts an untagged desk reply into a thread when the people's messages that started its turn were all said
// in that one thread (typed there, or in its card's chat): the desk's answer sits under the question, even when a worker's
// message reached the same turn. A person's words decide it: a card line that reached the same turn counts only when no person
// started it, so a card line never takes a person's turn into its thread. It runs after forceThreads has filed the
// answered main-chat messages, and before joinWorkerTurns, so the person's thread wins.
func joinAskedTurns(items []Item) {
	type said struct {
		task   string
		person bool
	}
	by := map[string]said{}
	for _, it := range items {
		if it.Role == "user" {
			by[it.ID] = said{it.Task, isPerson(it)}
		}
	}
	for i, it := range items {
		if it.Role != "front-desk" || it.Task != "" || it.tagged || len(it.asked) == 0 {
			continue
		}
		person := slices.ContainsFunc(it.asked, func(id string) bool { return by[id].person })
		task, first := "", true
		for _, id := range it.asked {
			if person && !by[id].person {
				continue
			}
			if first {
				task, first = by[id].task, false
			} else if by[id].task != task {
				task = ""
			}
		}
		items[i].Task = task
	}
}

// resolveTasks puts a reply tagged [task: <id>] or [card: <task or card>] into the thread of its task under the task's own
// id, and names the thread a card reference can be answered in when that task's thread lives on desk x: what the page
// offers to answer there, the service takes (a thread reply must be for a task of that desk). A reply whose task's
// thread lives on another desk links that thread to desk x too and goes there; only a tag naming no task leaves the reply untagged.
func (s *server) resolveTasks(ctx context.Context, x *desk, items []Item) {
	if s.cfg.store == nil {
		return
	}
	taskOf := func(name string) string { // the task a tag names: a card's task, or the task itself
		if slackTS.MatchString(name) {
			if p, ok, err := s.cfg.store.cardPost(ctx, name); err == nil && ok {
				return p.taskName()
			}
		}
		return name
	}
	found := map[string]string{}
	asked := map[string]string{}
	ownOnly := func(name string) string { // the chat before forceFrom keeps the threads it had: its desk's own
		task, ok := asked[name]
		if !ok {
			task, _ = askedOnDesk(ctx, s.cfg.store, taskOf(name), x.id)
			asked[name] = task
		}
		return task
	}
	onDesk := func(name string, link bool) string {
		task, ok := found[name]
		if !ok || task == "" && link {
			task, _ = s.threadOnDesk(ctx, taskOf(name), x.id)
			if task == "" && link {
				var err error
				if task, err = s.cfg.store.linkThread(ctx, x.id, taskOf(name)); err != nil {
					task = ""
				}
			}
			found[name] = task
		}
		return task
	}
	for i, it := range items {
		// a tag is only read once its ] and words after it are written (splitTask), so a reply still running links too; the
		// chat before forceFrom stays where it was
		reply, old := it.Role == "front-desk", it.At.Before(forceFrom)
		switch {
		case reply && old && it.Task != "":
			items[i].Task = ownOnly(it.Task)
		case reply && old && it.card != "":
			items[i].Task = ownOnly(it.card)
		case it.Role == "front-desk" && it.Task != "":
			items[i].Task = onDesk(it.Task, reply)
		case it.card != "" && it.Task == "":
			items[i].Task = onDesk(it.card, reply)
		}
		if reply && !old && items[i].Task == "" {
			items[i].tagged = false // a tag naming no task: the reply goes where an untagged one goes
		}
		if it.Ref != nil && it.Ref.Task != "" {
			ref := *it.Ref
			ref.Task = onDesk(ref.Task, false)
			items[i].Ref = &ref
		}
	}
}

var resumedSession = regexp.MustCompile(`-[0-9]+$`)

// workerTasks maps a worker session's name to its task when the task's thread lives on desk x ("" otherwise). A
// permanent session (Factory main, Internal dashboard, ...) is no task's worker, even when a task names it as its session:
// its messages are about many tasks.
func (s *server) workerTasks(ctx context.Context, x *desk) func(string) string {
	var names map[string]string
	var permanent map[string]bool
	onDesk := map[string]string{}
	return func(session string) string {
		if s.cfg.store == nil {
			return ""
		}
		if names == nil {
			var err error
			if names, err = s.cfg.store.usageTaskNames(ctx); err != nil {
				names = map[string]string{}
			}
			if s.cfg.watchdogPath != "" {
				permanent, _ = permanentSessions(s.cfg.watchdogPath) // unreadable: no session is left out
			}
		}
		if permanent[session] {
			return ""
		}
		id := names[session]
		if id == "" { // an earlier resumed session, <task>-2, after the task moved on to its next one
			id = names[resumedSession.ReplaceAllString(session, "")]
		}
		if id == "" {
			return ""
		}
		if task, ok := onDesk[id]; ok {
			return task
		}
		task, err := s.threadOnDesk(ctx, id, x.id)
		if err != nil {
			task = ""
		}
		onDesk[id] = task
		return task
	}
}

// chatView is what a desk's chat page shows of items (newest first): one task's thread, or the main chat without the
// threads.
func chatView(items []Item, task string) []Item {
	if task != "" {
		return taskThread(items, task)
	}
	return mainChat(items)
}

// allChat is a desk's chat as one chronological list, newest first: every message, reply, card line and notification,
// each with its sender, the message it answers and its task. The items come with the system lines (buildChat, all).
func allChat(items []Item) []Item {
	return items
}

// viewAll reads the view query: "all" asks for allChat, which takes no task and no filter; nothing else is a view.
func viewAll(r *http.Request) (all, ok bool) {
	q := r.URL.Query()
	switch q.Get("view") {
	case "":
		return false, true
	case "all":
		return true, q.Get("task") == "" && !q.Has("filter")
	}
	return false, false
}

// labelThreads sets the state of each thread's first message in a main chat (thread_state.go threadState), and returns
// the state of every thread on the desk but the done ones, by task: the page's filters count from it, whatever part of the
// chat it has loaded. The tasks give only the fallback for a thread no reply tagged.
func labelThreads(items []Item, tasks []Task) map[string]string {
	byID := make(map[string]*taskView, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = &taskView{ID: t.ID, Session: t.Session, State: t.State, ClosedAt: t.closedAt}
	}
	states := map[string]string{}
	for _, it := range items {
		if it.Task == "" || it.Thread == nil {
			continue
		}
		it.Thread.State = threadState(byID[it.Task], it.Thread)
		if it.Thread.State != "done" {
			states[it.Task] = it.Thread.State
		}
	}
	return states
}

// labelInputs keeps the tasks the thread states fall back on, read at most once per labelInputsAge for the whole
// service: a snapshot reads every task, and an active chat rebuilds its page on every message.
type labelInputs struct {
	mu    sync.Mutex
	at    time.Time
	tasks []Task
	ok    bool
}

const labelInputsAge = 10 * time.Second

// threadInputs is the tasks as read within labelInputsAge; ok is false when they could not be read. The callers only
// read what it returns.
func (s *server) threadInputs(ctx context.Context) (tasks []Task, ok bool) {
	m := &s.labels
	m.mu.Lock()
	defer m.mu.Unlock()
	if now := time.Now(); now.Sub(m.at) >= labelInputsAge {
		m.at, m.tasks, m.ok = now, nil, false
		if s.cfg.store != nil {
			if snap, err := s.cfg.store.snapshot(ctx); err == nil {
				m.tasks, m.ok = snap.Tasks, true
			}
		}
	}
	return m.tasks, m.ok
}

// allPage is a page of the desk's one chronological list (allChat), with the main chat's task states and counts
// (mainPage) when the tasks could be read: the page's filters count from them, and Front desk's chat is the only chat.
func allPage(items []Item, running bool, offset, size int, tasks []Task, ok bool) Conversation {
	page := pageOf(allChat(items), running, offset, size)
	if ok {
		main := chatView(items, "")
		page.Threads = labelThreads(main, tasks)
		page.Counts = chatCounts(main)
	}
	return page
}

// mainPage is a page of a desk's main chat, its threads labelled (labelThreads); when the tasks could not be read the
// labels are left out, and the page shows every thread as working until the next read. With a filter (the page's
// filters that are on, rowFilter), the page holds only the rows it keeps (filteredPage).
func mainPage(items []Item, running bool, offset, size int, tasks []Task, ok bool, filter map[string]bool) Conversation {
	items = chatView(items, "")
	var states map[string]string
	if ok {
		states = labelThreads(items, tasks)
	}
	var page Conversation
	if filter == nil {
		page = pageOf(items, running, offset, size)
	} else {
		page = filteredPage(items, running, offset, size, filter)
	}
	page.Threads = states
	if ok {
		page.Counts = chatCounts(items)
	}
	return page
}

// filteredPage is the next size rows from offset on that the filter keeps: each read of older messages is a whole page of matches, however many
// messages lie between them. Offsets stay places in the whole main chat, so filtered and unfiltered pages follow on.
func filteredPage(items []Item, running bool, offset, size int, filter map[string]bool) Conversation {
	page := []Item{}
	next, rows := len(items), 0
	for i := min(offset, len(items)); i < len(items); i++ {
		if !filter[rowFilter(items[i])] {
			continue
		}
		page = append(page, items[i])
		rows++
		if rows == size {
			next = i + 1
			break
		}
	}
	limitPage(page)
	return Conversation{Running: running, Total: len(items), Offset: offset, PageSize: size, Items: page, Next: &next}
}

// pageFilters are the page's filters (lib/thread-filters.ts THREAD_FILTERS).
var pageFilters = []string{"waiting", "working", "others", "loop", "done", "uncategorized"}

// rowFilter is the page's filter for an item of a labelled main chat, "" for one the page draws no row for, as the page
// sorts its rows (lib/thread-filters.ts rowFilter): a thread by its state; in no thread, a finished quiet or tidied Front
// desk reply is no row, while a message from a person is one whatever its words or flags.
func rowFilter(it Item) string {
	if it.Task != "" && it.Thread != nil {
		switch s := it.Thread.State; {
		case s == "needs-you":
			return "waiting"
		case s == "loop" || s == "done":
			return s
		case strings.HasPrefix(s, "waiting:"):
			return "others"
		}
		return "working"
	}
	if it.Role != "front-desk" || !it.Hidden && (it.Running || !it.Quiet) {
		return "uncategorized"
	}
	return ""
}

// chatCounts counts a labelled main chat's done threads, and the messages in no thread the page shows as rows.
func chatCounts(items []Item) *ChatCounts {
	n := &ChatCounts{}
	for _, it := range items {
		switch rowFilter(it) {
		case "done":
			n.Done++
		case "uncategorized":
			n.Uncategorized++
		}
	}
	return n
}

// taskThread is one task's items, newest first.
func taskThread(items []Item, task string) []Item {
	out := []Item{}
	for _, it := range items {
		if it.Task == task {
			out = append(out, it)
		}
	}
	return out
}

// threadOnDesk is the id of task (which may be an alias) when its thread lives on the desk: the desk that asked for it,
// or Admin's when nobody did, or a desk whose reply named it (chat_force.go linkThread). It is "" for any other task.
func (s *server) threadOnDesk(ctx context.Context, task, desk string) (string, error) {
	return taskOnDesk(ctx, s.cfg.store, task, desk)
}

// Filing: a desk
// moves any item of its chat (a person's message, its own reply, a service line) into a task's thread, or into General,
// the main chat's own thread. A filing overrides where the service put the item; undoing it puts the item back there.
const threadFileSchema = `
CREATE TABLE IF NOT EXISTS thread_files (
	desk TEXT NOT NULL,
	item TEXT NOT NULL,
	task TEXT NOT NULL,
	PRIMARY KEY (desk, item)
);`

// general names the main chat's own thread on the command line; it is stored as task "".
const general = "general"

const fileUsage = `usage: frontdesk-service file -desk <desk> -task <task, or general> <item id>...
       frontdesk-service file -desk <desk> -undo <item id>...
       frontdesk-service file -desk <desk> -list
Files chat items into a task's thread or General, prints each change and how to undo it; -undo puts an item back where
the service put it; -list prints General's newest items (id, time, sender, first words), the ones to file. Only items on the desk's chat
can be filed.`

var itemID = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// runFileCommand files items of a desk's chat. The task's thread must live on the desk, as for a reply typed in a thread.
// items reads every item of a desk's chat with its thread, newest first, from the running service.
func runFileCommand(ctx context.Context, st *store, args []string, out io.Writer, items func(desk string) ([]Item, error)) error {
	fs := flag.NewFlagSet("file", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	deskID, task, undo, listing := fs.String("desk", "", ""), fs.String("task", "", ""), fs.Bool("undo", false, ""), fs.Bool("list", false, "")
	err := fs.Parse(args)
	modes := 0 // exactly one of -task, -undo and -list
	for _, on := range []bool{*task != "", *undo, *listing} {
		if on {
			modes++
		}
	}
	if err != nil || !deskName.MatchString(*deskID) || modes != 1 || *listing != (fs.NArg() == 0) {
		return errors.New(fileUsage)
	}
	var onDesk []Item
	if !*undo { // an undo needs no chat: it only drops a filing
		var err error
		if onDesk, err = items(*deskID); err != nil {
			return err
		}
	}
	if *listing {
		enc := json.NewEncoder(out)
		enc.SetEscapeHTML(false)
		n := 0
		for _, it := range onDesk {
			if it.Task != "" || n == generalListed {
				continue
			}
			n++
			if err := enc.Encode(struct {
				ID     string    `json:"id"`
				At     time.Time `json:"at"`
				Sender string    `json:"sender"`
				Text   string    `json:"text"`
			}{it.ID, it.At, it.Sender, firstWords(it.Text, 120)}); err != nil {
				return err
			}
		}
		return nil
	}
	for _, id := range fs.Args() {
		if !itemID.MatchString(id) {
			return fmt.Errorf("%q is not a chat item id; nothing was changed", id)
		}
		if !*undo && !slices.ContainsFunc(onDesk, func(it Item) bool { return it.ID == id }) {
			return fmt.Errorf("%s is not in desk %s's chat; nothing was changed", id, *deskID)
		}
	}
	to := ""
	if *task != general && !*undo {
		id, err := taskOnDesk(ctx, st, *task, *deskID)
		if err != nil {
			return err
		}
		if id == "" {
			return fmt.Errorf("task %s has no thread on desk %s", *task, *deskID)
		}
		to = id
	}
	for _, id := range fs.Args() {
		was, err := st.fileItem(ctx, *deskID, id, to, *undo)
		if err != nil {
			return err
		}
		if *undo {
			_, _ = fmt.Fprintf(out, "%s: back where the service put it (was filed in %s)\n", id, was)
			continue
		}
		_, _ = fmt.Fprintf(out, "%s: %s -> %s; undo: frontdesk-service file -desk %s -undo %s\n", id, was, cmp.Or(to, general), *deskID, id)
	}
	return nil
}

func firstWords(text string, n int) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > n {
		return string(r[:n]) + "…"
	}
	return text
}

// fileItem files an item into task's thread ("" is General), or with undo removes its filing. It returns where the item
// was filed before: a thread, general, or "unfiled" when the service placed it.
func (s *store) fileItem(ctx context.Context, desk, item, task string, undo bool) (string, error) {
	s.writing.Lock()
	defer s.writing.Unlock()
	was := "unfiled"
	var prev string
	switch err := s.db.QueryRowContext(ctx, "SELECT task FROM thread_files WHERE desk = ? AND item = ?", desk, item).Scan(&prev); {
	case err == nil:
		was = cmp.Or(prev, general)
	case !errors.Is(err, sql.ErrNoRows):
		return "", err
	}
	var err error
	if undo {
		_, err = s.writer.ExecContext(ctx, "DELETE FROM thread_files WHERE desk = ? AND item = ?", desk, item)
	} else {
		_, err = s.writer.ExecContext(ctx, `INSERT INTO thread_files (desk, item, task) VALUES (?, ?, ?)
			ON CONFLICT (desk, item) DO UPDATE SET task = excluded.task`, desk, item, task)
	}
	return was, err
}

// filedItems is each filed item of a desk and its thread ("" is General).
func (s *store) filedItems(ctx context.Context, desk string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT item, task FROM thread_files WHERE desk = ?", desk)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var item, task string
		if err := rows.Scan(&item, &task); err != nil {
			return nil, err
		}
		out[item] = task
	}
	return out, rows.Err()
}

// fileMark changes whenever a desk's filings do, for the page's cheap change check.
func (s *store) fileMark(ctx context.Context, desk string) string {
	var all string
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(group_concat(item || ':' || task, ';'), '') FROM thread_files WHERE desk = ?",
		desk).Scan(&all); err != nil {
		return "files=?"
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(all))
	return fmt.Sprintf("files=%x", h.Sum64())
}

// applyFiled puts filed items where their desk filed them; no turn rule moves them after.
func (s *server) applyFiled(ctx context.Context, x *desk, items []Item) {
	if s.cfg.store == nil {
		return
	}
	filed, err := s.cfg.store.filedItems(ctx, x.id)
	if err != nil {
		return
	}
	for i, it := range items {
		if task, ok := filed[it.ID]; ok {
			items[i].Task, items[i].tagged = task, true
		}
	}
}

// generalListed is how many of General's newest items -list prints.
const generalListed = 50

// deskItems is every item of a desk's chat, newest first, each with its thread (task, empty for General): what a desk may
// file, and where each item is now.
func (s *server) deskItems(w http.ResponseWriter, r *http.Request) {
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	x, ok := s.resolveDesk(w, who, r.URL.Query().Get("desk"))
	if !ok {
		return
	}
	out := []Item{}
	if x.exists {
		out, _ = s.items(context.WithoutCancel(r.Context()), x, false)
	}
	respond(w, 200, out)
}

// deskChat is a desk's chat as the page shows it, for the commands that read and edit it (file, tidy, desk): the running
// service reads it with its warm transcript index, where a one-shot command would read every transcript's names again
// (seconds). A desk's turn still running (the desk running the command, say) shows as running, so its reply is not yet
// final. The steps of each turn are left out: no command reads them, and they are most of a chat's size.
func (s *server) deskChat(ctx context.Context, id string) []Item {
	x := s.desks.layout(id, true)
	paths := s.desks.finderFor(x).transcripts()
	defer s.parsing.lock(x.id)()
	_, busy := frontDeskState(s.cfg.sessionsDir, x.session) // after the lock, as itemsPending: a turn begun while waiting shows running
	items := s.threadedItems(ctx, x, paths, busy, false)
	for i := range items {
		items[i].Steps = nil
	}
	return items
}

// deskItemsWithin bounds a read of a desk's chat: desks run `desk` every turn, so a service that is down or restarting
// must end it with one line soon, not hold the turn.
var deskItemsWithin = 20 * time.Second

// deskItemsFrom reads a desk's chat from the running service over its admin socket (GET /desk-items). Desk sessions run as the owner of the socket (0600), so this local read needs no key.
func deskItemsFrom(socket string) func(desk string) ([]Item, error) {
	return func(id string) ([]Item, error) {
		var b strings.Builder
		if err := getAdminWithin(socket, "desk-items?desk="+url.QueryEscape(id), deskItemsWithin, &b); err != nil {
			return nil, fmt.Errorf("the Front desk service did not give desk %s's chat (down or restarting? try again in a minute): %s", id, strings.Join(strings.Fields(err.Error()), " "))
		}
		var items []Item
		return items, json.Unmarshal([]byte(b.String()), &items)
	}
}
