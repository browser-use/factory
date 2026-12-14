package frontdesk

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func statementJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func statementFixture(t *testing.T, choices []choice) (*server, approvalStatement) {
	t.Helper()
	return statementCardFixture(t, choices, false)
}

func statementCardFixture(t *testing.T, choices []choice, todo bool) (*server, approvalStatement) {
	t.Helper()
	return scopedStatementFixture(t, choices, todo, nil)
}

func scopedStatementFixture(t *testing.T, choices []choice, todo bool, shas []string) (*server, approvalStatement) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	statement := approvalStatement{
		Version: 2, Approval: "0123456789abcdef0123456789abcdef", Card: "946735380.000002",
		Choice: "1", Feature: "crosstalk-audit", Sender: "admin",
		At:       time.Now().UTC().Add(-time.Minute).Format(time.RFC3339),
		StepUpAt: time.Now().UTC().Add(-3 * time.Minute).Format(time.RFC3339), Key: "dash-approval-1",
	}
	if len(shas) > 0 {
		statement.Version, statement.Shas = 3, shas
	}
	// signed with the shared test-vector key (seed of 32 0x01 bytes), whose public key the fixture pins
	statement.Sig = base64.RawURLEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, 32)), statement.signedBytes()))
	st := testStore(t)
	dir := t.TempDir()
	s := newServer(config{login: primaryAdminLogin, store: st, approvalsDir: dir, answers: &answers{dir: dir, st: st}})
	var args []string
	if todo {
		args = []string{"--todo", "--title", "Check the request"}
	} else {
		args = []string{"--passkey"}
	}
	flags, err := parseAsk(append(args, statement.Feature, "Approve the request"))
	if err != nil {
		t.Fatal(err)
	}
	post := newPost(statement.Card, flags, statement.Feature, "Approve the request", nil, nil)
	post.Choices = choices
	scopedPost := struct {
		askPost
		Shas []string `json:"shas,omitempty"`
	}{post, shas}
	if err := st.recordCard(context.Background(), post.TS, cardWrite{Action: "posted", Task: post.Task, Kind: "approval", Post: statementJSON(t, scopedPost)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return s, statement
}

func TestApprovalStatementAnswer(t *testing.T) {
	s, statement := statementFixture(t, nil)
	pinStatementKey(t, statement.Key, statementPrivateKey())
	h := s.routes()
	if res := approvalsCall(h, http.MethodGet, "/approvals?as=admin", ""); res.Code != 200 || !strings.Contains(res.Body.String(), `"passkey":true`) {
		t.Fatalf("approvals: %d %s", res.Code, res.Body)
	}
	path := "/approvals/" + statement.Card + "/answer"
	body := map[string]any{"sender": primaryAdminLogin, "kind": "approve"}
	if res := approvalsCall(h, http.MethodPost, path, statementJSON(t, body)); res.Code != 400 || !strings.Contains(res.Body.String(), dashboardApprovalRequired) {
		t.Fatalf("missing statement: %d %s", res.Code, res.Body)
	}
	for _, mismatch := range []struct {
		field  string
		change func(*approvalStatement)
	}{
		{"v", func(p *approvalStatement) { p.Version-- }},
		{"card", func(p *approvalStatement) { p.Card = "3.3" }},
		{"choice", func(p *approvalStatement) { p.Choice = "2" }},
		{"feature", func(p *approvalStatement) { p.Feature = "different-task" }},
		{"sender", func(p *approvalStatement) { p.Sender = "bob" }},
	} {
		t.Run(mismatch.field, func(t *testing.T) {
			bad := statement
			mismatch.change(&bad)
			body["approval_statement"] = bad
			if res := approvalsCall(h, http.MethodPost, path, statementJSON(t, body)); res.Code != 400 {
				t.Fatalf("accepted mismatched %s: %d %s", mismatch.field, res.Code, res.Body)
			}
		})
	}
	if ledger := ledgerOf(t, s.cfg.store); len(ledger) != 0 {
		t.Fatalf("refused answers reached the ledger: %+v", ledger)
	}
	body["approval_statement"] = statement
	if res := approvalsCall(h, http.MethodPost, path, statementJSON(t, body)); res.Code != 200 {
		t.Fatalf("statement with local pins: %d %s", res.Code, res.Body)
	}
	ledger := s.cfg.store.ledgerLines(context.Background())
	if len(ledger) != 1 || !reflect.DeepEqual(ledger[0].ApprovalStatement, &statement) {
		t.Fatalf("ledger: %+v", ledger)
	}
}

func TestApprovalStatementKeysNotSetUp(t *testing.T) {
	s, statement := statementFixture(t, nil)
	h := s.routes()
	path := "/approvals/" + statement.Card + "/answer"
	keyFile := filepath.Join(os.Getenv("HOME"), ".config", "frontdesk-service", "approval-keys.json")
	if err := os.MkdirAll(filepath.Dir(keyFile), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"missing", "empty", "malformed", "unreadable"} {
		t.Run(state, func(t *testing.T) {
			switch state {
			case "empty", "malformed":
				contents := `{"keys":[]}`
				if state == "malformed" {
					contents = `{`
				}
				if err := os.WriteFile(keyFile, []byte(contents), 0o600); err != nil {
					t.Fatal(err)
				}
			case "unreadable":
				if err := os.Mkdir(keyFile, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if state != "missing" {
				t.Cleanup(func() {
					if err := os.Remove(keyFile); err != nil {
						t.Error(err)
					}
				})
			}
			unsigned := statement
			unsigned.Sig = ""
			for _, body := range []map[string]any{
				{"sender": primaryAdminLogin, "kind": "approve", "approval_statement": statement},
				{"sender": primaryAdminLogin, "kind": "approve", "approval_statement": unsigned},
				{"sender": primaryAdminLogin, "kind": "approve"},
				{"sender": primaryAdminLogin, "kind": "changes", "text": "Not yet"},
			} {
				res := approvalsCall(h, http.MethodPost, path, statementJSON(t, body))
				var payload map[string]string
				if res.Code != 400 || json.Unmarshal(res.Body.Bytes(), &payload) != nil || len(payload) != 1 || payload["detail"] != "approval keys are not set up; passkey cards can't be answered yet" {
					t.Fatalf("passkey refusal: %d %s", res.Code, res.Body)
				}
			}
		})
	}
	if ledger := ledgerOf(t, s.cfg.store); len(ledger) != 0 {
		t.Fatalf("refused answers reached the ledger: %+v", ledger)
	}
}

func TestApprovalStatementChoice(t *testing.T) {
	s, statement := statementFixture(t, []choice{{"1", "First"}, {"2", "Second"}})
	privateKey := statementPrivateKey()
	pinStatementKey(t, statement.Key, privateKey)
	body := map[string]any{"sender": primaryAdminLogin, "kind": "choose", "choice": "2", "approval_statement": statement}
	h := s.routes()
	path := "/approvals/" + statement.Card + "/answer"
	if res := approvalsCall(h, http.MethodPost, path, statementJSON(t, body)); res.Code != 400 {
		t.Fatalf("accepted a statement for the wrong choice: %d %s", res.Code, res.Body)
	}
	statement.Choice = "2"
	statement.Sig = base64.RawURLEncoding.EncodeToString(ed25519.Sign(privateKey, statement.signedBytes()))
	body["approval_statement"] = statement
	if res := approvalsCall(h, http.MethodPost, path, statementJSON(t, body)); res.Code != 200 {
		t.Fatalf("choice with a matching statement: %d %s", res.Code, res.Body)
	}
}

func statementPrivateKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize))
}

