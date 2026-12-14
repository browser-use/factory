package frontdesk

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type stallFixture struct {
	t      *testing.T
	w      *stallWatch
	st     *store
	now    time.Time
	nudges []string
}

func newStallFixture(t *testing.T) *stallFixture {
	f := &stallFixture{t: t, st: testStore(t), now: time.Date(2026, 11, 5, 12, 0, 0, 0, ist)}
	wd := filepath.Join(t.TempDir(), "watchdog")
	os.WriteFile(wd, []byte(watchdogFixture), 0o644)
	f.w = &stallWatch{
		st: f.st, watchdog: wd, off: func() bool { return false },
		nudge: func(_ context.Context, session, text string) error {
			f.nudges = append(f.nudges, session)
			return nil
		},
	}
	f.st.clock = func() time.Time { return f.now }
	return f
}

func (f *stallFixture) task(id, session, state string) {
	f.st.update(context.Background(), id, func(x *Task) { newTask("Fix " + id)(x); x.Session = session }, nil, "")
	closeIf(f.st, id, state)
}

func worker(name string, pid int) agent {
	return agent{ID: "id-" + name, Name: name, Kind: "background", State: "working", Status: "idle", PID: pid, SessionID: "sess-" + name}
}

func TestFYIWithoutATaskStillPushesIntoItsNamedThread(t *testing.T) {
	asker, server, push, _, _ := askFixture(t)
	// critical, the one kind of report that still reaches Admin's devices (primaryAdminHears)
	if err := asker.ask([]string{"--fyi", "--critical", "--task", "request-abc", "--title", "Codex is stalled", "request-abc", "No reply."}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-push.got:
	case <-time.After(2 * time.Second):
		t.Fatal("no push for a report without a task row")
	}
	ctx := context.Background()
	items := server.threadedItems(ctx, server.desks.layout(primaryAdminLogin, true), nil, false, false)
	if thread := chatView(items, "request-abc"); len(thread) != 1 || !strings.Contains(thread[0].Text, "No reply.") {
		t.Fatalf("thread %+v", thread)
	}
}
