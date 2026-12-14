// Package frontdesk serves the internal dashboard's Factory > Front desk page from this VM's files:
// area status from the running sessions, the conversation from Front desk's Claude transcripts, and new messages into its inbox.
// See skills/front-desk/SKILL.md. Factory routes require the gate; the original service routes require the bearer key.
package frontdesk

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"maps"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/issues"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/slack"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/usage"
)

const (
	addr      = "127.0.0.1:8420"
	frontDesk = "Front desk"

	maxText         = 8 << 10
	maxBody         = 64 << 10 // 8 KB of text JSON-escaped, plus the sender
	defaultPageSize = 20
	maxPageSize     = 100
	maxThreadSize   = 1000
	rateLimit       = 20 // messages per sender per rateWindow
	rateWindow      = time.Minute
)

// admins are the logins whose verified word counts as an admin's on every desk (AGENTS.md, Who has authority). What is
// Admin's own (his desk, his accounts, his Slack sends, his read marks) stays keyed on primaryAdminLogin.
var admins = append([]string{primaryAdminLogin}, configList("FRONTDESK_EXTRA_ADMINS")...)

// isAdmin says whether a verified login is one of the admins.
func isAdmin(login string) bool { return slices.Contains(admins, login) }

var (
	ist       = time.FixedZone("IST", 5*3600+1800)
	loginName = regexp.MustCompile(`^[A-Za-z0-9._+@-]{1,254}$`) // Admin's login, or a teammate's email
)

type config struct {
	home                     string
	key, login               string
	gateVerifier             *gateVerifier
	issueStore               *issues.Store
	projectsDir, sessionsDir string
	watchdogPath             string // the watchdog script, whose SESSIONS are the permanent sessions
	allowedIPs, filesDir     string
	blobs                    blobStore
	alertsPath               string // tasks.db, whose alerts GET /alerts serves
	healthDir                string // where POST /health/events writes the page's reports (health.go)
	loginsPath               string // the login doctor's state (doctor.go), served by GET /logins
	slackDir                 string // the Slack feed's inbox and the sent log, served by GET /slack-log
	slackProcess             *pluginSupervisor
	aiUsage                  usage.RouterSource // the account router's usage, served by GET /ai-usage
	logins                   accountLogins      // the account router's sign-ins for new accounts (accounts_login.go)
	routerAdmin              accountLogins      // the account router's own admin routes, such as an account's priority (ai_order.go)
	slack                    slackSay           // the factory bot's Slack, for teammates' daily threads (teammate_thread.go)
	store                    *store             // the live task list, served by GET /live/tasks and /live/stream
	webhook                  http.Handler       // the code host's deliveries, checked by signature instead of the key
	switchPath, mainInbox    string             // the factory's on/off switch, and Factory main's inbox that hears of a change
	background               bool               // defer the live service's desk deliverers until the background lock is held
	approvalsDir             string             // ask's state: the posts waiting for Admin's answer
	answers                  *answers           // writes Admin's answers to cards
	push                     *pusher            // native phone notifications
	// Teammates' desks. desksDir is the state directory holding the registry and the desks/ folders; without it only
	// Admin's desk exists.
	desksDir      string
	chanKey       string                // the key every desk's channel shares with this service
	channelURL    func(port int) string // where a desk's channel listens; default is loopback
	skipDeskCheck bool
	startSessions func()          // runs the watchdog so a new or stopped desk's session starts
	ctx           context.Context // stops the desks' deliverers; default is for the life of the process
	sideChatDir   string          // the folder desks run in, which a fork of one must run in too
	// sideChatOrphan overrides the constant, for a test
	sideChatOrphan time.Duration
	savedPagesDir  string // where each desk's newest chat page is kept for the reads right after a start; "" keeps none
	docsDir        string // the live export of software-factory main, whose rules, skills and templates GET /docs serves
	notesDir       string // ~/factory-notes, whose Markdown notes and drafts the notes viewer reads and edits (notes.go)
	notify         func()
	// startWorker starts a task's worker from its brief (start.go); a loop's worker schedule uses it.
	startWorker func(id, title, brief, asker, about, model string) error
}

type server struct {
	cfg     config
	desks   *desks
	best    bestMemo // each viewer's best day of impact points (points.go)
	catchup catchupScripts

	parsing deskLocks   // one parse of each desk at a time (desk_locks.go)
	forcing sync.Mutex  // one desk chat filed into threads at a time (chat_force.go)
	pages   pageCache   // the built chat pages the streams share (chat_stream.go)
	saved   savedPages  // each desk's newest page on disk, for the reads right after a start (chat_saved.go)
	marks   marksMemo   // the marks each desk's streams watch, looked at once per chatWatchGap
	threads threadCache // the built threads the reads of one desk's threads share (thread_cache.go)
	labels  labelInputs // the tasks and open cards the chat's thread states come from, read once per labelInputsAge
	tabs    tabStreams  // each tab's newest live and chat stream; a reload ends the one before (tab_streams.go)

	switchMu sync.Mutex // one flip at a time

	stepUpLocks  deskLocks
	stepUpRunner stepUpRunner

	mu   sync.Mutex // guards sent and appends to the inbox
	sent map[string][]time.Time

	copier *mediaCopier // copies the files Front desk sends (media.go)
	notes  *notifier    // the bell, toasts and pushes (notify.go); nil without a store

	sides sideChats // the replies side chats are writing (side_chat.go)
	docs  docList   // the Docs page's list for the current export (docs.go)
	// the Stats page's reads, kept ready so the page opens at once (ready.go)
	leadTimes    ready[leadKey, LeadTimes]
	spendReports ready[usage.SpendKey, usage.SpendReport]
	spendDataset ready[struct{}, usage.SpendData]
	activity     activityMemo // the Front desk meter (activity.go)
	accounts     *usage.Accounts
	inbound      *inboundRuntime
	machines     *machines // the factory machines for the Machines page (machines.go); nil: none
	ctx          context.Context

	typed             map[string]bool // the people's messages already read against the open cards (desk_asks.go)
	typedSince        time.Time       // messages from before this are never read against them
	deskChecked       string          // the hour the last desk check was sent for (desk_schedule.go)
	recordedQuestions map[string]bool
}

func newServer(cfg config) *server {
	ctx := cfg.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	s := &server{cfg: cfg, sent: map[string][]time.Time{}, typed: map[string]bool{}, copier: newMediaCopier(), ctx: ctx}
	s.recordedQuestions = map[string]bool{}
	s.saved.dir = cfg.savedPagesDir
	s.sides.orphan = cmp.Or(cfg.sideChatOrphan, sideChatOrphan)
	s.desks = newDesks(ctx, &s.cfg)
	if cfg.store != nil {
		s.cfg.store.deskOwner = s.desks.ownerOf
		s.cfg.store.deskKnown = s.desks.known
		s.notes = newNotifier(cfg.store.db, cfg.store.writer, cfg.push, s.canSee, func(who string) int { return s.waitingOn(context.WithoutCancel(ctx), who) })
		s.notes.ownerOf = s.ownerOf
		s.cfg.store.wentLive = s.notes.wentLive
		s.notes.mainInbox = cfg.mainInbox
		s.leadTimes = ready[leadKey, LeadTimes]{build: s.buildLeadTimes, fresh: readyFresh, writes: cfg.store.writes}
	}
	s.initUsage()
	return s
}

func (s *server) backgroundLoops() []func(context.Context) {
	loops := []func(context.Context){s.scheduleLoop, func(context.Context) { s.desks.startDeliverers() }}
	if s.notes != nil {
		loops = append(loops, s.renotifyCards, s.followChangeClocks, s.tellTeammates)
	}
	if s.cfg.answers != nil && s.cfg.store != nil && s.cfg.store.blobs != nil {
		loops = append(loops, s.followDeskChat, s.followChatQuestions)
	}
	return loops
}

