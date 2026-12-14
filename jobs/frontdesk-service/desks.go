package frontdesk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Every teammate has a desk of their own: a Front desk session, an inbox, a channel port. Admin's desk is the original
// one and keeps its paths, port and session; it is not in the registry. A teammate's desk is created by their first message.

const (
	firstDeskPort = 8430
	runnerGap     = time.Minute
)

// loopName is the name of a further desk; the watchdog puts it into a line of its session list, so it stays one plain line.
var loopName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._-]{0,39}$`)

// deskName is a desk id: the lowercase local part of the teammate's email.
var deskName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// deskIDOf is the desk a verified sender owns: "admin" for Admin, the lowercase local part of the email for anyone
// else. A sender with no valid desk (other characters, or a local part that would take Admin's or a message's name) has none.
func deskIDOf(sender string) (string, bool) {
	if sender == primaryAdminLogin {
		return primaryAdminLogin, true
	}
	local, domain, ok := strings.Cut(sender, "@")
	if !ok || domain == "" || strings.Contains(domain, "@") {
		return "", false
	}
	local = strings.ToLower(local)
	if !deskName.MatchString(local) || local == primaryAdminLogin || strings.HasPrefix(local, "msg_") {
		return "", false
	}
	return local, true
}

// wordCounts says whether a verified sender's word carries authority. Service names (local-codex, login-doctor, factory-test)
// have no desk, so they never count; neither does the read-only check account.
func wordCounts(sender string) bool {
	_, ok := deskIDOf(sender)
	return ok && sender != factoryCheck
}

// deskIdleAfter is how long after its last message a desk keeps running (jobs/watchdog/desks.jq); the Claude daemon retires a session idle that long.
const deskIdleAfter = time.Hour

var errDeskTaken = errors.New("this desk belongs to another email")

// deskRecord is a teammate's line in the registry, which the watchdog and the channel also read.
type deskRecord struct {
	Schedule    *deskSchedule `json:"schedule,omitempty"`
	ID          string        `json:"id"`
	Owner       string        `json:"owner,omitempty"`
	Loop        string        `json:"loop,omitempty"`
	Skill       string        `json:"skill,omitempty"`
	Name        string        `json:"name"`
	Email       string        `json:"email"`
	Port        int           `json:"port"`
	LastMessage time.Time     `json:"last_message"`
	Removed     bool          `json:"removed,omitempty"`
}

// desk is where one desk's files live and which session it is; its messages are rows of messages under its id.
type desk struct {
	id, session                  string
	deliveredOK, files, readMark string
	exists                       bool
}

func (d *desk) isPrimaryAdmin() bool { return d.id == primaryAdminLogin }

// desks is the registry and each desk's deliverer.
type desks struct {
	cfg *config

	progressMu sync.Mutex
	mu         sync.Mutex // This lock guards records and live and serializes registry writes.
	records    []deskRecord
	live       map[string]*deliverer
	running    bool

	finders map[string]*finder // by desk id, guarded by mu
	runner  *runner
	ctx     context.Context
	loadErr error // the registry exists but could not be read; nothing is written over it

	wg sync.WaitGroup // Tests wait on this group for the deliverers to stop before they remove the state directory.
}

func newDesks(ctx context.Context, cfg *config) *desks {
	d := &desks{cfg: cfg, ctx: ctx, running: !cfg.background, live: map[string]*deliverer{}, finders: map[string]*finder{primaryAdminLogin: newFinder(cfg.projectsDir)}}
	d.runner = &runner{gap: runnerGap, run: cfg.startSessions}
	if cfg.desksDir != "" {
		d.reload()
	}
	return d
}

func (d *desks) reload() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.loadErr, d.records = nil, nil
	clear(d.live)
	raw, err := os.ReadFile(d.registryPath())
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		d.loadErr = err
	default:
		if err := json.Unmarshal(raw, &d.records); err != nil {
			d.loadErr, d.records = err, nil
		}
	}
	for _, r := range d.records {
		if !r.Removed {
			d.startDeliverer(r)
		}
	}
}

func (d *desks) registryPath() string { return filepath.Join(d.cfg.desksDir, "desks.json") }

func sessionName(id string) string {
	if id == primaryAdminLogin {
		return frontDesk
	}
	return frontDesk + " – " + id
}

// layout is the desk with the given id, whether or not it has a record yet.
func (d *desks) layout(id string, exists bool) *desk {
	if id == primaryAdminLogin {
		return &desk{id: id, session: frontDesk, exists: true, deliveredOK: filepath.Join(d.cfg.desksDir, "delivered.jsonl.ok"), files: d.cfg.filesDir}
	}
	dir := filepath.Join(d.cfg.desksDir, "desks", id)
	return &desk{id: id, session: sessionName(id), exists: exists,
		deliveredOK: filepath.Join(dir, "delivered.jsonl.ok"),
		files:       filepath.Join(d.cfg.filesDir, id), readMark: filepath.Join(dir, "admin-read")}
}

// lookup finds an existing desk.
func (d *desks) lookup(id string) (*desk, bool) {
	if id == primaryAdminLogin {
		return d.layout(id, true), true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if i := d.find(id); i < 0 || d.records[i].Removed {
		return nil, false
	}
	return d.layout(id, true), true
}

func (d *desks) find(id string) int {
	return slices.IndexFunc(d.records, func(r deskRecord) bool { return r.ID == id })
}

// known says whether id is a live desk, Admin's or one in the registry: a task asked for there shows on it. A removed desk's
// old tasks keep their asker, since nothing writes it again (start sends only the calling desk).
func (d *desks) known(id string) bool {
	_, ok := d.lookup(id)
	return ok
}

// all is Admin's desk, then the teammates' by their latest message.
func (d *desks) all() []*desk {
	d.mu.Lock()
	recs := slices.Clone(d.records)
	d.mu.Unlock()
	slices.SortStableFunc(recs, func(a, b deskRecord) int { return b.LastMessage.Compare(a.LastMessage) })
	out := []*desk{d.layout(primaryAdminLogin, true)}
	for _, r := range recs {
		if !r.Removed {
			out = append(out, d.layout(r.ID, true))
		}
	}
	return out
}

// emailOf is the email a teammate's desk was created for.
func (d *desks) emailOf(id string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if i := d.find(id); i >= 0 {
		return d.records[i].Email
	}
	return ""
}

// ownerOf is the desk id of the person a desk belongs to: a further desk's owner, else the id itself.
func (d *desks) ownerOf(id string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if i := d.find(id); i >= 0 && d.records[i].Owner != "" {
		return d.records[i].Owner
	}
	return id
}

// loopOf is the name of a further desk; "" for a person's own desk.
func (d *desks) loopOf(id string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if i := d.find(id); i >= 0 {
		return d.records[i].Loop
	}
	return ""
}

// ownedBy says whether a verified sender owns a desk: their own, or a further desk made for them.
func (d *desks) ownedBy(sender, id string) bool {
	own, ok := deskIDOf(sender)
	if !ok {
		return false
	}
	if own == id {
		return d.ownerOf(id) == id && d.owns(sender, id)
	}
	return d.ownerOf(id) == own && strings.EqualFold(d.emailOf(id), sender)
}

// addLoopDesk makes a further desk for a person (Admin, or a teammate whose desk exists); it starts like any desk, unless worker
// makes it a worker-only loop, which starts removed so only its worker schedule runs.
func (d *desks) addLoopDesk(id, owner, loop, skill string, at time.Time, worker bool) (deskRecord, error) {
	if d.cfg.desksDir == "" {
		return deskRecord{}, errors.New("desks are not configured")
	}
	if !deskName.MatchString(id) || id == primaryAdminLogin || strings.HasPrefix(id, "msg_") {
		return deskRecord{}, errors.New("id must be a valid desk id")
	}
	if !loopName.MatchString(loop) {
		return deskRecord{}, errors.New("loop must be a short name: letters, digits, spaces, . _ -")
	}
	if skill == "" {
		skill = "front-desk"
	}
	if !deskName.MatchString(skill) {
		return deskRecord{}, errors.New("skill must be a skill name")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.loadErr != nil {
		return deskRecord{}, d.loadErr
	}
	if d.find(id) >= 0 {
		return deskRecord{}, errDeskTaken
	}
	email := primaryAdminLogin
	if owner != primaryAdminLogin {
		i := d.find(owner)
		if i < 0 || d.records[i].Owner != "" || !wordCounts(d.records[i].Email) {
			return deskRecord{}, errors.New("owner must be a person's desk, not a test or check account's")
		}
		email = d.records[i].Email
	}
	port := firstDeskPort
	for _, r := range d.records {
		port = max(port, r.Port+1)
	}
	r := deskRecord{ID: id, Owner: owner, Loop: loop, Skill: skill, Name: loop, Email: email, Port: port, LastMessage: at, Removed: worker}
	d.records = append(d.records, r)
	if err := d.save(); err != nil {
		d.records = d.records[:len(d.records)-1]
		return deskRecord{}, err
	}
	if !worker {
		d.startDeliverer(r)
	}
	return r, nil
}

// finderFor is the transcript finder of a desk's session.
func (d *desks) finderFor(x *desk) *finder {
	d.mu.Lock()
	defer d.mu.Unlock()
	f := d.finders[x.id]
	if f == nil {
		f = newNamedFinder(d.cfg.projectsDir, x.session)
		d.finders[x.id] = f
	}
	return f
}

// touch creates the desk of a teammate if it is new, records a message in it and writes the registry. It reports whether
// the desk is new. A desk id taken by another email is refused, so only its owner reaches a further desk.
func (d *desks) touch(id, email string, at time.Time) (created bool, err error) {
	if d.cfg.desksDir == "" {
		return false, errors.New("desks are not configured")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.loadErr != nil {
		return false, d.loadErr
	}
	i := d.find(id)
	if i >= 0 && (d.records[i].Removed || !strings.EqualFold(d.records[i].Email, email)) {
		return false, errDeskTaken
	}
	if i < 0 {
		port := firstDeskPort
		for _, r := range d.records {
			port = max(port, r.Port+1)
		}
		d.records = append(d.records, deskRecord{ID: id, Name: id, Email: email, Port: port})
		i = len(d.records) - 1
		created = true
	}
	if at.After(d.records[i].LastMessage) {
		d.records[i].LastMessage = at
	}
	if err := d.save(); err != nil {
		if created {
			d.records = d.records[:i] // the port is not given out
		}
		return false, err
	}
	if created {
		d.startDeliverer(d.records[i])
	}
	return created, nil
}

// save replaces the registry atomically.
func (d *desks) save() error {
	raw, err := json.MarshalIndent(d.records, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(d.cfg.desksDir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(d.cfg.desksDir, ".desks-*.json")
	if err != nil {
		return err
	}
	defer func(name string) { _ = os.Remove(name) }(tmp.Name())
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), d.registryPath())
}

// idle is whether the watchdog leaves a desk stopped: removed, or no message for deskIdleAfter.
func (d *desks) idle(id string, now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	i := d.find(id)
	if i < 0 {
		return false
	}
	r := d.records[i]
	return r.Removed || now.Sub(r.LastMessage.Truncate(time.Second)) >= deskIdleAfter // desks.jq drops fractions of a second
}

func (d *desks) startDeliverer(r deskRecord) {
	x := d.layout(r.ID, true)
	url := fmt.Sprintf("http://127.0.0.1:%d/event", r.Port)
	if d.cfg.channelURL != nil {
		url = d.cfg.channelURL(r.Port)
	}
	dv := newDeliverer(d.cfg.store, r.ID, x.deliveredOK, url, d.cfg.chanKey)
	dv.alerts = d.cfg.alertsPath
	dv.busy = func() bool { _, busy := frontDeskState(d.cfg.sessionsDir, x.session); return busy }
	dv.idle = func() bool { return d.idle(r.ID, time.Now()) }
	d.live[r.ID] = dv
	if d.running {
		d.wg.Go(func() { dv.run(d.ctx) })
	}
}

func (d *desks) startDeliverers() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.running = true
	for _, dv := range d.live {
		d.wg.Go(func() { dv.run(d.ctx) })
	}
}

// removeLoopDesk marks a further desk removed: the watchdog stops keeping it, it takes no messages or wake schedule (a worker
// schedule stays, as it starts its runs without the desk), and its record stays so its id, port and history are never given to
// another desk.
func (d *desks) removeLoopDesk(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.loadErr != nil {
		return d.loadErr
	}
	i := d.find(id)
	if i < 0 || d.records[i].Owner == "" || d.records[i].Owner == id || d.records[i].Removed {
		return errors.New("remove needs a registered further desk")
	}
	old := d.records[i]
	d.records[i].Removed = true
	if s := d.records[i].Schedule; s != nil && !s.Worker {
		d.records[i].Schedule = nil
	}
	if err := d.save(); err != nil {
		d.records[i] = old
		return err
	}
	return nil
}

// setSkill renames the skill a further desk runs under, so a skill rename keeps the desk's id and state.
func (d *desks) setSkill(id, skill string) (deskRecord, error) {
	if !deskName.MatchString(skill) {
		return deskRecord{}, errors.New("skill must be a skill name")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.loadErr != nil {
		return deskRecord{}, d.loadErr
	}
	i := d.find(id)
	if i < 0 || d.records[i].Owner == "" {
		return deskRecord{}, errors.New("skill needs a registered further desk")
	}
	old := d.records[i].Skill
	d.records[i].Skill = skill
	if err := d.save(); err != nil {
		d.records[i].Skill = old
		return deskRecord{}, err
	}
	return d.records[i], nil
}

// notify asks a desk's deliverer for a pass.
func (d *desks) notify(id string) {
	d.mu.Lock()
	dv := d.live[id]
	d.mu.Unlock()
	if dv != nil {
		dv.notify()
	}
}

// unread is how many messages from the desk's owner came after Admin last read it.
func (d *desks) unread(ctx context.Context, x *desk) int {
	if x.isPrimaryAdmin() {
		return 0
	}
	var seen time.Time
	if raw, err := os.ReadFile(x.readMark); err == nil {
		seen, _ = time.Parse(time.RFC3339Nano, strings.TrimSpace(string(raw)))
	}
	n := 0
	for _, m := range d.cfg.store.inbox(ctx, x.id) {
		if m.Sender != primaryAdminLogin && m.At.After(seen) {
			n++
		}
	}
	return n
}

func markRead(x *desk, at time.Time) {
	if x.isPrimaryAdmin() || !x.exists {
		return
	}
	err := os.MkdirAll(filepath.Dir(x.readMark), 0o700)
	if err == nil {
		err = os.WriteFile(x.readMark, []byte(at.Format(time.RFC3339Nano)+"\n"), 0o600)
	}
	if err != nil {
		slog.Error("mark desk read", "path", x.readMark, "err", err)
	}
}

// runner runs fn at most once per gap. A request inside the gap is not lost: one run is held until the gap has passed.
type runner struct {
	gap time.Duration
	run func()

	mu      sync.Mutex
	last    time.Time
	pending bool
}

func (r *runner) trigger() {
	if r.run == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending {
		return
	}
	wait := r.gap - time.Since(r.last)
	if wait <= 0 {
		r.last = time.Now()
		go r.run()
		return
	}
	r.pending = true
	time.AfterFunc(wait, func() {
		r.mu.Lock()
		r.pending = false
		r.last = time.Now()
		r.mu.Unlock()
		r.run()
	})
}

// Access. The login comes from the dashboard backend, which verified it; nothing else in a request names who is asking.

// viewer is the verified login of a read. A request without one is refused: no login must never mean Admin.
func viewer(r *http.Request) (string, bool) {
	as := r.URL.Query()["as"]
	if len(as) != 1 {
		return "", false
	}
	return as[0], loginName.MatchString(as[0])
}

// resolveDesk defaults to the viewer's own desk, which may not exist yet.
func (s *server) resolveDesk(w http.ResponseWriter, who, param string) (*desk, bool) {
	own, ok := deskIDOf(who)
	if !ok {
		fail(w, 403, "no desk for this login")
		return nil, false
	}
	if param == "" {
		param = own
	}
	if (param != own && !isAdmin(who) && !s.desks.ownedBy(who, param)) || !s.desks.ownedBy(who, own) {
		fail(w, 403, "not your desk")
		return nil, false
	}
	if x, ok := s.desks.lookup(param); ok {
		return x, true
	}
	if param == own {
		return s.desks.layout(own, false), true
	}
	fail(w, 404, "no such desk")
	return nil, false
}

type deskListing struct {
	ID     string `json:"id"`
	Owner  string `json:"owner"`
	Loop   string `json:"loop"`
	Name   string `json:"name"`
	Unread int    `json:"unread"`
	State  string `json:"state"`
}

func (s *server) visibleDesks(who string) ([]*desk, bool) {
	own, ok := deskIDOf(who)
	if !ok || !s.desks.owns(who, own) {
		return nil, false
	}
	admin := isAdmin(who)
	var list []*desk
	if admin {
		list = s.desks.all()
	} else if x, ok := s.desks.lookup(own); ok {
		list = []*desk{x}
	} else {
		list = []*desk{s.desks.layout(own, false)}
	}
	if !admin {
		s.desks.mu.Lock()
		recs := slices.Clone(s.desks.records)
		s.desks.mu.Unlock()
		for _, r := range recs {
			if r.ID != own && !r.Removed && s.desks.ownedBy(who, r.ID) {
				list = append(list, s.desks.layout(r.ID, true))
			}
		}
	}
	return list, true
}

func (s *server) deskList(w http.ResponseWriter, r *http.Request) {
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	list, ok := s.visibleDesks(who)
	if !ok {
		fail(w, 403, "no desk for this login")
		return
	}
	out := []deskListing{}
	for _, x := range list {
		l := deskListing{ID: x.id, Name: x.id, Owner: s.desks.ownerOf(x.id), Loop: s.desks.loopOf(x.id), State: "idle"}
		if x.isPrimaryAdmin() {
			l.Name = "Admin"
		}
		if l.Loop != "" {
			l.Name = l.Loop
		}
		if who == primaryAdminLogin { // unread counts against Admin's own read marks
			l.Unread = s.desks.unread(r.Context(), x)
		}
		if _, busy := frontDeskState(s.cfg.sessionsDir, x.session); busy {
			l.State = "working"
		}
		out = append(out, l)
	}
	respond(w, 200, map[string]any{"viewer": map[string]any{"login": who, "admin": isAdmin(who)}, "desks": out})
}

// findMessage looks a message up by id across every desk, and says which desk it is in.
func (s *server) findMessage(ctx context.Context, id string) (InboxLine, string, bool) {
	m, ok, err := s.cfg.store.findMessage(ctx, id)
	if err != nil {
		slog.Error(fmt.Sprintf("find message %s: %v", id, err))
	}
	return m.InboxLine, m.Desk, ok
}

// mayRead says whether a viewer may see what belongs to a desk: their own, or any if they are an admin.
func (d *desks) mayRead(who, deskID string) bool {
	_, ok := deskIDOf(who)
	return ok && (isAdmin(who) || d.ownedBy(who, deskID))
}

// owns says whether a login is the owner of the desk with its id: Admin's, or the email the desk was made for. A desk
// that has no record yet is anyone's to start.
func (d *desks) owns(who, id string) bool {
	if who == primaryAdminLogin {
		return id == primaryAdminLogin
	}
	e := d.emailOf(id)
	return e == "" || strings.EqualFold(e, who)
}

// mayAct says whether a verified sender can act on their own word: Admin, or a teammate who owns the desk of their email.
func (d *desks) mayAct(sender string) bool {
	own, _ := deskIDOf(sender)
	return wordCounts(sender) && d.owns(sender, own)
}

// visibleTo lists tasks asked for by a viewer's desks, or all tasks for an admin.
func (d *desks) visibleTo(who string, tasks []Task) []Task {
	out := []Task{}
	for _, t := range tasks {
		if isAdmin(who) || d.ownedBy(who, t.Asker) {
			t.Loop = d.loopOf(t.Asker)
			out = append(out, t)
		}
	}
	return out
}

// route picks a desk owned by the sender, or any existing desk for an admin.
func (s *server) route(target **desk, sender, param string, rejected func(int, string)) bool {
	own, ok := deskIDOf(sender)
	if !ok {
		rejected(403, "no desk for this sender")
		return false
	}
	if param == "" {
		param = own
	}
	if param != own && !isAdmin(sender) && !s.desks.ownedBy(sender, param) {
		rejected(403, "not your desk")
		return false
	}
	if x, ok := s.desks.lookup(param); ok {
		if !x.isPrimaryAdmin() && !isAdmin(sender) && !strings.EqualFold(s.desks.emailOf(param), sender) {
			rejected(403, "this desk belongs to another email")
			return false
		}
		*target = x
		return true
	}
	if param != own {
		rejected(404, "no such desk")
		return false
	}
	if s.cfg.desksDir == "" {
		rejected(503, "desks are not configured")
		return false
	}
	*target = s.desks.layout(own, false)
	return true
}

// deskEmail is the email a desk is kept under: its record's, or the sender's when the desk is new.
func (d *desks) deskEmail(id, sender string) string {
	if e := d.emailOf(id); e != "" {
		return e
	}
	return sender
}

// moveFiles moves an upload staged under from to its desk's folder, and returns the attachments at their new paths.
func (*server) moveFiles(files []FileRef, from, to string) ([]FileRef, string, error) {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return files, from, err
	}
	if err := os.Rename(from, to); err != nil {
		return files, from, err
	}
	moved := make([]FileRef, len(files))
	for i, f := range files {
		f.Path = filepath.Join(to, filepath.Base(f.Path))
		moved[i] = f
	}
	return moved, to, nil
}
