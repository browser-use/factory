package frontdesk

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The admin socket is how processes on this VM reach the service, and it is never reachable from the network. Owner-only
// file permissions let any of them read and do the work of a task. What only a desk, the card paths or the factory's own jobs
// may do (answer a card, notify as the factory, write to a desk's inbox) also needs the service's key, which `frontdesk-service`
// sends by itself. A side chat runs where that key is absent (sideChatCommand), so it is refused however it spells the request.

// taskWrite is one write to a task. Fields left out stay as they are; a new task needs a title.
type taskWrite struct {
	Title      *string `json:"title"`
	Owner      *string `json:"owner"`
	Asker      *string `json:"asker"` // the desk id of who asked for the task; empty clears it
	Session    *string `json:"session"`
	Step       *string `json:"step"`
	State      *string `json:"state"`
	StatusLine *string `json:"status_line"`
	Area       *string `json:"area"`       // one of taskAreas; empty clears one set by hand
	About      *string `json:"about"`      // what the task is for, one or two plain sentences
	IssueLink  *string `json:"issue_link"` // the Factory issue it works on, m:<n> or f:<n>; empty removes the link
	Asked      *string `json:"asked"`      // when Admin asked for the task, RFC 3339
	PR         string  `json:"pr"`         // owner/repo#number, linked to the task
	Event      *struct {
		Text string `json:"text"`
		URL  string `json:"url"`
	} `json:"event"`
	Issue    *string `json:"issue"`            // an issue raised on the task: holds the task's VM until resolved
	Resolved *string `json:"resolved"`         // what closed or fixed the task's issues
	Version  *int64  `json:"version"`          // with Resolved: the issues_version its writer reviewed; refused when it is no longer current
	Create   bool    `json:"create,omitempty"` // only a new task: refused when the id or an alias already names one
	Desk     *string `json:"desk"`             // for a task with no asker: its parent's asker, else this calling desk ("" none); Asker wins
}

// stateEvent is the event that puts the task in the given state: running reopens it, done or cancelled closes it. It is nil
// when the task is already there and nothing more was said.
func stateEvent(ctx context.Context, tasks *store, id, state string, ev *TaskEvent) (*TaskEvent, error) {
	t, err := tasks.task(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if ev == nil {
		if state == "running" && t.closedAt.IsZero() || state != "running" && t.State == state && !t.closedAt.IsZero() {
			return nil, nil
		}
		ev = &TaskEvent{Text: map[string]string{"running": "Reopened", "done": "Marked done", "cancelled": "Marked cancelled"}[state]}
	}
	ev.Kind = state
	if state == "running" {
		ev.Kind = "" // activity: it reopens the task
	}
	return ev, nil
}

func hasKey(key string, r *http.Request) bool {
	token, isBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	want := sha256.Sum256([]byte(key))
	got := sha256.Sum256([]byte(token))
	return key != "" && isBearer && subtle.ConstantTimeCompare(got[:], want[:]) == 1
}

// needsKey refuses a caller that does not send the service's key.
func needsKey(key string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !hasKey(key, r) {
			fail(w, 403, "this write needs the service's key as a bearer token, from ~/.config/frontdesk-service/key; frontdesk-service sends it where it can read it, and a side chat cannot: only Front desk answers cards and notifies, from the main chat")
			return
		}
		next(w, r)
	}
}

func adminHandler(key string, tasks *store, track *tracker, notes *notifier, ans *answers, service *server, plugins ...pluginRegistry) http.Handler {
	// Validate every pattern together once (ServeMux rejects conflicts), then layer the muxes so precedence is fixed:
	// key-checked plugin routes first, so no other route can answer a request one of them matches; then legacy plugin
	// routes on their historical mux; then the core routes.
	_ = adminHandlerMux(key, tasks, track, notes, ans, service, true, plugins...)
	legacy := http.NewServeMux()
	legacy.Handle("/", adminHandlerMux(key, tasks, track, notes, ans, service, false, plugins...))
	front := http.NewServeMux()
	front.Handle("/", legacy)
	for _, registry := range plugins {
		var old, authenticated pluginRegistry
		for _, plugin := range registry {
			if plugin.adminRoute == nil {
				old = append(old, plugin)
			} else {
				authenticated = append(authenticated, plugin)
			}
		}
		if err := old.mountAdmin(legacy, key); err != nil {
			panic(err)
		}
		for _, plugin := range authenticated {
			for _, pattern := range plugin.descriptor.Routes {
				if ownsEveryPath(pattern) {
					panic(fmt.Errorf("plugin %q: admin route %q would own every admin path", plugin.descriptor.Name, pattern))
				}
			}
		}
		if err := authenticated.mountAdmin(front, key); err != nil {
			panic(err)
		}
	}
	return front
}

// ownsEveryPath reports whether a ServeMux pattern matches every path: "/" or "/{name...}", with any method or host.
func ownsEveryPath(pattern string) bool {
	fields := strings.Fields(pattern)
	target := fields[len(fields)-1]
	_, rest, _ := strings.Cut(target, "/")
	path := "/" + rest
	return path == "/" || (strings.HasPrefix(path, "/{") && strings.HasSuffix(path, "...}") && strings.Count(path, "/") == 1)
}

