package frontdesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	lena = "lena.w@staff.example.com"
	moe  = "moe@staff.example.com"
)

type deskEnv struct {
	h       http.Handler
	srv     *server
	cfg     config
	plugins map[int]*fakePlugin
	started *atomic.Int32
	stop    func() // stop cancels the desks and waits for their deliverers.
}

// deskFixture is a service with fake channels on the first two teammate ports.
func deskFixture(t *testing.T) *deskEnv {
	t.Helper()
	_, cfg := fixture(t)
	env := &deskEnv{plugins: map[int]*fakePlugin{}, started: &atomic.Int32{}}
	urls := map[int]string{}
	for _, port := range []int{firstDeskPort, firstDeskPort + 1, firstDeskPort + 2} {
		p := &fakePlugin{status: http.StatusOK}
		srv := httptest.NewServer(p)
		t.Cleanup(srv.Close)
		env.plugins[port], urls[port] = p, srv.URL
	}
	ctx, cancel := context.WithCancel(context.Background())
	cfg.ctx = ctx
	cfg.channelURL = func(port int) string { return urls[port] }
	cfg.startSessions = func() { env.started.Add(1) }
	cfg.sessionsDir = filepath.Join(cfg.desksDir, "sessions")
	env.cfg = cfg
	env.srv = newServer(cfg)
	env.h = env.srv.handler()
	env.stopDesks(t, cancel)
	return env
}

// stopDesks makes the test stop the desks before it closes their database and removes their directories.
func (e *deskEnv) stopDesks(t *testing.T, cancel context.CancelFunc) {
	first := e.srv.desks
	e.stop = func() {
		cancel()
		first.wg.Wait()
		e.srv.desks.wg.Wait() // A test can replace the desks to simulate a restart.
	}
	t.Cleanup(e.stop)
}

func (e *deskEnv) call(method, path, body string) *httptest.ResponseRecorder {
	return do(e.h, method, path, bearer, body)
}

func (e *deskEnv) post(sender, desk, text string) *httptest.ResponseRecorder {
	m := map[string]string{"sender": sender, "text": text}
	if desk != "" {
		m["desk"] = desk
	}
	raw, _ := json.Marshal(m)
	return e.call("POST", "/messages", string(raw))
}

func (e *deskEnv) conversation(as, desk string) (Conversation, int) {
	q := url.Values{}
	if as != "" {
		q.Set("as", as)
	}
	if desk != "" {
		q.Set("desk", desk)
	}
	w := e.call("GET", "/conversation?"+q.Encode(), "")
	var c Conversation
	json.Unmarshal(w.Body.Bytes(), &c)
	return c, w.Code
}

func (e *deskEnv) desks(as string) (map[string]any, []deskListing) {
	w := e.call("GET", "/desks?as="+url.QueryEscape(as), "")
	var out struct {
		Viewer map[string]any `json:"viewer"`
		Desks  []deskListing  `json:"desks"`
	}
	if w.Code != 200 {
		return nil, nil
	}
	json.Unmarshal(w.Body.Bytes(), &out)
	return out.Viewer, out.Desks
}

