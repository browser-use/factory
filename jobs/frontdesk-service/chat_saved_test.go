package frontdesk

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The first read after a restart serves the saved page while the live view is rebuilt.
func TestTheFirstReadAfterAStartComesFromDisk(t *testing.T) {
	_, cfg := fixture(t)
	cfg.savedPagesDir = filepath.Join(t.TempDir(), "chat-pages")
	writeLines(t, filepath.Join(cfg.projectsDir, "p", "fd.jsonl"), `{"type":"agent-name","agentName":"Front desk"}`,
		pageLine(t, "m1", 1, primaryAdminLogin, "Is the sample card ready?"), ended(t, "r1", 5, "Yes, the proof is ready."))
	const read = "/conversation?as=admin&view=all"
	before := do(newHandler(cfg), "GET", read, bearer, "")
	if before.Code != 200 || !strings.Contains(before.Body.String(), "Yes, the proof is ready.") {
		t.Fatal(before.Code, before.Body)
	}
	files, _ := filepath.Glob(filepath.Join(cfg.savedPagesDir, "*.json"))
	if len(files) != 1 {
		t.Fatalf("pages kept: %v", files)
	}
	saved, _ := os.ReadFile(files[0])
	if string(saved) != before.Body.String() {
		t.Fatalf("kept %s, served %s", saved, before.Body)
	}
	// the copy on disk is marked, so a read it answers can be told from a built one
	kept := strings.Replace(string(saved), "Yes, the proof is ready.", "kept on disk", 1)
	if err := os.WriteFile(files[0], []byte(kept), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHandler(cfg) // a start
	if w := do(h, "GET", read, bearer, ""); w.Code != 200 || w.Body.String() != kept {
		t.Fatalf("first read after a start: %d %s", w.Code, w.Body)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		w := do(h, "GET", read, bearer, "")
		if w.Body.String() == before.Body.String() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("still not the built chat: %s", w.Body)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// older pages, threads and filters are never answered from disk
	if err := os.WriteFile(files[0], []byte(kept), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"view=all&offset=20", "task=build", "filter=waiting", "page_size=20"} {
		if w := do(newHandler(cfg), "GET", "/conversation?as=admin&"+q, bearer, ""); strings.Contains(w.Body.String(), "kept on disk") {
			t.Fatalf("%s answered from disk: %s", q, w.Body)
		}
	}
	// any build of the desk's chat, here an older page's, ends the answers from disk
	if err := os.WriteFile(files[0], []byte(kept), 0o600); err != nil {
		t.Fatal(err)
	}
	h = newHandler(cfg)
	do(h, "GET", "/conversation?as=admin&view=all&offset=20", bearer, "")
	if w := do(h, "GET", read, bearer, ""); w.Body.String() != before.Body.String() {
		t.Fatalf("answered from disk after a build: %s", w.Body)
	}
	// a copy that is not a page is not shown
	for _, bad := range []string{"null", `{"items":[1]}`, `{"items":[{"text":"no id"}]}`} {
		if err := os.WriteFile(files[0], []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if w := do(newHandler(cfg), "GET", read, bearer, ""); w.Body.String() != before.Body.String() {
			t.Fatalf("a copy that is not a page (%s) answered: %s", bad, w.Body)
		}
	}
	// a copy older than a day is not shown
	old := time.Now().Add(-savedPageAge - time.Minute)
	if err := os.WriteFile(files[0], []byte(kept), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(files[0], old, old); err != nil {
		t.Fatal(err)
	}
	if w := do(newHandler(cfg), "GET", read, bearer, ""); w.Body.String() != before.Body.String() {
		t.Fatalf("a day-old copy answered: %s", w.Body)
	}
	// nor one from the future
	future := time.Now().Add(time.Hour)
	if err := os.WriteFile(files[0], []byte(kept), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(files[0], future, future); err != nil {
		t.Fatal(err)
	}
	if w := do(newHandler(cfg), "GET", read, bearer, ""); w.Body.String() != before.Body.String() {
		t.Fatalf("a copy from the future answered: %s", w.Body)
	}
}