func adminHandlerMux(key string, tasks *store, track *tracker, notes *notifier, ans *answers, service *server, validateLegacy bool, plugins ...pluginRegistry) http.Handler {
	mux := http.NewServeMux()
	var slackProcess *pluginSupervisor
	if service != nil {
		slackProcess = service.cfg.slackProcess
	}
	if err := slackAdminRoutesWith(slackProcess).mountAdmin(mux); err != nil {
		panic(err)
	}
	if err := usageAdmin(tasks).mountAdmin(mux); err != nil {
		panic(err)
	}
	// `frontdesk-service preview` and ask --preview: mark a posted page for link previews
	mux.HandleFunc("POST /artifact-previews/{id}", needsKey(key, linkPreviewHandler(tasks)))
	mux.HandleFunc("POST /artifact-previews/{id}/off", needsKey(key, linkPreviewOffHandler(tasks)))
	// `frontdesk-service answer`: a desk closing a card answered in chat
	mux.HandleFunc("POST /answers/{ts}", needsKey(key, func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Kind, Text, Choice, Message string }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&body); err != nil || ans == nil || !slackTS.MatchString(r.PathValue("ts")) {
			fail(w, 400, "body must be {\"kind\", \"text\", \"choice\"} for a card")
			return
		}
		if body.Kind == "resolved" {
			summary, err := ans.resolve(context.WithoutCancel(r.Context()), r.PathValue("ts"), body.Text)
			respondAnswer(w, r.PathValue("ts"), summary, err)
			return
		}
		workerDone := body.Kind == "done" && body.Message == ""
		if body.Kind == "approve" || body.Kind == "choose" || workerDone {
			p, _, err := ans.post(r.Context(), r.PathValue("ts"))
			if err != nil {
				fail(w, 503, err.Error())
				return
			}
			if workerDone && p.StepUp != "" {
				text := strings.TrimSpace(body.Text)
				if text == "" || len(text) > maxText {
					fail(w, 400, "say what exe.dev approved, in at most 8 KiB")
					return
				}
				summary, err := ans.answer(context.WithoutCancel(r.Context()), body.Kind, r.PathValue("ts"), text, "", "")
				respondAnswer(w, r.PathValue("ts"), summary, err)
				return
			}
			if p.Passkey && !workerDone {
				failApprovalAnswer(w, 400, approveOnDashboard)
				return
			}
		}
		said, err := wordMessage(r.Context(), ans.st, body.Message)
		if err != nil {
			fail(w, 403, "an answer needs the message that gave it (-message <id>): "+err.Error())
			return
		}
		// Words said before the card was posted are not an answer to it.
		posted, err := ans.st.cardPostedAt(r.Context(), r.PathValue("ts"))
		if err != nil {
			fail(w, 503, err.Error())
			return
		}
		if !posted.IsZero() && said.saidAt().Before(posted) {
			fail(w, 409, "message "+body.Message+" was sent before this card was posted, so it does not answer it: close a card yourself with answer resolved <ts> -text <why>, or wait for the person's answer")
			return
		}
		if said.Spoken {
			// words said in a call answer nothing yet: the person hears the read-back and must say confirm (voice_cards.go)
			say, err := ans.proposeByVoice(context.WithoutCancel(r.Context()), r.PathValue("ts"), body.Kind, body.Choice, body.Text, said)
			if err != nil {
				respondAnswer(w, r.PathValue("ts"), "", err)
				return
			}
			respond(w, 200, map[string]any{"ok": true, "ts": r.PathValue("ts"), "pending": "voice", "say": say,
				"next": "Reply with exactly the say text. Nothing is answered unless the person then says confirm."})
			return
		}
		// an approval's quote is what the message says, so the ledger shows the words it rests on
		text := cmp.Or(body.Text, firstRunes(said.Text, 500))
		if body.Kind == "approve" {
			text = firstRunes(said.Text, 500)
		}
		summary, err := ans.answer(context.WithoutCancel(r.Context()), body.Kind, r.PathValue("ts"), text, body.Choice, said.Sender)
		respondAnswer(w, r.PathValue("ts"), summary, err)
	}))
	if service != nil { // `frontdesk-service desk add`: a further desk of a person (desks.go)
		service.deskAdminRoutes(mux, key)
		mux.HandleFunc("POST /desks", needsKey(key, func(w http.ResponseWriter, r *http.Request) {
			var body loopDeskWrite
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&body); err != nil {
				fail(w, 400, "body must be a desk write")
				return
			}
			record, err := service.desks.addLoopDesk(body.ID, body.Owner, body.Loop, body.Skill, time.Now().In(ist), body.Worker)
			if err != nil {
				fail(w, 400, err.Error())
				return
			}
			service.desks.runner.trigger()
			respond(w, 200, record)
		}))
	}
	if service != nil {
		mux.HandleFunc("GET /card-rule", service.serveCardRule)
		// a desk's chat as the page shows it, for `frontdesk-service desk`, `file` and `tidy` (chat_threads.go deskChat)
		mux.HandleFunc("GET /desk-items", func(w http.ResponseWriter, r *http.Request) {
			id := r.URL.Query().Get("desk")
			if !deskName.MatchString(id) {
				fail(w, 400, "desk must name a desk")
				return
			}
			respond(w, 200, service.deskChat(context.WithoutCancel(r.Context()), id))
		})
	}
	mux.HandleFunc("POST /notify", needsKey(key, notifyHandler(notes, tasks)))
	// `frontdesk-service chat`: a card's worker reading and answering the chat beside it
	mux.HandleFunc("GET /cards/{ts}/chat", func(w http.ResponseWriter, r *http.Request) {
		if ans == nil || !slackTS.MatchString(r.PathValue("ts")) {
			fail(w, 400, "not a card")
			return
		}
		view, err := ans.chatView(r.Context(), r.PathValue("ts"))
		if err != nil {
			respondAnswer(w, r.PathValue("ts"), "", err)
			return
		}
		respond(w, 200, view)
	})
	mux.HandleFunc("POST /cards/{ts}/chat", needsKey(key, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text string `json:"text"`
			More bool   `json:"more"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&body); err != nil || ans == nil || !slackTS.MatchString(r.PathValue("ts")) || len(body.Text) > maxText {
			fail(w, 400, "body must be {\"text\", \"more\"} for a card")
			return
		}
		respondAnswer(w, r.PathValue("ts"), "Sent", ans.chatReply(context.WithoutCancel(r.Context()), notes, r.PathValue("ts"), body.Text, body.More))
	}))
	mux.HandleFunc("POST /tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		var body taskWrite
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			fail(w, 400, "body must be a task write")
			return
		}
		set := func(dst *string, v *string) {
			if v != nil {
				*dst = *v
			}
		}
		change := func(t *Task) {
			set(&t.Title, body.Title)
			set(&t.Owner, body.Owner)
			set(&t.Session, body.Session)
			set(&t.StatusLine, body.StatusLine)
		}
		if body.State != nil && *body.State != "running" && *body.State != "done" && *body.State != "cancelled" {
			fail(w, 400, "state must be running, done or cancelled") // the rest is worked out from the session, cards and pull requests
			return
		}
		if body.Area != nil && strings.TrimSpace(*body.Area) != "" && canonicalArea(*body.Area) == "" {
			fail(w, 400, "area must be one of "+strings.Join(taskAreas, ", ")) // before anything is written
			return
		}
		closed := ""
		closing := context.WithoutCancel(r.Context())
		defer func() { // after the unlock below: an answer takes its own lock first, then workers
			if closed != "" && ans != nil {
				if err := ans.closeQuestions(closing, closed, *body.State); err != nil {
					slog.Error("close the cards of a closed task", "task", closed, "err", err)
				}
			}
		}()
		tasks.workers.Lock()
		defer tasks.workers.Unlock()
		id := r.PathValue("id")
		if t := tasks.taskID(context.WithoutCancel(r.Context()), id); t != "" {
			id = t // an alias kept from before names its task
		}
		if body.Create && (body.Title == nil || strings.TrimSpace(*body.Title) == "") {
			fail(w, 400, "a new task needs a title")
			return
		}
		for field, a := range map[string]*string{"asker": body.Asker, "calling desk": body.Desk} {
			if a == nil {
				continue
			}
			if err := tasks.checkAsker(*a); err != nil {
				fail(w, 400, field+": "+err.Error()) // before anything is written
				return
			}
		}
		var err error
		var asked time.Time
		if body.IssueLink != nil && *body.IssueLink != "" && !issueKey.MatchString(*body.IssueLink) {
			fail(w, 400, "issue-link must be m:<n> or f:<n>") // before anything is written
			return
		}
		if body.Asked != nil {
			var err error
			if asked, err = time.Parse(time.RFC3339, *body.Asked); err != nil {
				fail(w, 400, "asked must be a time like 2026-11-04T20:07:09+05:30")
				return
			}
		}
		var ev *TaskEvent
		if body.Event != nil {
			ev = &TaskEvent{Text: body.Event.Text, URL: body.Event.URL, Kind: eventNote} // a note: only -state running reopens a task
		}
		if body.Issue != nil || body.Resolved != nil {
			mark, text := issueRaised, body.Issue
			if body.Resolved != nil {
				mark, text = issueResolved, body.Resolved
			}
			switch {
			case body.Issue != nil && body.Resolved != nil:
				fail(w, 400, "raise an issue or resolve, not both")
				return
			case body.Event != nil || body.State != nil:
				fail(w, 400, "an issue or a resolution is its own write, without -event or -state")
				return
			case strings.TrimSpace(*text) == "":
				fail(w, 400, "say what the issue is, or what resolved it")
				return
			}
			if body.Resolved != nil && body.Version == nil {
				fail(w, 400, "-resolved needs -version <v>: the issues_version from the vm-facts answer whose issues you reviewed")
				return
			}
			ev = &TaskEvent{Text: *text, Kind: eventNote, Issue: mark}
			if body.Resolved != nil {
				ev.issuesVersion = body.Version
			}
		}
		if body.State != nil {
			if *body.State == "done" {
				open, err := tasks.alertsLeftOpen(closing, id)
				if err != nil {
					fail(w, 500, err.Error())
					return
				}
				if len(open) > 0 {
					fail(w, 409, fmt.Sprintf(`alerts %[2]s of this investigation are still open: when the evidence settles them, frontdesk-service alert result --task %[1]s --text "<one line>" --over; if only a person can, ask on a card and wait`, id, strings.Join(open, ", ")))
					return
				}
			}
			if ev, err = stateEvent(context.WithoutCancel(r.Context()), tasks, id, *body.State, ev); err != nil {
				fail(w, 500, err.Error())
				return
			}
		}
		if body.Create { // after every check, and checked and created in one write, as a chat's automatic thread is (chat_force.go createTask)
			switch created, err := tasks.createTask(context.WithoutCancel(r.Context()), id, *body.Title, nil); {
			case err != nil:
				fail(w, 503, err.Error())
				return
			case !created:
				fail(w, 409, "task "+id+" already exists")
				return
			}
		}
		if err := tasks.update(context.WithoutCancel(r.Context()), id, change, ev, ""); err != nil {
			if errors.Is(err, errStaleIssues) {
				fail(w, 409, err.Error())
				return
			}
			fail(w, 400, err.Error())
			return
		}
		if body.State != nil && *body.State != "running" {
			closed = id
		}
		if body.IssueLink != nil {
			if err := tasks.setIssueLink(context.WithoutCancel(r.Context()), id, *body.IssueLink); err != nil {
				fail(w, 500, err.Error())
				return
			}
		}
		if body.About != nil {
			if err := tasks.setAbout(context.WithoutCancel(r.Context()), id, *body.About); err != nil {
				fail(w, 500, err.Error())
				return
			}
		}
		if body.Area != nil {
			if err := setAreaByHand(context.WithoutCancel(r.Context()), tasks, id, *body.Area); err != nil {
				fail(w, 400, err.Error())
				return
			}
		}
		reply := map[string]string{"id": id}
		if body.Asker != nil {
			if err := tasks.setAsker(context.WithoutCancel(r.Context()), id, *body.Asker); err != nil {
				fail(w, 400, err.Error())
				return
			}
			reply["asker"] = *body.Asker
		} else if body.Desk != nil {
			recorded, err := tasks.claimAsker(context.WithoutCancel(r.Context()), id, *body.Desk)
			if err != nil {
				fail(w, 500, err.Error())
				return
			}
			reply["asker"] = recorded // start picks the worker's settings by it
		}
		if body.Asked != nil {
			if err := tasks.setAsked(context.WithoutCancel(r.Context()), id, asked, false); err != nil {
				fail(w, 500, err.Error())
				return
			}
		}
		if body.Step != nil {
			// a step set by hand holds for the task's pull requests too, which otherwise would pull it back
			if err := tasks.setPRSteps(context.WithoutCancel(r.Context()), id, *body.Step); err != nil {
				fail(w, 400, err.Error())
				return
			}
		}
		if body.PR != "" {
			repo, n, ok := splitRepoRef(body.PR)
			if !ok {
				fail(w, 400, "pr must look like owner/repo#123")
				return
			}
			if _, err := tasks.linkPR(context.WithoutCancel(r.Context()), id, repo, n); err != nil {
				fail(w, 400, err.Error())
				return
			}
			track.enqueue(prKey{repo, n})
		}
		respond(w, 200, reply)
	})
	writeCard := func(action string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var body cardWrite
			limit := int64(maxBody)
			if action == "posted" {
				limit += 256 << 10 // an inline to-do page, including its CSS and fonts
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&body); err != nil {
				fail(w, 400, "body must be a card write")
				return
			}
			body.Action = action
			if action == "posted" && service != nil {
				if err := service.firstStepUp(r.Context(), r.PathValue("ts"), &body); err != nil {
					fail(w, 400, err.Error())
					return
				}
			}
			if action == "posted" && ans != nil {
				unlock, err := ans.lock()
				if err != nil {
					fail(w, 500, err.Error())
					return
				}
				defer unlock()
			}
			// the time is read under the write lock, so a card's posted_at is never before it could be seen (the answer guard)
			if err := tasks.recordCard(context.WithoutCancel(r.Context()), r.PathValue("ts"), body, time.Time{}); err != nil {
				fail(w, 400, err.Error())
				return
			}
			respond(w, 200, map[string]string{"ts": r.PathValue("ts")})
		}
	}
	mux.HandleFunc("POST /cards/{ts}", writeCard("posted"))
	mux.HandleFunc("POST /cards/{ts}/answered", needsKey(key, writeCard("answered")))
	mux.HandleFunc("POST /cards/{ts}/notify", cardNotifyHandler(tasks, notes))
	mux.HandleFunc("GET /cards", func(w http.ResponseWriter, r *http.Request) {
		if name := r.URL.Query().Get("task"); name != "" { // the open decision cards posted under exactly this name, for ask
			open, err := tasks.openCardsOf(context.WithoutCancel(r.Context()), name)
			if err != nil {
				fail(w, 503, err.Error())
				return
			}
			respond(w, 200, open)
			return
		}
		if tasks.openCardList == nil {
			fail(w, 503, "cards unavailable")
			return
		}
		type card struct {
			ID     string    `json:"ts"`
			Task   string    `json:"task"`
			Kind   string    `json:"kind"`
			Title  string    `json:"title"`
			At     time.Time `json:"at"`
			Text   string    `json:"text,omitempty"`   // with all
			Images int       `json:"images,omitempty"` // with all
			Answer string    `json:"answer,omitempty"`
			When   time.Time `json:"answered_at,omitzero"`
			Desk   string    `json:"desk"` // the desk it shows on; Admin's when no desk asked for its task
		}
		out := []card{}
		want := r.URL.Query().Get("desk")
		if r.URL.Query().Get("all") != "" {
			for _, a := range allCardsOf(context.WithoutCancel(r.Context()), tasks.openCardList(), tasks, nil) {
				if desk := cmp.Or(a.Desk, primaryAdminLogin); want == "" || desk == want {
					out = append(out, card{a.ID, a.Feature, a.Kind, a.Title, a.At, a.Text, len(a.Images), a.Answer, a.AnsweredAt, desk})
				}
			}
			respond(w, 200, out)
			return
		}
		for _, a := range tasks.openCardList() {
			if desk := cmp.Or(a.Desk, primaryAdminLogin); want == "" || desk == want {
				out = append(out, card{ID: a.ID, Task: a.Task, Kind: a.Kind, Title: a.Title, At: a.At, Desk: desk})
			}
		}
		respond(w, 200, out)
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		st, ok, err := tasks.statusFromSessions(context.WithoutCancel(r.Context()), tasks.watchdog, time.Now().In(ist))
		switch {
		case err != nil:
			fail(w, 503, err.Error())
		case !ok:
			fail(w, 503, "the session list has not been read yet")
		default:
			respond(w, 200, st)
		}
	})
	if err := exevmsAdmin(tasks).mountAdmin(mux); err != nil {
		panic(err)
	}
	mux.HandleFunc("GET /turn-check/{session}", func(w http.ResponseWriter, r *http.Request) {
		v, err := tasks.turnCheck(context.WithoutCancel(r.Context()), r.PathValue("session"), time.Now())
		if err != nil {
			fail(w, 503, err.Error())
			return
		}
		if v.Block {
			log.Printf("turn-check: stopped %q at the end of its turn: task %s has no card, wait or done", r.PathValue("session"), v.Task)
		}
		respond(w, 200, v)
	})
	// the desk that asked for a task, aliases resolved; empty when nobody did through a desk (ask draws its card for that desk)
	mux.HandleFunc("GET /tasks/{id}/desk", func(w http.ResponseWriter, r *http.Request) {
		ctx, id := context.WithoutCancel(r.Context()), r.PathValue("id")
		desk, err := tasks.askerOfStrict(ctx, id)
		if err != nil {
			fail(w, 503, err.Error())
			return
		}
		respond(w, 200, map[string]string{"desk": desk})
	})
	mux.HandleFunc("GET /tasks", func(w http.ResponseWriter, r *http.Request) {
		if !tasks.liveRead() {
			fail(w, 503, "the service has not read the sessions and cards since it started; try again in a minute")
			return
		}
		snap, err := tasks.snapshot(context.WithoutCancel(r.Context()))
		if err != nil {
			fail(w, 503, err.Error())
			return
		}
		links, err := tasks.issueLinks(context.WithoutCancel(r.Context()))
		if err != nil {
			fail(w, 503, err.Error())
			return
		}
		issues := map[string][]string{}
		for _, l := range links {
			issues[l.task] = append(issues[l.task], l.issue)
		}
		out := make([]taskView, len(snap.Tasks))
		for i, t := range snap.Tasks {
			out[i] = taskView{ID: t.ID, Title: t.Title, Session: t.Session, State: t.State, Step: t.Step, Why: t.Why, Thread: t.Thread, StatusLine: t.StatusLine, Updated: t.Updated, Asker: t.Asker, Issues: issues[t.ID]}
			out[i].Closed, out[i].ClosedAt = t.closed, t.closedAt
			if t.closed == "" {
				out[i].WaitUntil = t.waitUntil.UTC()
				out[i].WaitWhat = t.waitWhat
			}
		}
		respond(w, 200, out)
	})
	mux.HandleFunc("POST /tasks/{id}/wait", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			waitRequest
			On   *string `json:"on"`
			Card *string `json:"card"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil || strings.TrimSpace(body.What) == "" {
			fail(w, 400, "body must be until and what")
			return
		}
		if body.On != nil || body.Card != nil {
			fail(w, 400, personWaitError)
			return
		}
		until, err := parseUntil(body.Until, time.Now())
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		id := tasks.taskID(context.WithoutCancel(r.Context()), r.PathValue("id")) // an alias works as for the other task commands
		if id == "" {
			fail(w, 404, errNoTask.Error())
			return
		}
		switch err := tasks.setWait(context.WithoutCancel(r.Context()), id, until, redactWait(trimTo(redactWait(body.What), 200))); {
		case errors.Is(err, errNoTask):
			fail(w, 404, err.Error())
		case err != nil:
			fail(w, 500, err.Error())
		default:
			respond(w, 200, map[string]string{"id": id, "until": until.Format(time.RFC3339)})
		}
	})
	mux.HandleFunc("POST /task-images/{id}/preview", func(w http.ResponseWriter, r *http.Request) {
		if err := tasks.setPreview(context.WithoutCancel(r.Context()), r.PathValue("id"), r.Body); err != nil {
			fail(w, 400, err.Error())
			return
		}
		respond(w, 200, map[string]any{"ok": true})
	})
	// converts, in the background and once, the PNG and JPEG images and previews kept before every picture was WebP
	mux.HandleFunc("POST /task-images/webp", func(w http.ResponseWriter, r *http.Request) {
		if !converting.TryLock() {
			fail(w, 409, "a conversion is already running")
			return
		}
		go func(ctx context.Context) { // outlives the request, which only starts it
			defer converting.Unlock()
			images, previews, err := tasks.convertOldImages(ctx)
			slog.Info(fmt.Sprintf("webp backfill: %d images and %d previews converted, error %v", images, previews, err))
		}(context.WithoutCancel(r.Context()))
		respond(w, 202, map[string]any{"started": true})
	})
	mux.HandleFunc("POST /tasks/{id}/images", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		at := time.Now()
		if v := q.Get("at"); v != "" {
			var err error
			if at, err = time.Parse(time.RFC3339, v); err != nil {
				fail(w, 400, "at must be a time like 2026-11-04T20:07:09+05:30")
				return
			}
		}
		typ, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
		id, err := tasks.addImage(context.WithoutCancel(r.Context()), r.PathValue("id"), q.Get("label"), q.Get("about"), q.Get("kind"), strings.TrimSpace(typ), at, r.Body)
		switch {
		case errors.Is(err, errNoTask):
			fail(w, 404, err.Error())
		case err != nil:
			fail(w, 400, err.Error())
		default:
			respond(w, 200, map[string]string{"id": id})
		}
	})
	if !validateLegacy {
		return mux
	}
	for _, registry := range plugins {
		if err := registry.mountAdmin(mux, key); err != nil {
			panic(err)
		}
	}
	return mux
}

