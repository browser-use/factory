package frontdesk

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	sharedtext "github.com/browser-use/factory/jobs/frontdesk-service/lib/text"
)

// Answers to the cards ask posts. A tap on the Front desk page and `frontdesk-service answer` (a desk closing a card answered
// in chat) both land in answer. It writes the approval to the ledger, the answer to the inbox of the session that owns
// the card's task (answerTo), the card's close to its record, and starts a fresh worker when the task's one was retired while
// it waited (resume.go).
type answers struct {
	dir     string // the approvals state: the owners' inboxes and the lock
	factory string // the factory CLI, which files a backlog issue
	st      *store
	resume  func(task, ts, said, approval string) // nil: no worker is started

	// the chat beside a card (card_chat.go); a nil chatWorker passes nothing on
	chatWorker func(ctx context.Context, task string) (session, state string, err error)
	sendChat   func(ctx context.Context, session, text string) error
	chatBusy   sync.Mutex // one delivery pass at a time

	voice voiceCards // read-backs waiting for a spoken confirm (voice_cards.go)
}

var cardPage = frontDeskPage + "?card="

// answerError is a refused answer: 400 for a bad request, 409 when the card was answered already.
type answerError struct {
	code int
	msg  string
}

func (e *answerError) Error() string { return e.msg }

func badAnswer(msg string) error { return &answerError{400, msg} }

var unfrozenCard = &answerError{400, "this card's page can no longer be shown; post a new card"}

// inboxLine is one answer as its owner's inbox gets it.
type inboxAnswer struct {
	At       float64 `json:"at"`
	Feature  string  `json:"feature"`
	Kind     string  `json:"kind"`
	Text     string  `json:"text"`
	ThreadTS string  `json:"thread_ts"`
	Approval string  `json:"approval,omitempty"`
	Choice   string  `json:"choice,omitempty"`
	Issue    string  `json:"issue,omitempty"`
	Sender   string  `json:"sender,omitempty"`    // who answered, as verified
	SharedBy string  `json:"shared_by,omitempty"` // set when a teammate answered a card an admin shared with them
	Grant    string  `json:"grant,omitempty"`     // the share that allowed it (share.go)
}

func unixNow() float64 { return float64(time.Now().UnixMicro()) / 1e6 }

func (a *answers) path(name string) string { return filepath.Join(a.dir, name) }

// post is the card's record.
func (a *answers) post(ctx context.Context, ts string) (postLine, bool, error) {
	return a.st.cardPost(ctx, ts)
}

// closedIDs is every card its record says is answered.
func (a *answers) closedIDs(ctx context.Context) (map[string]bool, error) {
	records, err := a.st.cardAnswerRecords(ctx)
	if err != nil {
		return nil, err
	}
	done := map[string]bool{}
	for ts := range records {
		done[ts] = true
	}
	return done, nil
}

// lock serializes answers and new posts, so a chat answer can check what is open before recording the answer.
func (a *answers) lock() (func(), error) {
	if err := os.MkdirAll(a.dir, 0o750); err != nil {
		return nil, err
	}
	return lockFile(a.path("answered.lock"))
}

// answer records one answer: approve, choose (with choice), changes (with text), cancelled, backlog or done.
// sender is who answered, verified: an admin answers any card, a teammate one of a task their own desk asked for or one an
// admin shared with them, in every way an admin can.
// It returns what the card shows in place of its buttons.
func (a *answers) answer(ctx context.Context, kind, ts, text, choice, sender string) (string, error) {
	return a.answerWithStatement(ctx, kind, ts, text, choice, sender, nil)
}

func (a *answers) answerWithStatement(ctx context.Context, kind, ts, text, choice, sender string, statement *approvalStatement) (string, error) {
	return a.answerPost(ctx, kind, ts, text, choice, sender, statement, "", "")
}

// mayAnswer says whether a person may answer the card: an admin, the asker or a teammate it was shared with.
func (a *answers) mayAnswer(ctx context.Context, p postLine, sender string) bool {
	return isAdmin(sender) || a.st.askedBy(ctx, p.taskName(), sender) || a.st.sharedTo(ctx, p, sender)
}

