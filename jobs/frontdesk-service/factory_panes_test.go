package frontdesk

import (
	"path/filepath"
	"strings"
	"testing"
)

const twoPanes = `{"panes":{"open":[{"id":"a1","kind":"side","chat":"11111111-2222-4333-8444-55555555555a","title":"Timing","scroll":120},{"id":"b2","kind":"file","files":{"key":"m1","task":"t","title":"Notes","at":"2026-12-09T10:00:00Z","files":[]}}],"focus":"b2"}}`

// Each person's open panes are their own, per desk they can see; another person or desk never reads them.
func TestFactoryPanesOwnership(t *testing.T) {
	s := newServer(config{alertsPath: filepath.Join(t.TempDir(), "tasks.db")})
	s.desks.records = []deskRecord{{ID: "bob", Email: secondaryAdminFixture}, {ID: "bob-emil", Owner: "bob", Email: secondaryAdminFixture}}
	h := s.factoryRoutes(s.routes())
	staff := gateUser{Email: secondaryAdminFixture, Admin: true}
	admin := factoryAdminUser
	check := gateUser{Email: factoryCheck}
	empty := `{"panes":null}`
	for _, test := range []struct {
		name                       string
		user                       gateUser
		method, query, body, reply string
		status                     int
	}{
		{"nothing saved", staff, "GET", "?desk=bob", "", empty, 200},
		{"save", staff, "POST", "?desk=bob", twoPanes, twoPanes, 200},
		{"read back", staff, "GET", "?desk=bob", "", twoPanes, 200},
		{"other desk is separate", staff, "GET", "?desk=bob-emil", "", empty, 200},
		{"other person is separate", admin, "GET", "?desk=bob", "", empty, 200},
		{"read-only account cannot save", check, "POST", "?desk=admin", twoPanes, "", 403},
		{"desk needed", staff, "GET", "", "", "", 422},
		{"one desk", staff, "GET", "?desk=bob&desk=admin", "", "", 422},
		{"staff unchanged", staff, "GET", "?desk=bob", "", twoPanes, 200},
	} {
		w := factoryTestCall(h, test.method, "/panes"+test.query, test.body, test.user)
		if w.Code != test.status || test.reply != "" && strings.TrimSpace(w.Body.String()) != test.reply {
			t.Errorf("%s: %d %s; want %d %s", test.name, w.Code, w.Body, test.status, test.reply)
		}
	}
}

func TestFactoryPanesValidation(t *testing.T) {
	pane := func(id, kind string) string { return `{"id":"` + id + `","kind":"` + kind + `"}` }
	many := make([]string, maxPanes+1)
	for i := range many {
		many[i] = pane("p"+string(rune('a'+i%26))+string(rune('a'+i/26)), "note")
	}
	for _, test := range []struct {
		raw string
		ok  bool
	}{
		{`{"open":[]}`, true},
		{`{"open":[],"focus":""}`, true},
		{`{"open":[` + pane("a", "side") + `,` + pane("b", "recent") + `],"focus":"a"}`, true},
		{`{"open":[` + pane("a", "side") + `],"focus":"b"}`, false},
		{`{"open":[` + pane("a", "side") + `,` + pane("a", "file") + `]}`, false},
		{`{"open":[` + pane("a", "approval") + `]}`, false},
		{`{"open":[` + pane("a/b", "side") + `]}`, false},
		{`{"open":["a"]}`, false},
		{`{"open":null}`, false},
		{`{}`, false},
		{`{"open":[],"extra":1}`, false},
		{`{"open":[` + strings.Join(many, ",") + `]}`, false},
		{`{"open":[` + strings.Join(many[:maxPanes], ",") + `]}`, true},
		{`{"open":[{"id":"a","kind":"note","path":"` + strings.Repeat("x", maxPaneBytes) + `"}]}`, false},
		{`{"open":[{"id":"a","kind":"note","path":"\u0000"}]}`, false},
		{`{"open":[],"focus":null}`, false},
		{`{"OPEN":[],"FOCUS":""}`, false},
		{`{"open":[{"ID":"a","KIND":"note"}]}`, false},
		{`{"open":[null]}`, false},
		{`{"open":[` + pane("a", "side") + `],"focus":"a","x":1}`, false},
	} {
		if got := validPanes([]byte(test.raw)); got != test.ok {
			t.Errorf("validPanes(%.80s) = %v, want %v", test.raw, got, test.ok)
		}
	}
}