func listenAdmin(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// a socket someone still answers on belongs to a running service: refuse rather than take it over
	c, err := (&net.Dialer{Timeout: time.Second}).DialContext(context.Background(), "unix", path)
	if err == nil {
		_ = c.Close()
	}
	if err == nil || (!errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, os.ErrNotExist)) {
		return nil, fmt.Errorf("admin socket %s is in use by a running service (%v)", path, err) //nolint:errorlint // err may be nil; preserve the existing diagnostic text
	}
	_ = os.Remove(path) // left behind by a service that died
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	// A successor may still be serving on this path.
	ln.SetUnlinkOnClose(false)
	return ln, nil
}

func serveAdmin(ln net.Listener, handler http.Handler, onState func(net.Conn, http.ConnState), done chan<- error) *http.Server {
	srv := &http.Server{Handler: handler, ConnState: onState, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second}
	go func() { done <- srv.Serve(ln) }()
	return srv
}

// runTaskCommand is `frontdesk-service task <id> [flags]`: create a task or change one, and optionally add an event.
func runTaskCommand(socket string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("task", flag.ContinueOnError)
	fs.SetOutput(out)
	var body taskWrite
	flagString := func(dst **string, name, usage string) {
		fs.Func(name, usage, func(v string) error { *dst = &v; return nil })
	}
	flagString(&body.Title, "title", "task title (required for a new task)")
	flagString(&body.Owner, "owner", "who does it now")
	flagString(&body.Asker, "asker", "only to file on another person's desk: that desk's id; a desk's own call takes its id")
	flagString(&body.Session, "session", "the Claude session working on it, as `claude agents` names it")
	flagString(&body.Step, "step", "building, testing or deployed, set on the merged pull requests")
	flagString(&body.State, "state", "done or cancelled closes the task, running reopens it")
	flagString(&body.StatusLine, "status", "one short line on where it stands")
	flagString(&body.Area, "area", "the area it works on: "+strings.Join(taskAreas, ", "))
	flagString(&body.About, "about", "one or two plain sentences saying what the task is for")
	flagString(&body.IssueLink, "issue-link", "the Factory issue it works on, m:<n> or f:<n>, whose status then follows the task; empty removes it")
	flagString(&body.Asked, "asked", "when Admin asked for the task, RFC 3339 like 2026-11-04T20:07:09+05:30")
	fs.StringVar(&body.PR, "pr", "", "link a pull request, owner/repo#123")
	flagString(&body.Issue, "issue", "an issue raised on the task, in one line: it holds the task's VM until -resolved")
	flagString(&body.Resolved, "resolved", "what closed or fixed the task's issues, in one line; needs -version")
	fs.Func("version", "with -resolved: the issues_version from the vm-facts answer you reviewed", func(v string) error {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return errors.New("-version must be the issues_version number")
		}
		body.Version = &n
		return nil
	})
	var text, url string
	fs.StringVar(&text, "event", "", "add a note with this text; a note never reopens a finished task (use -state running)")
	fs.StringVar(&url, "url", "", "link for the event")
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: frontdesk-service task <id> [-title t] [-session s] [-owner o] [-asker id] [-step s] [-state s] [-status l] [-area name] [-about text] [-issue-link m:<n>] [-asked t] [-pr owner/repo#n] [-event text [-url u]]")
	}
	id := args[0]
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if body.Asker == nil {
		// a desk's call gives a task with no asker its own desk; the service records it only while the task still has none
		desk, err := callerDesk()
		if err != nil {
			return err
		}
		if desk != "" {
			body.Desk = &desk
		}
	}
	eventSet := false
	fs.Visit(func(f *flag.Flag) { eventSet = eventSet || f.Name == "event" || f.Name == "url" })
	if eventSet && (body.Issue != nil || body.Resolved != nil) {
		return errors.New("-issue and -resolved are their own write: no -event or -url with them")
	}
	if text != "" {
		body.Event = &struct {
			Text string `json:"text"`
			URL  string `json:"url"`
		}{text, url}
	}
	raw, _ := json.Marshal(body) //nolint:errchkjson // Strings and an optional int64 only, including the event fields.
	if err := postAdmin(socket, "tasks/"+id, raw); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "ok %s\n", id)
	return nil
}

