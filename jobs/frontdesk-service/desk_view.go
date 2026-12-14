package frontdesk

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The desk view: a desk reads its chat as the page shows it, one short line per message, and
// edits it by the numbers printed. It keeps no state of its own: a rewrite or a hide is a tidy (chat_tidy.go), a move a
// filing (chat_threads.go), a title or done a task write, so the page, Earlier (N) and every undo work as they do there.
// The person's words are never changed, only moved.

const deskViewUsage = `usage: frontdesk-service desk <desk> [-n N] [-all]          the main chat's last N messages, then its threads
       frontdesk-service desk <desk> <thread> [-n N] [-full]    a thread's last N messages
       frontdesk-service desk <desk> [<thread>] mv <n>... <task, or general>
       frontdesk-service desk <desk> [<thread>] new <task> "<title>" <n>...
       frontdesk-service desk <desk> <thread> edit <n> "<new words>"
       frontdesk-service desk <desk> <thread> rm <n>...
       frontdesk-service desk <desk> <thread> title "<title>"
       frontdesk-service desk <desk> <thread> done
       frontdesk-service desk <desk> say <task, or general> "<words>"
       frontdesk-service desk <desk> say new <task> "<title>" "<words>"
A view numbers its messages from the oldest, so a new message never shifts a number; an item id works in place of one.
mv moves any message, the person's included; new creates the task's thread on the desk and moves the messages there; edit
and rm take only the desk's own replies in a thread (hidden and earlier words stay under Earlier). Each change prints its
undo. say posts one more desk reply straight into a thread, read like the turn's own ([notify] first; no [ask: ...] line,
since a question goes on a card with frontdesk-service ask), so news on several tasks goes to each thread; say new opens the task's thread with it. -n is 5 by default; -all lists every thread, -full prints whole messages.`

// deskVerbs are the edits of a view; the word after the desk is a thread unless it is one of them.
var deskVerbs = map[string]bool{"mv": true, "new": true, "edit": true, "rm": true, "title": true, "done": true, "say": true}

// isDeskView says whether `desk` args are a view rather than desk add, schedule, progress, skill or remove (admin.go).
func isDeskView(args []string) bool {
	return len(args) > 0 && !slices.Contains([]string{"add", "schedule", "progress", "skill", "remove"}, args[0])
}

// threadsShown is how many threads the main view lists without -all; a thread that needs the person is listed anyway.
const threadsShown = 10

// newTaskID is what a new task may be called: a thread's id as a reply's [task: ...] tag names it.
var newTaskID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// deskView reads and edits one desk's chat. items is the chat as the page shows it, newest first (deskChat, read from the service); tasks
// are the running service's (the admin socket), the fallback state of a thread no reply tagged; write is a task write, as
// `frontdesk-service task` sends it.
type deskView struct {
	st     *store
	items  func(desk string) ([]Item, error)
	tasks  func() ([]taskView, error)
	write  func(id string, w taskWrite) error
	attach func(string, string) (string, error)
	now    time.Time
	out    io.Writer
}

func (v *deskView) run(ctx context.Context, args []string) error {
	n, all, full := 5, false, false
	var pos, verb []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-n" && i+1 < len(args):
			i++
			k, err := strconv.Atoi(args[i])
			if err != nil || k < 1 || k > 200 {
				return errors.New("-n takes 1 to 200\n" + deskViewUsage)
			}
			n = k
		case a == "-all":
			all = true
		case a == "-full":
			full = true
		case strings.HasPrefix(a, "-"):
			return errors.New(deskViewUsage)
		case len(pos) > 0 && deskVerbs[a]:
			verb = args[i:] // the rest is the verb's, words and all
			i = len(args)
		default:
			pos = append(pos, a)
		}
	}
	if len(pos) == 0 || len(pos) > 2 || !deskName.MatchString(pos[0]) {
		return errors.New(deskViewUsage)
	}
	desk, task := pos[0], ""
	if len(pos) == 2 && pos[1] != general {
		id, err := taskOnDesk(ctx, v.st, pos[1], desk)
		if err != nil {
			return err
		}
		if id == "" {
			return fmt.Errorf("task %s has no thread on desk %s", pos[1], desk)
		}
		task = id
	}
	items, err := v.items(desk)
	if err != nil {
		return err
	}
	list := viewList(items, task)
	if verb == nil {
		carded, err := v.st.openCardTasks(ctx, desk)
		if err != nil {
			return err
		}
		for i := range items {
			items[i].openCard = carded[items[i].Task]
		}
		if task != "" {
			return v.printThread(items, list, task, n, full)
		}
		return v.printMain(items, list, n, all, full)
	}
	return v.edit(ctx, desk, task, list, verb)
}

