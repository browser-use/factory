package frontdesk

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestPutRequiresVideoAbout(t *testing.T) {
	const want = "a video needs --about: one or two plain sentences saying what it shows"
	for _, args := range [][]string{
		{"--task", "t1", "demo.mp4"},
		{"--task", "t1", "--about", " \n ", "notes.md", "demo.WEBM"},
	} {
		if err := (&asker{}).put(t.Context(), args); err == nil || err.Error() != want {
			t.Errorf("put %q: %v", args, err)
		}
	}
}

func TestPutVideoAbout(t *testing.T) {
	_, cfg := fixture(t)
	client, out, _ := askWithServer(t, newServer(cfg))
	clip := filepath.Join(t.TempDir(), "demo.mp4")
	putTestFile(t, clip, []byte("video bytes"))
	want := "Opens the task. Shows its files."
	if err := client.put(t.Context(), []string{"--task", "t1", "--about", "  Opens the task.\r\nShows its files.  ", clip}); err != nil {
		t.Fatal(err)
	}
	id, ok := strings.CutPrefix(strings.TrimSpace(out.String()), artifactLinkBase)
	if !ok || !taskImageID.MatchString(id) {
		t.Fatalf("bad link: %q", out)
	}
	var about string
	if err := cfg.store.db.QueryRowContext(t.Context(), "SELECT about FROM task_images WHERE id = ?", id).Scan(&about); err != nil || about != want {
		t.Fatalf("stored about = %q (%v)", about, err)
	}
}

func TestVideoAboutUploadAndReads(t *testing.T) {
	handler, cfg := fixture(t)
	st := cfg.store
	st.blobs = cfg.blobs
	if err := st.update(t.Context(), "t1", newTask("Plan"), nil, ""); err != nil {
		t.Fatal(err)
	}
	admin := adminHandler(adminTestKey, st, nil, nil, nil, nil)
	upload := func(typ, about string) string {
		t.Helper()
		query := url.Values{"label": {"Demo"}, "kind": {"fyi"}, "about": {about}}
		req := httptest.NewRequest("POST", "/tasks/t1/images?"+query.Encode(), strings.NewReader("file bytes"))
		req.Header.Set("Authorization", "Bearer "+adminTestKey)
		req.Header.Set("Content-Type", typ)
		res := httptest.NewRecorder()
		admin.ServeHTTP(res, req)
		var saved struct{ ID string }
		if err := json.Unmarshal(res.Body.Bytes(), &saved); res.Code != 200 || err != nil || saved.ID == "" {
			t.Fatalf("upload: %d %s (%v)", res.Code, res.Body, err)
		}
		return saved.ID
	}
	const want = "Opens the task. Shows its files."
	id := upload("video/mp4", "  Opens the task.\r\nShows its files.  ")
	task, err := st.task(t.Context(), "t1")
	if err != nil || len(task.Images) != 1 || task.Images[0].About != want {
		t.Errorf("missing task file description: %+v (%v)", task.Images, err)
	}
	response := do(handler, "GET", "/artifacts/"+id+"?as=admin", bearer, "")
	var detail struct {
		Item struct {
			About    string
			Versions []struct{ Files []struct{ About string } }
		}
	}
	if err := json.Unmarshal(response.Body.Bytes(), &detail); response.Code != 200 || err != nil {
		t.Fatalf("artifact: %d %s (%v)", response.Code, response.Body, err)
	}
	if detail.Item.About != want || len(detail.Item.Versions) != 1 || len(detail.Item.Versions[0].Files) != 1 || detail.Item.Versions[0].Files[0].About != want {
		t.Errorf("missing artifact description: %s", response.Body)
	}
	reply := []Item{{Role: "front-desk", Linked: replyFiles("[Demo](" + artifactLinkBase + id + ")")}}
	newServer(cfg).attachLinked(t.Context(), reply)
	linked, err := json.Marshal(reply[0].Linked)
	if err != nil || !strings.Contains(string(linked), `"about":"`+want+`"`) {
		t.Errorf("missing linked description: %s (%v)", linked, err)
	}
	long := strings.Repeat("x", aboutMax-1)
	text := upload("text/plain", long+"é")
	var about string
	if err := st.db.QueryRowContext(t.Context(), "SELECT about FROM task_images WHERE id = ?", text).Scan(&about); err != nil || about != long {
		t.Errorf("long about = %q (%v)", about, err)
	}
}

// TestPutTaskFiles checks that put prints links to the files it saves through the admin socket.
func TestPutTaskFiles(t *testing.T) {
	env := deskFixture(t)
	client, out, _ := askWithServer(t, env.srv)
	dir := t.TempDir()
	note, page := filepath.Join(dir, "notes.MD"), filepath.Join(dir, "demo.html")
	putTestFile(t, note, []byte("# Notes"))
	putTestFile(t, page, []byte("<h1>Demo</h1>"))
	if err := client.put(t.Context(), []string{"--task", "t1", note, page}); err != nil {
		t.Fatal(err)
	}
	if err := client.put(t.Context(), []string{"--task", "t1", "--label", "Demo page", page}); err != nil {
		t.Fatal(err)
	}
	links := strings.Fields(out.String())
	if len(links) != 3 {
		t.Fatalf("links: %q", links)
	}
	for i, want := range []struct{ label, typ, data string }{
		{"notes.MD", "text/markdown", "# Notes"}, {"demo.html", "text/html", "<h1>Demo</h1>"}, {"Demo page", "text/html", "<h1>Demo</h1>"},
	} {
		id, ok := strings.CutPrefix(links[i], artifactLinkBase)
		if !ok || !taskImageID.MatchString(id) {
			t.Fatalf("bad link: %q", links[i])
		}
		var task, label, typ, kind string
		if err := env.cfg.store.db.QueryRow("SELECT task_id, label, type, kind FROM task_images WHERE id = ?", id).Scan(&task, &label, &typ, &kind); err != nil {
			t.Fatal(err)
		}
		if task != "t1" || label != want.label || typ != want.typ || kind != "fyi" {
			t.Errorf("metadata for %s: %q %q %q %q", id, task, label, typ, kind)
		}
		if data, err := env.cfg.store.blobs.get(imageKey(id)); err != nil || string(data) != want.data {
			t.Errorf("blob for %s: %q (%v)", id, data, err)
		}
	}
	out.Reset()
	for _, args := range [][]string{{note}, {"--task", "unknown", note}} {
		if err := client.put(t.Context(), args); err == nil || out.Len() != 0 {
			t.Errorf("%q: output %q, error %v", args, out, err)
		}
	}
}