// routes registers the front desk service's HTTP endpoints.
func (s *server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", s.status)
	mux.HandleFunc("GET /live/tasks", s.liveTasks)
	mux.HandleFunc("GET /live/stream", s.liveStream)
	mux.HandleFunc("GET /notifications", s.notifications)
	mux.HandleFunc("GET /live/lead-times", s.liveLeadTimes)
	mux.HandleFunc("GET /live/activity", s.liveActivity)
	mux.HandleFunc("GET /live/pr-sides", s.livePRSides)
	mux.HandleFunc("GET /live/decided", s.liveDecided)
	mux.HandleFunc("GET /live/issue-waits", s.liveIssueWaits)
	mux.HandleFunc("GET /live/card-rule", s.liveCardRule)
	mux.HandleFunc("GET /desks", s.deskList)
	mux.HandleFunc("GET /desks/progress", s.deskProgressList)
	mux.HandleFunc("POST /health/events", s.healthEvents)
	mux.HandleFunc("GET /images/{id}", s.releaseImage)
	mux.HandleFunc("GET /videos/{id}", s.releaseVideo)
	mux.HandleFunc("GET /videos/{id}/preview", s.releaseVideoPreview)
	mux.HandleFunc("GET /machines", s.machinesRead)
	mux.HandleFunc("GET /conversation", s.conversation)
	mux.HandleFunc("GET /conversation/stream", s.conversationStream)
	mux.HandleFunc("GET /conversation/items", s.deskItems)
	mux.HandleFunc("GET /voice/pending", s.voicePendingRead)
	mux.HandleFunc("POST /messages", s.message)
	mux.HandleFunc("PATCH /messages/{id}", s.editMessage)
	mux.HandleFunc("DELETE /messages/{id}", s.editMessage)
	mux.HandleFunc("POST /messages/{id}/{action}", s.editMessage)
	mux.HandleFunc("POST /side-chat/{chat}", s.sideChat)
	mux.HandleFunc("GET /side-chat/{chat}/stream", s.sideChatStream)
	mux.HandleFunc("GET /side-chat/{chat}", s.sideChatHistory)
	mux.HandleFunc("GET /files/{id}/{n}", s.file)
	mux.HandleFunc("GET /artifacts", s.listArtifacts)
	mux.HandleFunc("GET /artifacts/{id}", s.getArtifact)
	// every path shape under it gets the one 404, a wrong id's
	mux.HandleFunc("GET /artifact-previews/{id...}", s.artifactPreview)
	mux.HandleFunc("GET /docs", s.listDocs)
	mux.HandleFunc("GET /docs/file", s.docFile)
	mux.HandleFunc("GET /notes/file", s.noteFile)
	mux.HandleFunc("GET /notes/image", s.noteImage)
	mux.HandleFunc("POST /notes/file", s.saveNote)
	mux.HandleFunc("GET /task-images/{id}", s.taskImage)
	mux.HandleFunc("GET /task-images/{id}/preview", s.taskImagePreview)
	mux.HandleFunc("GET /task-images/{id}/facts", s.taskImageFacts)
	mux.HandleFunc("GET /chat-media/{id}/{n}", s.chatMedia)
	mux.HandleFunc("GET /chat-files/{id}", s.chatFile)
	mux.HandleFunc("GET /chat-media/{id}/{n}/preview", s.chatMediaPart("preview"))
	mux.HandleFunc("GET /chat-media/{id}/{n}/facts", s.chatMediaPart("facts"))
	if err := s.alertRoutes().mountAdmin(mux); err != nil {
		panic(err)
	}
	mux.HandleFunc("GET /logins", s.logins)
	if err := s.usagePublic().mountAdmin(mux); err != nil {
		panic(err)
	}
	if err := s.crosstalkRegistry().mountAdmin(mux); err != nil {
		panic(err)
	}
	if err := s.slackDeskRoutes().mountAdmin(mux); err != nil {
		panic(err)
	}
	mux.HandleFunc("POST /account-logins", s.startLogin)
	mux.HandleFunc("GET /account-logins/{id}", s.loginStatus)
	mux.HandleFunc("POST /account-logins/{id}", s.finishLogin)
	mux.HandleFunc("GET /desk-accounts", s.getDeskAccounts)
	mux.HandleFunc("POST /desk-accounts", s.setDeskAccount)
	mux.HandleFunc("POST /desk-accounts/restart", s.restartDesk)
	mux.HandleFunc("GET /switch", func(w http.ResponseWriter, r *http.Request) { s.getSwitch(w, s.factorySwitch()) })
	mux.HandleFunc("POST /switch", func(w http.ResponseWriter, r *http.Request) { s.setSwitch(w, r, s.factorySwitch()) })
	mux.HandleFunc("GET /approvals", s.listApprovals)
	mux.HandleFunc("GET /approvals/all", s.listAllCards)
	mux.HandleFunc("POST /approvals/{ts}/answer", s.answerApproval)
	mux.HandleFunc("POST /approvals/{ts}/share", s.shareCard)
	mux.HandleFunc("POST /approvals/{ts}/take-back", s.takeBackCard)
	mux.HandleFunc("GET /approvals/{ts}/chat", s.getCardChat)
	mux.HandleFunc("GET /approvals/{ts}/page", s.cardPage)
	mux.HandleFunc("GET /reports/{ts}", s.reportLink)
	mux.HandleFunc("POST /approvals/{ts}/chat", s.postCardChat)
	mux.HandleFunc("GET /push/key", s.pushKey)
	mux.HandleFunc("POST /push/subscriptions", s.pushSubscribe)
	mux.HandleFunc("POST /push/test", s.pushTest)
	mux.HandleFunc("GET /settings/card-reminders", s.getReminder)
	mux.HandleFunc("POST /settings/card-reminders", s.setReminder)
	mux.HandleFunc("GET /explainers", s.explainers)
	mux.HandleFunc("POST /explainers/read", s.readExplainer)
	mux.HandleFunc("POST /explainers/unread", s.unreadExplainer)
	mux.HandleFunc("POST /explainers/read-all", s.readAllExplainers)
	if s.cfg.issueStore != nil {
		s.cfg.issueStore.MountAdmin(mux)
	}
	return mux
}

func (s *server) wrapRoutes(routes *http.ServeMux) http.Handler {
	protected := s.authorized(routes)
	if s.cfg.webhook != nil {
		root := http.NewServeMux()
		if err := githubIngress(s.cfg.webhook).mountAdmin(root); err != nil {
			panic(err)
		}
		root.Handle("/", protected)
		protected = root
	}
	factory := s.factoryRoutes(routes)
	factory.HandleFunc("GET /factory/whoami", factoryWhoami)
	verified := s.gate(factory)
	return http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		if strings.HasPrefix(incoming.URL.Path, factoryPrefix) {
			verified.ServeHTTP(writer, incoming)
			return
		}
		protected.ServeHTTP(writer, incoming)
	})
}

func (s *server) authorized(next http.Handler) http.Handler {
	want := sha256.Sum256([]byte(s.cfg.key))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, isBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		got := sha256.Sum256([]byte(token))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 || !isBearer {
			w.Header().Set("Connection", "close") // otherwise net/http waits for the body before answering
			fail(w, 401, "unauthorized")
			return
		}
		if !s.ipAllowed(r) {
			w.Header().Set("Connection", "close")
			fail(w, 403, "forbidden")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// ipAllowed checks the client against the allowlist file, read per request so an edit needs no restart; no file allows
// nobody. exe.dev appends the client it saw as the last X-Forwarded-For entry and anything before that is client-set
// (https://exe.dev/docs/proxy.md). This service listens on loopback only, so the route on the public port is its way in.
func (s *server) ipAllowed(r *http.Request) bool {
	values := r.Header.Values("X-Forwarded-For")
	if len(values) == 0 {
		return false
	}
	last := values[len(values)-1]
	if i := strings.LastIndexByte(last, ','); i >= 0 {
		last = last[i+1:]
	}
	client, err := netip.ParseAddr(strings.TrimSpace(last))
	if err != nil {
		return false
	}
	raw, err := os.ReadFile(s.cfg.allowedIPs)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line, _, _ = strings.Cut(line, "#")
		allowed, err := netip.ParseAddr(strings.TrimSpace(line))
		if err == nil && allowed.Unmap() == client.Unmap() {
			return true
		}
	}
	return false
}

func respond(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false) // the only client is a backend, and escaping would grow tool output up to sixfold
	_ = enc.Encode(body)     //nolint:errchkjson // The response is already committed; encoding or write failures have nowhere to go.
}

func fail(w http.ResponseWriter, code int, msg string) {
	respond(w, code, map[string]string{"error": msg})
}

// items returns the conversation and whether Front desk is busy, read before the transcripts so a turn that ends
// meanwhile is never shown as still running. Only a live reader gets the running turn listed (see conversation).
func (s *server) items(ctx context.Context, x *desk, live bool) ([]Item, bool) {
	items, busy, _ := s.itemsPending(ctx, x, live, false)
	return items, busy
}