func (a *answers) answerPost(ctx context.Context, kind, ts, text, choice, sender string, statement *approvalStatement, chatMessage, onlyOpenTask string) (string, error) {
	p, ok, err := a.post(ctx, ts)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", badAnswer("no such post")
	}
	var letters []string
	for _, c := range p.Choices {
		letters = append(letters, c[0])
	}
	pressed := cardPressFrom(ctx)
	workerDone := kind == "done" && p.StepUp != "" && sender == "" && !pressed
	switch {
	case !workerDone && !a.mayAnswer(ctx, p, sender):
		return "", &answerError{403, "this card is not of a task your desk asked for"}
	case kind == "done" && p.StepUp != "" && !workerDone:
		return "", &answerError{409, "approve this on exe.dev; the card closes once exe.dev or the worker confirms it"}
	case kind == "choose" && !slices.Contains(letters, choice):
		return "", badAnswer("that post offers no such choice")
	case kind == "approve" && p.isTodo():
		return "", badAnswer("mark a to-do done")
	case kind == "approve" && len(letters) > 0:
		return "", badAnswer("this post needs one of its choices")
	case kind == "done" && !p.isTodo():
		return "", badAnswer("only a to-do can be marked done")
	case kind == "changes" && strings.TrimSpace(text) == "":
		return "", badAnswer("say what should change")
	}
	unlock, err := a.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	if onlyOpenTask != "" {
		task := cmp.Or(a.st.taskID(ctx, onlyOpenTask), onlyOpenTask)
		open, err := a.st.openPosts(ctx, task)
		if err != nil {
			return "", err
		}
		if len(open) != 1 || open[0].TS != ts {
			return "", &answerError{409, "the task no longer has just this card open"}
		}
	}
	closed, by, err := a.st.cardClosure(ctx, ts)
	if err != nil {
		return "", err
	}
	if closed != "" {
		if workerDone && closed == "done" && by == stepUpCloser {
			return "Done", nil
		}
		return "", &answerError{409, "already answered"}
	}
	// Read the record again under the lock.
	if p, ok, err = a.post(ctx, ts); err != nil || !ok {
		return "", cmp.Or(err, badAnswer("no such post"))
	}
	if chatMessage != "" && (!p.takesTyped() || p.Passkey || p.isTodo()) {
		return "", badAnswer("answer this card on its page")
	}
	var decline string
	if p.Source != "" {
		switch kind {
		case "approve", "done":
			return "", unfrozenCard
		case "choose":
			decline = p.declineLabel(choice)
			if decline == "" {
				return "", unfrozenCard
			}
			kind = "cancelled"
		}
	}
	factoryApproval, _ := ctx.Value(factoryApprovalKey{}).(bool)
	requiresStatement := kind == "approve" || kind == "choose"
	if !p.Passkey || !requiresStatement {
		statement = nil
	}
	if p.Passkey && factoryApproval && requiresStatement {
		if statement == nil {
			return "", badAnswer(dashboardApprovalRequired)
		}
		signedChoice := choice
		if kind == "approve" {
			signedChoice = "1"
		}
		if err := matchApprovalStatement(*statement, p, signedChoice, sender); err != nil {
			return "", err
		}
		if sender != primaryAdminLogin {
			return "", &answerError{403, "only Admin can answer a passkey card"}
		}
	} else if p.Passkey && !factoryApproval {
		keys, err := loadApprovalKeys()
		if err != nil {
			return "", err
		}
		if requiresStatement {
			if statement == nil {
				return "", badAnswer(dashboardApprovalRequired)
			}
			if sender != primaryAdminLogin {
				return "", &answerError{403, "only Admin can answer a passkey card"}
			}
			signedChoice := choice
			if kind == "approve" {
				signedChoice = "1"
			}
			if err := checkApprovalStatement(*statement, p, signedChoice, sender, keys); err != nil {
				return "", err
			}
		}
	}
	switch kind {
	case "approve":
		return "Approved", a.deliver(ctx, p, "approved", text, "", sender, statement, "")
	case "choose":
		return "Build " + choice, a.deliver(ctx, p, "approved", "Build "+choice, choice, sender, statement, "")
	case "changes":
		return "Changes requested", a.deliver(ctx, p, "changes", strings.TrimSpace(text), "", sender, nil, chatMessage)
	case "cancelled":
		if decline != "" {
			return "Closed", a.deliver(ctx, p, "cancelled", decline, choice, sender, nil, "")
		}
		return "Closed", a.deliver(ctx, p, "cancelled", "", "", sender, nil, "")
	case "done":
		if workerDone {
			return a.settle(ctx, p, "desk", "", text)
		}
		return a.settle(ctx, p, "front-desk", sender, p.Note)
	case "backlog":
		return a.backlog(ctx, p, sender)
	}
	return "", badAnswer("kind must be approve, changes, backlog, choose, done or cancelled")
}