// viewList is a view's messages oldest first by time, the numbers' order: a thread's items, or the main chat's own
// (General); a thread's first message stands for the thread in the main chat and is listed with the threads. It sorts by
// time, not by the chat's order, which puts a queued message after later ones: a newer message then never takes a number.
func viewList(items []Item, task string) []Item {
	var out []Item
	for _, it := range slices.Backward(items) {
		if it.Task == task {
			out = append(out, it)
		}
	}
	slices.SortStableFunc(out, func(a, b Item) int { return a.At.Compare(b.At) })
	return out
}

// onPage says whether the page shows an item in its view: not what the desk tidied away under Earlier, nor in a thread the
// service's updates, which it folds into one line; the main chat shows every item it has.
func onPage(it Item) bool { return !it.Hidden && (it.Task == "" || !isUpdate(it)) }

func (v *deskView) printMain(items, list []Item, n int, all, full bool) error {
	var tasks []taskView
	var err error
	if tasks, err = v.tasks(); err != nil {
		return fmt.Errorf("tasks: %w", err)
	}
	v.printMessages("main chat", list, n, full)
	var heads []Item
	for _, it := range mainChat(items) {
		if it.Task != "" && it.Thread != nil {
			heads = append(heads, it)
		}
	}
	if len(heads) == 0 {
		return nil
	}
	byID := map[string]*taskView{}
	for i := range tasks {
		byID[tasks[i].ID] = &tasks[i]
	}
	more := 0
	_, _ = fmt.Fprintf(v.out, "threads, newest first (%d):\n", len(heads))
	for i, h := range heads {
		t := byID[h.Task]
		state := threadState(t, h.Thread)
		if !all && i >= threadsShown && state != "needs-you" {
			more++
			continue
		}
		title := taskName(h.Task)
		if t != nil && t.Title != "" {
			title = t.Title
		}
		last := ""
		for _, it := range taskThread(items, h.Task) {
			if onPage(it) && strings.TrimSpace(body(it)) != "" { // a reply of files alone says nothing here
				last = " · " + who(it) + ": " + words(it, 60)
				break
			}
		}
		_, _ = fmt.Fprintf(v.out, "  %s · %s · %d repl · %s%s\n", h.Task, state, h.Thread.Replies, firstWords(title, 60), last)
	}
	if more > 0 {
		_, _ = fmt.Fprintf(v.out, "  … %d older threads (-all)\n", more)
	}
	return nil
}

func (v *deskView) printThread(items, list []Item, task string, n int, full bool) error {
	tasks, err := v.tasks()
	if err != nil {
		return fmt.Errorf("tasks: %w", err)
	}
	var t *taskView
	for i := range tasks {
		if tasks[i].ID == task {
			t = &tasks[i]
		}
	}
	title, info := taskName(task), &ThreadInfo{}
	if t != nil && t.Title != "" {
		title = t.Title
	}
	for _, it := range mainChat(items) {
		if it.Task == task && it.Thread != nil {
			info = it.Thread
		}
	}
	earlier, updates := 0, 0
	for _, it := range list {
		earlier += len(it.Earlier)
		if it.Hidden {
			earlier++
		}
		if isUpdate(it) {
			updates++
		}
	}
	head := fmt.Sprintf("%s · %s · %s", task, threadState(t, info), firstWords(title, 80))
	if earlier > 0 {
		head += fmt.Sprintf(" · Earlier (%d)", earlier)
	}
	if updates > 0 {
		head += fmt.Sprintf(" · %d updates", updates)
	}
	_, _ = fmt.Fprintln(v.out, head)
	v.printMessages("thread", list, n, full)
	return nil
}

