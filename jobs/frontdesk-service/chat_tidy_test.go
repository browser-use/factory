package frontdesk

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

// tidy hides or rewrites only the desk's own finished replies in the thread it names, keeps the earlier words, and undoes
// the newest change of a reply.
func TestTidyCommand(t *testing.T) {
	e, st := deskCards(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 16, 3, 0, 0, 0, ist)
	chat := func() []Item { // newest first, as the service builds a desk's chat
		return []Item{
			{ID: "r4", Role: "front-desk", Sender: frontDesk, Task: "lena-task", Text: "Merged.", At: at.Add(4 * time.Minute)},
			{ID: "run", Role: "front-desk", Sender: frontDesk, Task: "lena-task", Running: true, At: at.Add(4 * time.Minute)},
			{ID: "files", Role: "user", Sender: deskLinesSender, Task: "lena-task", Text: "files posted · lena-task · shot.webp", At: at.Add(3 * time.Minute)},
			{ID: "r2", Role: "front-desk", Sender: frontDesk, Task: "lena-task", Text: "Building.", At: at.Add(2 * time.Minute)},
			{ID: "media", Role: "front-desk", Sender: frontDesk, Task: "lena-task", Text: "Here it is.", Media: []Media{{}}, At: at.Add(2 * time.Minute)},
			{ID: "u1", Role: "user", Sender: "lena.w", Task: "lena-task", Text: "please fix", At: at.Add(time.Minute)},
			{ID: "r0", Role: "front-desk", Sender: frontDesk, Task: "lena-task", Text: "Started.", At: at},
			{ID: "other", Role: "front-desk", Sender: frontDesk, Task: "", Text: "hello", At: at},
			{ID: "dup", Role: "front-desk", Sender: frontDesk, Task: "lena-task", Text: "one", At: at},
			{ID: "dup", Role: "front-desk", Sender: frontDesk, Task: "lena-task", Text: "two", At: at},
		}
	}
	// the command reads the desk's chat as the page shows it, tidying applied (deskChat)
	read := func(string) ([]Item, error) {
		items := chat()
		e.srv.applyTidy(ctx, &desk{id: "lena.w"}, items)
		return items, nil
	}
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := runTidyCommand(ctx, st, args, &out, read, at.Add(10*time.Minute))
		return out.String(), err
	}
	view := func() []Item {
		items := chat()
		e.srv.applyTidy(ctx, &desk{id: "lena.w"}, items)
		return items
	}
	byID := func(items []Item, id string) Item {
		for _, it := range items {
			if it.ID == id {
				return it
			}
		}
		t.Fatalf("no %s", id)
		return Item{}
	}

	// refused, and nothing changes: the person's message, a worker's files, a reply being written, a hide of a reply
	// with files, a reply in another thread or not on the desk, and bad usage
	mark := st.tidyMark(ctx, "lena.w")
	for _, args := range [][]string{
		{"-desk", "lena.w", "-task", "lena-task", "-hide", "u1"},
		{"-desk", "lena.w", "-task", "lena-task", "-hide", "files"},
		{"-desk", "lena.w", "-task", "lena-task", "-replace", "files", "-text", "nothing"},
		{"-desk", "lena.w", "-task", "lena-task", "-replace", "u1", "-text", "I meant"},
		{"-desk", "lena.w", "-task", "lena-task", "-hide", "run"},
		{"-desk", "lena.w", "-task", "lena-task", "-hide", "media"},
		{"-desk", "lena.w", "-task", "lena-task", "-hide", "r2", "u1"}, // all or nothing
		{"-desk", "lena.w", "-task", "lena-task", "-hide", "other"},
		{"-desk", "lena.w", "-task", "lena-task", "-hide", "nope"},
		{"-desk", "lena.w", "-task", "lena-task", "-hide"},
		{"-desk", "lena.w", "-task", "lena-task", "-replace", "r4"},
		{"-desk", "lena.w", "-task", "lena-task", "-replace", "r4", "-text", " "},
		{"-desk", "lena.w", "-task", "lena-task", "-replace", "r4", "-text", strings.Repeat("x", maxTidyText+1)},
		{"-desk", "lena.w", "-hide", "r2"},
		{"-desk", "lena.w", "-task", "lena-task", "-undo", "r2"},
		{"-task", "lena-task", "-hide", "r2"},
		{"-desk", "lena.w", "-task", "lena-task", "-hide", "-list", "r2"},
		{"-desk", "lena.w", "-task", "lena-task", "-hide", "bad id"},
		{"-desk", "lena.w", "-task", "lena-task", "-hide", "dup"}, // two items of the thread share the id
	} {
		if _, err := run(args...); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
	if st.tidyMark(ctx, "lena.w") != mark {
		t.Fatal("a refused tidy changed something")
	}

	// the desk hides its progress and keeps one living status, replaced twice; files with a reply can still be reworded
	if out, err := run("-desk", "lena.w", "-task", "lena-task", "-hide", "r0", "r2"); err != nil ||
		out != "r0: hidden under Earlier; undo: frontdesk-service tidy -desk lena.w -undo r0\nr2: hidden under Earlier; undo: frontdesk-service tidy -desk lena.w -undo r2\n" {
		t.Fatalf("hide: %q, %v", out, err)
	}
	for _, words := range []string{"Building, PR open.", "Done: live."} {
		if _, err := run("-desk", "lena.w", "-task", "lena-task", "-replace", "r4", "-text", words); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := run("-desk", "lena.w", "-task", "lena-task", "-replace", "media", "-text", "Shot attached."); err != nil {
		t.Fatal(err)
	}
	if st.tidyMark(ctx, "lena.w") == mark {
		t.Error("an open chat would not see the tidy: the mark did not change")
	}
	items := view()
	r4 := byID(items, "r4")
	if r4.Text != "Done: live." || strings.Join(r4.Earlier, "|") != "Merged.|Building, PR open." || r4.Hidden || r4.EditedAt.IsZero() {
		t.Errorf("living status: %+v", r4)
	}
	if !byID(items, "r0").Hidden || !byID(items, "r2").Hidden || byID(items, "u1").Hidden || byID(items, "files").Hidden {
		t.Errorf("hidden: %+v", items)
	}
	if m := byID(items, "media"); m.Text != "Shot attached." || len(m.Media) != 1 {
		t.Errorf("media reply: %+v", m)
	}
	if byID(items, "other").Hidden || byID(items, "other").Text != "hello" {
		t.Error("another item changed")
	}
	// a hidden reply still counts as a reply (the page's read mark is a count), and a reply with the same id in another
	// thread, or one filed away from the thread it was tidied in, is untouched
	if head := mainChat(items); len(head) != 2 || head[0].Thread == nil || head[0].Thread.Replies != 7 { // r4, run, files, r2, media, u1, r0 after the oldest, dup
		t.Errorf("thread summary: %+v", head[0].Thread)
	}
	moved := chat()
	moved[0].Task, moved[6].Task = "", "moe-task"
	e.srv.applyTidy(ctx, &desk{id: "lena.w"}, moved)
	if moved[0].Text != "Merged." || moved[6].Hidden {
		t.Errorf("tidied outside its thread: %+v, %+v", moved[0], moved[6])
	}
	// an alias names its task's thread
	if _, err := st.writer.Exec("INSERT INTO aliases (alias, task_id) VALUES ('lena-alias', 'lena-task')"); err != nil {
		t.Fatal(err)
	}
	if out, err := run("-desk", "lena.w", "-task", "lena-alias", "-list"); err != nil || !strings.Contains(out, `"id":"r4"`) {
		t.Errorf("alias list: %q, %v", out, err)
	}
	if _, err := run("-desk", "lena.w", "-task", "no-such-task", "-list"); err == nil {
		t.Error("an unknown task: no error")
	}
	// another desk sees nothing of it, and a row naming the person's message changes nothing
	if err := st.tidyItem(ctx, "lena.w", "lena-task", "u1", nil, at); err != nil {
		t.Fatal(err)
	}
	other := chat()
	e.srv.applyTidy(ctx, &desk{id: "moe"}, other)
	if byID(view(), "u1").Hidden || byID(other, "r0").Hidden {
		t.Error("tidied what the desk doesn't own")
	}
	if _, err := run("-desk", "lena.w", "-undo", "u1"); err != nil {
		t.Fatal(err)
	}

	// -list prints the thread and what may be tidied
	out, err := run("-desk", "lena.w", "-task", "lena-task", "-list")
	if err != nil || !strings.Contains(out, `"id":"r4","at":"2026-11-16T03:04:00+05:30","sender":"Front desk","tidy":"yes","edited":true,"text":"Done: live."`) ||
		!strings.Contains(out, `"id":"u1"`) || !strings.Contains(out, `"tidy":"not the desk's own reply"`) || strings.Contains(out, `"id":"other"`) {
		t.Errorf("list: %q %v", out, err)
	}

	// undo takes back the newest change of each reply
	if out, err := run("-desk", "lena.w", "-undo", "r4", "r2"); err != nil || out != "r4: replacement undone\nr2: shown again\n" {
		t.Fatalf("undo: %q, %v", out, err)
	}
	items = view()
	if r4 := byID(items, "r4"); r4.Text != "Building, PR open." || len(r4.Earlier) != 1 || byID(items, "r2").Hidden || !byID(items, "r0").Hidden {
		t.Errorf("after undo: %+v", items)
	}
	if _, err := run("-desk", "lena.w", "-undo", "r4", "r4", "r2"); err == nil {
		t.Error("undo with nothing left: no error")
	}
	// the open chat's mark follows the state, not only the row count: hide, undo, hide another
	before := st.tidyMark(ctx, "lena.w")
	if _, err := run("-desk", "lena.w", "-task", "lena-task", "-hide", "r2"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("-desk", "lena.w", "-undo", "r2"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("-desk", "lena.w", "-task", "lena-task", "-hide", "r4"); err != nil {
		t.Fatal(err)
	}
	if st.tidyMark(ctx, "lena.w") == before {
		t.Error("the mark did not change")
	}
}

func TestTidyReplyTags(t *testing.T) {
	st := testStore(t)
	s := newServer(config{store: st})
	ctx := t.Context()
	at := time.Now()
	item := sayItem("reply", at, "[task: example]\n[quiet] Checking.")
	if err := st.tidyItem(ctx, "example-desk", "example", item.ID, nil, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	items := []Item{item}
	s.applyTidy(ctx, &desk{id: "example-desk"}, items)
	if !items[0].Quiet || !items[0].Hidden {
		t.Fatalf("quiet reply after hiding: %+v", items[0])
	}
	words := "[notify] Done."
	if err := st.tidyItem(ctx, "example-desk", "example", item.ID, &words, at.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	items[0] = item
	s.applyTidy(ctx, &desk{id: "example-desk"}, items)
	if it := items[0]; it.Quiet || it.Hidden || it.Text != "Done." || len(it.Earlier) != 1 || it.Earlier[0] != "Checking." || it.EditedAt.IsZero() {
		t.Fatalf("unhidden edited reply with clean history: %+v", it)
	}
}