// itemsPending is items, also reporting whether a file's copy is still to be stored, so a stream reads again soon.
func (s *server) itemsPending(ctx context.Context, x *desk, live, all bool) ([]Item, bool, bool) {
	// found before the lock: a desk's first look reads every transcript new to the index, which no other desk waits for
	paths := s.desks.finderFor(x).transcripts()
	defer s.parsing.lock(x.id)()
	_, busy := frontDeskState(s.cfg.sessionsDir, x.session)
	items := s.threadedItems(ctx, x, paths, busy && live, all)
	s.attachLinked(ctx, items)
	pending := s.attachMedia(ctx, items)
	return items, stillBusy(items, busy, live), pending
}

// threadedItems is a desk's chat with every item in its thread or the main chat, as the page shows it; the file command
// reads it too.
func (s *server) threadedItems(ctx context.Context, x *desk, paths []string, busy bool, all bool) []Item {
	items := buildChat(paths, s.cfg.store.inbox(ctx, x.id), s.cfg.store.resolvedIDs(ctx, x.id), s.cfg.login, busy, all)
	s.saved.builtDesk(x.id) // its transcripts are read now: later reads are built (chat_saved.go)
	items = s.withSays(ctx, x, items)
	s.placeItems(ctx, x, items)
	s.applyTidy(ctx, x, items)
	s.applyThreadCards(ctx, x.id, items)
	return items
}

// placeItems puts each item of a desk's chat into its thread (chat_threads.go, chat_force.go), in this order: a reply's
// own tag, the person's answered main-chat messages filed into threads, the desk's filings, the turn's page messages,
// the turn's one worker, and last the person's newest message.
func (s *server) placeItems(ctx context.Context, x *desk, items []Item) {
	s.resolveTasks(ctx, x, items)
	s.forceThreads(ctx, x, items)
	s.applyFiled(ctx, x, items)
	joinAskedTurns(items)
	joinWorkerTurns(items, s.workerTasks(ctx, x))
	lastThread(items)
}

// stillBusy is busy unless the newest item is a finished reply: Front desk stays busy for a few seconds after its last
// message, and the page must not show "thinking" under a reply that is complete.
// A reply the desk said mid-turn (desk_say.go) ends nothing, so the newest other item decides.
func stillBusy(items []Item, busy, live bool) bool {
	i := slices.IndexFunc(items, func(it Item) bool { return !it.Said })
	if live && i >= 0 && items[i].Role == "front-desk" && !items[i].Running {
		return false
	}
	return busy
}

func (s *server) status(w http.ResponseWriter, r *http.Request) {
	if s.cfg.store != nil && s.cfg.watchdogPath != "" {
		st, ok, err := s.cfg.store.statusFromSessions(context.WithoutCancel(r.Context()), s.cfg.watchdogPath, time.Now().In(ist))
		if err != nil {
			fail(w, 503, "status unavailable") // once the sessions have been read, never the hand-kept file
			return
		}
		if ok {
			respond(w, 200, st)
			return
		}
	}
	respond(w, 200, Status{AsOf: time.Now().In(ist), Rows: []StatusRow{}}) // the session list is read within seconds of a start
}

func (s *server) conversation(w http.ResponseWriter, r *http.Request) {
	offset, ok := intQuery(r, "offset", 0, 0, 1<<31)
	if !ok {
		fail(w, 400, "offset must be a non-negative integer")
		return
	}
	task := r.URL.Query().Get("task") // one task's thread; without it, the main chat (chat_threads.go)
	if task != "" && !deskName.MatchString(task) {
		fail(w, 400, "task must name a task")
		return
	}
	most := maxPageSize
	if task != "" {
		most = maxThreadSize // a thread is read in one go, so a reply arriving between pages cannot shift one
	}
	size, ok := intQuery(r, "page_size", defaultPageSize, 1, most)
	if !ok {
		fail(w, 400, "page_size must be between 1 and "+strconv.Itoa(most))
		return
	}
	// view=all: every item of the desk, newest first, in one list (allChat)
	all, ok := viewAll(r)
	if !ok {
		fail(w, 400, "view must be all, for the main chat with no filter, or left out")
		return
	}
	// filter=waiting,done: a page of the main chat's rows under those filters (filteredPage)
	var filter map[string]bool
	if v, set := r.URL.Query()["filter"]; set && task == "" && !all {
		filter = map[string]bool{}
		for f := range strings.SplitSeq(strings.Join(v, ","), ",") {
			if f != "" && !slices.Contains(pageFilters, f) {
				fail(w, 400, "filter must list the page's filters")
				return
			}
			filter[f] = f != ""
		}
	}
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	x, ok := s.resolveDesk(w, who, r.URL.Query().Get("desk"))
	if !ok {
		return
	}
	if !x.exists { // a teammate's desk before their first message
		if filter != nil {
			respond(w, 200, filteredPage(nil, false, offset, size, filter))
		} else {
			respond(w, 200, pageOf(nil, false, offset, size))
		}
		return
	}
	// live=1 lists the running turn, which may have no text yet; a reader that does not ask never sees an item without text
	live := r.URL.Query().Get("live") == "1"
	// the newest page is answered from disk until this desk's chat is built after a start (chat_saved.go)
	savedKey := "reply-tags/" + x.id + "/" + strconv.Itoa(size) + "/" + strconv.FormatBool(live)
	var disk []byte
	var build bool
	if all && offset == 0 {
		disk, build = s.saved.early(x.id, savedKey, time.Now())
	}
	// a page from disk may miss newer messages, so it marks nothing read
	if who == primaryAdminLogin && offset == 0 && task == "" && disk == nil { // one thread read leaves the rest of the chat unread
		s.mu.Lock() // a message gets its time under this lock when it is stored, so none lands earlier than this mark
		markRead(x, time.Now())
		s.mu.Unlock()
	}
	if task != "" && offset == 0 && size == maxThreadSize && !live { // the page's read of a whole thread (thread_cache.go)
		raw, err := s.threadPage(context.WithoutCancel(r.Context()), x, task)
		if err != nil {
			fail(w, 500, "the thread can't be read")
			return
		}
		respondRaw(w, raw)
		return
	}
	if all && offset == 0 {
		ctx := context.WithoutCancel(r.Context())
		page := func() []byte {
			items, busy, _ := s.itemsPending(ctx, x, live, true)
			tasks, labelled := s.threadInputs(ctx)
			raw := encodeJSON(allPage(items, busy, 0, size, tasks, labelled))
			s.saved.put(savedKey, raw)
			return raw
		}
		if disk != nil {
			if build {
				go page()
			}
			respondRaw(w, disk)
			return
		}
		respondRaw(w, page())
		return
	}
	if all {
		ctx := context.WithoutCancel(r.Context())
		items, busy, _ := s.itemsPending(ctx, x, live, true)
		tasks, labelled := s.threadInputs(ctx)
		respond(w, 200, allPage(items, busy, offset, size, tasks, labelled))
		return
	}
	items, busy := s.items(context.WithoutCancel(r.Context()), x, live)
	if task != "" {
		respond(w, 200, pageOf(chatView(items, task), busy, offset, size))
		return
	}
	tasks, labelled := s.threadInputs(context.WithoutCancel(r.Context()))
	respond(w, 200, mainPage(items, busy, offset, size, tasks, labelled, filter))
}

func intQuery(r *http.Request, name string, fallback, low, high int) (int, bool) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return fallback, true
	}
	n, err := strconv.Atoi(v)
	return n, err == nil && n >= low && n <= high
}

func pageOf(items []Item, running bool, offset, size int) Conversation {
	start := min(offset, len(items))
	end := min(start+size, len(items))
	page := items[start:end]
	if page == nil {
		page = []Item{}
	}
	limitPage(page)
	var next *int
	if end < len(items) {
		next = &end
	}
	return Conversation{Running: running, Total: len(items), Offset: offset, PageSize: size, Items: page, Next: next}
}

// limitPage empties tool input and output once the page's encoded text and tool fields reach maxPageJSON, newest first;
// each call stays listed with its summary and truncated:true. Items are rebuilt per request, so changing them here is safe.
func limitPage(page []Item) {
	budget := maxPageJSON
	for _, it := range page {
		budget -= encodedLen(it.Text)
		for _, step := range it.Steps {
			budget -= encodedLen(step.Text)
			for _, c := range step.ToolCalls {
				if budget > 0 {
					if n := encodedLen(c.Input) + encodedLen(c.Output); n <= budget {
						budget -= n
						continue
					}
				}
				c.Input, c.Output, c.Truncated = "", "", true
				budget = 0
			}
		}
	}
}