// taskView is one task as `frontdesk-service tasks` prints it: what the page shows, with the session it works through.
type taskView struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	Session    string    `json:"session"`
	State      string    `json:"state"`
	Closed     string    `json:"closed,omitempty"` // done or cancelled while it is closed by a close event; State can also read done from deployed PRs
	ClosedAt   time.Time `json:"closed_at,omitzero"`
	Asker      string    `json:"asker,omitempty"` // the desk id of who asked for it; empty when nobody did through a desk
	Step       string    `json:"step"`
	Why        string    `json:"why"`
	Thread     string    `json:"thread,omitempty"`
	StatusLine string    `json:"status_line,omitempty"`
	Updated    time.Time `json:"updated"`
	WaitUntil  time.Time `json:"wait_until,omitzero"` // when the declared wait of an open task ends; chat-check leaves its retired worker alone until then
	WaitWhat   string    `json:"wait_what,omitempty"` // what that wait is for: chat-check names it when it resumes the worker
	Issues     []string  `json:"issues,omitempty"`    // the Factory issues it works on, by link or by its issue-m-<n> name
}

// getCards is `frontdesk-service cards [-all] [-desk <id>]`: the cards open for Admin exactly as the Inbox lists them, newest
// first, as JSON, each with its desk.
func getCards(socket string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("cards", flag.ContinueOnError)
	all := fs.Bool("all", false, "every card ever posted, with its text, its files and how it was answered")
	desk := fs.String("desk", "", "only the cards on this desk")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q := url.Values{}
	if *all {
		q.Set("all", "1")
	}
	if *desk != "" {
		q.Set("desk", *desk)
	}
	return getAdmin(socket, "cards?"+q.Encode(), out)
}