func pinStatementKey(t *testing.T, keyID string, privateKey ed25519.PrivateKey) {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(privateKey.Public())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(os.Getenv("HOME"), ".config", "frontdesk-service")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	pins := statementJSON(t, map[string][]approvalKey{"keys": {{ID: keyID, PublicKey: base64.StdEncoding.EncodeToString(der)}}})
	if err := os.WriteFile(filepath.Join(dir, "approval-keys.json"), []byte(pins), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestApprovalStatementV3Vector(t *testing.T) {
	statement := approvalStatement{
		Version: 3, Approval: "0123456789abcdef0123456789abcdef", Card: "946735380.000002", Choice: "1",
		Feature: "crosstalk-audit", Sender: "admin", At: "2000-01-01T14:05:09Z", StepUpAt: "2000-01-01T14:03:00Z",
		Shas: []string{strings.Repeat("1", 64), strings.Repeat("a", 64)},
	}
	const expected = "622P9DYkiwR1sXFGNhoXUCPJyZ3w1yZKwq5mwyP7Jheupq5YP__ClPLvJhLbsSPAlMM9MrUC2IwzUABBjDRpBw"
	if sig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(statementPrivateKey(), statement.signedBytes())); sig != expected {
		t.Fatalf("v3 signature = %s, want %s", sig, expected)
	}
	card := postLine{TS: statement.Card, Feature: statement.Feature, Shas: statement.Shas}
	wrong, noShas, old := statement, statement, statement
	wrong.Shas = []string{statement.Shas[1], statement.Shas[0]}
	noShas.Shas, old.Shas, old.Version = nil, nil, 2
	for _, invalid := range []approvalStatement{wrong, noShas, old} {
		if err := matchApprovalStatement(invalid, card, statement.Choice, statement.Sender); err == nil {
			t.Errorf("matched invalid scope: %+v", invalid)
		}
	}
	card.Shas = nil
	if err := matchApprovalStatement(noShas, card, statement.Choice, statement.Sender); err == nil {
		t.Fatal("matched an empty v3 scope")
	}
}

func TestApprovalStatementSignature(t *testing.T) {
	s, statement := scopedStatementFixture(t, nil, false, []string{strings.Repeat("1", 64), strings.Repeat("a", 64)})
	privateKey := statementPrivateKey()
	if sig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(privateKey, statement.signedBytes())); sig != statement.Sig {
		t.Fatalf("test vector signature = %s, want %s", sig, statement.Sig)
	}
	pinStatementKey(t, statement.Key, privateKey)
	st := s.cfg.store
	h := s.routes()
	if res := approvalsCall(h, http.MethodGet, "/approvals?as=admin", ""); res.Code != 200 ||
		!strings.Contains(res.Body.String(), `"shas":`+statementJSON(t, statement.Shas)) {
		t.Fatalf("v3 approvals listing: %d %s", res.Code, res.Body)
	}
	path := "/approvals/" + statement.Card + "/answer"
	body := map[string]any{"sender": primaryAdminLogin, "kind": "approve"}
	badTime, badKey, badSig := statement, statement, statement
	badTime.StepUpAt = statement.At
	badKey.Key = "unknown"
	badSig.Sig = "not-a-signature"
	for _, bad := range []approvalStatement{badTime, badKey, badSig} {
		body["approval_statement"] = bad
		if res := approvalsCall(h, http.MethodPost, path, statementJSON(t, body)); res.Code != 400 || !strings.Contains(res.Body.String(), "signature") {
			t.Fatalf("invalid signature or key: %d %s", res.Code, res.Body)
		}
	}
	body["approval_statement"] = statement
	if res := approvalsCall(h, http.MethodPost, path, statementJSON(t, body)); res.Code != 200 {
		t.Fatalf("signed answer: %d %s", res.Code, res.Body)
	}
	ledger := st.ledgerLines(context.Background())
	if len(ledger) != 1 {
		t.Fatalf("ledger: %+v", ledger)
	}
}

