package frontdesk

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFYIReportsReachTheAskersChat(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	s := newServer(config{login: primaryAdminLogin, store: st})
	st.update(ctx, "rows", newTask("Rows"), nil, "")
	st.update(ctx, "other", newTask("Other"), nil, "")
	if err := st.setAsker(ctx, "rows", "lena"); err != nil {
		t.Fatal(err)
	}
	n := 0
	add := func(task, kind, typ string) string {
		n++
		id := fmt.Sprintf("img%d", n)
		if err := st.recordImage(ctx, task, id, "Page", "", kind, typ, time.Now()); err != nil {
			t.Fatal(err)
		}
		return id
	}
	page, shot := add("rows", "fyi", "text/html"), add("rows", "fyi", "image/webp")
	card, foreign := add("rows", "approval", "text/html"), add("other", "fyi", "text/html")
	body := `{"report":true,"title":"How · it works","body":"The result.\n\n**Evidence**.","severity":"done","tag":"9.1","task":"rows","files":["` + page + `","` + card + `","` + foreign + `","` + shot + `","nope"]}`
	for range 2 {
		if w := adminNotify(s, body); w.Code != 200 {
			t.Fatalf("got %d %s", w.Code, w.Body)
		}
	}
	want := "report posted · rows · How - it works · " + page + "/html " + shot + "/image\nThe result.\n\n**Evidence**."
	if got := deskTexts(st, "lena"); len(got) != 1 || got[0] != want {
		t.Fatalf("lena's desk: %q, want %q", got, want)
	}
	adminNotify(s, `{"report":true,"title":"No files","body":"This still reaches the thread.","severity":"info","tag":"9.2","task":"rows"}`)
	if got := deskTexts(st, "lena"); !slices.Equal(got, []string{want, "report posted · rows · No files · \nThis still reaches the thread."}) {
		t.Fatalf("lena's desk: %q", got)
	}
	if got := deskTexts(st, primaryAdminLogin); len(got) != 0 {
		t.Fatalf("Admin's desk: %q", got)
	}
	items := buildChat(nil, st.inbox(ctx, "lena"), nil, "lena", false, false)
	if len(items) != 2 {
		t.Fatalf("the thread has %d items, want the two reports: %+v", len(items), items)
	}
	for _, it := range items {
		if it.Task != "rows" || isUpdate(it) || !strings.HasPrefix(it.Text, "report posted") {
			t.Fatalf("not a message in the task thread: %+v", it)
		}
	}
}

func TestFYIReportKeepsALongTaskID(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	s := newServer(config{login: primaryAdminLogin, store: st})
	// 32 token characters, which the credential redaction matches
	const task = "example-export-button-2000010100"
	st.update(ctx, task, newTask("Export button"), nil, "")
	if err := st.setAsker(ctx, task, "lena"); err != nil {
		t.Fatal(err)
	}
	if w := adminNotify(s, `{"report":true,"title":"Result","body":"Done.","severity":"done","tag":"9.1","task":"`+task+`"}`); w.Code != 200 {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if got, want := deskTexts(st, "lena"), "report posted · "+task+" · Result · \nDone."; len(got) != 1 || got[0] != want {
		t.Fatalf("lena's desk: %q, want %q", got, want)
	}
}

func TestFYIPushesOnlyCriticalReportsToAdmin(t *testing.T) {
	dir := t.TempDir()
	pusher, err := newPusher(filepath.Join(dir, "vapid.json"), filepath.Join(dir, "subscriptions.json"))
	if err != nil {
		t.Fatal(err)
	}
	public, auth := fakeDevice(t)
	if err := pusher.subscribe(pushSub{Login: primaryAdminLogin, Endpoint: "https://fcm.googleapis.com/device", P256dh: public, Auth: auth}); err != nil {
		t.Fatal(err)
	}
	pushes := make(chan string, 4)
	pusher.client = &http.Client{Transport: reportPushTransport(pushes)}
	s := newServer(config{login: primaryAdminLogin, store: testStore(t), push: pusher})
	// only a critical report reaches Admin's devices (primaryAdminHears); a result, a production report and plain information do not
	for _, kind := range []string{"info", "live", "done", "critical"} {
		if w := adminNotify(s, `{"report":true,"title":"Result","severity":"`+kind+`","tag":"`+kind+`","task":"rows"}`); w.Code != 200 {
			t.Fatalf("%s: %d %s", kind, w.Code, w.Body)
		}
		if kind != "critical" {
			continue
		}
		select {
		case path := <-pushes:
			if path != "/device" {
				t.Fatalf("%s: push to %s", kind, path)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %s push", kind)
		}
	}
	select {
	case path := <-pushes:
		t.Fatalf("an extra push to %s: info, live or done pushed", path)
	case <-time.After(200 * time.Millisecond):
	}
	if got, err := s.notes.recent(context.Background(), primaryAdminLogin); err != nil || len(got) != 0 {
		t.Fatalf("bell: %+v, %v", got, err)
	}
}

type reportPushTransport chan string

func (p reportPushTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	p <- r.URL.Path
	return &http.Response{StatusCode: http.StatusCreated, Body: http.NoBody}, nil
}