// printMessages prints a view's last n shown messages, each under its number.
func (v *deskView) printMessages(name string, list []Item, n int, full bool) {
	var idx []int
	for i, it := range list {
		if onPage(it) {
			idx = append(idx, i)
		}
	}
	if len(idx) > n {
		idx = idx[len(idx)-n:]
	}
	if len(idx) == 0 {
		_, _ = fmt.Fprintf(v.out, "%s: no messages\n", name)
		return
	}
	_, _ = fmt.Fprintf(v.out, "%s (%d of %d shown messages):\n", name, len(idx), countShown(list))
	for _, i := range idx {
		it := list[i]
		var marks []string
		if it.Running {
			marks = append(marks, "writing")
		}
		if it.Queued {
			marks = append(marks, "queued")
		}
		if len(it.Earlier) > 0 {
			marks = append(marks, "edited")
		}
		if k := len(it.Media) + len(it.Files); k > 0 {
			marks = append(marks, fmt.Sprintf("%d files", k))
		}
		mark := ""
		if len(marks) > 0 {
			mark = " (" + strings.Join(marks, ", ") + ")"
		}
		text := words(it, 80)
		if full {
			text = "\n    " + strings.ReplaceAll(strings.TrimSpace(body(it)), "\n", "\n    ")
		}
		_, _ = fmt.Fprintf(v.out, "%d %s %s%s: %s\n", i+1, v.when(it.At), who(it), mark, text)
	}
}

func countShown(list []Item) int {
	n := 0
	for _, it := range list {
		if onPage(it) {
			n++
		}
	}
	return n
}

// when is an item's time in IST, with the day when it is not today.
func (v *deskView) when(at time.Time) string {
	at, now := at.In(ist), v.now.In(ist)
	if at.YearDay() == now.YearDay() && at.Year() == now.Year() {
		return at.Format("15:04")
	}
	return at.Format("2 Jan 15:04")
}

// who names an item's writer as the page does: the desk, the service, or the person's login.
func who(it Item) string {
	switch {
	case it.Sender == deskLinesSender:
		return "service"
	case it.Role == "front-desk":
		return "desk"
	}
	return it.Sender
}

// body is an item's words as the page shows them, without the opening tags it drops.
func body(it Item) string { return it.Text[len(openingTags.FindString(it.Text)):] }

func words(it Item, n int) string { return firstWords(body(it), n) }

// taskName is a thread's name when its task has no title: its id in plain words (lib/threads.ts taskName).
func taskName(task string) string {
	w := strings.TrimSpace(strings.Join(strings.FieldsFunc(task, func(r rune) bool { return r == '-' || r == '_' || r == '.' }), " "))
	if w == "" {
		return task
	}
	return strings.ToUpper(w[:1]) + w[1:]
}

// pick finds the items a view's numbers or ids name, all of them or an error. An id two items share names neither.
func pick(list []Item, refs []string) ([]Item, error) {
	var out []Item
	for _, ref := range refs {
		i := slices.IndexFunc(list, func(it Item) bool { return it.ID == ref })
		if k, err := strconv.Atoi(ref); err == nil {
			i = k - 1
		}
		if i < 0 || i >= len(list) {
			return nil, fmt.Errorf("%q is not a message of this view; nothing was changed", ref)
		}
		it := list[i]
		if slices.ContainsFunc(out, func(o Item) bool { return o.ID == it.ID }) {
			return nil, fmt.Errorf("%s is named twice; nothing was changed", ref)
		}
		if slices.ContainsFunc(list[i+1:], func(o Item) bool { return o.ID == it.ID }) ||
			slices.ContainsFunc(list[:i], func(o Item) bool { return o.ID == it.ID }) {
			return nil, fmt.Errorf("%s names more than one message; nothing was changed", ref)
		}
		out = append(out, it)
	}
	return out, nil
}