func TestPasskeyCardRefusesCLIAndChat(t *testing.T) {
	s, st, post, say := structuralFixture(t)
	post(postLine{TS: "3.1", Passkey: true}, "ask")
	post(postLine{TS: "3.2", Passkey: true, Choices: [][2]string{{"1", "Ship"}, {"2", "Wait"}}}, "ask")
	h := adminHandler("k", st, nil, nil, s.cfg.answers, s)
	for card, kind := range map[string]string{"3.1": "approve", "3.2": "choose"} {
		body := statementJSON(t, map[string]string{"kind": kind, "choice": "1"})
		if res := approvalsCall(h, http.MethodPost, "/answers/"+card, body); res.Code != 400 || !strings.Contains(res.Body.String(), approveOnDashboard) {
			t.Fatalf("CLI %s: %d %s", kind, res.Code, res.Body)
		}
	}
	say(primaryAdminLogin, "launch", "Approve", &CardRef{Card: "3.1", Task: "launch"})
	say(primaryAdminLogin, "launch", "1", &CardRef{Card: "3.2", Task: "launch"})
	refusals := 0
	for _, line := range st.inbox(context.Background(), primaryAdminLogin) {
		if line.Text == approveOnDashboard {
			refusals++
		}
	}
	if refusals != 2 || cardAnswer(t, st, "3.1").Kind != "" || cardAnswer(t, st, "3.2").Kind != "" || len(ledgerOf(t, st)) != 0 {
		t.Fatalf("CLI or chat answered a passkey card, or chat did not report both refusals (%d)", refusals)
	}
}

