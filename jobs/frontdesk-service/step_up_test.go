package frontdesk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var stepUpAskArgs = []string{"--todo", "--step-up", "repo-ssh@cloud-watch", "--title", "Approve access", "t1", "Approve access on exe.dev"}

const stepUpApproved = `{"integrations":[{"name":"repo-ssh"}]}`

func stepUpNeeded(link string, expiry time.Time) string {
	return fmt.Sprintf(`{"integrations":[{"name":"other","approval":{"status":"needed","url":"ignored"}},{"name":"repo-ssh","approval":{"status":"needed","url":%q,"url_expires_at":%q}}]}`,
		link, expiry.Format(time.RFC3339))
}

func stepUpReply(body string) stepUpRunner {
	return func(context.Context, string) ([]byte, error) { return []byte(body), nil }
}

func stepUpFixtureRunner(link string) stepUpRunner {
	return stepUpReply(stepUpNeeded(link, time.Now().Add(time.Hour)))
}

func TestMintStepUp(t *testing.T) {
	expiry := time.Now().Add(time.Hour).Truncate(time.Second)
	const fresh = "https://exe.dev/a/fresh"
	for _, tc := range []struct {
		name, body, problem string
		approved            bool
	}{
		{name: "needed", body: stepUpNeeded(fresh, expiry)},
		{name: "approved", body: stepUpApproved, approved: true},
		{name: "other status", body: `{"integrations":[{"name":"repo-ssh","approval":{"status":"usable"}}]}`, approved: true},
		{name: "missing", body: `{"integrations":[]}`, problem: "repo-ssh is not attached to cloud-watch"},
		{name: "malformed", body: `{"integrations":"secret"}`, problem: "invalid exe.dev integrations response"},
		{name: "expired", body: stepUpNeeded(fresh, time.Now().Add(-time.Minute)), problem: "exe.dev did not return an unexpired approval URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			link, approved, err := mintStepUp(t.Context(), stepUpSource{Integration: "repo-ssh", VM: "cloud-watch"}, func(_ context.Context, vm string) ([]byte, error) {
				if vm != "cloud-watch" {
					t.Fatalf("vm = %q", vm)
				}
				return []byte(tc.body), nil
			})
			if tc.problem != "" {
				if err == nil || err.Error() != tc.problem || link != "" || approved {
					t.Fatalf("mint = %q, %t, %v", link, approved, err)
				}
				return
			}
			if err != nil || approved != tc.approved || approved && link != "" || !approved && link != fresh {
				t.Fatalf("mint = %q, %t, %v", link, approved, err)
			}
		})
	}
	for _, bad := range []string{"http://exe.dev/a/a", "https://exe.dev.example/a/a", "https://secret@exe.dev/a/a", "https://exe.dev:443/a/a", "https://exe.dev/%ZZ"} {
		link, _, err := mintStepUp(t.Context(), stepUpSource{Integration: "repo-ssh", VM: stepUpHost}, stepUpReply(stepUpNeeded(bad, expiry)))
		if link != "" || err == nil || err.Error() != "exe.dev returned an invalid approval URL" {
			t.Fatalf("accepted or leaked %q: %q %v", bad, link, err)
		}
	}
}

func TestAskRefusesUnneededStepUp(t *testing.T) {
	for _, tc := range []struct{ reply, want string }{
		{stepUpApproved, "repo-ssh is already approved on cloud-watch; nothing to ask"},
		{`{"integrations":[]}`, "repo-ssh is not attached to cloud-watch"},
	} {
		asker, srv, _, out, _ := askFixture(t)
		srv.stepUpRunner = stepUpReply(tc.reply)
		if err := asker.ask(stepUpAskArgs); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("ask error = %v, want %q", err, tc.want)
		}
		posts, err := cardPosts(t.Context(), srv.cfg.store.db)
		if err != nil || len(posts) != 0 || out.Len() != 0 {
			t.Fatalf("refused ask posted a card: %v %v %q", posts, err, out)
		}
	}
}