func (v *deskView) edit(ctx context.Context, desk, task string, list []Item, verb []string) error {
	args := verb[1:]
	if verb[0] == "say" {
		if task != "" {
			return errors.New("say names its thread after it: desk <desk> say <task> \"<words>\"")
		}
		return v.say(ctx, desk, args)
	}
	inThread := func() error {
		if task == "" {
			return fmt.Errorf("%s works in a thread: the main chat shows every message as it came; move it into a thread instead", verb[0])
		}
		return nil
	}
	ownThread := func() error { // title and done change the task: only its own desk's
		if err := inThread(); err != nil {
			return err
		}
		if own, err := askedOnDesk(ctx, v.st, task, desk); err != nil || own == "" {
			return cmp.Or(err, fmt.Errorf("%s: task %s was asked for on another desk; only that desk changes it", verb[0], task))
		}
		return nil
	}
	switch verb[0] {
	case "mv":
		if len(args) < 2 {
			return errors.New(deskViewUsage)
		}
		to, err := v.destination(ctx, desk, args[len(args)-1])
		if err != nil {
			return err
		}
		got, err := pick(list, args[:len(args)-1])
		if err != nil {
			return err
		}
		return v.move(ctx, desk, got, to) // also where it is now: the filing holds it there, so no turn rule moves it after
	case "new":
		if len(args) < 3 || strings.TrimSpace(args[1]) == "" {
			return errors.New(deskViewUsage)
		}
		id, title := args[0], strings.TrimSpace(args[1])
		if err := v.checkNew(ctx, id, title); err != nil {
			return err
		}
		got, err := pick(list, args[2:])
		if err != nil {
			return err
		}
		asked := got[0].At
		for _, it := range got {
			if it.At.Before(asked) {
				asked = it.At
			}
		}
		at := asked.Format(time.RFC3339Nano)
		// Create refuses a task made since the check above, so a race never takes over another desk's task
		if err := v.write(id, taskWrite{Title: &title, Asker: &desk, Asked: &at, Create: true}); err != nil {
			return err
		}
		if err := v.move(ctx, desk, got, id); err != nil { // an empty new thread is no use: take the task back
			cancelled := "cancelled"
			if err2 := v.write(id, taskWrite{State: &cancelled}); err2 != nil {
				return fmt.Errorf("%w; task %s was created but not cancelled: %w", err, id, err2)
			}
			return fmt.Errorf("%w; task %s was created and is cancelled again", err, id)
		}
		_, _ = fmt.Fprintf(v.out, "task %s created with its thread on desk %s; undo: frontdesk-service task %s -state cancelled\n", id, desk, id)
		return nil
	case "edit":
		if err := inThread(); err != nil {
			return err
		}
		if len(args) != 2 || strings.TrimSpace(args[1]) == "" {
			return errors.New(deskViewUsage)
		}
		if len(args[1]) > maxTidyText {
			return fmt.Errorf("the new words are over %d bytes; nothing was changed", maxTidyText)
		}
		got, err := pick(list, args[:1])
		if err != nil {
			return err
		}
		if why := tidyable(got[0], false); why != "" {
			return fmt.Errorf("%s: %s; nothing was changed", args[0], why)
		}
		if err := v.st.tidyItems(ctx, desk, task, []string{got[0].ID}, &args[1], v.now); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(v.out, "%s: words replaced, the earlier words under Earlier; undo: frontdesk-service tidy -desk %s -undo %s\n", args[0], desk, got[0].ID)
		return nil
	case "rm":
		if err := inThread(); err != nil {
			return err
		}
		got, err := pick(list, args)
		if err != nil || len(got) == 0 {
			return cmp.Or(err, errors.New(deskViewUsage))
		}
		for i, it := range got { // every item is checked before any change
			if why := tidyable(it, true); why != "" {
				return fmt.Errorf("%s: %s; nothing was changed", args[i], why)
			}
		}
		ids := make([]string, len(got))
		for i, it := range got {
			ids[i] = it.ID
		}
		if err := v.st.tidyItems(ctx, desk, task, ids, nil, v.now); err != nil {
			return err
		}
		for i, id := range ids {
			_, _ = fmt.Fprintf(v.out, "%s: hidden under Earlier; undo: frontdesk-service tidy -desk %s -undo %s\n", args[i], desk, id)
		}
		return nil
	case "title":
		if err := ownThread(); err != nil {
			return err
		}
		if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
			return errors.New(deskViewUsage)
		}
		title := strings.TrimSpace(args[0])
		t, err := v.task(task)
		if err != nil {
			return err
		}
		old := t.Title
		if err := v.write(task, taskWrite{Title: &title}); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(v.out, "%s: titled; undo: frontdesk-service desk %s %s title %s\n", task, desk, task, shellQuote(old))
		return nil
	case "done":
		if err := ownThread(); err != nil {
			return err
		}
		if len(args) != 0 {
			return errors.New(deskViewUsage)
		}
		t, err := v.task(task)
		if err != nil {
			return err
		}
		if t.State == "done" || t.State == "cancelled" { // its undo reopens it, which only a running task had
			return fmt.Errorf("%s is already %s; nothing was changed", task, t.State)
		}
		state := "done"
		if err := v.write(task, taskWrite{State: &state}); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(v.out, "%s: done; undo: frontdesk-service task %s -state running\n", task, task)
		return nil
	}
	return errors.New(deskViewUsage)
}