// A gated decision card on Admin's desk is a passkey card without --passkey, so its approval carries a signed statement.
func TestAskGatedWhyIsPasskey(t *testing.T) {
	a, st, out := cardGuidanceFixture(t)
	ctx := t.Context()
	st.update(ctx, "t2", func(t *Task) { t.Title = "Dana's task" }, nil, "")
	if err := st.setAsker(ctx, "t2", "dana"); err != nil {
		t.Fatal(err)
	}
	page := pngFile(t, t.TempDir(), "plan.png")
	for _, tc := range []struct {
		args    []string
		passkey bool
	}{
		{[]string{"--why", "security", "--title", "Suspend the outside account?"}, true},
		{[]string{"--why", "delete", "--title", "Delete the old logs?"}, true},
		{[]string{"--why", "money", "--title", "Buy the larger plan?"}, true},
		{[]string{"--why", "one-way", "--title", "Turn the old route off?"}, true},
		{[]string{"--why", "admin-word", "--title", "Grant the role?", "--choices", "1: Grant | a", "2: Wait | b"}, true},
		{[]string{"--why", "taste", "--title", "Use the darker header?"}, false},
		{[]string{"--why", "message", "--title", "Send Acme the outage summary?"}, false},
		{[]string{"--todo", "--why", "security", "--title", "Check the account suspension"}, false},
		{[]string{"--why", "security", "--title", "Suspend the outside account?", "--task", "t2"}, false},
	} {
		out.Reset()
		args := append(tc.args, "--keep")
		if tc.args[0] != "--todo" {
			args = append(args, "--recommend", "1", "It keeps the plan safe")
		}
		if !slices.Contains(tc.args, "--task") {
			args = append(args, "--task", "t1")
		}
		if err := a.ask(append(args, "feature", "Suspends the account in production, which stops its sign-ins.\n\nPlan: #12.", page)); err != nil {
			t.Fatalf("ask %v: %v", tc.args, err)
		}
		ts := strings.TrimSpace(out.String())
		p, _, err := st.cardPost(ctx, ts)
		if err != nil || p.Passkey != tc.passkey {
			t.Errorf("ask %v: passkey %v (%v), want %v", tc.args, p.Passkey, err, tc.passkey)
		}
	}
}

func TestApprovalTimes(t *testing.T) {
	now := time.Date(2000, 1, 1, 14, 10, 0, 0, time.UTC)
	ok := approvalStatement{At: "2000-01-01T14:05:09Z", StepUpAt: "2000-01-01T14:03:00Z"}
	if err := checkApprovalTimes(ok, now); err != nil {
		t.Fatalf("fresh statement refused: %v", err)
	}
	for name, p := range map[string]approvalStatement{
		"expired":        {At: "1999-12-31T14:05:09Z", StepUpAt: "1999-12-31T14:03:00Z"},
		"future":         {At: "2000-01-01T14:20:00Z", StepUpAt: "2000-01-01T14:19:00Z"},
		"old step-up":    {At: "2000-01-01T14:05:09Z", StepUpAt: "2000-01-01T13:50:00Z"},
		"step-up after":  {At: "2000-01-01T14:05:09Z", StepUpAt: "2000-01-01T14:06:00Z"},
		"unparseable at": {At: "yesterday", StepUpAt: "2000-01-01T14:03:00Z"},
	} {
		if err := checkApprovalTimes(p, now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