func (p postLine) declineLabel(choice string) string {
	for _, option := range p.Choices {
		if option[0] != choice {
			continue
		}
		label := strings.ToLower(strings.Join(strings.Fields(option[1]), " "))
		if split := strings.IndexAny(label, ",.!:;—–"); split >= 0 {
			label = strings.TrimSpace(label[:split])
		}
		if label == "no" || label == "decline" || strings.HasPrefix(label, "decline ") {
			return option[1]
		}
	}
	return ""
}

// deliver hands an approval, a choice, a request for changes or a cancel to the card's owner.
func (a *answers) deliver(ctx context.Context, p postLine, kind, text, choice, sender string, statement *approvalStatement, chatMessage string) error {
	answer := cardWrite{Action: "answered", Answer: kind, By: cmp.Or(chatMessage, "front-desk"), Sender: sender, Choice: choice}
	if chatMessage != "" {
		answer.chatAnswer = text
	}
	unlock := func() {}
	if kind == "changes" && a.st != nil {
		// first of all, before the answer reaches anyone or the card counts as answered: an issue on the task, so its VM is
		// never without a hold; a failure here delivers nothing and leaves the card open. Held under s.workers, which every
		// task and alias write takes, until the card is closed, so the card cannot gain a task in between.
		a.st.workers.Lock()
		held := true
		unlock = func() {
			if held {
				held = false
				a.st.workers.Unlock()
			}
		}
		defer unlock()
		if err := a.recordIssue(ctx, p, text); err != nil {
			return err
		}
	}
	line := a.answeredBy(ctx, p, sender, inboxAnswer{At: unixNow(), Feature: p.Feature, Kind: kind, Text: text, ThreadTS: p.TS, Choice: choice})
	inbox, to, err := a.answerTo(ctx, p)
	if err != nil {
		return err
	}
	if kind == "approved" {
		// in the ledger before the inbox, so the owner always finds it; a tap has no words of its own
		scope := map[string]any{"kind": "feature", "feature": p.Feature}
		quote := cmp.Or(text, "Approve")
		if choice != "" {
			scope["choice"] = choice
		}
		if line.SharedBy != "" {
			scope["card"] = p.TS // a shared answer is spent only by naming its card (ledgerMatch)
		}
		e, err := a.st.ledgerAddShared(ctx, "front-desk", quote, sender, scope, to, p.TS, line.SharedBy, line.Grant, statement)
		if err != nil {
			return err
		}
		line.Approval = e.ID
	}
	if err := appendJSONLine(a.path(inbox), line); err != nil {
		return err
	}
	if err := a.st.recordCard(ctx, p.TS, answer, time.Now()); err != nil {
		return err
	}
	unlock() // resuming a worker takes s.workers itself
	said := map[string]string{"approved": "approved", "cancelled": "cancelled: the card was closed, so do not proceed"}[kind]
	if text != "" {
		said = text
	}
	a.resumeTask(p, said, line.Approval)
	return nil
}