// encodedLen is the size of s as a JSON string, at most what the response encoder writes for it.
func encodedLen(s string) int {
	raw, _ := json.Marshal(s) //nolint:errchkjson // A string always encodes.
	return len(raw)
}

func (s *server) message(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Ref    json.RawMessage `json:"ref"`
		Sender string          `json:"sender"`
		Desk   string          `json:"desk"`
		Text   string          `json:"text"`
	}
	id := newID()
	var files []FileRef
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		var err error
		body.Sender, body.Desk, body.Text, body.Ref, files, err = readUpload(w, r, filepath.Join(s.cfg.filesDir, id))
		if err != nil {
			var ue *uploadError
			if errors.As(err, &ue) {
				fail(w, ue.code, ue.msg)
			} else {
				fail(w, 400, "could not read the upload")
			}
			return
		}
	} else {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				fail(w, 413, "text must be at most "+strconv.Itoa(maxText)+" bytes")
				return
			}
			fail(w, 400, "body must be {\"sender\": string, \"text\": string}")
			return
		}
	}
	filesAt := filepath.Join(s.cfg.filesDir, id) // where the upload was staged, then where it lives
	rejected := func(code int, msg string) {
		_ = os.RemoveAll(filesAt)
		fail(w, code, msg)
	}
	var target *desk
	switch {
	case !loginName.MatchString(body.Sender):
		rejected(400, "sender must be a login")
		return
	case !s.route(&target, body.Sender, body.Desk, rejected):
		return
	case strings.TrimSpace(body.Text) == "" && len(files) == 0 || strings.ContainsRune(body.Text, 0):
		if len(files) == 0 && !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			rejected(400, "text is required and must not contain NUL")
		} else {
			rejected(400, "text or a file is required, and text must not contain NUL")
		}
		return
	case len(body.Text) > maxText:
		rejected(413, "text must be at most "+strconv.Itoa(maxText)+" bytes")
		return
	}
	task := r.URL.Query().Get("task") // a reply typed in that task's thread, which must be on this desk
	if task != "" {
		if !deskName.MatchString(task) || body.Ref != nil {
			rejected(400, "task must name a task, and a thread reply takes no card reference")
			return
		}
		var err error
		task, err = s.threadOnDesk(context.WithoutCancel(r.Context()), task, target.id)
		if err != nil {
			rejected(503, "could not read the task")
			return
		}
		if task == "" {
			rejected(404, "no such thread on this desk")
			return
		}
	}
	var ref *CardRef
	var card *Approval
	if body.Ref != nil {
		if !s.desks.ownedBy(body.Sender, target.id) {
			rejected(400, "card references are for your own desk")
			return
		}
		var request struct {
			Card string `json:"card"`
		}
		dec := json.NewDecoder(bytes.NewReader(body.Ref))
		dec.DisallowUnknownFields()
		if len(body.Ref) > 1024 {
			rejected(413, "ref must be at most 1024 bytes")
			return
		}
		if dec.Decode(&request) != nil || dec.Decode(new(any)) != io.EOF || !slackTS.MatchString(request.Card) {
			rejected(400, "ref must name a card")
			return
		}
		for _, a := range s.approvalsFor(context.WithoutCancel(r.Context()), body.Sender) {
			if a.ID == request.Card {
				card = &a
				break
			}
		}
		if card == nil {
			rejected(409, "that card is no longer open")
			return
		}
	}
	now := time.Now().In(ist)
	if !s.allow(body.Sender, now) {
		rejected(429, "too many messages")
		return
	}
	if !target.isPrimaryAdmin() && len(files) > 0 {
		var err error
		if files, filesAt, err = s.moveFiles(files, filesAt, filepath.Join(target.files, id)); err != nil {
			slog.Error(fmt.Sprintf("move attachments of %s: %v", id, err))
			rejected(503, "could not store the files")
			return
		}
	}
	if card != nil {
		var err error
		ref, err = s.cardRef(context.WithoutCancel(r.Context()), *card, filesAt)
		if err != nil {
			rejected(503, "could not read the card files")
			return
		}
	}
	if err := s.storeFiles(context.WithoutCancel(r.Context()), files); err != nil {
		slog.Error(fmt.Sprintf("store attachments of %s: %v", id, err))
		rejected(503, "could not store the files")
		return
	}
	line := InboxLine{ID: id, At: now, Sender: body.Sender, Text: body.Text, Files: files, Ref: ref, Task: task, ChatOnly: r.URL.Query().Get("chat_only") == "1", Spoken: r.URL.Query().Get("spoken") == "1", Queued: r.URL.Query().Get("queued") == "1", Device: r.URL.Query().Get("device") == "1"}
	if line.Spoken && s.cfg.answers != nil {
		// a read-back waiting on this person: these words confirm it or drop it (voice_cards.go)
		shownAfter := time.Duration(-1)
		if ms, err := strconv.Atoi(r.URL.Query().Get("shown_ms")); err == nil && ms >= 0 {
			shownAfter = time.Duration(ms) * time.Millisecond
		}
		line.VoiceResult = s.cfg.answers.confirmByVoice(context.WithoutCancel(r.Context()), target.id, line, r.URL.Query().Get("shown"), shownAfter)
	}
	// words the call's brief did not answer: the task records may, before the desk's turn (voice_lookup.go)
	if line.Spoken && line.VoiceResult == "" && line.Ref == nil && len(files) == 0 && r.URL.Query().Get("lookup") == "1" {
		line.VoiceLookup = s.voiceLookup(context.WithoutCancel(r.Context()), body.Sender, line.Text, now)
	}
	dropBlobs := func() {
		for _, f := range files {
			if key, ok := fileKey(s.cfg.filesDir, f.Path); ok {
				s.cfg.blobs.remove(key)
			}
		}
	}
	created := false
	if !target.isPrimaryAdmin() {
		var err error
		if created, err = s.desks.touch(target.id, s.desks.deskEmail(target.id, body.Sender), now); err != nil {
			dropBlobs()
			if errors.Is(err, errDeskTaken) {
				rejected(403, err.Error())
				return
			}
			slog.Error(fmt.Sprintf("record desk %s: %v", target.id, err))
			rejected(503, "could not create the desk")
			return
		}
	}
	// the lookup's reply is saved first, so the desk is told of an answer only when the call can find it: the desk's
	// reply to these words; if it can't be saved, the desk answers them as it would without a lookup
	reply := ""
	if line.VoiceLookup != "" {
		var err error
		if reply, err = s.cfg.store.addLookupReply(context.WithoutCancel(r.Context()), target.id, line.ID, line.VoiceLookup,
			time.Now().Add(lookupReplyLag).In(ist)); err != nil {
			slog.Error("voice lookup reply not saved", "desk", target.id, "error", err)
			line.VoiceLookup = ""
		}
	}
	if err := s.deliver(r.Context(), target, line); err != nil {
		dropBlobs()
		if reply != "" {
			_ = s.cfg.store.removeLookupReply(context.WithoutCancel(r.Context()), reply)
		}
		rejected(503, "could not deliver the message")
		return
	}
	s.wake(target, created, now)
	respond(w, 202, map[string]string{"id": line.ID})
}

// wake tells a desk's page of a new line that came at at, and starts the desk's session if it needs one.
func (s *server) wake(target *desk, created bool, at time.Time) {
	if target.isPrimaryAdmin() {
		if s.cfg.notify != nil {
			s.cfg.notify()
		}
		return
	}
	s.desks.notify(target.id)
	// the watchdog and chat-check keep only a desk with a recent message, so a waiting line counts as one
	if email := s.desks.emailOf(target.id); email != "" {
		if _, err := s.desks.touch(target.id, email, at); err != nil {
			slog.Error(fmt.Sprintf("wake desk %s: %v", target.id, err))
		}
	}
	if running, _ := frontDeskState(s.cfg.sessionsDir, target.session); created || !running {
		s.desks.runner.trigger()
	}
}

func (s *server) allow(sender string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.sent[sender][:0]
	for _, at := range s.sent[sender] {
		if now.Sub(at) < rateWindow {
			kept = append(kept, at)
		}
	}
	if len(kept) >= rateLimit {
		s.sent[sender] = kept
		return false
	}
	s.sent[sender] = append(kept, now)
	return true
}