// runTasksCommand is `frontdesk-service tasks`: every task as the page shows it, newest first within each priority, as JSON.
func runTasksCommand(socket string, out io.Writer) error { return getAdmin(socket, "tasks", out) }

// getAdmin copies the answer to a GET of a path of the admin socket to out.
func getAdmin(socket, path string, out io.Writer) error {
	return getAdminWithin(socket, path, 10*time.Second, out)
}

func getAdminWithin(socket, path string, timeout time.Duration, out io.Writer) error {
	return getAdminWithinContext(context.Background(), socket, path, timeout, out)
}

func getAdminWithinContext(ctx context.Context, socket, path string, timeout time.Duration, out io.Writer) error {
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}, Timeout: timeout}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://admin/"+path, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		reply, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(reply)))
	}
	_, err = io.Copy(out, resp.Body)
	return err
}

type waitRequest struct {
	Until string `json:"until"`
	What  string `json:"what"`
}

const personWaitError = "a wait on a person is a card: frontdesk-service ask"

// runWaitCommand records a timer for the worker.
func runWaitCommand(socket string, args []string, out io.Writer) error {
	return runWorkerOutcome(socket, "wait", args, out)
}

// runDoneCommand is `frontdesk-service done <task> --note <line>`: the worker's answer when its task is finished.
func runDoneCommand(socket string, args []string, out io.Writer) error {
	return runWorkerOutcome(socket, "done", args, out)
}