// answerTo is the session that owns the card's task, which an answer is addressed to (the ledger's to), and the inbox file
// that carries it: an Internal dashboard task (its area or its owner) is Internal dashboard's; any other task is its
// owner's, else its session's, else Factory main's. Internal dashboard, Slack and Skills each have an answers file of their
// own, so an answer wakes only its owner; every other answer goes to needs.jsonl, which Factory main reads.
func (a *answers) answerTo(ctx context.Context, p postLine) (inbox, to string, err error) {
	to = factoryMainSession
	if a.st != nil {
		var owner, session, area string
		err = a.st.db.QueryRowContext(ctx, `SELECT t.owner, t.session, COALESCE(a.area, '') FROM tasks t
			LEFT JOIN task_area a ON a.task_id = t.id
			WHERE t.id = COALESCE((SELECT task_id FROM aliases WHERE alias = ?1), ?1)`, p.taskName()).Scan(&owner, &session, &area)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return "", "", err
		case area == dashboardSession || owner == dashboardSession:
			to = dashboardSession
		default:
			to = cmp.Or(owner, session, factoryMainSession)
		}
	}
	if to == dashboardSession {
		return "inbox.jsonl", to, nil
	}
	if file, ok := ownAnswers[to]; ok {
		return file, to, nil
	}
	return "needs.jsonl", to, nil
}

// ownAnswers is the answers file of each on-demand session that owns cards, next to needs.jsonl; the inboxes plugin
// (jobs/frontdesk-channel/inboxes/server.ts) and inboxBoxes read the same names.
var ownAnswers = map[string]string{"Slack": "answers-slack.jsonl", "Skills": "answers-skills.jsonl"}

// recordIssue marks a change request, in full, as an issue of the card's task (aliases resolved), which holds its VM
// until Factory main resolves it. A card whose name is no task has no VM to hold.
func (a *answers) recordIssue(ctx context.Context, p postLine, text string) error {
	if a.st == nil {
		return nil
	}
	id, err := a.st.taskIDStrict(ctx, p.taskName())
	if err != nil || id == "" {
		return err
	}
	if strings.TrimSpace(text) == "" {
		text = "changes requested on a card"
	}
	return a.st.update(ctx, id, nil, &TaskEvent{Text: strings.TrimSpace(text), Kind: eventNote, Issue: issueRaised}, "")
}

// closeCard is the one place a card is marked answered: the page lists a card until a line names it. kind "replaced" is a
// newer card for the same ask taking over; it is never an answer.
// sender is who answered, verified, and choice the number they picked.
func (a *answers) closeCard(ctx context.Context, ts, kind, by, sender, choice string) error {
	if err := a.st.recordCard(ctx, ts, cardWrite{Action: "answered", Answer: kind, By: by, Sender: sender, Choice: choice}, time.Now()); err != nil {
		return err
	}
	return nil
}

func (a *answers) resumeTask(p postLine, said, approval string) {
	if a.resume != nil {
		a.resume(p.taskName(), p.TS, said, approval)
	}
}

// answeredBy names who answered on an answer's inbox line and, for a teammate answering a card an admin shared with them,
// who shared it and the grant that allowed it.
func (a *answers) answeredBy(ctx context.Context, p postLine, sender string, line inboxAnswer) inboxAnswer {
	line.Sender = sender
	if a.st != nil && !isAdmin(sender) && !a.st.askedBy(ctx, p.taskName(), sender) {
		line.Grant, line.SharedBy = a.st.shareGrant(ctx, p, sender)
	}
	return line
}

// settle records a to-do's Done for the session that owns its task.
func (a *answers) settle(ctx context.Context, p postLine, by, sender, text string) (string, error) {
	inbox, _, err := a.answerTo(ctx, p)
	if err != nil {
		return "", err
	}
	line := inboxAnswer{At: unixNow(), Feature: p.Feature, Kind: "done", Text: text, ThreadTS: p.TS}
	if sender != "" {
		line = a.answeredBy(ctx, p, sender, line)
	}
	if err := appendJSONLine(a.path(inbox), line); err != nil {
		return "", err
	}
	if err := a.closeCard(ctx, p.TS, "done", by, sender, ""); err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(text, "\n")
	a.resumeTask(p, fmt.Sprintf("Done: what the card asked was done (%s)", firstRunes(first, 120)), "")
	return "Done", nil
}