// deliver saves one message to the desk's inbox, the queue the channel delivers from.
func (s *server) deliver(ctx context.Context, x *desk, line InboxLine) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	line.At = time.Now().In(ist)
	if err := s.cfg.store.addMessage(context.WithoutCancel(ctx), x.id, line); err != nil {
		return err
	}
	log.Printf("chat received desk=%s id=%s", x.id, line.ID)
	return nil
}

// editMessage changes the text of (PATCH, {"text": ...}), deletes (DELETE), sends now (POST .../steer) or moves (POST
// .../up, .../down) the sender's own message while it is still queued; once it has gone to Front desk the answer is 409.
func (s *server) editMessage(w http.ResponseWriter, r *http.Request) {
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	x, ok := s.resolveDesk(w, who, r.URL.Query().Get("desk"))
	if !ok {
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	remove := r.Method == http.MethodDelete
	if r.Method == http.MethodPatch {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
		dec.DisallowUnknownFields()
		switch {
		case dec.Decode(&body) != nil:
			fail(w, 400, "body must be {\"text\": string}")
			return
		case strings.TrimSpace(body.Text) == "" || strings.ContainsRune(body.Text, 0):
			fail(w, 400, "text is required and must not contain NUL")
			return
		case len(body.Text) > maxText:
			fail(w, 413, "text must be at most "+strconv.Itoa(maxText)+" bytes")
			return
		}
	}
	ctx, id := context.WithoutCancel(r.Context()), r.PathValue("id")
	var changed bool
	var err error
	switch action := r.PathValue("action"); {
	case r.Method != http.MethodPost:
		changed, err = s.cfg.store.editQueued(ctx, x.id, who, id, body.Text, remove)
	case action == "steer":
		if changed, err = s.cfg.store.steerQueued(ctx, x.id, who, id, time.Now().In(ist)); changed {
			s.wake(x, false, time.Now())
		}
	case action == "up" || action == "down":
		changed, err = s.cfg.store.moveQueued(ctx, x.id, who, id, action == "up")
	default:
		fail(w, 404, "no such action")
		return
	}
	if err != nil {
		slog.Error(fmt.Sprintf("edit queued message %s: %v", r.PathValue("id"), err))
		fail(w, 503, "could not change the message")
		return
	}
	if !changed {
		fail(w, 409, "the message has already gone to Front desk")
		return
	}
	respond(w, 200, map[string]string{"id": r.PathValue("id")})
}

func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return "msg_" + hex.EncodeToString(b)
}

// fixedID is the id of a message the service raises for an event, the same on every retry so it is queued once. Like
// newID it is msg_ and 32 hex digits, the only ids the channel accepts: it refuses any other, and the in-order
// delivery then stops behind that message.
func fixedID(event string) string {
	sum := sha256.Sum256([]byte(event))
	return "msg_" + hex.EncodeToString(sum[:16])
}

// frontDeskState looks for a live process in Claude's session records, the same files `claude agents` reads, and
// whether it is busy with a turn rather than idle.
func frontDeskState(dir, name string) (running, busy bool) {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, p := range paths {
		raw, err := os.ReadFile(p) //nolint:gosec // Session record paths come from the configured sessions directory.
		if err != nil {
			continue
		}
		var rec struct {
			PID    int    `json:"pid"`
			Name   string `json:"name"`
			Status string `json:"status"`
		}
		if json.Unmarshal(raw, &rec) != nil || rec.Name != name || rec.PID <= 0 {
			continue
		}
		if processAlive(rec.PID) {
			running = true
			busy = busy || rec.Status == "busy"
		}
	}
	return running, busy
}

func readJSONL(path string, each func([]byte)) {
	f, err := os.Open(path) //nolint:gosec // The JSONL path comes from operator state or transcript directories.
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			each(line)
		}
		if err != nil {
			return
		}
	}
}

// loadOrCreateKey keeps a random key in a 0600 file, creating it on first start.
func loadOrCreateKey(path string) (string, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, []byte(hex.EncodeToString(raw)+"\n"), 0o600); err != nil {
			return "", err
		}
	}
	return readKey(path)
}

func readKey(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if fi.Mode().Perm() != 0o600 {
		return "", errors.New("key file must be mode 0600")
	}
	raw, err := os.ReadFile(path) //nolint:gosec // The key path comes from operator configuration and its permissions are checked.
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(raw))
	if key == "" {
		return "", errors.New("key file is empty")
	}
	return key, nil
}

// tasksDB is the Front desk database, which holds the tasks and the alerts.
func tasksDB(home string) string {
	return filepath.Join(home, ".local", "state", "front-desk", "tasks.db")
}

// env is for running a second copy beside the live one on other ports.
func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// jobs are the factory's scheduled jobs and tools, each run as `frontdesk-service <name> ...`.
func jobs(registrations []Registration, home string) map[string]func([]string) error {
	exitIf := func(failed bool) {
		if failed {
			os.Exit(1)
		}
	}
	return map[string]func([]string) error{
		"health-probe": func([]string) error { return runHealthProbe(home) },
		"chat-backup": func([]string) error {
			return runChatBackup(filepath.Join(home, ".claude", "projects"), filepath.Join(home, ".local", "state", "chat-backup"),
				newR2Blobs(env("FRONTDESK_BLOB_URL", "")), os.Stdout)
		},
		"notes-backup": func([]string) error {
			state := filepath.Join(home, ".local", "state", "notes-backup")
			return runNotesBackup(factoryBackupRoots(home, state), state,
				newR2Blobs(env("FRONTDESK_BLOB_URL", "")), time.Now(), os.Stdout)
		},
		"notes-restore": func(a []string) error {
			blobs := newR2Blobs(env("FRONTDESK_BLOB_URL", ""))
			blobs.limit = 1 << 30
			return runNotesRestore(blobs, a, time.Now(), os.Stdout)
		},
		"review-media": func(a []string) error {
			pass, err := runReviewMedia(a, os.Stdout)
			exitIf(err == nil && !pass)
			return err
		},
		"context": func(a []string) error { return runContextCommand(registrations, home, a, os.Stdout) },
		"preview": func(a []string) error {
			return runLinkPreview(filepath.Join(home, ".local", "state", "front-desk", "admin.sock"), a, os.Stdout)
		},
		"annotate": annotate,
		"image-put": func(a []string) error {
			return runImagePut(context.Background(), newR2Blobs(env("FRONTDESK_BLOB_URL", "")), a, os.Stdout)
		},
		"put": func(a []string) error {
			return newAsker(registrations, home, os.Stdout, os.Stderr).put(context.Background(), a)
		},
		"chart": func(a []string) error {
			return newAsker(registrations, home, os.Stdout, os.Stderr).chart(context.Background(), a, runSandboxed)
		},
	}
}

// commands are the words main itself answers; jobs adds its own. A run with no command prints them, so a look at the
// usage never starts a second copy of the service.
var commands = []string{"answer", "ask", "card-page", "card-rule", "cards", "chat", "desk", "done", "file", "findings",
	"handover-capable", "issues", "launch-args", "layout", "ledger", "logins-doctor",
	"mem-check", "messages", "points", "resolve", "serve", "start", "status",
	"task", "tasks", "tidy", "turn-check", "voice-calls", "voice-set", "voice-timing", "wait", "wake"}

func printUsage(w io.Writer, registrations []Registration) {
	words := slices.Concat(commands, slices.Collect(maps.Keys(jobs(registrations, ""))))
	words = slices.AppendSeq(words, maps.Keys(commandPlugins(registrations, "", "").commands()))
	slices.Sort(words)
	_, _ = fmt.Fprintf(w, "usage: frontdesk-service <command> [args]; serve runs the service\ncommands: %s\n", strings.Join(words, " "))
}

// MainComposition validates the composer's contract before command dispatch.
func MainComposition(c Composition) {
	mainValidated(c.Registrations, func() error { return ValidateComposition(c) })
}