// destination is the thread a move goes to: General, or a task whose thread lives on the desk.
func (v *deskView) destination(ctx context.Context, desk, name string) (string, error) {
	if name == general {
		return "", nil
	}
	id, err := taskOnDesk(ctx, v.st, name, desk)
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", fmt.Errorf("task %s has no thread on desk %s; nothing was changed", name, desk)
	}
	return id, nil
}

func (v *deskView) move(ctx context.Context, desk string, got []Item, to string) error {
	ids := make([]string, len(got))
	for i, it := range got {
		ids[i] = it.ID
	}
	if err := v.st.fileItems(ctx, desk, ids, to); err != nil {
		return err
	}
	for _, it := range got {
		_, _ = fmt.Fprintf(v.out, "%s -> %s: %s; undo: frontdesk-service file -desk %s -undo %s\n", it.ID, cmp.Or(to, general), words(it, 40), desk, it.ID)
	}
	return nil
}

func (v *deskView) task(id string) (taskView, error) {
	tasks, err := v.tasks()
	if err != nil {
		return taskView{}, err
	}
	for _, t := range tasks {
		if t.ID == id {
			return t, nil
		}
	}
	return taskView{}, fmt.Errorf("no task %s", id)
}

// taskOnDesk is the id of task (which may be an alias) when its thread lives on the desk: the desk that asked for it, or
// Admin's when nobody did, or a desk whose reply named it (chat_force.go linkThread). It is "" for any other task: a desk
// edits only its own threads.
func taskOnDesk(ctx context.Context, st *store, task, desk string) (string, error) {
	id, own, err := taskOfDesk(ctx, st, task, desk)
	if err != nil || id == "" || own {
		return id, err
	}
	if linked, err := st.linkedThread(ctx, desk, id); err != nil || !linked {
		return "", err
	}
	return id, nil
}

// askedOnDesk is the id of task when the desk asked for it (Admin's: when nobody did); a thread linked by a reply
// (taskOnDesk) is not enough to change the task itself.
func askedOnDesk(ctx context.Context, st *store, task, desk string) (string, error) {
	id, own, err := taskOfDesk(ctx, st, task, desk)
	if err != nil || !own {
		return "", err
	}
	return id, nil
}