func TestDeskAccessRules(t *testing.T) {
	e := deskFixture(t)
	for _, s := range []string{lena, moe} {
		if w := e.post(s, "", "hello from "+s); w.Code != 202 {
			t.Fatalf("%s first message = %d %s", s, w.Code, w.Body)
		}
	}
	if w := e.post("admin", "", "admin's own"); w.Code != 202 {
		t.Fatal(w.Code)
	}

	reads := []struct {
		name, as, desk string
		code           int
		text           string // the oldest message of the conversation, when it is returned
	}{
		{"own desk by default", lena, "", 200, "hello from " + lena},
		{"own desk by name", lena, "lena.w", 200, "hello from " + lena},
		{"another teammate's desk", lena, "moe", 403, ""},
		{"Admin's desk", lena, "admin", 403, ""},
		{"a desk that does not exist, as a teammate", lena, "ghost", 403, ""},
		{"Admin reads a teammate's desk", "admin", "lena.w", 200, "hello from " + lena},
		{"Admin reads another", "admin", "moe", 200, "hello from " + moe},
		{"Admin's default is his own", "admin", "", 200, "admin's own"},
		{"Admin, unknown desk", "admin", "ghost", 404, ""},
		{"no as is refused", "", "", 400, ""},
		{"a sender with no valid desk", "a+b@staff.example.com", "", 403, ""},
		{"a teammate whose local part is admin", "admin@staff.example.com", "", 403, ""},
	}
	for _, c := range reads {
		conv, code := e.conversation(c.as, c.desk)
		if code != c.code {
			t.Errorf("read %s: %d, want %d", c.name, code, c.code)
			continue
		}
		if c.text != "" && (len(conv.Items) == 0 || conv.Items[len(conv.Items)-1].Text != c.text) {
			t.Errorf("read %s: %+v", c.name, conv.Items)
		}
	}
	if conv, code := e.conversation("new.person@staff.example.com", ""); code != 200 || conv.Total != 0 || conv.Items == nil {
		t.Errorf("a teammate with no desk yet: %d %+v", code, conv)
	}
	if _, code := e.conversation("new.person@staff.example.com", ""); code != 200 {
		t.Error("reading must not create the desk")
	}
	if _, ds := e.desks("admin"); len(ds) != 3 {
		t.Errorf("reading created a desk: %+v", ds)
	}

	posts := []struct {
		name, sender, desk string
		code               int
	}{
		{"own desk", lena, "", 202},
		{"another's desk", lena, "moe", 403},
		{"Admin's desk", lena, "admin", 403},
		{"Admin posts to a teammate", "admin", "moe", 202},
		{"Admin to an unknown desk", "admin", "ghost", 404},
		{"a sender claiming Admin's name by email", "admin@staff.example.com", "", 403},
		{"a plus address", "lena.w+x@staff.example.com", "", 403},
		{"a bare name that is not Admin", "lena", "", 403},
		{"another email with a taken desk id", "lena.w@elsewhere.com", "", 403},
		{"capital letters are the same desk", "Lena.W@staff.example.com", "", 202},
	}
	for _, c := range posts {
		if w := e.post(c.sender, c.desk, "x"); w.Code != c.code {
			t.Errorf("post %s: %d %s, want %d", c.name, w.Code, w.Body, c.code)
		}
	}
	// a refused message leaves nothing in anyone's inbox: lena has hello, "x" (own), the capitals one; moe has hello and Admin's
	if n := len(e.cfg.store.inbox(context.Background(), "lena.w")); n != 3 {
		t.Errorf("lena's inbox = %d lines", n)
	}
	moeInbox := e.cfg.store.inbox(context.Background(), "moe")
	if len(moeInbox) != 2 || moeInbox[1].Sender != "admin" || moeInbox[1].Text != "x" {
		t.Errorf("moe's inbox = %+v", moeInbox)
	}
	if n := len(e.cfg.store.inbox(context.Background(), primaryAdminLogin)); n != 1 {
		t.Errorf("Admin's inbox = %d lines", n)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestConversationOfADeskIsOnlyItsOwnSession(t *testing.T) {
	e := deskFixture(t)
	projects := e.cfg.projectsDir
	writeLines(t, filepath.Join(projects, "p", "a.jsonl"), jl(t, map[string]any{"type": "agent-name", "agentName": "Front desk – lena.w"}),
		user(t, "u1", 0, "human", "lena's request"), say(t, "a1", 2, "Lena's reply."))
	writeLines(t, filepath.Join(projects, "p", "b.jsonl"), jl(t, map[string]any{"type": "agent-name", "agentName": "Front desk – moe"}),
		user(t, "u2", 0, "human", "moe's request"), say(t, "a2", 2, "Moe's reply."))
	writeLines(t, filepath.Join(projects, "p", "c.jsonl"), jl(t, map[string]any{"type": "agent-name", "agentName": "Front desk"}),
		user(t, "u3", 0, "human", "admin's request"), say(t, "a3", 2, "Admin's reply."))
	e.post(lena, "", "x")
	e.post(moe, "", "y")
	for _, c := range []struct{ as, desk, want string }{
		{lena, "", "Lena's reply."}, {moe, "", "Moe's reply."}, {"admin", "", "Admin's reply."}, {"admin", "lena.w", "Lena's reply."},
	} {
		conv, code := e.conversation(c.as, c.desk)
		var all strings.Builder
		for _, it := range conv.Items {
			all.WriteString(it.Text + "|")
		}
		if code != 200 || strings.Count(all.String(), "reply") != 1 || !strings.Contains(all.String(), c.want) {
			t.Errorf("%s/%s: %d %s", c.as, c.desk, code, all.String())
		}
	}
}

func TestFilesFollowTheDeskRule(t *testing.T) {
	e := deskFixture(t)
	w := upload(e.h, lena, "see", [2]string{"shot.png", pngHead + "data"})
	if w.Code != 202 {
		t.Fatalf("upload = %d %s", w.Code, w.Body)
	}
	var out struct{ ID string }
	json.Unmarshal(w.Body.Bytes(), &out)
	e.post(moe, "", "hi")
	lines := e.cfg.store.inbox(context.Background(), "lena.w")
	if len(lines) != 1 || len(lines[0].Files) != 1 || !strings.HasPrefix(lines[0].Files[0].Path, filepath.Join(e.cfg.filesDir, "lena.w", out.ID)) {
		t.Fatalf("inbox = %+v", lines)
	}
	if _, err := os.Stat(filepath.Join(e.cfg.filesDir, out.ID)); err == nil {
		t.Error("the staged upload was left behind")
	}
	path := "/files/" + out.ID + "/0"
	for _, c := range []struct {
		name, as string
		code     int
	}{{"owner", lena, 200}, {"another teammate", moe, 403}, {"Admin", "admin", 200}, {"no as is refused", "", 400}, {"no desk", "x+y@staff.example.com", 403}} {
		p := path
		if c.as != "" {
			p += "?as=" + url.QueryEscape(c.as)
		}
		if got := e.call("GET", p, ""); got.Code != c.code {
			t.Errorf("%s: %d %s", c.name, got.Code, got.Body)
		}
	}
	if got := e.call("GET", "/files/msg_unknown/0?as=admin", ""); got.Code != 404 {
		t.Errorf("unknown message = %d", got.Code)
	}
	// an upload to a desk the sender may not use leaves no file behind
	if w := uploadTo(e.h, lena, "moe", "x", [2]string{"a.png", pngHead}); w.Code != 403 {
		t.Errorf("upload to another desk = %d", w.Code)
	}
	if entries, _ := os.ReadDir(e.cfg.filesDir); len(entries) != 1 || entries[0].Name() != "lena.w" {
		t.Errorf("files dir = %v", entries)
	}
	if w := uploadTo(e.h, "admin", "moe", "from Admin", [2]string{"a.png", pngHead}); w.Code != 202 {
		t.Errorf("Admin's upload to moe = %d %s", w.Code, w.Body)
	}
}

func TestTaskAskerFollowsTheDeskRuleAndEveryMemberSeesEveryImage(t *testing.T) {
	e := deskFixture(t)
	s := testStore(t)
	s.blobs = dirBlobs(t.TempDir())
	e.cfg.store = s
	h := newHandler(e.cfg)
	at := time.Now()
	s.update(context.Background(), "t1", func(t *Task) { t.Title = "Lena's" }, nil, "")
	s.update(context.Background(), "t2", func(t *Task) { t.Title = "Nobody's" }, nil, "")
	if err := s.setAsker(context.Background(), "t1", "Not A Desk"); err == nil {
		t.Error("a bad asker was accepted")
	}
	if err := s.setAsker(context.Background(), "t1", "lena.w"); err != nil {
		t.Fatal(err)
	}
	img1, err := s.addImage(context.Background(), "t1", "mock", "", "fyi", "image/png", at, strings.NewReader("png"))
	if err != nil {
		t.Fatal(err)
	}
	img2, _ := s.addImage(context.Background(), "t2", "mock", "", "fyi", "image/png", at, strings.NewReader("png"))
	if t1, _ := s.task(context.Background(), "t1"); t1.Asker != "lena.w" {
		t.Errorf("task = %+v", t1)
	}
	get := func(path string) *httptest.ResponseRecorder { return do(h, "GET", path, bearer, "") }
	for _, c := range []struct {
		name, path string
		code       int
	}{
		{"asker sees the image", "/task-images/" + img1 + "?as=" + lena, 200},
		{"another teammate", "/task-images/" + img1 + "?as=" + moe, 200},
		{"Admin", "/task-images/" + img1 + "?as=admin", 200},
		{"no as is refused", "/task-images/" + img2, 400},
		{"a task nobody asked for, as a teammate", "/task-images/" + img2 + "?as=" + lena, 200},
	} {
		if w := get(c.path); w.Code != c.code {
			t.Errorf("%s: %d", c.name, w.Code)
		}
	}
	var snap Tasks
	json.Unmarshal(get("/live/tasks?as="+lena).Body.Bytes(), &snap)
	if len(snap.Tasks) != 1 || snap.Tasks[0].ID != "t1" {
		t.Errorf("a teammate's tasks = %+v", snap.Tasks)
	}
	json.Unmarshal(get("/live/tasks?as=admin").Body.Bytes(), &snap)
	if len(snap.Tasks) != 2 {
		t.Errorf("Admin's tasks = %+v", snap.Tasks)
	}
	if err := s.setAsker(context.Background(), "t1", ""); err != nil {
		t.Fatal(err)
	}
	if t1, _ := s.task(context.Background(), "t1"); t1.Asker != "" {
		t.Errorf("cleared asker = %q", t1.Asker)
	}
}

// A read that names no login is refused on every route that checks one: no login must never mean Admin.
func TestReadsWithoutAsAreRefused(t *testing.T) {
	h, _ := fixture(t)
	for _, p := range []string{"/desks", "/conversation", "/files/msg_x/0", "/conversation?as="} {
		if w := do(h, "GET", p, bearer, ""); w.Code != 400 {
			t.Errorf("GET %s with no as = %d, want 400", p, w.Code)
		}
	}
}

// A line for an idle desk, such as a card answer, makes the desk active, also when its session still runs, as its channel may have died.
func TestWakeMakesAnIdleDeskActive(t *testing.T) {
	for _, running := range []bool{false, true} {
		e := deskFixture(t)
		if w := e.post(lena, "", "hello"); w.Code != 202 {
			t.Fatal(w.Code, w.Body)
		}
		d := e.srv.desks
		d.mu.Lock()
		id := d.records[0].ID
		d.records[0].LastMessage = time.Now().Add(-2 * deskIdleAfter)
		d.mu.Unlock()
		if running {
			raw, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "name": d.layout(id, true).session})
			if err := os.MkdirAll(e.cfg.sessionsDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(e.cfg.sessionsDir, "1.json"), raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if !d.idle(id, time.Now()) {
			t.Fatalf("running=%v: the desk is not idle before the wake", running)
		}
		e.srv.wake(d.layout(id, true), false, time.Now())
		if d.idle(id, time.Now()) {
			t.Errorf("running=%v: the desk is still idle after the wake", running)
		}
	}
}

func loopDeskFixture(t *testing.T) *deskEnv {
	t.Helper()
	_, cfg := fixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cfg.ctx = ctx
	cfg.sessionsDir = filepath.Join(cfg.desksDir, "sessions")
	started := &atomic.Int32{}
	cfg.startSessions = func() { started.Add(1) }
	srv := newServer(cfg)
	e := &deskEnv{h: srv.handler(), srv: srv, cfg: cfg, started: started}
	e.stopDesks(t, cancel)
	return e
}

func TestLoopDesks(t *testing.T) {
	e := loopDeskFixture(t)
	ctx := context.Background()
	const mia = "mia@staff.example.com"
	if w := e.post(mia, "", "hello"); w.Code != 202 {
		t.Fatal(w.Code, w.Body)
	}
	d := e.srv.desks
	at := time.Now()
	if _, err := d.addLoopDesk("mia-sales", "mia", "Sales", "reporting-desk", at, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.addLoopDesk("mia-support", "mia", "Support", "", at, false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"mia", "mia-sales", "mia-support"} {
		if !d.ownedBy(mia, id) || d.ownedBy(moe, id) || d.ownedBy("mia@elsewhere.com", id) {
			t.Errorf("ownership of %s", id)
		}
	}
	if _, err := d.touch("mia-sales", "mia-sales@x", at); err == nil {
		t.Fatal("touch claimed a loop desk")
	}
	for _, c := range []struct {
		sender string
		code   int
	}{{mia, 202}, {moe, 403}} {
		if w := e.post(c.sender, "mia-sales", "approved"); w.Code != c.code {
			t.Errorf("post %s: %d %s", c.sender, w.Code, w.Body)
		}
	}
	if _, code := e.conversation(mia, "mia-sales"); code != 200 {
		t.Errorf("owner read: %d", code)
	}
	if _, code := e.conversation(moe, "mia-sales"); code != 403 {
		t.Errorf("other read: %d", code)
	}
	_, list := e.desks(mia)
	if len(list) != 3 || list[0].ID != "mia" || list[0].Loop != "" || list[1].ID != "mia-sales" || list[1].Name != "Sales" || list[2].ID != "mia-support" {
		t.Fatalf("desks: %+v", list)
	}
	for _, desk := range list {
		if desk.Owner != "mia" {
			t.Errorf("owner: %+v", desk)
		}
	}
	tasks := []Task{{ID: "sales", Asker: "mia-sales"}, {ID: "other", Asker: "moe"}}
	for _, who := range []string{mia, primaryAdminLogin} {
		visible := d.visibleTo(who, tasks)
		if len(visible) == 0 || visible[0].Loop != "Sales" {
			t.Errorf("visible to %s: %+v", who, visible)
		}
	}
	if tasks[0].Loop != "" {
		t.Fatal("visibleTo changed input")
	}
	if len(d.visibleTo(moe, tasks)) != 1 {
		t.Fatal("other teammate saw loop task")
	}
	st := e.cfg.store
	if err := st.update(ctx, "sales", func(t *Task) { t.Title = "Sales task" }, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.setAsker(ctx, "sales", "mia-sales"); err != nil {
		t.Fatal(err)
	}
	if !st.askedBy(ctx, "sales", mia) || st.askedBy(ctx, "sales", moe) {
		t.Fatal("askedBy ownership")
	}
	if !e.srv.answerableBy(ctx, mia, "sales") || e.srv.answerableBy(ctx, moe, "sales") {
		t.Fatal("answerableBy ownership")
	}
	cards := e.srv.cardsSeenBy(mia, []Approval{{ID: "1", Task: "sales", Desk: "mia-sales"}})
	if len(cards) != 1 || cards[0].Loop != "Sales" {
		t.Fatalf("cards: %+v", cards)
	}
	for i, sender := range []string{mia, moe} {
		id := "loop-approval-" + itoa(i)
		if err := st.addMessage(ctx, "mia-sales", InboxLine{ID: id, Sender: sender, Text: "yes", At: at}); err != nil {
			t.Fatal(err)
		}
		_, err := approvingMessage(ctx, st, id)
		if (err == nil) != (sender == mia) {
			t.Errorf("approval from %s: %v", sender, err)
		}
	}
}

func TestAddLoopDesk(t *testing.T) {
	e := loopDeskFixture(t)
	d := e.srv.desks
	at := time.Now()
	if _, err := d.addLoopDesk("admin-sales", "admin", "Sales", "", at, false); err != nil {
		t.Fatal(err)
	}
	if !d.ownedBy("admin", "admin-sales") {
		t.Fatal("Admin does not own loop")
	}
	if _, err := d.touch("qa-test", "qa-test@example.com", at); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ id, owner, loop, skill string }{
		{"admin-sales", "admin", "Sales", ""}, {"bad id", "admin", "Sales", ""},
		{"missing", "ghost", "Sales", ""}, {"nested", "admin-sales", "Sales", ""},
		{"empty", "admin", "", ""}, {"bad-skill", "admin", "Sales", "bad skill"},
		{"two-lines", "admin", "Sales\nX|front-desk|y", ""},
	} {
		if _, err := d.addLoopDesk(c.id, c.owner, c.loop, c.skill, at, false); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	d.mu.Lock()
	r := d.records[d.find("admin-sales")]
	d.mu.Unlock()
	if r.Skill != "front-desk" || r.Email != "admin" || r.Port != firstDeskPort || !r.LastMessage.Equal(at) {
		t.Errorf("record: %+v", r)
	}
	h := adminHandler(e.cfg.key, e.cfg.store, nil, nil, nil, e.srv)
	if w := do(h, "POST", "/desks", "wrong", `{"id":"admin-support","owner":"admin","loop":"Support"}`); w.Code != 403 {
		t.Fatal(w.Code)
	}
	w := do(h, "POST", "/desks", bearer, `{"id":"admin-support","owner":"admin","loop":"Support"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	var created deskRecord
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Skill != "front-desk" || created.Owner != "admin" || created.Port != firstDeskPort+2 { // after the two desks above
		t.Errorf("created: %+v", created)
	}
}

func TestDailyDeskSchedule(t *testing.T) {
	for _, c := range []struct{ day, requested, actual string }{
		{"2026-11-14", "06:00", "06:00"},
		{"2026-11-01", "06:00", "06:00"},
		{"2026-03-08", "06:00", "06:00"},
		{"2026-03-08", "02:30", "03:00"},
	} {
		day := c.day
		t.Run(day+"/"+c.requested, func(t *testing.T) {
			e := deskFixture(t)
			logFile, err := os.CreateTemp(t.TempDir(), "schedule-log")
			if err != nil {
				t.Fatal(err)
			}
			output := log.Writer()
			log.SetOutput(logFile)
			t.Cleanup(func() {
				log.SetOutput(output)
				_ = logFile.Close()
			})
			d := e.srv.desks
			loc, err := time.LoadLocation("America/Los_Angeles")
			if err != nil {
				t.Fatal(err)
			}
			at, err := time.ParseInLocation("2006-01-02 15:04", day+" "+c.actual, loc)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := d.addLoopDesk("admin-daily", "admin", "Daily", "", at.Add(-48*time.Hour), false); err != nil {
				t.Fatal(err)
			}
			if _, err := d.setSchedule("admin-daily", c.requested, loc.String(), "", "", false, false); err != nil {
				t.Fatal(err)
			}
			for _, now := range []time.Time{at.Add(-time.Minute), at, at.Add(time.Minute)} {
				if err := e.srv.fireSchedules(context.Background(), now); err != nil {
					t.Fatal(err)
				}
				inbox := e.cfg.store.inbox(context.Background(), "admin-daily")
				want := 1
				if now.Before(at) {
					want = 0
				}
				if len(inbox) != want {
					t.Fatalf("at %s inbox has %d messages, want %d", now, len(inbox), want)
				}
			}
			inbox := e.cfg.store.inbox(context.Background(), "admin-daily")
			want := "Scheduled daily run " + day + " " + c.requested + " America/Los_Angeles: run your daily loop now; if your previous run is still unfinished, continue it instead of starting a second one."
			if inbox[0].Sender != "factory-schedule" || inbox[0].Text != want {
				t.Fatalf("wake = %+v", inbox[0])
			}
			logged, err := os.ReadFile(logFile.Name())
			if err != nil || !strings.Contains(string(logged), "chat received desk=admin-daily id="+inbox[0].ID) {
				t.Fatalf("schedule log = %s, error = %v", logged, err)
			}
			if _, ok := deskIDOf(inbox[0].Sender); ok || wordCounts(inbox[0].Sender) {
				t.Fatal("schedule sender has authority")
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			e.srv.desks = newDesks(ctx, &e.srv.cfg)
			if err := e.srv.fireSchedules(ctx, at.Add(2*time.Minute)); err != nil {
				t.Fatal(err)
			}
			if got := len(e.cfg.store.inbox(ctx, "admin-daily")); got != 1 {
				t.Fatalf("reload sent %d messages, want 1", got)
			}
			r := e.srv.desks.records[0]
			if !r.LastMessage.Equal(at) || r.Schedule.LastFired != day {
				t.Fatalf("persisted record = %+v", r)
			}
			next := nextRun(r.Schedule, at)
			if next.Format("15:04") != c.requested || next.Format("2006-01-02") != at.AddDate(0, 0, 1).Format("2006-01-02") {
				t.Fatalf("next run = %s", next)
			}
			if _, err := e.srv.desks.setSchedule("admin-daily", "07:00", loc.String(), "", "", true, false); err != nil {
				t.Fatal(err)
			}
			if err := e.srv.fireSchedules(ctx, at.AddDate(0, 0, 1)); err != nil {
				t.Fatal(err)
			}
			if got := len(e.cfg.store.inbox(ctx, "admin-daily")); got != 1 {
				t.Fatalf("disabled schedule sent %d messages", got)
			}
		})
	}
}

func TestScheduleRetriesFailedInsert(t *testing.T) {
	e := deskFixture(t)
	d := e.srv.desks
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 20, 0, 0, 0, time.UTC)
	if _, err := d.addLoopDesk("daily", "admin", "Daily", "", now.Add(-time.Hour), false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.setSchedule("daily", "06:00", "UTC", "", "", false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.addLoopDesk("second", "admin", "Second", "", now, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.setSchedule("second", "06:00", "UTC", "", "", false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.cfg.store.writer.Exec(`CREATE TRIGGER fail_schedule_insert BEFORE INSERT ON messages
		WHEN NEW.desk = 'daily'
		BEGIN SELECT RAISE(FAIL, 'insert failed'); END`); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.fireSchedules(ctx, now); err == nil {
		t.Fatal("schedule ignored insert failure")
	}
	r := d.records[0]
	if r.Schedule.LastFired != "" || !r.LastMessage.Equal(now.Add(-time.Hour)) {
		t.Fatalf("failed insert changed record: %+v", r)
	}
	if got := e.cfg.store.inbox(ctx, "daily"); len(got) != 0 {
		t.Fatalf("failed insert stored %+v", got)
	}
	if got := e.cfg.store.inbox(ctx, "second"); len(got) != 1 {
		t.Fatalf("second desk stored %d wakes, want 1", len(got))
	}
	if _, err := e.cfg.store.writer.Exec("DROP TRIGGER fail_schedule_insert"); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.fireSchedules(ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := e.cfg.store.inbox(ctx, "daily"); len(got) != 1 {
		t.Fatalf("retry stored %d messages, want 1", len(got))
	}
	if got := e.cfg.store.inbox(ctx, "second"); len(got) != 1 {
		t.Fatalf("second desk stored %d wakes, want 1", len(got))
	}
	r = d.records[0]
	if r.Schedule.LastFired != "2026-11-14" || !r.LastMessage.Equal(now.Add(time.Minute)) {
		t.Fatalf("retry record = %+v", r)
	}
}

func TestScheduleInsertReleasesRegistryLock(t *testing.T) {
	e := deskFixture(t)
	d := e.srv.desks
	now := time.Date(2026, 11, 14, 20, 0, 0, 0, time.UTC)
	if _, err := d.addLoopDesk("daily", "admin", "Daily", "", now, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.setSchedule("daily", "06:00", "UTC", "", "", false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.cfg.store.writer.Exec(`CREATE TRIGGER fail_schedule_insert BEFORE INSERT ON messages
		BEGIN SELECT RAISE(FAIL, 'insert failed'); END`); err != nil {
		t.Fatal(err)
	}
	conn, err := e.cfg.store.writer.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waits := e.cfg.store.writer.Stats().WaitCount
	done := make(chan error, 1)
	go func() { done <- e.srv.fireSchedules(ctx, now) }()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for e.cfg.store.writer.Stats().WaitCount == waits {
		select {
		case <-deadline.C:
			t.Fatal("schedule did not wait for the database connection")
		default:
			runtime.Gosched()
		}
	}
	unlocked := make(chan struct{})
	go func() {
		d.mu.Lock()
		d.mu.Unlock()
		close(unlocked)
	}()
	select {
	case <-unlocked:
	case <-deadline.C:
		t.Fatal("schedule held the registry lock during insertion")
	}
	if e.srv.mu.TryLock() {
		e.srv.mu.Unlock()
		t.Fatal("schedule insertion did not hold the unread marker lock")
	}
	cancel()
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "insert failed") {
			t.Fatalf("schedule error = %v, want insert failed", err)
		}
	case <-deadline.C:
		t.Fatal("schedule did not finish insertion")
	}
}

func TestScheduleCatchUpAndPersistenceFailure(t *testing.T) {
	e := deskFixture(t)
	d := e.srv.desks
	now := time.Date(2026, 11, 14, 20, 0, 0, 0, time.UTC)
	if _, err := d.addLoopDesk("daily", "admin", "Daily", "", now, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.setSchedule("daily", "06:00", "UTC", "", "", false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.addLoopDesk("second", "admin", "Second", "", now, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.setSchedule("second", "06:00", "UTC", "", "", false, false); err != nil {
		t.Fatal(err)
	}
	if next := nextRun(d.records[0].Schedule, now); !next.Equal(now.Add(-14 * time.Hour)) {
		t.Fatalf("catch-up next = %s", next)
	}
	registry := d.registryPath()
	raw, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(registry); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(registry, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.fireSchedules(context.Background(), now); err == nil {
		t.Fatal("schedule ignored registry write failure")
	}
	inbox := e.cfg.store.inbox(context.Background(), "daily")
	if len(inbox) != 1 || inbox[0].ID != fixedID("sched-daily-2026-11-14") {
		t.Fatalf("failed save inbox = %+v", inbox)
	}
	if got := e.cfg.store.inbox(context.Background(), "second"); len(got) != 1 {
		t.Fatalf("second desk stored %d wakes after first save failed, want 1", len(got))
	}
	if d.records[0].Schedule.LastFired != "" {
		t.Fatalf("failed save changed last_fired: %s", d.records[0].Schedule.LastFired)
	}
	if err := os.Remove(registry); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(registry, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	e.srv.desks = newDesks(e.cfg.ctx, &e.srv.cfg)
	d = e.srv.desks
	if d.records[0].Schedule.LastFired != "" {
		t.Fatalf("reload last_fired = %s, want empty", d.records[0].Schedule.LastFired)
	}
	ticks := make(chan time.Time)
	done := make(chan struct{})
	go func() { e.srv.runSchedules(context.Background(), ticks); close(done) }()
	ticks <- now
	close(ticks)
	<-done
	if got := len(e.cfg.store.inbox(context.Background(), "daily")); got != 1 {
		t.Fatalf("catch-up sent %d messages", got)
	}
	got := e.cfg.store.inbox(context.Background(), "daily")[0]
	if got.ID != inbox[0].ID || !got.At.Equal(inbox[0].At) {
		t.Fatalf("retry changed stored wake: got %+v, want %+v", got, inbox[0])
	}
	if d.records[0].Schedule.LastFired != "2026-11-14" {
		t.Fatalf("retry last_fired = %s", d.records[0].Schedule.LastFired)
	}
	if _, err := d.setSchedule("daily", "05:00", "UTC", "", "", false, false); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.fireSchedules(context.Background(), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := len(e.cfg.store.inbox(context.Background(), "daily")); got != 1 {
		t.Fatalf("time change repeated firing: %d", got)
	}
	if err := e.srv.fireSchedules(context.Background(), now.AddDate(0, 0, 3)); err != nil {
		t.Fatal(err)
	}
	if got := len(e.cfg.store.inbox(context.Background(), "daily")); got != 2 {
		t.Fatalf("missed days replayed: %d", got)
	}
}

func TestDeskScheduleValidation(t *testing.T) {
	e := loopDeskFixture(t)
	d := e.srv.desks
	if _, err := d.addLoopDesk("daily", "admin", "Daily", "", time.Now(), false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.touch("moe", moe, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ id, at, tz string }{
		{"daily", "6:00", "UTC"}, {"daily", "24:00", "UTC"}, {"daily", "06:60", "UTC"},
		{"daily", "06:00", "invalid/timezone"}, {"missing", "06:00", "UTC"},
	} {
		if _, err := d.setSchedule(c.id, c.at, c.tz, "", "", false, false); err == nil {
			t.Errorf("accepted schedule %+v", c)
		}
	}
	if _, err := d.setSchedule("moe", "06:00", "UTC", "", "", false, false); err != nil {
		t.Errorf("person's own desk schedule: %v", err)
	}
}

// A removed further desk leaves the lists and takes no messages or schedule, but keeps its id and port from reuse.
func TestRemoveLoopDesk(t *testing.T) {
	e := loopDeskFixture(t)
	d := e.srv.desks
	if _, err := d.touch("moe", moe, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := d.addLoopDesk("moe-sales", "moe", "Sales", "reporting-desk", time.Now(), false); err != nil {
		t.Fatal(err)
	}
	h := adminHandler(e.cfg.key, e.cfg.store, nil, nil, nil, e.srv)
	if w := do(h, "POST", "/desks/moe-sales/remove", bearer, "{}"); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if _, ok := d.lookup("moe-sales"); ok || len(d.all()) != 2 {
		t.Fatal("removed desk still listed")
	}
	if _, err := d.touch("moe-sales", moe, time.Now()); !errors.Is(err, errDeskTaken) {
		t.Errorf("message to removed desk: %v", err)
	}
	if _, err := d.setSchedule("moe-sales", "06:00", "UTC", "", "", false, false); err == nil {
		t.Error("removed desk took a schedule")
	}
	if _, err := d.addLoopDesk("moe-sales", "moe", "Sales", "", time.Now(), false); !errors.Is(err, errDeskTaken) {
		t.Errorf("removed id reused: %v", err)
	}
	if _, err := d.touch("lena.w", lena, time.Now()); err != nil {
		t.Fatal(err)
	}
	ports := map[int]bool{}
	for _, r := range d.records {
		ports[r.Port] = true
	}
	if len(ports) != len(d.records) {
		t.Errorf("port reused: %+v", d.records)
	}
	for _, id := range []string{"moe", "moe-sales"} {
		if w := do(h, "POST", "/desks/"+id+"/remove", bearer, "{}"); w.Code != 400 {
			t.Errorf("remove %s = %d, want 400", id, w.Code)
		}
	}
}

const validDeskProgress = `{"version":1,"desk":"daily","updated_at":"2026-11-14T12:00:00Z","last_success_at":null,"current_action":"Prepare changes","source_cutoff":null,"blocked":null,"counters":[{"id":"pull-requests","label":"Pull requests","today":null,"week":2,"note":null}],"items":[{"id":"pr-1","at":"2026-11-14T11:00:00Z","title":"Fix","state":"prepared","link":"https://example.com/pr/1","before":null,"after":null,"metric":null}]}`

func TestDeskProgressStorageAndVisibility(t *testing.T) {
	e := deskFixture(t)
	if w := e.post(lena, "", "hello"); w.Code != 202 {
		t.Fatal(w.Code, w.Body)
	}
	if _, err := e.srv.desks.addLoopDesk("daily", "lena.w", "Daily", "", time.Now(), false); err != nil {
		t.Fatal(err)
	}
	h := adminHandler(e.cfg.key, e.cfg.store, nil, nil, nil, e.srv)
	for _, path := range []string{"/desks/daily/progress", "/desks/daily/progress/show", "/desks/daily/schedule"} {
		if w := do(h, "POST", path, "wrong", validDeskProgress); w.Code != 403 {
			t.Fatalf("unprotected %s: %d", path, w.Code)
		}
	}
	w := do(h, "POST", "/desks/daily/progress?owner=admin", bearer, validDeskProgress)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	stored, err := e.srv.desks.readProgress("daily")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Owner != "lena.w" || stored.ReceivedAt.IsZero() || stored.Counters[0].Today != nil || stored.LastSuccessAt != nil {
		t.Fatalf("stored = %+v", stored)
	}
	if _, err := e.srv.desks.setSchedule("daily", "06:00", "UTC", "", "", false, false); err != nil {
		t.Fatal(err)
	}
	raw := strings.Replace(validDeskProgress, `"desk":"daily"`, `"desk":"activation","decisions":[{"id":"old","title":"Old"}]`, 1)
	if w := do(h, "POST", "/desks/activation/progress?owner=lena.w", bearer, raw); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if saved, err := os.ReadFile(e.srv.desks.progressPath("activation")); err != nil || strings.Contains(string(saved), "decisions") {
		t.Fatalf("old writer's progress = %s (%v), want it saved without decisions", saved, err)
	}
	if _, err := e.srv.desks.addLoopDesk("empty", "admin", "Empty", "", time.Now(), false); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		who  string
		want int
	}{{lena, 2}, {moe, 0}, {"lena.w@elsewhere.com", -403}, {"admin", 3}} {
		w := e.call("GET", "/desks/progress?as="+url.QueryEscape(c.who), "")
		if c.want < 0 {
			if w.Code != -c.want {
				t.Errorf("%s: %d", c.who, w.Code)
			}
			continue
		}
		var views []deskProgressView
		if err := json.Unmarshal(w.Body.Bytes(), &views); err != nil {
			t.Fatal(err)
		}
		if w.Code != 200 || len(views) != c.want {
			t.Fatalf("%s: %d %s", c.who, w.Code, w.Body)
		}
		if c.who == lena {
			if views[0].Progress == nil || views[0].Schedule == nil || views[0].Schedule.NextRun == nil || views[1].Loop != "activation" || views[1].Schedule != nil {
				t.Fatalf("views = %+v", views)
			}
		}
		if c.who == "admin" && (views[1].Progress != nil || views[1].Schedule != nil) {
			t.Fatalf("empty desk = %+v", views[1])
		}
	}
	if w := do(h, "POST", "/desks/daily/progress/show", bearer, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"today":null`) {
		t.Fatal(w.Code, w.Body)
	}
	for _, path := range []string{"/desks/progress", "/desks/progress?as=factory-schedule"} {
		w := e.call("GET", path, "")
		if w.Code != 400 && w.Code != 403 {
			t.Fatalf("unverified read: %d", w.Code)
		}
	}
}

func waitForDeskMutex(t *testing.T, method string, done <-chan error) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	stack := make([]byte, 64<<10)
	for {
		for _, goroutine := range bytes.Split(stack[:runtime.Stack(stack, true)], []byte("\n\n")) {
			if bytes.Contains(goroutine, []byte("(*desks)."+method+"(")) && bytes.Contains(goroutine, []byte("[sync.Mutex.Lock]")) {
				return
			}
		}
		select {
		case err := <-done:
			t.Fatalf("%s completed before the mutex unlocked: %v", method, err)
		case <-deadline.C:
			t.Fatalf("%s did not wait for the mutex", method)
		default:
			runtime.Gosched()
		}
	}
}

func TestDeskProgressWriteReleasesRegistryLock(t *testing.T) {
	e := deskFixture(t)
	d := e.srv.desks
	d.progressMu.Lock()
	locked := true
	defer func() {
		if locked {
			d.progressMu.Unlock()
		}
	}()
	done := make(chan error, 1)
	go func() {
		_, err := d.writeProgress("daily", "admin", []byte(validDeskProgress), time.Now())
		done <- err
	}()
	waitForDeskMutex(t, "writeProgress", done)
	if !d.mu.TryLock() {
		t.Fatal("progress write held the registry lock while waiting to write")
	}
	d.mu.Unlock()
	d.progressMu.Unlock()
	locked = false
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("progress write did not finish")
	}
	if doc, err := d.readProgress("daily"); err != nil || doc.Owner != "admin" {
		t.Fatalf("stored progress = %+v, error = %v", doc, err)
	}
}

func TestDeskProgressListingSkipsUnreadableFiles(t *testing.T) {
	for _, failure := range []string{"invalid", "unreadable"} {
		t.Run(failure, func(t *testing.T) {
			e := deskFixture(t)
			d := e.srv.desks
			for _, id := range []string{"zulu", "alpha"} {
				if _, err := d.addLoopDesk(id, "admin", id, "", time.Now(), false); err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range []string{"z-only", "a-only"} {
				raw := strings.Replace(validDeskProgress, `"desk":"daily"`, `"desk":"`+id+`"`, 1)
				if _, err := d.writeProgress(id, "admin", []byte(raw), time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range []string{"zulu", "broken-only"} {
				if failure == "unreadable" {
					if err := os.Symlink(d.progressPath(id), d.progressPath(id)); err != nil {
						t.Fatal(err)
					}
				} else if err := os.WriteFile(d.progressPath(id), []byte("invalid JSON"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			w := e.call("GET", "/desks/progress?as=admin", "")
			var views []deskProgressView
			if err := json.Unmarshal(w.Body.Bytes(), &views); err != nil {
				t.Fatalf("listing status %d: %s (%v)", w.Code, w.Body, err)
			}
			if w.Code != 200 || len(views) != 4 {
				t.Fatalf("listing status %d: %s", w.Code, w.Body)
			}
			for i, id := range []string{"zulu", "alpha", "a-only", "z-only"} {
				if views[i].ID != id {
					t.Fatalf("row %d id = %s, want %s", i, views[i].ID, id)
				}
			}
			if views[0].Progress != nil {
				t.Fatalf("unreadable progress = %+v, want null", views[0].Progress)
			}
		})
	}
}

func TestDeskProgressRejectsInvalidDocuments(t *testing.T) {
	e := loopDeskFixture(t)
	if _, err := e.srv.desks.addLoopDesk("daily", "admin", "Daily", "", time.Now(), false); err != nil {
		t.Fatal(err)
	}
	h := adminHandler(e.cfg.key, e.cfg.store, nil, nil, nil, e.srv)
	cases := []struct{ name, old, value, errorText string }{
		{"unknown field", `"version":1`, `"unknown":1,"version":1`, "unknown field"},
		{"nested unknown", `"today":null`, `"extra":1,"today":null`, "unknown field"},
		{"version", `"version":1`, `"version":2`, "version"},
		{"null title", `"title":"Fix"`, `"title":null`, "items[0].title"},
		{"null list", `"counters":[{"id":"pull-requests","label":"Pull requests","today":null,"week":2,"note":null}]`, `"counters":null`, "counters"},
		{"negative", `"week":2`, `"week":-1`, "nonnegative"},
		{"overflow", `"week":2`, `"week":1e999`, "float64"},
		{"long string", "Prepare changes", strings.Repeat("x", 201), "current_action"},
		{"control", "Prepare changes", `bad\ntext`, "control"},
		{"http", "https://example.com/pr/1", "http://example.com/pr/1", "https"},
		{"long URL", "https://example.com/pr/1", "https://example.com/" + strings.Repeat("x", 500), "500"},
		{"mismatch", `"desk":"daily"`, `"desk":"other"`, "desk must equal"},
		{"duplicate counter", `"counters":[`, `"counters":[{"id":"pull-requests","label":"Other"},`, "duplicates"},
		{"duplicate item", `"items":[`, `"items":[{"id":"pr-1","at":"2026-11-14T11:00:00Z","title":"Other","state":"info"},`, "duplicates"},
		{"timestamp", "2026-11-14T12:00:00Z", "yesterday", "updated_at"},
		{"nullable timestamp", `"source_cutoff":null`, `"source_cutoff":"bad"`, "source_cutoff"},
		{"state", `"state":"prepared"`, `"state":"invalid"`, "state"},
		{"slug", "pull-requests", "bad id", "slug"},
		{"size", "Prepare changes", strings.Repeat("x", maxProgress), "32 KiB"},
		{"trailing", validDeskProgress, validDeskProgress + ` {}`, "one JSON"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw := strings.Replace(validDeskProgress, c.old, c.value, 1)
			w := do(h, "POST", "/desks/daily/progress", bearer, raw)
			if w.Code != 400 || !strings.Contains(w.Body.String(), c.errorText) {
				t.Fatalf("got %d %s; want 400 containing %q", w.Code, w.Body, c.errorText)
			}
		})
	}
	if _, err := os.Stat(e.srv.desks.progressPath("daily")); !os.IsNotExist(err) {
		t.Fatalf("invalid progress created a file: %v", err)
	}
	for _, c := range []struct{ id, owner string }{{"../escape", "admin"}, {"daily-only", ""}, {"daily-only", "ghost"}, {"admin", "admin"}} {
		raw := strings.Replace(validDeskProgress, `"desk":"daily"`, `"desk":"`+c.id+`"`, 1)
		if _, err := e.srv.desks.writeProgress(c.id, c.owner, []byte(raw), time.Now()); err == nil {
			t.Errorf("accepted id %q owner %q", c.id, c.owner)
		}
	}
}

func TestDeskStateCommands(t *testing.T) {
	useAdminKey(t)
	e := loopDeskFixture(t)
	e.srv.cfg.key = adminTestKey
	if _, err := e.srv.desks.addLoopDesk("daily", "admin", "Daily", "", time.Now(), false); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(t.TempDir(), "admin.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: adminHandler(adminTestKey, e.cfg.store, nil, nil, nil, e.srv), ReadHeaderTimeout: time.Second}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close(); <-done })
	file := filepath.Join(t.TempDir(), "progress.json")
	if err := os.WriteFile(file, []byte(validDeskProgress), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for _, args := range [][]string{
		{"schedule", "--id", "daily", "--at", "06:00"},
		{"progress", "--id", "daily", "--file", file},
		{"progress", "--id", "daily", "--show"},
		{"schedule", "--id", "daily", "--at", "06:00", "--off"},
		{"schedule", "--id", "daily", "--at", "06:00", "--every", "1h"},
		{"skill", "--id", "daily", "--skill", "daily-demo-picks"},
	} {
		out.Reset()
		if err := runDeskCommand(socket, args, &out); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if args[0] == "progress" {
			var doc storedProgress
			if err := json.Unmarshal(out.Bytes(), &doc); err != nil || doc.Desk != "daily" || doc.Owner != "admin" {
				t.Fatalf("progress output: %s (%v)", &out, err)
			}
		} else {
			var record deskRecord
			if err := json.Unmarshal(out.Bytes(), &record); err != nil || record.Schedule == nil || record.Schedule.TZ != "America/Los_Angeles" {
				t.Fatalf("schedule output: %s (%v)", &out, err)
			}
			if args[0] == "skill" && (record.Skill != "daily-demo-picks" || record.Schedule.Every != "1h") {
				t.Fatalf("skill output: %s", &out)
			}
			if args[len(args)-1] == "1h" && record.Schedule.Every != "1h" {
				t.Fatalf("schedule every = %q, want 1h", record.Schedule.Every)
			}
		}
	}
	for _, args := range [][]string{
		{"schedule", "--id", "daily", "--at", "6:00"},
		{"schedule", "--id", "daily", "--at", "06:00", "--every", "7h"},
		{"progress", "--id", "daily"},
		{"progress", "--id", "daily", "--show", "--file", file},
		{"skill", "--id", "daily", "--skill", "bad name"},
	} {
		if err := runDeskCommand(socket, args, &out); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestDeskProgressListLimits(t *testing.T) {
	for _, c := range []struct {
		name  string
		limit int
		entry any
	}{
		{"counters", 12, progressCounter{ID: "count", Label: "Count"}},
		{"items", 40, progressItem{ID: "item", At: "2026-11-14T12:00:00Z", Title: "Item", State: "info"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var object map[string]any
			if err := json.Unmarshal([]byte(validDeskProgress), &object); err != nil {
				t.Fatal(err)
			}
			entries := make([]any, c.limit+1)
			for i := range entries {
				raw, err := json.Marshal(c.entry)
				if err != nil {
					t.Fatal(err)
				}
				var entry map[string]any
				if err := json.Unmarshal(raw, &entry); err != nil {
					t.Fatal(err)
				}
				entry["id"] = "id-" + itoa(i)
				entries[i] = entry
			}
			for _, size := range []int{c.limit, c.limit + 1} {
				object[c.name] = entries[:size]
				raw, err := json.Marshal(object)
				if err != nil {
					t.Fatal(err)
				}
				_, err = decodeProgress("daily", raw)
				if size == c.limit && err != nil {
					t.Fatalf("%d entries: %v", size, err)
				}
				if size > c.limit && (err == nil || !strings.Contains(err.Error(), c.name)) {
					t.Fatalf("%d entries: got %v, want %s limit error", size, err, c.name)
				}
			}
		})
	}
}

func TestDeskScheduleSlots(t *testing.T) {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	type tick struct {
		now, key string
		busy     bool
		count    int
	}
	cases := []struct {
		name, at, every string
		ticks           []tick
	}{
		{"daily", "10:30", "", []tick{
			{"2026-11-14T10:30-08:00", "2026-11-14", true, 1},
			{"2026-11-14T11:30-08:00", "2026-11-14", false, 1},
		}},
		{"hourly", "00:30", "1h", []tick{
			{"2026-11-14T10:30-08:00", "2026-11-14T10:30-08:00", false, 1},
			{"2026-11-14T10:45-08:00", "2026-11-14T10:30-08:00", false, 1},
			{"2026-11-14T11:30-08:00", "2026-11-14T11:30-08:00", false, 2},
			{"2026-11-14T12:31-08:00", "2026-11-14T12:30-08:00", false, 3},
			{"2026-11-14T15:40-08:00", "2026-11-14T15:30-08:00", false, 4},
			{"2026-11-14T15:41-08:00", "2026-11-14T15:30-08:00", false, 4},
		}},
		{"yesterday", "03:00", "6h", []tick{
			{"2026-11-14T01:00-08:00", "2026-11-13T21:00-08:00", false, 1},
			{"2026-11-14T01:01-08:00", "2026-11-13T21:00-08:00", false, 1},
		}},
		{"busy", "00:30", "1h", []tick{
			{"2026-11-14T10:30-08:00", "", true, 0},
			{"2026-11-14T10:31-08:00", "2026-11-14T10:30-08:00", false, 1},
			{"2026-11-14T10:32-08:00", "2026-11-14T10:30-08:00", false, 1},
			{"2026-11-14T11:30-08:00", "2026-11-14T10:30-08:00", true, 1},
			{"2026-11-14T12:31-08:00", "2026-11-14T12:30-08:00", false, 2},
		}},
	}
	var spring []tick
	start := time.Date(2026, 3, 8, 0, 0, 0, 0, loc)
	for i := 0; i < 23; i++ {
		key := start.Add(time.Duration(i) * time.Hour).Format("2006-01-02T15:04Z07:00")
		spring = append(spring, tick{key, key, false, i + 1}, tick{key, key, false, i + 1})
	}
	cases = append(cases, struct {
		name, at, every string
		ticks           []tick
	}{"spring forward", "00:00", "1h", spring})
	var fall []tick
	fallStart := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	for i := 0; i < 5; i++ {
		key := fallStart.Add(time.Duration(i) * time.Hour).Format("2006-01-02T15:04Z07:00")
		fall = append(fall, tick{key, key, false, i + 1}, tick{key, key, false, i + 1})
	}
	cases = append(cases, struct {
		name, at, every string
		ticks           []tick
	}{"fall back", "00:00", "1h", fall})
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := deskFixture(t)
			d := e.srv.desks
			ctx := context.Background()
			if _, err := d.addLoopDesk("scheduled", "admin", "Scheduled", "", start, false); err != nil {
				t.Fatal(err)
			}
			if _, err := d.setSchedule("scheduled", c.at, loc.String(), c.every, "", false, false); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(e.cfg.sessionsDir, 0o700); err != nil {
				t.Fatal(err)
			}
			for _, step := range c.ticks {
				now, err := time.ParseInLocation("2006-01-02T15:04Z07:00", step.now, loc)
				if err != nil {
					t.Fatal(err)
				}
				status := "idle"
				if step.busy {
					status = "busy"
				}
				raw, err := json.Marshal(map[string]any{"pid": os.Getpid(), "name": d.layout("scheduled", true).session, "status": status})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(e.cfg.sessionsDir, "schedule.json"), raw, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := e.srv.fireSchedules(ctx, now); err != nil {
					t.Fatal(err)
				}
				inbox := e.cfg.store.inbox(ctx, "scheduled")
				if len(inbox) != step.count || d.records[0].Schedule.LastFired != step.key {
					t.Fatalf("at %s: inbox count = %d, want %d; last_fired = %q, want %q", step.now, len(inbox), step.count, d.records[0].Schedule.LastFired, step.key)
				}
				if step.count == 0 {
					continue
				}
				want := "Scheduled run " + step.key + " America/Los_Angeles (every " + c.every + "): run your loop now; if your previous run is still unfinished, continue it instead of starting a second one."
				if c.every == "" {
					want = "Scheduled daily run " + step.key + " " + c.at + " America/Los_Angeles: run your daily loop now; if your previous run is still unfinished, continue it instead of starting a second one."
				}
				found := false
				for _, line := range inbox {
					if line.ID == fixedID("sched-scheduled-"+step.key) {
						found = true
						if line.Text != want || line.Sender != "factory-schedule" {
							t.Fatalf("wake = %+v, want text %q", line, want)
						}
					}
				}
				if !found {
					t.Fatalf("missing slot %s in inbox %+v", step.key, inbox)
				}
				if !step.busy {
					next := nextRun(d.records[0].Schedule, now)
					if !next.After(now) {
						t.Fatalf("next = %s, want after %s", next, now)
					}
					if c.every != "" {
						fired, err := time.ParseInLocation("2006-01-02T15:04Z07:00", step.key, loc)
						if err != nil {
							t.Fatal(err)
						}
						interval, err := time.ParseDuration(c.every)
						if err != nil {
							t.Fatal(err)
						}
						if want := fired.Add(interval); !next.Equal(want) {
							t.Fatalf("next = %s, want %s", next, want)
						}
					}
				}
			}
		})
	}
}

func TestDeskScheduleIntervalValidation(t *testing.T) {
	e := deskFixture(t)
	d := e.srv.desks
	if _, err := d.addLoopDesk("scheduled", "admin", "Scheduled", "", time.Now(), false); err != nil {
		t.Fatal(err)
	}
	for _, every := range []string{"10m", "7h", "90s", "25h", "0m", "-1h", "invalid"} {
		_, err := d.setSchedule("scheduled", "00:30", "UTC", every, "", false, false)
		if err == nil || err.Error() != "every must be a whole number of minutes from 15m to 12h that divides 24h" {
			t.Errorf("every %q: error = %v", every, err)
		}
	}
	for _, every := range []string{"15m", "1h", "12h"} {
		if _, err := d.setSchedule("scheduled", "00:30", "UTC", every, "", false, false); err != nil {
			t.Errorf("every %q: %v", every, err)
		}
	}
}

func TestDeskSchedulePreservesLastFiredOnlyForSameInterval(t *testing.T) {
	e := deskFixture(t)
	d := e.srv.desks
	if _, err := d.addLoopDesk("scheduled", "admin", "Scheduled", "", time.Now(), false); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ oldEvery, every, key, want string }{
		{"", "", "2026-11-14", "2026-11-14"},
		{"1h", "1h", "2026-11-14T10:30Z", "2026-11-14T10:30Z"},
		{"", "1h", "2026-11-14", ""},
		{"1h", "", "2026-11-14T10:30Z", ""},
		{"1h", "6h", "2026-11-14T10:30Z", ""},
	} {
		d.records[0].Schedule = &deskSchedule{At: "00:30", TZ: "UTC", Every: c.oldEvery, Enabled: true, LastFired: c.key}
		record, err := d.setSchedule("scheduled", "01:30", "UTC", c.every, "", false, false)
		if err != nil {
			t.Fatal(err)
		}
		if record.Schedule.LastFired != c.want {
			t.Errorf("every %q -> %q: last_fired = %q, want %q", c.oldEvery, c.every, record.Schedule.LastFired, c.want)
		}
	}
}

func TestDeskScheduleIntervalEditDuringDelivery(t *testing.T) {
	e := deskFixture(t)
	d := e.srv.desks
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 20, 0, 0, 0, time.UTC)
	if _, err := d.addLoopDesk("scheduled", "admin", "Scheduled", "", now, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.setSchedule("scheduled", "00:00", "UTC", "1h", "", false, false); err != nil {
		t.Fatal(err)
	}
	e.stop() // The schedule must be the only database waiter, so the wait count signals its insert.
	conn, err := e.cfg.store.writer.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waits := e.cfg.store.writer.Stats().WaitCount
	done := make(chan error, 1)
	go func() { done <- e.srv.fireSchedules(ctx, now) }()
	finished := false
	defer func() {
		_ = conn.Close()
		if !finished {
			<-done
		}
	}()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for e.cfg.store.writer.Stats().WaitCount == waits {
		select {
		case <-deadline.C:
			t.Fatal("schedule did not wait for the database connection")
		default:
			runtime.Gosched()
		}
	}
	if _, err := d.setSchedule("scheduled", "00:00", "UTC", "", "", false, false); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		finished = true
		if err != nil {
			t.Fatal(err)
		}
	case <-deadline.C:
		t.Fatal("schedule did not finish insertion")
	}
	if got := e.cfg.store.inbox(ctx, "scheduled"); len(got) != 1 {
		t.Fatalf("inbox count = %d, want 1", len(got))
	}
	if schedule := d.records[0].Schedule; schedule.Every != "" || schedule.LastFired != "" {
		t.Fatalf("edited schedule = %+v, want daily with empty last_fired", schedule)
	}
}

func TestWorkerScheduleStartsFreshRun(t *testing.T) {
	e := deskFixture(t)
	d := e.srv.desks
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 6, 0, 0, 0, time.UTC)
	e.srv.cfg.docsDir, e.srv.cfg.notesDir = t.TempDir(), t.TempDir()
	skill := filepath.Join(e.srv.cfg.docsDir, "skills", "emil-skill", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skill, []byte("---\nname: emil-skill\nmodel: sonnet\n---\nbody\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	type start struct{ id, title, brief, asker, about, model string }
	var starts []start
	e.srv.cfg.startWorker = func(id, title, brief, asker, about, model string) error {
		starts = append(starts, start{id, title, brief, asker, about, model})
		_, err := e.cfg.store.createTask(context.Background(), id, title, nil)
		return err
	}
	if _, err := d.addLoopDesk("emil", "admin", "Emil", "emil-skill", now.Add(-time.Hour), false); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("a", 60)
	if _, err := d.addLoopDesk(long, "admin", "Long", "", now, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.setSchedule(long, "06:00", "UTC", "", "", false, true); err == nil {
		t.Fatal("a worker schedule took an id too long for its run task ids")
	}
	if _, err := d.setSchedule("emil", "06:00", "UTC", "1h", "", false, true); err == nil {
		t.Fatal("a worker schedule took an interval")
	}
	if _, err := d.setSchedule("emil", "06:00", "UTC", "", "", false, true); err != nil {
		t.Fatal(err)
	}
	if err := d.removeLoopDesk("emil"); err != nil {
		t.Fatal(err)
	}
	if s := d.records[d.find("emil")].Schedule; s == nil || !s.Worker {
		t.Fatalf("remove dropped the worker schedule: %+v", s)
	}
	if _, err := d.setSchedule("emil", "06:00", "UTC", "", "", false, false); err == nil {
		t.Fatal("a removed desk took a wake schedule")
	}
	for range 2 {
		if err := e.srv.fireSchedules(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	if len(starts) != 1 {
		t.Fatalf("started %d runs, want 1: %+v", len(starts), starts)
	}
	got := starts[0]
	if got.id != "emil-20261114" || got.asker != "admin" || got.model != "sonnet" {
		t.Fatalf("start = %+v", got)
	}
	brief, err := os.ReadFile(got.brief)
	if err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(e.srv.cfg.notesDir, "admin-desks", "emil", "notes.md")
	for _, want := range []string{"skill `emil-skill`", "--task emil-20261114", notes, "task emil-20261114 -state done"} {
		if !strings.Contains(string(brief), want) {
			t.Fatalf("brief lacks %q:\n%s", want, brief)
		}
	}
	if got := e.cfg.store.inbox(ctx, "emil"); len(got) != 0 {
		t.Fatalf("worker schedule woke the desk: %+v", got)
	}
	if s := d.records[d.find("emil")].Schedule; s.LastFired != "2026-11-14" {
		t.Fatalf("last fired = %q", s.LastFired)
	}
	// While the 14th's worker is alive, the next two days start nothing, and the day after it ends starts one.
	if err := os.MkdirAll(e.srv.cfg.sessionsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	session := filepath.Join(e.srv.cfg.sessionsDir, "1.json")
	if err := os.WriteFile(session, []byte(`{"pid":`+strconv.Itoa(os.Getpid())+`,"name":"emil-20261114"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for day := 1; day <= 2; day++ {
		if err := e.srv.fireSchedules(ctx, now.AddDate(0, 0, day)); err != nil {
			t.Fatal(err)
		}
	}
	if len(starts) != 1 {
		t.Fatalf("started beside a running run: %+v", starts)
	}
	if err := os.Remove(session); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.fireSchedules(ctx, now.AddDate(0, 0, 3)); err != nil {
		t.Fatal(err)
	}
	if len(starts) != 2 || starts[1].id != "emil-20261117" {
		t.Fatalf("run after the long one ended: %+v", starts)
	}
	// A day whose task already exists (a retry after a failed save) starts nothing.
	if _, err := e.cfg.store.createTask(ctx, "emil-20261118", "x", nil); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.fireSchedules(ctx, now.AddDate(0, 0, 4)); err != nil {
		t.Fatal(err)
	}
	if len(starts) != 2 {
		t.Fatalf("started an existing day: %+v", starts)
	}
	// A failed start leaves the day unfired, so the next minute tries again.
	e.srv.cfg.startWorker = func(string, string, string, string, string, string) error { return errors.New("no claude") }
	for minute := range 2 {
		if err := e.srv.fireSchedules(ctx, now.AddDate(0, 0, 5).Add(time.Duration(minute)*time.Minute)); err == nil {
			t.Fatalf("failed start %d was not reported, so not retried", minute+1)
		}
	}
	if s := d.records[d.find("emil")].Schedule; s.LastFired != "2026-11-18" {
		t.Fatalf("failed start fired the day: %q", s.LastFired)
	}
}

func TestSkillModel(t *testing.T) {
	dir := t.TempDir()
	for body, want := range map[string]string{
		"---\nname: a\nmodel: opus\n---\n":    "opus",
		"---\nname: a\nmodel: inherit\n---\n": "",
		"---\nname: a\n---\nmodel: haiku\n":   "",
		"no header\nmodel: haiku\n":           "",
	} {
		p := filepath.Join(dir, "SKILL.md")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := skillModel(p); got != want {
			t.Fatalf("skillModel(%q) = %q, want %q", body, got, want)
		}
	}
	if got := skillModel(filepath.Join(dir, "missing")); got != "" {
		t.Fatalf("missing skill model = %q", got)
	}
}

func TestLaunchFailed(t *testing.T) {
	at := time.Date(2026, 11, 14, 6, 0, 0, 0, time.UTC)
	started := TaskEvent{At: at, Text: workerStarted + "b.md"}
	failed := TaskEvent{At: at.Add(time.Minute), Text: workerFailed + "no claude"}
	other := TaskEvent{At: at.Add(2 * time.Minute), Text: "progress"}
	for _, c := range []struct {
		events []TaskEvent
		want   bool
	}{
		{nil, false},
		{[]TaskEvent{started, other}, false},
		{[]TaskEvent{started, failed, other}, true},
		{[]TaskEvent{failed, {At: at.Add(3 * time.Minute), Text: workerStarted + "b.md"}}, false},
	} {
		if got := launchFailed(Task{Events: c.events}); got != c.want {
			t.Errorf("launchFailed(%v) = %v, want %v", c.events, got, c.want)
		}
	}
}

func TestWeeklyDeskSchedule(t *testing.T) {
	e := deskFixture(t)
	d := e.srv.desks
	ist, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 11, 27, 16, 45, 0, 0, ist) // a Friday
	if _, err := d.addLoopDesk("weekly", "admin", "Weekly", "", created, false); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ every, weekday string }{{"", "monday"}, {"", "Mon"}, {"", "x"}, {"1h", "mon"}} {
		if _, err := d.setSchedule("weekly", "10:00", ist.String(), c.every, c.weekday, false, false); err == nil {
			t.Errorf("every %q weekday %q accepted", c.every, c.weekday)
		}
	}
	if _, err := d.setSchedule("weekly", "10:00", ist.String(), "", "mon", false, false); err != nil {
		t.Fatal(err)
	}
	monday := time.Date(2026, 11, 30, 10, 0, 0, 0, ist)
	if next := nextRun(d.records[0].Schedule, created); !next.Equal(monday) {
		t.Fatalf("first run = %s, want %s", next, monday)
	}
	for _, now := range []time.Time{created, monday.Add(-time.Minute), monday, monday.Add(time.Hour)} {
		if err := e.srv.fireSchedules(context.Background(), now); err != nil {
			t.Fatal(err)
		}
		want := 1
		if now.Before(monday) {
			want = 0
		}
		if got := len(e.cfg.store.inbox(context.Background(), "weekly")); got != want {
			t.Fatalf("at %s inbox has %d messages, want %d", now, got, want)
		}
	}
	if next := nextRun(d.records[0].Schedule, monday.Add(time.Hour)); !next.Equal(monday.AddDate(0, 0, 7)) {
		t.Fatalf("next run = %s", next)
	}
}

func TestWorkerLoopAddStartsNoDesk(t *testing.T) {
	d := loopDeskFixture(t).srv.desks
	now := time.Now()
	if _, err := d.addLoopDesk("finder", "admin", "Finder", "", now, true); err != nil {
		t.Fatal(err)
	}
	if !d.idle("finder", now) || d.live["finder"] != nil {
		t.Fatal("a worker-only loop got a desk session or a deliverer")
	}
	if _, err := d.setSchedule("finder", "06:00", "UTC", "", "", false, false); err == nil {
		t.Fatal("a worker-only loop took a wake schedule")
	}
	if _, err := d.setSchedule("finder", "06:00", "UTC", "", "", false, true); err != nil {
		t.Fatal(err)
	}
}