func TestRefreshStepUp(t *testing.T) {
	const initial = "https://exe.dev/a/initial"
	const fresh = "https://exe.dev/a/fresh"
	asker, srv, _, out, _ := askFixture(t)
	srv.stepUpRunner = stepUpFixtureRunner(initial)
	if err := asker.ask(stepUpAskArgs); err != nil {
		t.Fatal(err)
	}
	ts := strings.TrimSpace(out.String())
	st := srv.cfg.store
	srv.cfg.answers = &answers{dir: asker.state, st: st}
	routes := srv.factoryRoutes(http.NewServeMux())
	call := func(ts, body string, user gateUser, code int, want string) {
		t.Helper()
		w := factoryTestCall(routes, "POST", "/approvals/"+ts+"/step-up", body, user)
		if w.Code != code || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("step-up = %d %s, want %d %s", w.Code, w.Body, code, want)
		}
	}
	checkPost := func(want string) {
		t.Helper()
		p, found, err := st.cardPost(t.Context(), ts)
		if err != nil || !found || p.StepUp != want || p.StepUpSource == nil || *p.StepUpSource != (stepUpSource{Integration: "repo-ssh", VM: "cloud-watch"}) {
			t.Fatalf("post = %+v, %t, %v; want %q", p, found, err, want)
		}
	}
	checkPost(initial)
	srv.stepUpRunner = stepUpFixtureRunner(fresh)
	call(ts, "{}", gateUser{Email: factoryCheck}, 403, "Read-only account")
	// a staff member who sees the task but may not answer the card can't refresh it (or close it)
	call(ts, "{}", gateUser{Email: "lena@staff.example.com"}, 403, "cannot answer")
	call(ts, `{"extra":true}`, factoryAdminUser, 400, "empty object")
	checkPost(initial)
	call(ts, "{}", factoryAdminUser, 200, `"url":"`+fresh+`"`)
	checkPost(fresh)
	srv.stepUpRunner = func(context.Context, string) ([]byte, error) { return nil, errors.New("sensitive output") }
	call(ts, "", factoryAdminUser, 502, `{"error":"could not read exe.dev integrations on cloud-watch"}`)
	checkPost(fresh)
	srv.stepUpRunner = stepUpReply(stepUpApproved)
	call(ts, "", factoryAdminUser, 200, `"approved":true`)
	call(ts, "", factoryAdminUser, 409, "Already answered")
	call("1.2", "", factoryAdminUser, 404, "Approval not found")

	socket := filepath.Join(t.TempDir(), "admin.sock")
	startTestAdmin(t, socket, adminHandler(adminTestKey, st, nil, nil, srv.cfg.answers, srv))
	for _, kind := range []string{"done", "resolved"} {
		if err := runAnswerCommand(socket, []string{kind, ts, "-text", "Approved for an hour"}, os.Stdout); err != nil {
			t.Fatalf("later worker %s: %v", kind, err)
		}
	}
	needs := jsonLines[inboxAnswer](filepath.Join(asker.state, "needs.jsonl"))
	if len(needs) != 1 || needs[0].Kind != "done" || needs[0].Text != "Approved on exe.dev" {
		t.Fatalf("needs: %+v", needs)
	}

	for _, card := range []struct{ ts, link string }{{"1.3", initial}, {"1.4", ""}} {
		raw, err := json.Marshal(askPost{TS: card.ts, Task: "t1", Todo: true, StepUp: card.link})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.writeCard(t.Context(), card.ts, cardWrite{Action: "posted", Task: "t1", Kind: "todo", Post: string(raw)}, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	srv.stepUpRunner = func(context.Context, string) ([]byte, error) {
		t.Fatal("legacy card should not mint")
		return nil, nil
	}
	call("1.3", "", factoryAdminUser, 200, `"url":"`+initial+`"`)
	call("1.4", "", factoryAdminUser, 409, "Not an exe.dev step-up card")
}
