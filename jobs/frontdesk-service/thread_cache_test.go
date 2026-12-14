package frontdesk

import (
	"net/url"
	"strings"
	"testing"
)

// The page's reads of a desk's threads share one build of its chat while the chat is unchanged, and a reply sent after
// that build shows in the next read.
func TestThreadReadsShareABuildUntilTheChatChanges(t *testing.T) {
	e, _ := deskCards(t)
	read := func(task string) string {
		w := e.call("GET", "/conversation?"+url.Values{"as": {lena}, "task": {task}, "page_size": {"1000"}}.Encode(), "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		return w.Body.String()
	}
	send := func(text string) {
		if w := e.call("POST", "/messages?task=lena-task", `{"sender":"`+lena+`","text":"`+text+`"}`); w.Code != 202 {
			t.Fatal(w.Code, w.Body)
		}
	}
	send("first <reply> & more")
	first := read("lena-task")
	if !strings.Contains(first, `"text":"first <reply> & more"`) {
		t.Fatalf("the thread, as respond writes it: %s", first)
	}
	built := e.srv.threads.desks["lena.w"].at
	if built.IsZero() {
		t.Fatal("the build was not kept")
	}
	if again := read("lena-task"); again != first || e.srv.threads.desks["lena.w"].at != built {
		t.Error("a second read rebuilt the chat")
	}
	if other := read("moe-task"); !strings.Contains(other, `"items":[]`) || e.srv.threads.desks["lena.w"].at != built {
		t.Errorf("another task's read: %s", other)
	}
	send("second")
	if next := read("lena-task"); !strings.Contains(next, `"text":"second"`) || !strings.Contains(next, `"text":"first <reply> & more"`) {
		t.Errorf("the reply sent after the build: %s", next)
	}
	// a desk nobody reads for pageMaxAge is let go when another desk is read
	e.srv.threads.desks["lena.w"].read = built.Add(-pageMaxAge)
	if w := e.call("GET", "/conversation?"+url.Values{"as": {moe}, "task": {"moe-task"}, "page_size": {"1000"}}.Encode(), ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if _, kept := e.srv.threads.desks["lena.w"]; kept {
		t.Error("an idle desk's build was kept")
	}
	// any other page size reads as before
	w := e.call("GET", "/conversation?"+url.Values{"as": {lena}, "task": {"lena-task"}, "page_size": {"1"}}.Encode(), "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"text":"second"`) || strings.Contains(w.Body.String(), "first <reply>") {
		t.Errorf("a one-item page: %d %s", w.Code, w.Body)
	}
}
