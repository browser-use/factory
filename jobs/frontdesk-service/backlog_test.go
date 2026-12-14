package frontdesk

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Add to backlog files a todo issue without approving the card.
func TestBacklogOnEveryCard(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(`{"ts":"1.1","feature":"rows","task":"rows","note":"Approve the rows","at":1793840000}
{"ts":"2.2","feature":"plan","task":"plan","needs":true,"title":"Pick a plan","note":"Recommended: A, because it is fast\npick one","at":1793850000,"choices":[["A","fast"],["B","slow"]],"recommend":"A"}
{"ts":"3.3","feature":"zoom","task":"zoom","needs":true,"todo":true,"note":"pick a zoom","at":1793860000,"choices":[["A","90"],["B","100"]]}
`), 0o600)
	factory := filepath.Join(t.TempDir(), "factory")
	titles := filepath.Join(t.TempDir(), "titles")
	os.WriteFile(factory, []byte("#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in --title) echo \"$2\" >> "+titles+";; --status) status=$2;; esac; shift; done\n[ \"$status\" = todo ] || exit 1\necho '{\"id\":\"m:7\"}'\n"), 0o700)
	st := testStore(t)
	if err := st.update(t.Context(), "rows", func(task *Task) { task.Title, task.Owner = "Rows", dashboardSession }, nil, ""); err != nil {
		t.Fatal(err)
	}
	syncCardFiles(t, st, dir)
	ans := &answers{dir: dir, st: st, factory: factory}
	for _, ts := range []string{"1.1", "2.2", "3.3"} {
		if said, err := ans.answer(context.Background(), "backlog", ts, "", "", primaryAdminLogin); err != nil || said != "Filed as m:7; its worker starts in priority order" {
			t.Fatalf("%s: %q %v", ts, said, err)
		}
	}
	inbox := jsonLines[inboxAnswer](filepath.Join(dir, "inbox.jsonl"))
	needs := jsonLines[inboxAnswer](filepath.Join(dir, "needs.jsonl"))
	if len(inbox) != 1 || inbox[0].ThreadTS != "1.1" || inbox[0].Kind != "backlogged" || inbox[0].Issue != "m:7" ||
		len(needs) != 2 || needs[0].Kind != "backlogged" || needs[1].Kind != "backlogged" {
		t.Fatalf("inbox %+v needs %+v", inbox, needs)
	}
	if got, _ := os.ReadFile(titles); string(got) != "Approve the rows\nPick a plan\npick a zoom\n" {
		t.Fatalf("issue titles %q", got)
	}
	var senders int
	if err := st.db.QueryRow("SELECT COUNT(*) FROM cards WHERE answer = 'backlogged' AND sender = ?", primaryAdminLogin).Scan(&senders); err != nil || senders != 3 {
		t.Fatalf("%d backlogged cards keep the sender: %v", senders, err)
	}
	if len(ledgerOf(t, st)) != 0 {
		t.Fatal("a backlog press was recorded as an approval")
	}
	if got := len(openApprovals(context.Background(), st)); got != 0 {
		t.Fatalf("%d cards still open", got)
	}
	if _, err := ans.answer(context.Background(), "backlog", "1.1", "", "", primaryAdminLogin); err == nil {
		t.Fatal("a second backlog press was accepted")
	}
}

// Close (cancelled) works on every card, goes to the owner, keeps the sender and is never an approval.
func TestCloseEveryCard(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(`{"ts":"1.1","feature":"rows","task":"rows","note":"Approve the rows","at":1793840000}
{"ts":"2.2","feature":"plan","task":"plan","needs":true,"title":"Pick a plan","note":"pick one","at":1793850000,"choices":[["A","fast"],["B","slow"]],"recommend":"A"}
{"ts":"3.3","feature":"zoom","task":"zoom","needs":true,"todo":true,"note":"check the zoom","at":1793860000}
`), 0o600)
	st := testStore(t)
	if err := st.update(t.Context(), "rows", func(task *Task) { task.Title, task.Owner = "Rows", dashboardSession }, nil, ""); err != nil {
		t.Fatal(err)
	}
	syncCardFiles(t, st, dir)
	ans := &answers{dir: dir, st: st}
	for _, ts := range []string{"1.1", "2.2", "3.3"} {
		if said, err := ans.answer(context.Background(), "cancelled", ts, "", "", primaryAdminLogin); err != nil || said != "Closed" {
			t.Fatalf("%s: %q %v", ts, said, err)
		}
	}
	inbox := jsonLines[inboxAnswer](filepath.Join(dir, "inbox.jsonl"))
	needs := jsonLines[inboxAnswer](filepath.Join(dir, "needs.jsonl"))
	if len(inbox) != 1 || inbox[0].Kind != "cancelled" || len(needs) != 2 || needs[0].Kind != "cancelled" {
		t.Fatalf("inbox %+v needs %+v", inbox, needs)
	}
	var senders int
	if err := st.db.QueryRow("SELECT COUNT(*) FROM cards WHERE answer = 'cancelled' AND sender = ?", primaryAdminLogin).Scan(&senders); err != nil || senders != 3 {
		t.Fatalf("%d closed cards keep the sender: %v", senders, err)
	}
	if len(ledgerOf(t, st)) != 0 {
		t.Fatal("a close was recorded as an approval")
	}
}
