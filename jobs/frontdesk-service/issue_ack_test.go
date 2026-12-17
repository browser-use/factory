package frontdesk

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type ackFake struct {
	a      *issueAcks
	now    time.Time
	issues []ackIssue
	posts  []string
	reacts []string
}

func ackTest(t *testing.T) *ackFake {
	t.Helper()
	f := &ackFake{now: ackStart}
	teams := map[string]string{"UOURS": ourSlackTeam, "UGREG": ourSlackTeam, "UCUST": "TTIMES"}
	f.a = &issueAcks{st: testStore(t), now: func() time.Time { return f.now }, switchPath: filepath.Join(t.TempDir(), "switch.json"),
		ours: func(_ context.Context, u string) (bool, error) {
			team, ok := teams[u]
			if !ok {
				return false, errors.New("user_not_found")
			}
			return team == ourSlackTeam, nil
		},
		issues: func(context.Context) ([]ackIssue, error) { return f.issues, nil },
		react: func(_ context.Context, channel, ts, emoji string) error {
			f.reacts = append(f.reacts, channel+" "+ts+" "+emoji)
			return nil
		},
		post: func(_ context.Context, channel, thread, text string) (string, error) {
			f.posts = append(f.posts, channel+" "+thread+" "+text)
			return "https://your-org.slack.com/archives/X/p1", nil
		},
	}
	return f
}

func (f *ackFake) at(t *testing.T, d time.Duration) {
	t.Helper()
	f.now = ackStart.Add(d)
	if err := f.a.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func teamLine(channel, id, user, ts string, shared, aimed bool) slackLine {
	return slackLine{Kind: "slack", Channel: channel, ChannelID: id, TS: ts, User: "Alice", UserID: user, Shared: &shared, Aimed: aimed,
		Text: "the EU runs fail", Link: "https://your-org.slack.com/archives/" + id + "/p" + strings.Replace(ts, ".", "", 1)}
}

func ptr(s string) *string { return &s }

// A teammate's report in our channel: 👀 at once, "On it" in its thread once its issue is filed, ✅ and the done line once
// the issue is done; nothing in a customer or c-* channel, and nothing for a message not aimed at Admin or the bot.
func TestIssueAckInternal(t *testing.T) {
	f := ackTest(t)
	ts := fmt.Sprintf("%d.000000", ackStart.Unix())
	must(t, f.a.heard(context.Background(), []slackLine{
		teamLine("design-review", "CFIXTUREART", "UGREG", ts, false, true),
		teamLine("design-review", "CFIXTUREART", "UGREG", "2.0", false, false), // not aimed
		teamLine("c-acme", "C0ACME", "UGREG", "3.0", false, true),              // a customer's channel
		groupDM("4.0"),
	}))
	f.at(t, 30*time.Second)
	if len(f.reacts) != 1 || f.reacts[0] != "CFIXTUREART "+ts+" eyes" || len(f.posts) != 0 {
		t.Fatalf("reacts %q posts %q", f.reacts, f.posts)
	}
	key := "https://your-org.slack.com/archives/CFIXTUREART/p" + strings.Replace(ts, ".", "", 1)
	// a longer ts that starts with this one's digits is another message
	f.issues = []ackIssue{{ID: "m:7", Title: "Other", Summary: key + "7"}, {ID: "m:9", Title: "EU runs fail", Summary: "Alice: " + key, State: "todo"}}
	f.at(t, 2*time.Minute)
	if len(f.posts) != 0 {
		t.Fatalf("on it before a worker has it: %q", f.posts)
	}
	f.issues[1].State = "in_progress"
	f.at(t, 3*time.Minute)
	if len(f.reacts) != 1 || len(f.posts) != 1 || f.posts[0] != "CFIXTUREART "+ts+" On it: m:9, a worker is looking into it." {
		t.Fatalf("reacts %q posts %q", f.reacts, f.posts)
	}
	f.issues[1].State, f.issues[1].PRURL = "done", ptr("https://github.com/your-org/cloud/pull/5")
	f.at(t, 48*time.Hour) // done by hand: the sync has not seen it deployed
	if len(f.posts) != 1 {
		t.Fatalf("live before deployed: %q", f.posts)
	}
	f.synced(t, "m:9")
	f.at(t, 49*time.Hour)
	f.at(t, 50*time.Hour)
	if len(f.reacts) != 2 || f.reacts[1] != "CFIXTUREART "+ts+" white_check_mark" || len(f.posts) != 2 ||
		f.posts[1] != "CFIXTUREART "+ts+" Fixed and live: https://github.com/your-org/cloud/pull/5" {
		t.Fatalf("reacts %q posts %q", f.reacts, f.posts)
	}
}

// A teammate's DM to Admin: the bot DMs the teammate, never posting as Admin; the issue named in its notes counts.
func TestIssueAckDM(t *testing.T) {
	f := ackTest(t)
	ts := fmt.Sprintf("%d.000000", ackStart.Unix())
	must(t, f.a.heard(context.Background(), []slackLine{teamLine("dm", "D1A8ABMGDQQ", "UGREG", ts, false, true)}))
	f.issues = []ackIssue{{ID: "m:12", Title: "EU runs fail.", Notes: ptr("also archives/D1A8ABMGDQQ/p" + strings.Replace(ts, ".", "", 1)), State: "in_progress"}}
	f.at(t, time.Minute)
	f.issues[0].State = "done"
	f.synced(t, "m:12")
	f.at(t, time.Hour)
	want := []string{"UGREG  Factory here: got your message to Admin about “EU runs fail”; on it (m:12).", "UGREG  Factory here: “EU runs fail” is fixed and live: m:12"}
	if len(f.reacts) != 0 || strings.Join(f.posts, "|") != strings.Join(want, "|") {
		t.Fatalf("reacts %q posts %q", f.reacts, f.posts)
	}
}

// A customer's message: nothing from the bot; when its issue is live Front desk is asked for the note. A message no issue
// names within the hour is dropped; a canceled issue ends the watch.

func groupDM(ts string) slackLine {
	l := teamLine("mpdm-x", "C0MPIM", "UGREG", ts, false, true)
	l.GroupDM = true
	return l
}

// synced records what the issue sync writes once every PR of the issue is deployed and its tasks closed.
func (f *ackFake) synced(t *testing.T, issue string) {
	t.Helper()
	if err := f.a.st.saveIssueSync(context.Background(), issue, issueSynced{want: issueWant{Status: "done"}, wrote: "done"}); err != nil {
		t.Fatal(err)
	}
}

var ackStart = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
