package frontdesk

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// voiceCardsFixture is a desk with four open cards: a taste choice, a money approval, a passkey card and a to-do.
func voiceCardsFixture(t *testing.T) (*store, *answers, func(ts, body string) *httptest.ResponseRecorder, func(id, text string)) {
	t.Setenv("FRONTDESK_VOICE_SPOKEN_CONFIRM", "on") // most tests walk the spoken confirm; TestVoiceSpokenConfirmOff the switch
	t.Setenv("FRONTDESK_VOICE_FACE_ID", "")          // today's rule unless a test turns Face ID cards on (voice_faceid_test.go)
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	at := strconv.FormatInt(time.Now().Add(-time.Hour).Unix(), 10)
	posts := strings.Join([]string{
		`{"ts":"3.1","feature":"va-test","task":"va-test","needs":true,"decides":"taste","title":"Which lantern shape?","note":"Pick one","choices":[["1","Round lantern | soft light"],["2","Star lantern | patterned light"]],"at":` + at + `}`,
		`{"ts":"3.2","feature":"va-money","task":"va-money","needs":true,"decides":"money","title":"Spend it?","note":"Spend","at":` + at + `}`,
		`{"ts":"3.3","feature":"va-key","task":"va-key","needs":true,"decides":"taste","passkey":true,"title":"Key card?","note":"Key","at":` + at + `}`,
		`{"ts":"3.5","feature":"va-plan","task":"va-plan","needs":true,"decides":"taste","title":"Build the plan?","note":"Plan","at":` + at + `}`,
		`{"ts":"3.4","feature":"va-todo","task":"va-todo","needs":true,"todo":true,"title":"Sign in again","note":"Sign in","at":` + at + `}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "posts.jsonl"), []byte(posts), 0o600); err != nil {
		t.Fatal(err)
	}
	st := testStore(t)
	syncCardFiles(t, st, dir)
	ans := &answers{dir: dir, st: st}
	h := adminHandler(adminTestKey, st, nil, nil, ans, nil)
	call := func(ts, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/answers/"+ts, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+adminTestKey)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	said := func(id, text string) {
		if err := st.addMessage(ctx, primaryAdminLogin, InboxLine{ID: id, At: time.Now(), Sender: primaryAdminLogin, Text: text, Spoken: true}); err != nil {
			t.Fatal(err)
		}
		ans.voice.spoke(primaryAdminLogin, primaryAdminLogin, id, false)
	}
	return st, ans, call, said
}

func cardClosed(t *testing.T, a *answers, ts string) bool {
	t.Helper()
	done, err := a.closedIDs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return done[ts]
}

// A desk's answer naming a spoken message answers nothing: it gets the read-back, and only the person's spoken confirm
// carries it out, as that person, with the words it rests on on the ledger line.
func TestVoiceAnswerNeedsTheReadBackConfirmed(t *testing.T) {
	ctx := context.Background()
	st, ans, call, said := voiceCardsFixture(t)
	said("msg_ask", "pick the star lantern for the winter fair")
	w := call("3.1", `{"kind":"choose","choice":"2","message":"msg_ask"}`)
	var got struct{ Pending, Say string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Pending != "voice" ||
		got.Say != `Pick option 2, Star lantern, on "Which lantern shape?"? Tap Confirm, or say confirm when the countdown ends.` {
		t.Fatalf("no read-back: %d %s", w.Code, w.Body)
	}
	if cardClosed(t, ans, "3.1") {
		t.Fatal("the spoken words answered the card before the confirm")
	}
	if p, ok := ans.voice.peek(primaryAdminLogin, primaryAdminLogin); !ok || p.Card != "3.1" || p.Readback != got.Say {
		t.Fatalf("pending: %+v %v", p, ok)
	}
	if !armShown(ans) {
		t.Fatal("the read-back shown could not be armed")
	}
	result := ans.confirmByVoice(ctx, primaryAdminLogin, InboxLine{ID: "msg_yes", Sender: primaryAdminLogin, Text: "Confirm.", Spoken: true}, shownID(ans), 11*time.Second)
	if !strings.HasPrefix(result, "Done: Picked option 2, Star lantern") || !cardClosed(t, ans, "3.1") {
		t.Fatalf("the confirm did not answer: %q", result)
	}
	lines, err := st.ledgerRead(ctx)
	if err != nil || len(lines) == 0 {
		t.Fatal(err, len(lines))
	}
	raw, _ := json.Marshal(lines[len(lines)-1])
	var line ledgerEntry
	if err := json.Unmarshal(raw, &line); err != nil {
		t.Fatal(err)
	}
	v := line.Voice
	if line.Sender != primaryAdminLogin || line.SlackTS != "3.1" || line.Scope["choice"] != "2" || v == nil ||
		v.Request != "pick the star lantern for the winter fair" || v.RequestID != "msg_ask" || v.Readback != got.Say ||
		v.Confirm != "Confirm." || v.ConfirmID != "msg_yes" || v.Card != "3.1" || v.Title != "Which lantern shape?" {
		t.Fatalf("ledger line: %s", raw)
	}
	if _, ok := ans.voice.peek(primaryAdminLogin, primaryAdminLogin); ok {
		t.Fatal("the read-back stayed after its confirm")
	}
}

// Approving a money, security, customer-message or release card stays a tap, and a passkey card takes nothing by voice;
// asking for changes on a tap-only card still works by voice.
func TestVoiceRefusesTapOnlyCards(t *testing.T) {
	t.Setenv("FRONTDESK_VOICE_FACE_ID", "") // today's rule: money and the rest stay a tap
	_, ans, call, said := voiceCardsFixture(t)
	said("msg_money", "approve the spend")
	if w := call("3.2", `{"kind":"approve","message":"msg_money"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "needs a tap") {
		t.Fatalf("money card by voice: %d %s", w.Code, w.Body)
	}
	if w := call("3.3", `{"kind":"cancelled","message":"msg_money"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "passkey") {
		t.Fatalf("passkey card by voice: %d %s", w.Code, w.Body)
	}
	if _, ok := ans.voice.peek(primaryAdminLogin, primaryAdminLogin); ok {
		t.Fatal("a refused card left a read-back")
	}
	if w := call("3.2", `{"kind":"changes","message":"msg_money","text":"halve it"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "halve it") {
		t.Fatalf("changes on a tap-only card: %d %s", w.Code, w.Body)
	}
	for _, p := range []postLine{
		{Decides: "security"}, {Decides: "message"}, {Decides: "delete"}, {Decides: "one-way"}, {Decides: "money"}, {},
		{Why: "taste"},
	} {
		if voiceTapOnly(p, "approve", "") == "" || voiceTapOnly(p, "choose", "") == "" {
			t.Fatalf("approvable by voice: %+v", p)
		}
	}
	if voiceTapOnly(postLine{Decides: "taste"}, "approve", "") != "" || voiceTapOnly(postLine{Decides: "admin-word"}, "choose", "") != "" ||
		voiceTapOnly(postLine{Decides: "money"}, "backlog", "") != "" {
		t.Fatal("refused a voice action that is allowed")
	}
}

// A spoken "cancel" drops the read-back; other words, or Post's own read-back heard back, end only the spoken path: the
// card stays for the tap. A confirm with
// nothing pending, or after the read-back lapsed, answers nothing.
func TestVoiceReadBackDropsWithoutConfirm(t *testing.T) {
	ctx := context.Background()
	_, ans, call, said := voiceCardsFixture(t)
	readback := func(id string) string {
		said(id, "I signed in, mark it done")
		w := call("3.4", `{"kind":"done","message":"`+id+`"}`)
		if w.Code != 200 || !armShown(ans) {
			t.Fatalf("to-do read-back: %d %s", w.Code, w.Body)
		}
		return shownID(ans)
	}
	readback("msg_done")
	if got := ans.confirmByVoice(ctx, primaryAdminLogin, InboxLine{ID: "msg_cancel", Sender: primaryAdminLogin, Text: "cancel"}, "", -1); !strings.Contains(got, "Cancelled") || cardClosed(t, ans, "3.4") {
		t.Fatalf("cancel: %q", got)
	}
	if _, ok := ans.voice.peek(primaryAdminLogin, primaryAdminLogin); ok {
		t.Fatal("cancel left the read-back")
	}
	for _, words := range []string{"what was that about the release", "Say confirm or cancel please and more"} {
		id := readback("msg_done_" + words[:4])
		said("msg_other_"+words[:4], words)
		got := ans.confirmByVoice(ctx, primaryAdminLogin, InboxLine{ID: "msg_other_" + words[:4], Sender: primaryAdminLogin, Text: words}, id, 11*time.Second)
		if !strings.Contains(got, "tap on Confirm") || cardClosed(t, ans, "3.4") {
			t.Fatalf("%q: %q", words, got)
		}
		// a spoken confirm no longer counts, the tap still does
		said("msg_conf_"+words[:4], "confirm")
		if got := ans.confirmByVoice(ctx, primaryAdminLogin, InboxLine{ID: "msg_conf_" + words[:4], Sender: primaryAdminLogin, Text: "confirm"}, id, 12*time.Second); !strings.Contains(got, "spoken confirm already ended") || cardClosed(t, ans, "3.4") {
			t.Fatalf("a confirm after other words: %q", got)
		}
		if _, ok := ans.voice.takeID(primaryAdminLogin, primaryAdminLogin, id); !ok {
			t.Fatalf("%q took the tap away", words)
		}
	}
	if got := ans.confirmByVoice(ctx, primaryAdminLogin, InboxLine{ID: "msg_x", Sender: primaryAdminLogin, Text: "confirm"}, shownID(ans), 11*time.Second); got != "" || cardClosed(t, ans, "3.4") {
		t.Fatalf("a confirm with nothing pending: %q", got)
	}
	// another person's words, a confirm included, never touch the read-back given to Admin
	id := readback("msg_done_lena")
	for _, words := range []string{"confirm", "what about the release"} {
		if got := ans.confirmByVoice(ctx, primaryAdminLogin, InboxLine{ID: "msg_lena_" + words[:4], Sender: "lena.w", Text: words}, id, 11*time.Second); got != "" || cardClosed(t, ans, "3.4") {
			t.Fatalf("someone else's %q: %q", words, got)
		}
	}
	if p, ok := ans.voice.peek(primaryAdminLogin, primaryAdminLogin); !ok || p.Spent {
		t.Fatalf("someone else's words changed Admin's read-back: %+v %v", p, ok)
	}
}

func TestVoiceConfirmWord(t *testing.T) {
	for text, want := range map[string][2]bool{
		"Confirm.": {true, false}, "confirm": {true, false}, " CONFIRM! ": {true, false},
		"confirmed": {false, false}, "confirm 2": {false, false}, "yes, confirm": {false, false}, "I confirm it": {false, false},
		"cancel": {false, true}, "No.": {false, true}, "don't confirm": {false, true}, "do not confirm": {false, true},
		"Say confirm or cancel.": {false, false}, "no, cancel it": {false, true}, "": {false, false}, "yes": {false, false}, "confirm the release": {false, false},
	} {
		if c, x := voiceConfirmWord(text); c != want[0] || x != want[1] {
			t.Errorf("%q: confirm %v cancel %v", text, c, x)
		}
	}
}

func TestVoiceResultReachesTheDesk(t *testing.T) {
	got := withFiles(InboxLine{Text: "confirm", Spoken: true, VoiceResult: `Done by voice: Star lantern on "Which lantern shape?".`})
	if !strings.Contains(got, `tell the person: Done by voice: Star lantern on "Which lantern shape?".`) || !strings.Contains(got, "Spoken in a voice call") {
		t.Fatalf("desk sees: %q", got)
	}
}

// A test login's spoken message on its own test desk may get a read-back, for the staging check; typed, or on any other
// desk, its word still counts for nothing.

// A confirm counts only for the read-back Post finished saying, and only in the 10 seconds after: a confirm before that,
// after a newer read-back replaced the one heard (even one with the same words), or late, answers nothing.
func TestVoiceConfirmOnlyForTheReadBackHeard(t *testing.T) {
	ctx := context.Background()
	_, ans, call, said := voiceCardsFixture(t)
	readback := func(id string) voicePending {
		said(id, "ask for a larger paper lantern")
		if w := call("3.1", `{"kind":"changes","message":"`+id+`","text":"use a larger paper lantern"}`); w.Code != 200 {
			t.Fatalf("read-back: %d %s", w.Code, w.Body)
		}
		p, _ := ans.voice.peek(primaryAdminLogin, primaryAdminLogin)
		return p
	}
	confirm := func(id string) string {
		return ans.confirmByVoice(ctx, primaryAdminLogin, InboxLine{ID: id, Sender: primaryAdminLogin, Text: "confirm"}, shownID(ans), 11*time.Second)
	}
	readback("msg_1")
	if got := confirm("msg_c1"); !strings.Contains(got, "nothing was answered") || cardClosed(t, ans, "3.1") {
		t.Fatalf("a confirm before the read-back was said: %q", got)
	}
	first := readback("msg_2")
	second := readback("msg_3") // the same words, a newer read-back
	if first.Readback != second.Readback || first.ID == second.ID {
		t.Fatalf("read-backs: %+v %+v", first, second)
	}
	if ans.voice.arm(primaryAdminLogin, primaryAdminLogin, first.ID) {
		t.Fatal("the replaced read-back armed the newer one")
	}
	if got := confirm("msg_c2"); !strings.Contains(got, "nothing was answered") || cardClosed(t, ans, "3.1") {
		t.Fatalf("a confirm for the replaced read-back: %q", got)
	}
	late := readback("msg_4")
	if !ans.voice.arm(primaryAdminLogin, primaryAdminLogin, late.ID) || ans.voice.arm(primaryAdminLogin, primaryAdminLogin, late.ID) {
		t.Fatal("arm once")
	}
	armedAgo(ans, voiceConfirmLate+time.Second) // held on the way past the service's bound
	if got := confirm("msg_c3"); !strings.Contains(got, "after its time") || cardClosed(t, ans, "3.1") {
		t.Fatalf("a late confirm: %q", got)
	}
}

// Changes said in a call are read back whole; ones too long to say are refused.
func TestVoiceChangesReadBackWhole(t *testing.T) {
	_, _, call, said := voiceCardsFixture(t)
	said("msg_long", "change it")
	long := strings.Repeat("make the header wider ", 20) + "and the end matters"
	w := call("3.1", `{"kind":"changes","message":"msg_long","text":"`+long[:290]+` the end"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), " the end?") {
		t.Fatalf("changes read back: %d %s", w.Code, w.Body)
	}
	if w := call("3.1", `{"kind":"changes","message":"msg_long","text":"`+long+`"}`); w.Code != 400 || !strings.Contains(w.Body.String(), "too long") {
		t.Fatalf("long changes: %d %s", w.Code, w.Body)
	}
}

// A card that gains a source between the read-back and the confirm is refused, as a press on a page that showed none is.

// armShown arms the read-back waiting on Admin's desk, as the call view does once Post has said it.
func armShown(ans *answers) bool {
	p, ok := ans.voice.peek(primaryAdminLogin, primaryAdminLogin)
	if !ok || !ans.voice.arm(primaryAdminLogin, primaryAdminLogin, p.ID) {
		return false
	}
	armedAgo(ans, 11*time.Second) // inside the 10-20 s window for a spoken confirm
	return true
}

// armedAgo moves the read-back's arm back in time.
func armedAgo(ans *answers, ago time.Duration) {
	ans.voice.mu.Lock()
	defer ans.voice.mu.Unlock()
	p := ans.voice.pending[voiceKey(primaryAdminLogin, primaryAdminLogin)]
	p.ArmedAt = time.Now().Add(-ago)
	ans.voice.pending[voiceKey(primaryAdminLogin, primaryAdminLogin)] = p
}

// Two open cards with the same title can't be told apart by a read-back: voice refuses both, a tap answers them.
func TestVoiceSameTitleNeedsATap(t *testing.T) {
	ctx := context.Background()
	st, _, call, said := voiceCardsFixture(t)
	p, _, err := st.cardPost(ctx, "3.1")
	if err != nil {
		t.Fatal(err)
	}
	p.TS, p.Feature, p.Task = "3.9", "va-twin", "va-twin"
	raw, _ := json.Marshal(p)
	if err := st.recordCard(ctx, "3.9", cardWrite{Action: "posted", Task: p.Task, Title: p.Title, Kind: "approval", Post: string(raw)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	said("msg_twin", "option two on which layout")
	if w := call("3.1", `{"kind":"choose","choice":"2","message":"msg_twin"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "same title") {
		t.Fatalf("a card with a twin by voice: %d %s", w.Code, w.Body)
	}
}

// Changes that say confirm or cancel can't be read back clearly; a new call drops the person's read-backs.
func TestVoiceChangesWithoutTheAskAndANewCallStartsClean(t *testing.T) {
	_, ans, call, said := voiceCardsFixture(t)
	said("msg_c", "change it")
	if w := call("3.1", `{"kind":"changes","message":"msg_c","text":"say confirm or cancel, then make it red"}`); w.Code != 400 {
		t.Fatalf("changes with the ask: %d %s", w.Code, w.Body)
	}
	if w := call("3.1", `{"kind":"changes","message":"msg_c","text":"make it red"}`); w.Code != 200 || !armShown(ans) {
		t.Fatalf("read-back: %d %s", w.Code, w.Body)
	}
	ans.voice.dropSender(primaryAdminLogin)
	if _, ok := ans.voice.peek(primaryAdminLogin, primaryAdminLogin); ok {
		t.Fatal("a new call kept the read-back")
	}
}

// A tap on Confirm answers the read-back shown, by its id, armed or not; an old id answers nothing.
func TestVoiceTapConfirm(t *testing.T) {
	ctx := context.Background()
	_, ans, call, said := voiceCardsFixture(t)
	said("msg_ask", "option two for the lantern")
	if w := call("3.1", `{"kind":"choose","choice":"2","message":"msg_ask"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	p, _ := ans.voice.peek(primaryAdminLogin, primaryAdminLogin)
	if _, ok := ans.voice.takeID(primaryAdminLogin, primaryAdminLogin, "old"); ok || cardClosed(t, ans, "3.1") {
		t.Fatal("an old id was taken")
	}
	pend, ok := ans.voice.takeID(primaryAdminLogin, primaryAdminLogin, p.ID)
	if !ok {
		t.Fatal("the shown id was not taken")
	}
	if got := ans.carryOut(ctx, primaryAdminLogin, primaryAdminLogin, pend, "tap", ""); !strings.HasPrefix(got, "Done: Picked option 2, Star lantern") || !cardClosed(t, ans, "3.1") {
		t.Fatalf("tap: %q", got)
	}
}

// shownID is the read-back the call view shows on Admin's desk, as it names it with his spoken words.
func shownID(ans *answers) string {
	p, _ := ans.voice.peek(primaryAdminLogin, primaryAdminLogin)
	return p.ID
}

// A spoken "confirm" counts only when its transcript reaches the page 10 to 25 s after the arm with nothing said in between, only for the
// read-back on screen when the person began to speak, and never from words said before a cancel or call end.
func TestVoiceConfirmWindowShownAndDrops(t *testing.T) {
	ctx := context.Background()
	_, ans, call, said := voiceCardsFixture(t)
	readback := func(id string) voicePending {
		said(id, "close the layout card")
		if w := call("3.1", `{"kind":"cancelled","message":"`+id+`"}`); w.Code != 200 {
			t.Fatalf("read-back: %d %s", w.Code, w.Body)
		}
		p, _ := ans.voice.peek(primaryAdminLogin, primaryAdminLogin)
		return p
	}
	setArmed := func(ago time.Duration) {
		ans.voice.mu.Lock()
		p := ans.voice.pending[voiceKey(primaryAdminLogin, primaryAdminLogin)]
		p.Armed, p.ArmedAt = true, time.Now().Add(-ago)
		ans.voice.pending[voiceKey(primaryAdminLogin, primaryAdminLogin)] = p
		ans.voice.mu.Unlock()
	}
	after := 11 * time.Second
	confirm := func(id, shown string) string {
		return ans.confirmByVoice(ctx, primaryAdminLogin, InboxLine{ID: id, Sender: primaryAdminLogin, Text: "confirm"}, shown, after)
	}
	p := readback("msg_1")
	setArmed(12 * time.Second)
	after = 9900 * time.Millisecond // the page saw it 9.9 s after the arm: before the countdown ends
	if got := confirm("c1", p.ID); !strings.Contains(got, "before the countdown ended") || cardClosed(t, ans, "3.1") {
		t.Fatalf("9.9 s after the arm: %q", got)
	}
	p = readback("msg_1b")
	setArmed(26 * time.Second)
	after = 25100 * time.Millisecond // 25.1 s: after the window (words begun at 17 s with the slowest transcript arrive by 24.7 s)
	if got := confirm("c1b", p.ID); !strings.Contains(got, "after its time") || cardClosed(t, ans, "3.1") {
		t.Fatalf("25.1 s after the arm: %q", got)
	}
	// anything said in between drops it: the confirm after it answers nothing
	p = readback("msg_1c")
	setArmed(11 * time.Second)
	after = 11 * time.Second
	if got := ans.confirmByVoice(ctx, primaryAdminLogin, InboxLine{ID: "c1c-hmm", Sender: primaryAdminLogin, Text: "hmm, wait"}, p.ID, after); !strings.Contains(got, "nothing was answered") {
		t.Fatalf("words in between: %q", got)
	}
	said("c1c", "confirm")
	if got := confirm("c1c", p.ID); got != "" || cardClosed(t, ans, "3.1") {
		t.Fatalf("a confirm after words in between: %q", got)
	}
	p = readback("msg_2")
	setArmed(11 * time.Second)
	if got := confirm("c2", "another"); !strings.Contains(got, "not on screen") || cardClosed(t, ans, "3.1") {
		t.Fatalf("another read-back on screen: %q", got)
	}
	// words said before a cancel propose nothing
	said("msg_3", "close the layout card")
	ans.voice.dropSender(primaryAdminLogin)
	if w := call("3.1", `{"kind":"cancelled","message":"msg_3"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "cancelled or ended") {
		t.Fatalf("a proposal from before the drop: %d %s", w.Code, w.Body)
	}
	time.Sleep(5 * time.Millisecond)
	p = readback("msg_4")
	setArmed(11 * time.Second)
	after = 10100 * time.Millisecond // 10.1 s after the arm: inside the window
	if got := confirm("c4", p.ID); !strings.HasPrefix(got, "Done: Closed") || !cardClosed(t, ans, "3.1") {
		t.Fatalf("10.1 s after the arm: %q", got)
	}
}

// A tap on Confirm answers the card and tells the desk what it did, as a spoken confirm does.
func TestVoiceTappedConfirmReachesTheDesk(t *testing.T) {
	ctx := context.Background()
	st, ans, call, said := voiceCardsFixture(t)
	s := newServer(config{alertsPath: filepath.Join(t.TempDir(), "tasks.db")})
	s.cfg.store, s.cfg.answers = st, ans
	h := s.factoryRoutes(s.routes())
	said("msg_ask", "option two for the lantern")
	if w := call("3.1", `{"kind":"choose","choice":"2","message":"msg_ask"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	w := factoryTestCall(h, "POST", "/voice/pending/confirm", `{"id":"`+shownID(ans)+`"}`, factoryAdminUser)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Done: Picked option 2, Star lantern") || !cardClosed(t, ans, "3.1") {
		t.Fatalf("tap: %d %s", w.Code, w.Body)
	}
	lines, err := st.messagesWhere(ctx, "desk = ?", primaryAdminLogin)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(lines, func(m storedMessage) bool {
		return m.Sender == deskLinesSender && strings.Contains(m.Text, "tapped Confirm") && strings.Contains(m.Text, "Done: Picked option 2, Star lantern")
	}) {
		t.Fatal("the desk was not told what the tap did")
	}
}

// Only the person's latest spoken message becomes a read-back: a "no" said while the desk worked on the request stops
// it; and a drop between the check and the keeping wins.
func TestVoiceReadBackOnlyForTheLatestWords(t *testing.T) {
	_, ans, call, said := voiceCardsFixture(t)
	said("msg_ask", "close the layout card")
	said("msg_no", "no")
	if w := call("3.1", `{"kind":"cancelled","message":"msg_ask"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "said more since") {
		t.Fatalf("a read-back after more words: %d %s", w.Code, w.Body)
	}
	said("msg_ask2", "close the layout card")
	ans.voice.dropSender(primaryAdminLogin)
	if why := ans.voice.put(primaryAdminLogin, primaryAdminLogin, voicePending{voiceProof: voiceProof{RequestID: "msg_ask2"}}, time.Now().Add(-time.Second)); !strings.Contains(why, "cancelled or ended") {
		t.Fatalf("kept after a drop: %q", why)
	}
}

// "test" turns spoken confirm on for test logins only: the staging check, while production stays off.

// With the switch off (the default), only a tap answers: a spoken "confirm" is refused, and the read-back asks for a tap.
func TestVoiceSpokenConfirmOff(t *testing.T) {
	ctx := context.Background()
	_, ans, call, said := voiceCardsFixture(t)
	t.Setenv("FRONTDESK_VOICE_SPOKEN_CONFIRM", "")
	said("msg_ask", "option two for the lantern")
	w := call("3.1", `{"kind":"choose","choice":"2","message":"msg_ask"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Tap Confirm on screen.") {
		t.Fatalf("read-back: %d %s", w.Code, w.Body)
	}
	if !armShown(ans) {
		t.Fatal("arm")
	}
	if got := ans.confirmByVoice(ctx, primaryAdminLogin, InboxLine{ID: "msg_c", Sender: primaryAdminLogin, Text: "confirm"}, shownID(ans), 11*time.Second); !strings.Contains(got, "tap Confirm on screen") || cardClosed(t, ans, "3.1") {
		t.Fatalf("spoken confirm with the switch off: %q", got)
	}
	// the read-back stays for the tap it asks for
	if _, ok := ans.voice.peek(primaryAdminLogin, primaryAdminLogin); !ok {
		t.Fatal("a spoken confirm with the switch off took the read-back away")
	}
}

// ask keeps a card's --why category on its post, which voice reads; the recommendation's reason stays apart.
func TestAskKeepsWhoDecides(t *testing.T) {
	t.Setenv("FRONTDESK_VOICE_FACE_ID", "") // today's rule: money and the rest stay a tap
	p := newPost("1.1", askFlags{why: "money", recommend: []string{"1", "Test card for the voice check."}}, "t", "note", nil, nil)
	raw, _ := json.Marshal(p)
	var got postLine
	if err := json.Unmarshal(raw, &got); err != nil || got.Decides != "money" || got.Why != "Test card for the voice check." {
		t.Fatalf("post: %s", raw)
	}
	if voiceTapOnly(got, "approve", "") == "" {
		t.Fatal("a money card is approvable by voice")
	}
}

// The page's own measure decides the 10 s: words begun just before the arm and slow to send never pass on the service's
// clock. The page's value is missing: nothing counts.
func TestVoiceConfirmUsesThePagesMeasure(t *testing.T) {
	ctx := context.Background()
	_, ans, call, said := voiceCardsFixture(t)
	said("msg_ask", "close the layout card")
	if w := call("3.1", `{"kind":"cancelled","message":"msg_ask"}`); w.Code != 200 || !armShown(ans) {
		t.Fatal(w.Code)
	}
	armedAgo(ans, 12*time.Second) // the service armed it 12 s ago, but the page saw the words 8 s after its arm
	if got := ans.confirmByVoice(ctx, primaryAdminLogin, InboxLine{ID: "c1", Sender: primaryAdminLogin, Text: "confirm"}, shownID(ans), 8*time.Second); !strings.Contains(got, "before the countdown ended") || cardClosed(t, ans, "3.1") {
		t.Fatalf("an early confirm sent late: %q", got)
	}
	said("msg_ask2", "close the layout card")
	if w := call("3.1", `{"kind":"cancelled","message":"msg_ask2"}`); w.Code != 200 || !armShown(ans) {
		t.Fatal(w.Code)
	}
	if got := ans.confirmByVoice(ctx, primaryAdminLogin, InboxLine{ID: "c2", Sender: primaryAdminLogin, Text: "confirm"}, shownID(ans), -1); !strings.Contains(got, "before the countdown ended") || cardClosed(t, ans, "3.1") {
		t.Fatalf("no page measure: %q", got)
	}
}

// A "confirm" outside its time keeps the read-back for the tap, and no later spoken confirm counts for it; a tap then still answers.
func TestVoiceMissedConfirmKeepsTheTap(t *testing.T) {
	ctx := context.Background()
	_, ans, call, said := voiceCardsFixture(t)
	said("msg_ask", "close the layout card")
	if w := call("3.1", `{"kind":"cancelled","message":"msg_ask"}`); w.Code != 200 || !armShown(ans) {
		t.Fatal(w.Code)
	}
	id := shownID(ans)
	if got := ans.confirmByVoice(ctx, primaryAdminLogin, InboxLine{ID: "c1", Sender: primaryAdminLogin, Text: "confirm"}, id, 5*time.Second); !strings.Contains(got, "before the countdown ended") || cardClosed(t, ans, "3.1") {
		t.Fatalf("early: %q", got)
	}
	if got := ans.confirmByVoice(ctx, primaryAdminLogin, InboxLine{ID: "c2", Sender: primaryAdminLogin, Text: "confirm"}, id, 12*time.Second); !strings.Contains(got, "spoken confirm already ended") || cardClosed(t, ans, "3.1") {
		t.Fatalf("a second spoken confirm: %q", got)
	}
	pend, ok := ans.voice.takeID(primaryAdminLogin, primaryAdminLogin, id)
	if !ok {
		t.Fatal("the read-back was not kept for the tap")
	}
	if got := ans.carryOut(ctx, primaryAdminLogin, primaryAdminLogin, pend, "tap", ""); !strings.HasPrefix(got, "Done: Closed") || !cardClosed(t, ans, "3.1") {
		t.Fatalf("tap: %q", got)
	}
}

// A spent read-back is never taken by a spoken confirm, even one that checked before it was spent.
func TestVoiceSpentIsNeverTakenBySpeech(t *testing.T) {
	_, ans, call, said := voiceCardsFixture(t)
	said("msg_ask", "close the layout card")
	if w := call("3.1", `{"kind":"cancelled","message":"msg_ask"}`); w.Code != 200 || !armShown(ans) {
		t.Fatal(w.Code)
	}
	id := shownID(ans)
	ans.voice.spend(primaryAdminLogin, primaryAdminLogin, id)
	if _, ok := ans.voice.takeSpoken(primaryAdminLogin, primaryAdminLogin, id); ok {
		t.Fatal("a spent read-back was taken by speech")
	}
	if _, ok := ans.voice.takeID(primaryAdminLogin, primaryAdminLogin, id); !ok {
		t.Fatal("the tap lost the spent read-back")
	}
}

// A phone or Mac key's spoken confirm does only what its signed tap may (no close, backlog or done; no tap-only card),
// and the service's own clock must agree the countdown ran: its stated measure alone is not enough.
func TestVoiceDeviceConfirmKeepsTheDeviceRules(t *testing.T) {
	ctx := context.Background()
	_, ans, call, said := voiceCardsFixture(t)
	said("msg_close", "close the layout card")
	if w := call("3.1", `{"kind":"cancelled","message":"msg_close"}`); w.Code != 200 || !armShown(ans) {
		t.Fatal(w.Code)
	}
	armedAgo(ans, 12*time.Second)
	device := InboxLine{ID: "c1", Sender: primaryAdminLogin, Text: "confirm", Device: true}
	if got := ans.confirmByVoice(ctx, primaryAdminLogin, device, shownID(ans), 12*time.Second); !strings.Contains(got, "by a tap") || cardClosed(t, ans, "3.1") {
		t.Fatalf("a device closing a card by voice: %q", got)
	}
	said("msg_change", "change the layout card")
	if w := call("3.1", `{"kind":"changes","message":"msg_change","text":"use bigger type"}`); w.Code != 200 || !armShown(ans) {
		t.Fatal(w.Code)
	}
	armedAgo(ans, time.Second) // the service armed it a second ago, whatever the device says
	device.ID = "c2"
	if got := ans.confirmByVoice(ctx, primaryAdminLogin, device, shownID(ans), 12*time.Second); !strings.Contains(got, "before the countdown ended") {
		t.Fatalf("a device's own measure alone, armed just now: %q", got)
	}
	said("msg_change2", "change the layout card")
	if w := call("3.1", `{"kind":"changes","message":"msg_change2","text":"use bigger type"}`); w.Code != 200 || !armShown(ans) {
		t.Fatal(w.Code)
	}
	armedAgo(ans, 12*time.Second)
	device.ID = "c3"
	if got := ans.confirmByVoice(ctx, primaryAdminLogin, device, shownID(ans), 12*time.Second); got == "" || strings.Contains(got, "Nothing was answered") || strings.Contains(got, "nothing was answered") {
		t.Fatalf("a device's timely confirm of changes: %q", got)
	}
}
