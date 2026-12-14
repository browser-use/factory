package frontdesk

import (
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The Front desk page answers a card from two places: the card itself (Inbox, panel, phone) and the card drawn inside its
// task's thread. Both send the page's one answer call, which reaches this service as the body below with the sender the
// dashboard verified. A production, money or AWS card pressed in the thread must leave the same ledger line as one pressed
// on the card: same sender, quote, scope, owner and share, only the card's own id, time and grant differ. The scope stays a
// feature scope naming no production, so a thread press never stands in for a production approval.
func TestThreadAnswerLedgersLikeTheCard(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700)
		os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600)
	}
	// each kind twice in one task: the card page answers the first, the thread the second
	write("posts.jsonl", `{"ts":"1.1","feature":"prod-release","task":"prod-release","needs":true,"critical":true,"title":"Release to production","note":"Ship sha abc to production","at":1793840000}
{"ts":"1.2","feature":"prod-release","task":"prod-release","needs":true,"critical":true,"title":"Release to production","note":"Ship sha abc to production","at":1793840001}
{"ts":"2.1","feature":"refund","task":"refund","needs":true,"title":"Refund $120","note":"Pick the refund","at":1793850000,"choices":[["1","Full"],["2","Half"]],"recommend":"1"}
{"ts":"2.2","feature":"refund","task":"refund","needs":true,"title":"Refund $120","note":"Pick the refund","at":1793850001,"choices":[["1","Full"],["2","Half"]],"recommend":"1"}
{"ts":"3.1","feature":"aws-plan","task":"aws-plan","needs":true,"title":"Apply the AWS plan","note":"Apply the reviewed plan","at":1793860000}
{"ts":"3.2","feature":"aws-plan","task":"aws-plan","needs":true,"title":"Apply the AWS plan","note":"Apply the reviewed plan","at":1793860001}
`)
	write("allowed", "203.0.113.7\n")
	write("state/desks.json", `[{"id":"dana","name":"Dana","email":"dana@staff.example.com","port":0}]`)
	st := testStore(t)
	syncCardFiles(t, st, dir)
	h := newDeskHandler(t, config{key: "k", login: "admin", allowedIPs: filepath.Join(dir, "allowed"), store: st, approvalsDir: dir,
		answers: &answers{dir: dir, st: st}, desksDir: filepath.Join(dir, "state")})
	call := func(path, body string) {
		t.Helper()
		if code := approvalsCall(h, "POST", path, body).Code; code != 200 {
			t.Fatalf("%s %s: %d", path, body, code)
		}
	}
	// the AWS card is shared with a teammate, both copies by the same admin
	for _, ts := range []string{"3.1", "3.2"} {
		call("/approvals/"+ts+"/share", `{"sender":"admin","teammates":["dana@staff.example.com"]}`)
	}
	// the body the dashboard forwards for a press, whichever of the two places it came from (dashboard answerApproval)
	presses := []struct{ card, thread, body string }{
		{"1.1", "1.2", `{"sender":"admin","kind":"approve","text":"","choice":""}`},
		{"2.1", "2.2", `{"sender":"` + secondaryAdminFixture + `","kind":"choose","text":"","choice":"2"}`},
		{"3.1", "3.2", `{"sender":"dana@staff.example.com","kind":"approve","text":"","choice":""}`},
	}
	for _, p := range presses {
		call("/approvals/"+p.card+"/answer", p.body)
		call("/approvals/"+p.thread+"/answer", p.body)
	}
	byCard := map[string]map[string]any{}
	for _, l := range ledgerOf(t, st) {
		byCard[l["slack_ts"].(string)] = l
	}
	if len(byCard) != 6 {
		t.Fatalf("ledger: %v", byCard)
	}
	same := func(l map[string]any) map[string]any {
		l = maps.Clone(l)
		for _, k := range []string{"id", "at", "slack_ts", "grant"} {
			delete(l, k)
		}
		if s, ok := l["scope"].(map[string]any); ok {
			s = maps.Clone(s)
			delete(s, "card") // a shared answer names its own card
			l["scope"] = s
		}
		return l
	}
	// what each line must say, whichever place the press came from: exactly these fields, nothing more
	want := []map[string]any{
		{"via": "front-desk", "quote": "Approve", "sender": "admin", "to": "Factory main",
			"scope": map[string]any{"kind": "feature", "feature": "prod-release"}},
		{"via": "front-desk", "quote": "Build 2", "sender": secondaryAdminFixture, "to": "Factory main",
			"scope": map[string]any{"kind": "feature", "feature": "refund", "choice": "2"}},
		{"via": "front-desk", "quote": "Approve", "sender": "dana@staff.example.com", "to": "Factory main", "shared_by": "admin",
			"scope": map[string]any{"kind": "feature", "feature": "aws-plan"}},
	}
	for i, p := range presses {
		for _, ts := range []string{p.card, p.thread} {
			l := byCard[ts]
			if got := same(l); !reflect.DeepEqual(got, want[i]) {
				t.Errorf("%s: got %v, want %v", ts, got, want[i])
			}
			// a shared answer names its own card and carries the grant that allowed it
			if _, shared := want[i]["shared_by"]; shared && (l["scope"].(map[string]any)["card"] != ts || l["grant"] == nil || l["grant"] == "") {
				t.Errorf("%s: the shared line %v", ts, l)
			}
		}
	}
}