func runWorkerOutcome(socket, verb string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet(verb, flag.ContinueOnError)
	fs.SetOutput(out)
	var until, what string
	var personWait bool
	usage := fmt.Sprintf("usage: frontdesk-service %s <task> %s", verb, map[string]string{"wait": `--until "<HH:MM IST [d Mon]>" --what "<line>"`, "done": `--note "<line>"`}[verb])
	if verb == "wait" {
		fs.StringVar(&until, "until", "", `when the wait ends, like "02:00 IST 6 Nov"`)
		fs.StringVar(&what, "what", "", "what the worker waits for")
		fs.Usage = func() { _, _ = fmt.Fprintln(out, usage) }
		rejectPersonWait := func(string) error {
			personWait = true
			return nil
		}
		fs.BoolFunc("on", "", rejectPersonWait)
		fs.BoolFunc("card", "", rejectPersonWait)
	} else {
		fs.StringVar(&what, "note", "", "what was delivered")
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New(usage)
	}
	id := args[0]
	err := fs.Parse(args[1:])
	if personWait {
		return errors.New(personWaitError)
	}
	if err != nil {
		return err
	}
	if verb == "wait" && fs.NArg() != 0 {
		return fmt.Errorf("wait: unexpected argument %q", fs.Arg(0))
	}
	if strings.TrimSpace(what) == "" || (verb == "wait" && until == "") {
		return fmt.Errorf("%s needs its flags: see usage", verb)
	}
	var raw []byte
	path := "tasks/" + id
	if verb == "wait" {
		raw, _ = json.Marshal(waitRequest{Until: until, What: what}) //nolint:errchkjson // Strings only.
		path += "/wait"
	} else {
		state := "done"
		raw, _ = json.Marshal(taskWrite{State: &state, Event: &struct { //nolint:errchkjson // Strings and an optional int64 only, including the event fields.
			Text string `json:"text"`
			URL  string `json:"url"`
		}{"Worker said it is done: " + trimTo(redact(what), 200), ""}})
	}
	if err := postAdmin(socket, path, raw); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "ok %s\n", id)
	return nil
}