// mainValidated runs validate before anything is dispatched, then dispatches.
func mainValidated(registrations []Registration, validate func() error) {
	pluginLaunchArgs()
	if err := validate(); err != nil {
		log.Fatal(err)
	}
	if len(os.Args) < 2 || slices.Contains([]string{"help", "-h", "--help"}, os.Args[1]) {
		printUsage(os.Stderr, registrations)
		os.Exit(2)
	}
	if os.Args[1] == "handover-capable" {
		fmt.Println("yes")
		return
	}
	if os.Args[1] == pluginWorkerCommand {
		if nativePluginLauncherState() != 1 {
			log.Fatal("plugin worker requires a confirmed isolated launch")
		}
		runPluginWorker(registrations, os.Args[2:])
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	var pluginModes map[string]string
	if os.Args[1] == "serve" && len(os.Args) == 2 {
		if err := checkHomePlugins(context.Background(), home, registrations); err != nil {
			log.Fatal(err)
		}
		pluginModes, err = loadDaemonFactoryModes(registrations, context.Background(), home)
		if err != nil {
			log.Fatal(err)
		}
	}
	if len(os.Args) > 2 && os.Args[1] == "issues" && os.Args[2] == "import" {
		if err := runIssuesImport(context.Background(), home, os.Args[3:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Args[1] == "issues" || os.Args[1] == "findings" {
		if err := runIssueCLI(context.Background(), home, os.Args[1:], os.Stdout); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "factory:", err)
			os.Exit(1)
		}
		return
	}
	if os.Args[1] == "layout" {
		if err := runLayoutCommand(context.Background(), tasksDB(home), os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	state := filepath.Join(home, ".local", "state", "front-desk")
	adminSocket := filepath.Join(state, "admin.sock")
	if os.Args[1] == "card-rule" {
		if err := runCardRuleCommand(adminSocket, os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	cliPlugin := factoryCLIPluginID(registrations, os.Args[1])
	processCLI, err := factoryCLIProcessEnabled(registrations, context.Background(), home, cliPlugin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// before any alert is read or written: a raise before the history is in would duplicate an alert still open in the file
	if n, err := importAlertsFile(context.Background(), tasksDB(home), filepath.Join(home, "factory-notes", "alerts.jsonl")); err != nil {
		log.Fatalf("alerts.jsonl not moved into tasks.db: %v", err)
	} else if n > 0 {
		slog.Info(fmt.Sprintf("moved %d alerts from alerts.jsonl into tasks.db", n))
	}
	setUsagePath(state)
	gate := &memGate{meminfo: "/proc/meminfo", sessions: filepath.Join(home, ".claude", "sessions")}
	sessionHold = gate.check
	if os.Args[1] == "desk" && isDeskView(os.Args[2:]) {
		st, err := openHomeStore(registrations, context.Background(), home)
		if err != nil {
			log.Fatal(err)
		}
		if err := newDeskView(st, adminSocket, os.Stdout).run(context.Background(), os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if os.Args[1] == "desk" {
		if err := runDeskCommand(adminSocket, os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Args[1] == "task" {
		if err := runTaskCommand(adminSocket, os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	approvalsDir := filepath.Join(home, ".local", "state", "approvals")
	if os.Args[1] == "card-page" {
		if len(os.Args) > 2 && (os.Args[2] == "-h" || os.Args[2] == "--help") {
			fmt.Println(cardPageUsage)
			return
		}
		if err := runCardPage(cmp.Or(os.Getenv("CARD_ROOT"), filepath.Join(home, "factory-live")), os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if os.Args[1] == "ask" {
		if len(os.Args) > 2 && (os.Args[2] == "-h" || os.Args[2] == "--help") {
			fmt.Println(askUsage)
			return
		}
		if err := newAsker(registrations, home, os.Stdout, os.Stderr).ask(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if os.Args[1] == "logins-doctor" {
		report, err := newLoginDoctor(registrations, home).run(slices.Contains(os.Args[2:], "--dry-run"), unixNow())
		fmt.Println(strings.Join(report, "\n"))
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	if run, ok := commandPlugins(registrations, home, tasksDB(home)).commands()[os.Args[1]]; ok {
		if processCLI {
			switch cliPlugin {
			case slack.ID:
				exitSlackCLI(home, os.Args[1], os.Args[2:])
			}
		}
		if code := run(os.Args[2:], commandOutput(os.Stdout, os.Stderr)); code != 0 {
			os.Exit(code)
		}
		return
	}
	if run, ok := jobs(registrations, home)[os.Args[1]]; ok {
		if err := run(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if os.Args[1] == "answer" {
		if err := runAnswerCommand(adminSocket, os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Args[1] == "chat" {
		if err := runChatCommand(adminSocket, os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Args[1] == "file" {
		st, err := openHomeStore(registrations, context.Background(), home)
		if err != nil {
			log.Fatal(err)
		}
		if err := runFileCommand(context.Background(), st, os.Args[2:], os.Stdout, deskItemsFrom(adminSocket)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if os.Args[1] == "tidy" {
		st, err := openHomeStore(registrations, context.Background(), home)
		if err != nil {
			log.Fatal(err)
		}
		if err := runTidyCommand(context.Background(), st, os.Args[2:], os.Stdout, deskItemsFrom(adminSocket), time.Now()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if os.Args[1] == "points" {
		if len(os.Args) > 2 && (os.Args[2] == "-h" || os.Args[2] == "--help") {
			fmt.Println(pointsUsage)
			return
		}
		known, err := pointsDesks(pointsRegistry(home))
		if err != nil {
			log.Fatal(err)
		}
		st, err := openHomeStore(registrations, context.Background(), home)
		if err != nil {
			log.Fatal(err)
		}
		if err := runPointsCommand(context.Background(), st, known, os.Args[2:], os.Stdout, time.Now()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if os.Args[1] == "ledger" {
		open := func(ctx context.Context, home string) (*store, error) { return openHomeStore(registrations, ctx, home) }
		if len(os.Args) > 2 && (os.Args[2] == "match" || os.Args[2] == "get") {
			open = openHomeStoreReadOnly // a side chat, whose state is read-only, reads the ledger too
		}
		st, err := open(context.Background(), home)
		if err != nil {
			log.Fatal(err)
		}
		owners := &desks{}
		raw, err := os.ReadFile(filepath.Join(state, "desks.json")) //nolint:gosec // The registry path is fixed under the user's state directory.
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Fatal(err)
		}
		if err == nil {
			if err := json.Unmarshal(raw, &owners.records); err != nil {
				log.Fatal(err)
			}
		}
		st.deskOwner = owners.ownerOf
		if err := runLedgerCommand(context.Background(), st, os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Args[1] == "messages" || os.Args[1] == "resolve" {
		open := func(ctx context.Context, home string) (*store, error) { return openHomeStore(registrations, ctx, home) }
		if os.Args[1] == "messages" {
			open = openHomeStoreReadOnly // a side chat, whose state is read-only, reads the inbox too
		}
		st, err := open(context.Background(), home)
		if err != nil {
			log.Fatal(err)
		}
		if err := runMessagesCommand(context.Background(), st, os.Args[1], os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Args[1] == "voice-calls" {
		st, err := openHomeStoreReadOnly(context.Background(), home)
		if err != nil {
			log.Fatal(err)
		}
		if err := runVoiceCalls(context.Background(), st, os.Args[2:], os.Stdout, time.Now()); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Args[1] == "voice-set" {
		if err := runVoiceSet(context.Background(), filepath.Join(state, "desks.json"), tasksDB(home), os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Args[1] == "voice-timing" {
		st, err := openHomeStoreReadOnly(context.Background(), home)
		if err != nil {
			log.Fatal(err)
		}
		if err := runVoiceTiming(context.Background(), st, os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Args[1] == "cards" {
		if err := getCards(adminSocket, os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Args[1] == "status" {
		if err := getAdmin(adminSocket, "status", os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Args[1] == "turn-check" {
		runTurnCheckCommand(adminSocket, filepath.Join(home, ".claude", "sessions"), os.Stdin, os.Stdout)
		return
	}
	if os.Args[1] == "launch-args" {
		if err := runLaunchArgsCommand(home, os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Args[1] == "start" {
		if err := runStartCommand(adminSocket, home, os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Args[1] == "mem-check" { // chat-check's floor: exit 6 while new sessions are held
		if err := sessionHold(); err != nil {
			fmt.Println(err)
			os.Exit(6)
		}
		return
	}
	if os.Args[1] == "wake" {
		if err := runWakeCommand(adminSocket, newWaker(home), os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Args[1] == "tasks" {
		if err := runTasksCommand(adminSocket, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if os.Args[1] == "wait" || os.Args[1] == "done" {
		run := runWaitCommand
		if os.Args[1] == "done" {
			run = runDoneCommand
		}
		if err := run(adminSocket, os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	// any word left but serve is no command: say so, rather than start a second copy of the service
	if os.Args[1] != "serve" || len(os.Args) > 2 {
		log.Fatalf("unknown command %q (frontdesk-service help lists them)", strings.Join(os.Args[1:], " "))
	}
	gate.say = true // the service logs held and free, before any loop reads the gate
	// the port is taken first: a second copy fails here, before it touches the socket, the database or the inbox
	listeners, err := openListeners(env("FRONTDESK_ADDR", addr), adminSocket)
	if err != nil {
		log.Fatal(err)
	}
	// A cold start takes the lock now; a successor warms up first, says ready, and takes it once the old program has exited.
	lockPath := filepath.Join(state, "background.lock")
	coldStart := listeners.readyPipe == nil
	if coldStart {
		if err := lockService(lockPath); err != nil {
			log.Fatalf("background lock: %v", err)
		}
	}
	keyDir := filepath.Join(home, ".config", "frontdesk-service")
	if err := os.MkdirAll(keyDir, 0o700); err != nil {
		log.Fatal(err)
	}
	key, err := loadOrCreateKey(filepath.Join(keyDir, "key"))
	if err != nil {
		log.Fatal(err)
	}
	chanKey, err := loadOrCreateKey(filepath.Join(keyDir, "channel-key"))
	if err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(state, 0o700); err != nil {
		log.Fatal(err)
	}
	// opening it while the old program runs is safe: every CLI command does, and its imports happen once between processes
	tasks, err := openHomeStore(registrations, context.Background(), home)
	if err != nil {
		log.Fatal(err)
	}
	tasks.watchdog = filepath.Join(home, "factory-live", "jobs", "watchdog", "watchdog")
	tasks.home = home
	tasks.projects = filepath.Join(home, ".claude", "projects")
	ghCalls.low = func(text string) {
		line, _ := json.Marshal(map[string]string{"kind": "github-budget", "text": text, "at": time.Now().Format(time.RFC3339)}) //nolint:errchkjson // Strings only.
		if err := appendLine(filepath.Join(home, ".local", "state", "factory-main", "inbox.jsonl"), line); err != nil {
			slog.Error("GitHub budget: tell Factory main", "err", err)
		}
	}
	tasks.cards = func() (map[string]bool, error) {
		return openCards(context.Background(), tasks)
	}
	tasks.openCardList = func() []Approval {
		return openApprovals(context.Background(), tasks)
	}

	blobURL := env("FRONTDESK_BLOB_URL", "")
	tasks.blobs = newR2Blobs(blobURL)
	primaryChannel := os.Getenv("FRONTDESK_CHANNEL_URL")
	if _, err := os.Stat(tasks.watchdog); err == nil && primaryChannel == "" {
		primaryChannel = channelURL
	}
	d := newDeliverer(tasks, primaryAdminLogin, filepath.Join(state, "delivered.jsonl.ok"), primaryChannel, chanKey)
	d.alerts = tasksDB(home)
	d.busy = func() bool {
		_, busy := frontDeskState(filepath.Join(home, ".claude", "sessions"), frontDesk)
		return busy
	}
	webhookSecret, err := loadOrCreateKey(filepath.Join(keyDir, "webhook-secret"))
	if err != nil {
		log.Fatal(err)
	}
	track := newTracker(tasks, configuredGitHub(ghCalls, tasks),
		filepath.Join(home, "software-factory"), filepath.Join(home, "factory-notes", "scheduled-checks.log"))
	track.liveCommit = filepath.Join(home, "factory-live", ".commit")
	inboxes := newSessionInboxes(tasks, home)
	track.inboxes = inboxes
	effects := &effectsRuntime{}
	plugins := servicePlugins(registrations, home, tasksDB(home), effects)
	var processes []*pluginSupervisor
	var slackProcess *pluginSupervisor
	if slackProcessEnabled(pluginModes) {
		slackProcess = newSlackProcess(home, slackConfig, func(ctx context.Context) *exec.Cmd { return slackCommand(ctx, slackDaemon) })
		processes = append(processes, slackProcess)
	}
	vmLoops := exevmsBackground(tasks, track.gh, home).loops()
	pluginLoops := plugins.loops()
	shell := newShellWatch(home)
	usageLoops := usageBackground(tasks, home).loops()
	workersOn := workerConfigured(home)
	checker := newAlertChecker(home, adminSocket, tasks)
	if !workersOn {
		checker.Tasks, checker.StartCheck = nil, nil
	}
	alertLoops := alertBackground(shell, checker).loops()
	var loops []func(context.Context)
	if primaryChannel != "" {
		loops = append(loops, d.run)
	}
	githubOn := githubEnabled()
	if githubOn {
		loops = append(loops, track.run)
		loops = append(loops, githubBackground(tasks, track.gh).loops()...)
	}
	loops = append(loops, vmLoops...)
	loops = append(loops, pluginLoops...)
	loops = append(loops, alertLoops...)
	loops = append(loops, usageLoops...)
	if blobURL != "" {
		loops = append(loops, newChatBackupLoop(home).follow, newNotesBackupLoop(home).follow)
	}
	loops = append(loops,
		func(ctx context.Context) {
			guardOOM(ctx, filepath.Join(home, ".claude", "sessions"), tasks.watchdog)
		},
		func(ctx context.Context) {
			watchChildren(ctx, tasksDB(home), filepath.Join(state, "children-ok"))
		},
	)
	brief := newBriefs(filepath.Join(home, "factory-notes"), filepath.Join(home, ".claude", "projects"), factoryIssues(filepath.Join(home, "bin", "factory")))
	links := newLinker(tasks, track, home)
	res := &resumer{notes: filepath.Join(home, "factory-notes"), jobs: filepath.Join(home, ".claude", "jobs"),
		projects: filepath.Join(home, ".claude", "projects"),
		workdir:  filepath.Join(home, "software-factory"), home: home, st: tasks}
	reap := newReaper(tasks, filepath.Join(home, "factory-live", "jobs", "watchdog", "watchdog"), filepath.Join(home, ".claude", "sessions"))
	reap.res = res
	reap.jobsDir = filepath.Join(home, ".claude", "jobs")
	ans := &answers{dir: approvalsDir, factory: filepath.Join(home, "bin", "factory"), st: tasks}
	inboxWake := newInboxWaker(home)
	followAgents := func(ctx context.Context) ([]agent, error) {
		agents, err := readAgentsNow(ctx)
		if err == nil {
			if githubOn {
				followPRLinks(ctx, links, agents)
			}
			reap.reap(ctx, agents, time.Now())
			inboxWake.check(ctx, agents, time.Now())
		}
		return agents, err
	}
	resumeWake := make(chan struct{}, 1)
	ans.resume = func(task, ts, said, approval string) {
		res.resume(task, ts, said, approval)
		select {
		case resumeWake <- struct{}{}:
		default:
		}
	}
	ans.chatWorker = res.chatWorker
	ans.sendChat = func(ctx context.Context, session, text string) error {
		return sendToSession(ctx, filepath.Join(home, "software-factory"), session, text)
	}
	var s *server
	slackSwitch := filepath.Join(home, "factory-notes", "factory-switch.json")
	var issueStore *issues.Store
	if issuesEnabled(home) {
		issueStore = issues.New(tasks.db, tasks.writer)
		loops = append(loops, issueStore.KeepOverviews)
		if githubOn {
			loops = append(loops, func(ctx context.Context) { issueStore.KeepGitHubFeed(ctx, track.gh) })
		}
	}
	dashIssues := configuredIssues(home, issueStore)
	acks := newIssueAcks(tasks, time.Now, slackSwitch, slackTeamMember, dashIssues)
	feed, _ := slackFeedPlugin(home, slackSwitch, slackConsumers(acks, newSlackRequests(tasks)), slackProcess)
	about := &aboutFiller{st: tasks, notes: filepath.Join(home, "factory-notes"), briefs: brief, write: aboutFromHaiku}
	statusLines := newStatusLines(tasks, tasks.projects, nowWithHaiku)
	area := &areaFiller{about: about}
	if githubOn {
		area.gh = track.gh
	}
	if _, err := exec.LookPath("claude"); err == nil {
		area.write = labelFromHaiku
		loops = append(loops,
			func(ctx context.Context) { tasks.followThreads(ctx, followAgents) },
			func(ctx context.Context) { statusLines.follow(ctx, readAgents) },
			func(ctx context.Context) { about.follow(ctx, readAgents) },
		)
		report := newDailyReport(home, adminSocket)
		if _, err := os.Stat(report.skill); workersOn && err == nil {
			loops = append(loops, report.run)
		}
		distill := newMemoryDistill(home, adminSocket)
		if _, err := os.Stat(distill.skill); workersOn && err == nil {
			loops = append(loops, distill.run)
		}
	}
	if area.gh != nil || area.write != nil {
		loops = append(loops, func(ctx context.Context) { area.follow(ctx, readAgents) })
	}
	loops = append(loops,
		func(ctx context.Context) { ans.follow(ctx, res, resumeWake) },
	)
	if slackConfig.ReadAPI != "" && slackConfig.BotAPI != "" {
		loops = append(loops, feed.loops()...)
	}
	loops = append(loops,
		acks.follow,
		inboxTicker{inboxes: inboxTicks(home), off: func() bool { return factoryOff(filepath.Join(home, "factory-notes", "factory-switch.json")) }}.follow,
		(&issueSyncer{st: tasks, api: dashIssues}).follow,
		func(context.Context) {
			for now := range time.Tick(time.Hour) {
				dropAttachments(filepath.Join(state, "files"), tasks.blobs, attachmentKeep, now)
			}
		},
	)
	push, err := newPusher(filepath.Join(home, ".config", "frontdesk-service", "vapid.json"), filepath.Join(state, "push-subscriptions.json"))
	if err != nil {
		log.Fatal(err)
	}
	push.apns = &apnsSender{
		keyFile: os.Getenv("FRONTDESK_APNS_KEY_FILE"),
		keyID:   os.Getenv("FRONTDESK_APNS_KEY_ID"),
		teamID:  os.Getenv("FRONTDESK_APNS_TEAM_ID"),
		client:  push.client,
	}
	gateVerifier, err := loadGateVerifier(os.Getenv("FRONTDESK_GATE_PUBLIC_KEY_FILE"), os.Getenv("FRONTDESK_GATE_ENV"), os.Getenv("FRONTDESK_GATE_STAGING_PUBLIC_KEY_FILE"))
	if err != nil {
		log.Fatal(err)
	}
	usageSource, logins, routerAdmin := usageRouter(home)
	s = newServer(config{
		home:          home,
		key:           key,
		gateVerifier:  gateVerifier,
		login:         primaryAdminLogin,
		projectsDir:   filepath.Join(home, ".claude", "projects"),
		sideChatDir:   filepath.Join(home, "software-factory"),
		sessionsDir:   filepath.Join(home, ".claude", "sessions"),
		watchdogPath:  filepath.Join(home, "factory-live", "jobs", "watchdog", "watchdog"),
		docsDir:       env("CARD_ROOT", filepath.Join(home, "factory-live")),
		notesDir:      filepath.Join(home, "factory-notes"),
		store:         tasks,
		issueStore:    issueStore,
		webhook:       newGitHubWebhook([]byte(webhookSecret), track, nil),
		alertsPath:    tasksDB(home),
		healthDir:     healthDir(home),
		allowedIPs:    filepath.Join(home, ".config", "frontdesk-service", "allowed-ips"),
		notify:        d.notify,
		filesDir:      filepath.Join(state, "files"),
		savedPagesDir: filepath.Join(home, ".cache", "frontdesk-service", "chat-pages"),
		blobs:         tasks.blobs,
		switchPath:    filepath.Join(home, "factory-notes", "factory-switch.json"),
		mainInbox:     filepath.Join(home, ".local", "state", "factory-main", "inbox.jsonl"),
		background:    true,
		loginsPath:    filepath.Join(home, ".local", "state", "logins", "state.json"),
		slackDir:      slackStateDir(home),
		slackProcess:  slackProcess,
		slack:         factoryBotSay,
		aiUsage:       usageSource,
		logins:        logins,
		routerAdmin:   routerAdmin,
		approvalsDir:  filepath.Join(home, ".local", "state", "approvals"),
		answers:       ans,
		push:          push,
		desksDir:      state,
		chanKey:       chanKey,
		skipDeskCheck: primaryChannel == "",
		startWorker: func(id, title, brief, asker, about, model string) error {
			args := []string{id, "-title", title, "-brief", brief, "-asker", asker, "-about", about}
			if model != "" {
				args = append(args, "-model", model)
			}
			return runStartCommand(adminSocket, home, args, io.Discard)
		},
		startSessions: func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			if out, err := exec.CommandContext(ctx, tasks.watchdog).CombinedOutput(); err != nil && !errors.Is(err, os.ErrNotExist) { //nolint:gosec // The watchdog executable path comes from the operator home.
				slog.Error(fmt.Sprintf("watchdog: %v: %.200s", err, out))
			}
		},
	})
	stalls := newStallWatch(tasks, home, adminSocket)
	stalls.push = tasks.stallToFrontDesk
	starter := newIssueStarter(home, adminSocket, tasks, dashIssues)
	starter.stalls = stalls
	s.configureInbound(plugins, loadCrosstalk(filepath.Join(home, ".config", "crosstalk", crosstalkTokenFile), crosstalkURL))
	loops = append(loops, func(ctx context.Context) { stalls.follow(ctx, starter) })
	loops = append(loops, s.crosstalkRegistry().loops()...)

	s.machines = newMachines(home, tasks)
	loops = append(loops, s.backgroundLoops()...)
	routes := s.routes()
	copier := s.copier
	s.copier = nil
	if err := warmUp(func(ctx context.Context) error {
		newFinder(s.cfg.projectsDir).transcripts()
		if agents, err := readAgents(ctx); err == nil && len(agents) != 0 {
			if err := tasks.rememberShown(ctx); err != nil {
				return err
			}
			if _, err := tasks.loadLiveFacts(ctx, agents); err != nil {
				return err
			}
		}
		return nil
	}, routes); err != nil {
		log.Fatal(err)
	}
	s.copier = copier
	srv := &http.Server{
		Handler:           s.wrapRoutes(routes),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       90 * time.Second, // liveStream lifts it for its own connection
		WriteTimeout:      60 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	admin := adminHandler(key, tasks, track, s.notes, ans, s, plugins.pluginRegistry)
	// activate runs once this program holds the lock, before it serves: what the old program may have written since this one
	// read it is read again.
	activate := func() error { //nolint:unparam // serveUntilSignal's activate callback may fail; this one cannot
		if !coldStart {
			tasks.shown = nil
			s.desks.reload()
			stalls.load()
		}
		for _, process := range processes {
			process.enabled.Store(true)
		}
		// Plugin capabilities open only now: this process holds the service lock and has reloaded state.
		activateCapabilities(effects, s.inbound, tasks, d, s)
		go pprofOnSignal()
		return nil
	}
	var stopPlugins []func()
	for _, process := range processes {
		if err := process.start(); err != nil {
			for _, stop := range stopPlugins {
				stop()
			}
			log.Fatal(err)
		}
		stopPlugins = append(stopPlugins, process.stop)
	}
	err = serveWithCapabilities(effects, s.inbound, func() error {
		return serveUntilSignal(srv, admin, listeners, shutdownGrace, lockPath, activate, loops, stopPlugins...)
	})
	if err != nil {
		log.Fatal(err)
	}
}

// configureServiceEffects connects registration effects to the service's live resources.
func configureServiceEffects(effects *effectsRuntime, tasks *store, d *deliverer, s *server) {
	effects.configure(pluginHost{store: tasks, spendApproval: tasks.ledgerUseForPlugin, releaseApproval: tasks.ledgerReleaseForPlugin, notify: d.notify, recipientExists: func(id string) bool { _, ok := s.desks.lookup(id); return ok }})
}

// activateCapabilities opens the plugin effects host and inbound acknowledgement once the service is active.
func activateCapabilities(effects *effectsRuntime, inbound *inboundRuntime, tasks *store, d *deliverer, s *server) {
	configureServiceEffects(effects, tasks, d, s)
	inbound.activate()
}

// serveWithCapabilities revokes inbound acknowledgement and the effects host after serving and all shutdown work return.
func serveWithCapabilities(effects *effectsRuntime, inbound *inboundRuntime, serve func() error) error {
	defer effects.close()
	defer inbound.deactivate()
	return serve()
}