// resolve closes a card whose matter resolved without the person; it is the desk's own action, so it is never an approval.
func (a *answers) resolve(ctx context.Context, ts, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > maxText {
		return "", badAnswer("say why it resolved, in at most 8 KiB")
	}
	p, ok, err := a.post(ctx, ts)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", badAnswer("no such post")
	}
	unlock, err := a.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	closed, by, err := a.st.cardClosure(ctx, ts)
	if err != nil {
		return "", err
	}
	if p.StepUp != "" && closed == "done" && by == stepUpCloser {
		return "Done", nil
	}
	ledger, err := a.st.ledgerLinesStrict(ctx)
	if err != nil {
		return "", err
	}
	// an approval in the ledger answers the card before the sweep records it
	if _, approved := ledgerAnswers(ledger, p, func(task, sender string) bool { return a.st.askedBy(ctx, task, sender) }); closed != "" || approved {
		return "", &answerError{409, "already answered"}
	}
	inbox, _, err := a.answerTo(ctx, p)
	if err != nil {
		return "", err
	}
	// the card's chat shows the reason, as a worker's word; it comes first, so a failed write tells the owner nothing
	if err := a.st.addChat(ctx, ts, "", text, false, nil); err != nil {
		return "", err
	}
	if err := appendJSONLine(a.path(inbox), inboxAnswer{At: unixNow(), Feature: p.Feature, Kind: "resolved", Text: text, ThreadTS: p.TS}); err != nil {
		return "", err
	}
	return "Resolved", a.closeCard(ctx, ts, "resolved", "desk", "", "")
}

// closeQuestions closes the to-dos of a task that is done or cancelled as resolved.
// Any other open card waits for the person: the task's desk is told which are left.
func (a *answers) closeQuestions(ctx context.Context, task, state string) error {
	open, err := a.st.openPosts(ctx, task)
	if err != nil {
		return err
	}
	var errs []error
	var left, ids []string
	for _, p := range open {
		if !p.isTodo() {
			left, ids = append(left, cmp.Or(p.Title, p.Feature)+" "+cardPage+p.TS), append(ids, p.TS)
			continue
		}
		var answered *answerError
		if _, err := a.resolve(ctx, p.TS, "Its task "+task+" is "+state+"."); err != nil && !errors.As(err, &answered) {
			errs = append(errs, fmt.Errorf("card %s: %w", p.TS, err))
		}
	}
	if len(left) > 0 {
		errs = append(errs, a.st.tellDesk(ctx, task, "left-open-"+task+"-"+strings.Join(ids, "-"),
			fmt.Sprintf("cards left open · %s · the task is %s, and these wait for an answer: %s", task, state, strings.Join(left, ", "))))
	}
	return errors.Join(errs...)
}

// backlog files a todo issue from a card without approving it.
func (a *answers) backlog(ctx context.Context, p postLine, sender string) (string, error) {
	inbox, _, err := a.answerTo(ctx, p) // before the issue: a failed read must not leave an issue behind for a retry to repeat
	if err != nil {
		return "", err
	}
	item := p.Note
	first, _, _ := strings.Cut(item, "\n")
	// a choice card's note leads with its recommendation
	issue, err := a.createIssue(cmp.Or(p.Title, first), item, cardPage+p.TS) //nolint:contextcheck // Issue creation must finish independently of the request, with its existing timeout.
	if err != nil {
		return "", badAnswer("could not file an issue: " + err.Error())
	}
	// delivered before the record, as every answer is: a failure may repeat it, and never loses it
	if err := appendJSONLine(a.path(inbox), a.answeredBy(ctx, p, sender, inboxAnswer{At: unixNow(), Feature: p.Feature, Kind: "backlogged", Text: item, ThreadTS: p.TS, Issue: issue})); err != nil {
		return "", err
	}
	if err := a.st.recordCard(ctx, p.TS, cardWrite{Action: "answered", Answer: "backlogged", By: issue, Sender: sender}, time.Now()); err != nil {
		return "", err
	}
	return "Filed as " + issue + "; its worker starts in priority order", nil
}