// adminPost sends a body to a path of the admin socket, with the service's key if this process can read it.
func adminPost(socket, path, contentType string, body io.Reader, timeout time.Duration) (*http.Response, error) {
	return adminPostContext(context.Background(), socket, path, contentType, body, timeout)
}

// adminPostContext posts to the admin socket with the caller's cancellation and timeout.
func adminPostContext(ctx context.Context, socket, path, contentType string, body io.Reader, timeout time.Duration) (*http.Response, error) {
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}, Timeout: timeout}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://admin/"+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	if home, err := os.UserHomeDir(); err == nil {
		if key, err := readKey(filepath.Join(home, ".config", "frontdesk-service", "key")); err == nil {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	return client.Do(req)
}

// postAdmin sends a JSON body to a path of the admin socket.
func postAdmin(socket, path string, raw []byte) error {
	_, err := postAdminReply(socket, path, raw)
	return err
}

// postAdminReply is postAdmin that also returns the reply. Its timeout covers an answer that files a backlog issue.
func postAdminReply(socket, path string, raw []byte) ([]byte, error) {
	resp, err := adminPost(socket, path, "application/json", strings.NewReader(string(raw)), 90*time.Second)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	reply, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode != http.StatusOK {
		return reply, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(reply)))
	}
	return reply, nil
}