// taskOfDesk is task's id ("" when none) and whether desk asked for it.
func taskOfDesk(ctx context.Context, st *store, task, desk string) (string, bool, error) {
	id, err := st.taskIDStrict(ctx, task)
	if err != nil || id == "" {
		return "", false, err
	}
	asker, err := st.askerOfStrict(ctx, id)
	if err != nil {
		return "", false, err
	}
	return id, cmp.Or(asker, primaryAdminLogin) == desk, nil
}

// newDeskView reads the chat in this process, as file and tidy do (deskChat, read from the service), and the tasks from the running
// service.
func newDeskView(st *store, socket string, out io.Writer) *deskView {
	down := func(err error) error { // one line: desks run desk every turn
		return fmt.Errorf("the Front desk service did not answer (down or restarting? try again in a minute): %s",
			strings.Join(strings.Fields(err.Error()), " "))
	}
	get := func(path string, v any) error {
		var b strings.Builder
		if err := getAdminWithin(socket, path, deskItemsWithin, &b); err != nil {
			return down(err)
		}
		return json.Unmarshal([]byte(b.String()), v)
	}
	return &deskView{
		st:     st,
		attach: uploadMessageText,
		items:  deskItemsFrom(socket),
		tasks:  func() ([]taskView, error) { var ts []taskView; err := get("tasks", &ts); return ts, err },
		write: func(id string, w taskWrite) error {
			raw, err := json.Marshal(w)
			if err != nil {
				return err
			}
			resp, err := adminPost(socket, "tasks/"+id, "application/json", bytes.NewReader(raw), deskItemsWithin)
			if err != nil {
				return down(err)
			}
			defer func() { _ = resp.Body.Close() }()
			reply, err := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
			switch {
			case err != nil:
				return down(err) // a cut answer: the write may or may not have landed; the next view shows which
			case resp.StatusCode != http.StatusOK:
				return fmt.Errorf("task %s: %s: %s", id, resp.Status, strings.Join(strings.Fields(string(reply)), " "))
			}
			return nil
		},
		now: time.Now(),
		out: out,
	}
}

// tidyItems hides items, or gives one new words, all in one transaction: a failure changes none of them.
func (s *store) tidyItems(ctx context.Context, desk, task string, items []string, text *string, at time.Time) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	var v any
	if text != nil {
		v = *text
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		for _, item := range items {
			if _, err := tx.ExecContext(ctx, "INSERT INTO thread_tidy (desk, item, task, text, at) VALUES (?, ?, ?, ?, ?)",
				desk, item, task, v, at.UTC().Format(time.RFC3339Nano)); err != nil {
				return err
			}
		}
		return nil
	})
}

// fileItems files items into task's thread ("" is General) in one transaction: a failure files none of them.
func (s *store) fileItems(ctx context.Context, desk string, items []string, task string) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	return s.inTx(ctx, func(tx *sql.Tx) error {
		for _, item := range items {
			if _, err := tx.ExecContext(ctx, `INSERT INTO thread_files (desk, item, task) VALUES (?, ?, ?)
				ON CONFLICT (desk, item) DO UPDATE SET task = excluded.task`, desk, item, task); err != nil {
				return err
			}
		}
		return nil
	})
}

// inTx runs f in a transaction, committed only when f succeeds.
func (s *store) inTx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := f(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// checkNew refuses a new task's id or title: one the view would read as a verb, or one a task already has.
func (v *deskView) checkNew(ctx context.Context, id, title string) error {
	if !newTaskID.MatchString(id) || deskVerbs[id] || id == general {
		return fmt.Errorf("%q can't name a task: lower-case letters, digits and . _ - only, and not a verb or general", id)
	}
	if title == "" {
		return errors.New("a new task needs a title")
	}
	switch had, err := v.st.taskIDStrict(ctx, id); {
	case err != nil:
		return err
	case had != "":
		return fmt.Errorf("task %s already exists; use mv to move messages into its thread", id)
	}
	return nil
}