func (a *answers) createIssue(title, item, link string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, a.factory, "issues", "create", "--json", "--status", "todo", "--severity", "medium", //nolint:gosec // The factory executable comes from operator configuration and issue arguments from the saved card.
		"--title", firstRunes(title, 200), "--summary", item+"\nCard: "+link).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			lines := strings.Split(strings.TrimSpace(string(exit.Stderr)), "\n")
			return "", errors.New(trimTo(lines[len(lines)-1], 200))
		}
		return "", err
	}
	var reply struct {
		ID    string `json:"id"`
		Issue struct {
			ID string `json:"id"`
		} `json:"issue"`
	}
	err = json.Unmarshal(out, &reply) // a reply that names the issue counts even if another field doesn't decode
	id := reply.ID
	if id == "" {
		id = reply.Issue.ID
	}
	if !strings.HasPrefix(id, "m:") {
		return "", errors.Join(errors.New("the factory CLI returned no issue id"), err)
	}
	return id, nil
}

// sweep closes every open card the ledger answers (an approval Front desk recorded from chat), so the notifications and the
// timings agree with the page.
func (a *answers) sweep(ctx context.Context) error {
	posts, err := cardPosts(ctx, a.st.db)
	if err != nil {
		return err
	}
	done, err := a.closedIDs(ctx)
	if err != nil {
		return err
	}
	ledger := a.st.ledgerLines(ctx)
	for _, p := range posts {
		if p.TS == "" || done[p.TS] {
			continue
		}
		l, ok := ledgerAnswers(ledger, p, func(task, sender string) bool { return a.st.askedBy(ctx, task, sender) })
		if !ok {
			continue
		}
		unlock, err := a.lock()
		if err != nil {
			return err
		}
		if now, cerr := a.closedIDs(ctx); cerr != nil {
			err = cerr
		} else if !now[p.TS] {
			err = a.closeCard(ctx, p.TS, "approved", "ledger", l.Sender, l.Scope.Choice)
		}
		unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

// runAnswerCommand is `frontdesk-service answer approve|changes|backlog|choose|done|cancelled|resolved <ts> [-text t]
// [-choice c] [-message id]`: a desk closing a card answered in chat, with the message that answered it, or resolved with no message. The service records it.
func runAnswerCommand(socket string, args []string, out *os.File) error {
	usage := errors.New("usage: frontdesk-service answer approve|changes|backlog|choose|done|cancelled <ts> -message <id of the message that answered> [-text <their words>] [-choice <number>]\n       frontdesk-service answer resolved <ts> -text <why the matter resolved without the person>")
	if len(args) < 2 {
		return usage
	}
	body := map[string]string{"kind": args[0]}
	rest := args[2:]
	for len(rest) > 0 {
		name, value, ok := strings.Cut(strings.TrimLeft(rest[0], "-"), "=")
		if !ok && len(rest) > 1 {
			value, ok, rest = rest[1], true, rest[1:]
		}
		if !ok || name != "text" && name != "choice" && name != "message" {
			return usage
		}
		body[name] = value
		rest = rest[1:]
	}
	raw, _ := json.Marshal(body) //nolint:errchkjson // Strings only.
	reply, err := postAdminReply(socket, "answers/"+args[1], raw)
	if err == nil {
		_, _ = fmt.Fprintln(out, strings.TrimSpace(string(reply)))
	}
	return err
}

// firstRunes is s cut to at most n characters.
func firstRunes(s string, n int) string {
	return sharedtext.FirstRunes(s, n)
}

// follow closes the cards the ledger answers every half minute, and retries the failed resumes every minute.
func (a *answers) follow(ctx context.Context, r *resumer, resumeWake <-chan struct{}) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for ticks := 0; ; {
		select {
		case <-ctx.Done():
			return
		case <-resumeWake:
			go r.retryPending(context.WithoutCancel(ctx)) // starting a worker can take minutes; the sweep goes on meanwhile
			continue
		case <-tick.C:
			ticks++
		}
		if err := a.sweep(context.WithoutCancel(ctx)); err != nil {
			slog.Error(fmt.Sprintf("sweep cards: %v", err))
		}
		go a.deliverChat(ctx)
		if ticks%2 == 0 {
			go r.retryPending(context.WithoutCancel(ctx))
		}
	}
}