// loopDeskWrite is the body of POST /desks.
type loopDeskWrite struct {
	ID     string `json:"id"`
	Owner  string `json:"owner"`
	Loop   string `json:"loop"`
	Skill  string `json:"skill,omitempty"`
	Worker bool   `json:"worker,omitempty"`
}

// runDeskCommand is `frontdesk-service desk add`.
func runDeskCommand(socket string, args []string, out io.Writer) error {
	if len(args) > 0 && (args[0] == "schedule" || args[0] == "progress" || args[0] == "remove" || args[0] == "skill") {
		return runDeskStateCommand(socket, args, out)
	}
	if len(args) == 0 || args[0] != "add" {
		return errors.New("usage: frontdesk-service desk add --id <id> --owner <desk id> --loop <name> [--skill <skill>] [--worker], or desk schedule, progress, skill or remove --id <id>")
	}
	fs := flag.NewFlagSet("desk add", flag.ContinueOnError)
	fs.SetOutput(out)
	var body loopDeskWrite
	fs.StringVar(&body.ID, "id", "", "desk id")
	fs.StringVar(&body.Owner, "owner", "", "owner's desk id")
	fs.StringVar(&body.Loop, "loop", "", "loop name")
	fs.StringVar(&body.Skill, "skill", "", "skill name (default front-desk)")
	fs.BoolVar(&body.Worker, "worker", false, "a worker-only loop: no desk session, only a worker schedule")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || body.ID == "" || body.Owner == "" || strings.TrimSpace(body.Loop) == "" {
		return errors.New("id, owner and loop are required")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	reply, err := postAdminReply(socket, "desks", raw)
	if err != nil {
		return err
	}
	_, err = out.Write(reply)
	return err
}
