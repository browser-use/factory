package frontdesk

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Card answers by voice. A spoken
// message never answers a card by itself. One read-back at a time per person and desk, in three steps:
//  1. proposed: the desk answers a card naming the person's spoken message, as for a typed one; the service answers
//     nothing, keeps the action pending under a fresh id and returns its read-back (refused before this for a card that
//     only a tap or its passkey may approve, or whose title another open card shares).
//  2. shown: the call view shows the read-back with a big Confirm; after 2 s on screen it arms it by its id, once.
//  3. confirmed: a tap on Confirm (that id), or the person's next spoken message being "confirm" alone within
//     voiceConfirmFrom to voiceConfirmUntil after the arm, carries it out as that person through the path a press takes; any other spoken
//     message ends the spoken path (a spoken "cancel" drops the read-back), and the tap stays until it lapses.
// Ending the call, starting another or Cancel drops it; it lapses voicePendingTTL after step 1.

// voicePendingTTL bounds a read-back: the desk's reply, Post saying it, and the person's confirm all fit in it.
const voicePendingTTL = 60 * time.Second

// A spoken "confirm" counts only when its transcript reached the call page voiceConfirmFrom to voiceConfirmUntil after
// the page armed the read-back (the page measures it, so no sending delay counts as waiting). A transcript reaches the
// page after the words begin. The minimum delay allows in-flight transcripts to arrive. The page prompts for the word from 10 to 17 s, so voiceConfirmUntil leaves room for the
// slowest transcript of words begun at 17 s. voiceConfirmLate bounds the same on the service's clock, for words held on
// the way.
const (
	voiceConfirmFrom  = 10 * time.Second
	voiceConfirmUntil = 25 * time.Second
	voiceConfirmLate  = 35 * time.Second
)

// voiceSpokenConfirm is the service switch for a spoken "confirm" (FRONTDESK_VOICE_SPOKEN_CONFIRM): "on" for everyone,
// "test" only for test logins (the staging check; one service answers both gates), anything else off. Off, only a tap
// on Confirm answers a read-back.
func voiceSpokenConfirm(sender string) bool {
	switch env("FRONTDESK_VOICE_SPOKEN_CONFIRM", "") {
	case "on":
		return true
	}
	return false
}

// deviceMayConfirm is whether a phone or Mac key's spoken confirm may carry out pend: the kinds and cards its tap may.
func (a *answers) deviceMayConfirm(ctx context.Context, pend voicePending, sender string) bool {
	p, found, err := a.post(ctx, pend.Card)
	return err == nil && found && phoneKinds[pend.Kind] && voiceTapOnly(p, "approve", sender) == ""
}

// voiceChangesMax bounds changes asked for by voice, so the read-back says all of them.
const voiceChangesMax = 300

// voiceDecides are the card categories (ask --why) whose approval voice may carry out on a spoken confirm alone; every
// other one (money, message, delete, security, one-way) and a card that recorded none, such as one posted before
// categories were kept, also needs Face ID (voiceNeedsFaceID).
var voiceDecides = []string{"taste", "admin-word"}

// voiceProof is what a voice answer rests on, written on its ledger line.
type voiceProof struct {
	Request   string `json:"request"`    // the person's spoken words that asked for it, as transcribed
	RequestID string `json:"request_id"` // that spoken message
	Readback  string `json:"readback"`   // the read-back the service gave
	Confirm   string `json:"confirm"`    // the person's confirm, as transcribed
	ConfirmID string `json:"confirm_id"` // that spoken message
	Card      string `json:"card"`
	Title     string `json:"title"` // the card's title the read-back named
}

type voiceProofKey struct{}

func withVoiceProof(ctx context.Context, p voiceProof) context.Context {
	return context.WithValue(ctx, voiceProofKey{}, &p)
}

func voiceProofFrom(ctx context.Context) *voiceProof {
	p, _ := ctx.Value(voiceProofKey{}).(*voiceProof)
	return p
}

// voicePending is one read-back waiting for the person's confirm; each person has at most one per desk. It is armed once
// the call view has shown it and Post has finished saying it: a confirm before then, or after a newer read-back replaced
// the one the person heard, answers nothing.
type voicePending struct {
	voiceProof
	ID                 string // names this read-back to the call view, which arms it
	Kind, Choice, Text string
	At, ArmedAt        time.Time
	Armed              bool
	// Spent: the person said "confirm" outside its window; the read-back stays for the tap, and no later spoken confirm
	// counts for it
	Spent bool
	// Heard: a spoken confirm counted on a card that also needs Face ID or Touch ID; Post asks for it and confirms
	Heard bool
	// FaceID: the card needed Face ID or Touch ID when it was read back, for the call view (each answer checks it again)
	FaceID bool
}

// spend marks the person's read-back as past its spoken confirm, when it is still the one with this id.
func (v *voiceCards) spend(desk, sender, id string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if p, ok := v.pending[voiceKey(desk, sender)]; ok && p.ID == id {
		p.Spent = true
		v.pending[voiceKey(desk, sender)] = p
	}
}

// hear marks the person's read-back, when it is still the one with this id, as confirmed by voice and waiting for Face ID
// or Touch ID in Post (voiceNeedsFaceID); its spoken path ends, as after any spoken confirm.
func (v *voiceCards) hear(desk, sender, id, confirm, confirmID string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if p, ok := v.pending[voiceKey(desk, sender)]; ok && p.ID == id {
		p.Heard, p.Spent = true, true
		p.Confirm, p.ConfirmID = confirm, confirmID // for the ledger line, when Post's signed confirm carries it out
		v.pending[voiceKey(desk, sender)] = p
	}
}

// needsFaceID says whether carrying out pend takes Face ID or Touch ID in Post (voiceNeedsFaceID), from the card as it is
// now; a card that can't be read counts as needing it.
func (a *answers) needsFaceID(ctx context.Context, pend voicePending) bool {
	p, found, err := a.post(ctx, pend.Card)
	return err != nil || !found || voiceNeedsFaceID(p, pend.Kind)
}

type voiceCards struct {
	mu      sync.Mutex
	pending map[string]voicePending // by desk and sender
	// dropped is when each person last cancelled, ended or started a call: words said before it propose nothing
	dropped map[string]time.Time
	// last is each person's latest spoken message on a desk: only it may become a read-back
	last map[string]string
}

// spoke notes the person's latest spoken message on a desk; with endSpoken (words that are neither a confirm nor a
// refusal) it also ends the spoken path of their read-back there, in the same step, so no spoken confirm can take it in
// between, and returns that read-back.
func (v *voiceCards) spoke(desk, sender, id string, endSpoken bool) (voicePending, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.last == nil {
		v.last = map[string]string{}
	}
	v.last[voiceKey(desk, sender)] = id
	p, ok := v.pending[voiceKey(desk, sender)]
	if !endSpoken || !ok || time.Since(p.At) > voicePendingTTL {
		return voicePending{}, false
	}
	p.Spent = true
	v.pending[voiceKey(desk, sender)] = p
	return p, true
}

// markDropped notes that the person's read-backs were dropped now; the caller holds mu.
func (v *voiceCards) markDropped(sender string) {
	if v.dropped == nil {
		v.dropped = map[string]time.Time{}
	}
	v.dropped[sender] = time.Now()
}

func voiceKey(desk, sender string) string { return desk + "\x00" + sender }

// voiceShownMS is the shape of shown_ms: whole milliseconds, under 1000 s.
var voiceShownMS = regexp.MustCompile(`^[0-9]{1,6}$`)

// voicePendingID is the shape of a read-back's id (randomHex).
var voicePendingID = regexp.MustCompile(`^[0-9a-f]{8,64}$`)

// put keeps a read-back for the spoken message saidAt, unless, all under one lock, the person has said anything since or
// cancelled, ended or started a call since: then it returns why not.
func (v *voiceCards) put(desk, sender string, p voicePending, saidAt time.Time) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	switch {
	case v.dropped[sender].After(saidAt):
		return "the person cancelled or ended the call after saying it: ask the person again"
	case v.last[voiceKey(desk, sender)] != p.RequestID:
		return "the person has said more since: ask the person again"
	}
	if v.pending == nil {
		v.pending = map[string]voicePending{}
	}
	p.ID = randomHex()
	v.pending[voiceKey(desk, sender)] = p
	return ""
}

// take removes and returns the person's pending action on a desk; drop leaves it out of take's result as well.
func (v *voiceCards) take(desk, sender string) (voicePending, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, ok := v.pending[voiceKey(desk, sender)]
	delete(v.pending, voiceKey(desk, sender))
	return p, ok && time.Since(p.At) <= voicePendingTTL
}

// voiceWords is text as words, for comparing titles: lower case, letters and digits only.
func voiceWords(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}

// sameTitleOpen says whether another open card has this card's title, so a read-back could not tell them apart.
func (a *answers) sameTitleOpen(ctx context.Context, ts, title string) (bool, error) {
	rows, err := a.st.db.QueryContext(ctx, "SELECT post FROM cards WHERE answered_at = '' AND post != '' AND ts != ?", ts)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var raw string
		var p postLine
		if err := rows.Scan(&raw); err != nil {
			return false, err
		}
		if json.Unmarshal([]byte(raw), &p) == nil && voiceWords(voiceTitle(p)) == voiceWords(title) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// arm marks the person's read-back as said, when it is still the one pending (by its id); a read-back is armed once.
func (v *voiceCards) arm(desk, sender, id string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, ok := v.pending[voiceKey(desk, sender)]
	if !ok || time.Since(p.At) > voicePendingTTL || p.ID != id || p.Armed {
		return false
	}
	p.Armed, p.ArmedAt = true, time.Now()
	v.pending[voiceKey(desk, sender)] = p
	return true
}

// takeID removes and returns the person's read-back on a desk when it is still the one with this id.
func (v *voiceCards) takeID(desk, sender, id string) (voicePending, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, ok := v.pending[voiceKey(desk, sender)]
	if !ok || p.ID != id || time.Since(p.At) > voicePendingTTL {
		return voicePending{}, false
	}
	delete(v.pending, voiceKey(desk, sender))
	return p, true
}

// takeSpoken is takeID for a spoken confirm: under the same lock, the read-back must still be armed and not spent.
func (v *voiceCards) takeSpoken(desk, sender, id string) (voicePending, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, ok := v.pending[voiceKey(desk, sender)]
	if !ok || p.ID != id || !p.Armed || p.Spent || time.Since(p.At) > voicePendingTTL {
		return voicePending{}, false
	}
	delete(v.pending, voiceKey(desk, sender))
	return p, true
}

// dropSender drops the person's read-backs on every desk: a new call starts clean.
func (v *voiceCards) dropSender(sender string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.markDropped(sender)
	for k := range v.pending {
		if strings.HasSuffix(k, "\x00"+sender) {
			delete(v.pending, k)
		}
	}
}

func (v *voiceCards) peek(desk, sender string) (voicePending, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	p, ok := v.pending[voiceKey(desk, sender)]
	return p, ok && time.Since(p.At) <= voicePendingTTL
}

// voiceTapOnly says why a card can't take this action by voice or from Post, or "" when it can. who is the person or
// desk asking, for the Face ID switch (voiceFaceIDOn). A card it allows may still need Face ID (voiceNeedsFaceID).
func voiceTapOnly(p postLine, kind string, who string) string {
	if p.Passkey {
		return "this card needs the passkey on screen"
	}
	if p.StepUp != "" {
		return "this card is answered on exe.dev"
	}
	if kind != "approve" && kind != "choose" {
		return ""
	}
	if voiceNeedsFaceID(p, kind) && !voiceFaceIDOn(who) {
		return "approving this card needs a tap on screen"
	}
	return ""
}

// voiceNeedsFaceID says whether approving or choosing on the card by voice or from Post also takes Face ID or Touch ID in
// the person's Post app, so that only their face or finger approves it: every card but a taste or admin's-word one, such
// as a release, money, a customer message, a delete, security or a one-way step, and a card that recorded no category
// A passkey card never takes voice or Post (voiceTapOnly).
func voiceNeedsFaceID(p postLine, kind string) bool {
	if kind != "approve" && kind != "choose" {
		return false
	}
	return !slices.Contains(voiceDecides, p.Decides)
}

// voiceFaceIDOn is the service switch for cards that need Face ID (FRONTDESK_VOICE_FACE_ID): "on" for everyone, "test"
// only for test logins and desks (the staging check; one service answers both gates), anything else off. Off, voice and
// Post answer only taste and admin's-word cards, as before.
func voiceFaceIDOn(who string) bool {
	switch env("FRONTDESK_VOICE_FACE_ID", "") {
	case "on":
		return true
	}
	return false
}

// voiceTitle is how a read-back names the card.
func voiceTitle(p postLine) string {
	if t := strings.TrimSpace(p.Title); t != "" {
		return t
	}
	first, _, _ := strings.Cut(strings.TrimSpace(p.Note), "\n")
	return firstRunes(first, 80)
}

// voiceReadback is what Post says before the person confirms: the card's title and the action, with the option's label.
func voiceReadback(p postLine, kind, choice, text, sender string) string {
	title := voiceTitle(p)
	var ask string
	switch kind {
	case "approve":
		ask = fmt.Sprintf("Approve %q?", title)
	case "choose":
		ask = fmt.Sprintf("Pick option %s, %s, on %q?", choice, choiceLabel(p.Choices, choice), title)
	case "changes":
		ask = fmt.Sprintf("Ask for changes on %q: %s?", title, text) // whole: proposeByVoice bounds it
	case "backlog":
		ask = fmt.Sprintf("File %q as an issue and start its worker?", title)
	case "cancelled":
		ask = fmt.Sprintf("Close %q?", title)
	case "done":
		ask = fmt.Sprintf("Mark %q done?", title)
	}
	if !voiceSpokenConfirm(sender) {
		return ask + readbackTapOnly
	}
	return ask + readbackSpoken
}

// A read-back's last words, by which the voice seed knows one (voice_seed.go cardTurns).
const (
	readbackTapOnly = " Tap Confirm on screen."
	readbackSpoken  = " Tap Confirm, or say confirm when the countdown ends."
	// voiceTapLine starts the line the desk gets when the person tapped Confirm (factoryVoiceConfirm).
	voiceTapLine = "The person tapped Confirm on the card read back in the call."
)

// isVoiceReadback says whether a desk reply holds a read-back (or the earlier spoken-confirm form of one): one of its
// endings, with the desk's markdown emphasis, line breaks and case ignored. A desk that rephrases it is not caught here,
// which only leaves it in a later call's seed (voice_seed.go).
func isVoiceReadback(text string) bool {
	norm := func(t string) string {
		return strings.ToLower(strings.Join(strings.Fields(strings.NewReplacer("*", "", "_", "", "`", "").Replace(t)), " "))
	}
	text = norm(text)
	for _, end := range []string{readbackTapOnly, readbackSpoken, " Say confirm or cancel."} {
		if strings.Contains(text, norm(end)) {
			return true
		}
	}
	return false
}

// voiceConfirmWord reads the person's reply to a read-back: the word "confirm" alone (any case, with trailing
// punctuation) carries the action out; a short refusal (at most three words, one of cancel, no, not, stop, wait...)
// cancels it; anything else, Post's own read-back heard back included, is neither.
func voiceConfirmWord(text string) (confirm, cancel bool) {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && r != '\'' })
	refuse := []string{"cancel", "no", "not", "never", "stop", "don't", "dont", "wait", "nope"}
	if len(words) <= 3 && slices.ContainsFunc(words, func(w string) bool { return slices.Contains(refuse, w) }) {
		return false, true
	}
	return strings.EqualFold(strings.TrimRight(strings.TrimSpace(text), ".!?,;: "), "confirm"), false
}

func slicesContainAny(words []string, any ...string) bool {
	return slices.ContainsFunc(words, func(w string) bool { return slices.Contains(any, w) })
}

// voiceKinds are the card answers voice may ask for.
var voiceKinds = []string{"approve", "choose", "changes", "backlog", "cancelled", "done"}

// proposeByVoice keeps a desk's answer that names a spoken message pending, and returns the read-back the desk says.
func (a *answers) proposeByVoice(ctx context.Context, ts, kind, choice, text string, m storedMessage) (string, error) {
	if !slices.Contains(voiceKinds, kind) {
		return "", badAnswer("a voice call may approve, choose, ask for changes, backlog, close or mark done")
	}
	if time.Since(m.saidAt()) > 5*time.Minute {
		return "", &answerError{409, "the spoken words are over five minutes old: ask the person again"}
	}
	p, ok, err := a.post(ctx, ts)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", badAnswer("no such post")
	}
	if why := voiceTapOnly(p, kind, m.Sender); why != "" {
		return "", &answerError{409, why + ": tell the person, and show the card"}
	}
	switch same, err := a.sameTitleOpen(ctx, ts, voiceTitle(p)); {
	case err != nil:
		return "", err
	case same:
		return "", &answerError{409, "another open card has the same title, so a read-back could not tell them apart: this card needs a tap on screen"}
	}
	switch {
	case kind == "choose" && !slices.ContainsFunc(p.Choices, func(c [2]string) bool { return c[0] == choice }):
		return "", badAnswer("that post offers no such choice")
	case kind == "approve" && len(p.Choices) > 0:
		return "", badAnswer("this post needs one of its choices")
	case kind == "approve" && p.isTodo(), kind == "done" && !p.isTodo():
		return "", badAnswer("a to-do is marked done; any other card is approved or chosen")
	}
	if kind == "changes" {
		text = strings.TrimSpace(cmp.Or(text, m.Text))
	} else {
		text = firstRunes(m.Text, 500) // an approval's quote is what the person said
	}
	if kind == "changes" && text == "" {
		return "", badAnswer("say what should change")
	}
	if kind == "changes" && voiceWords(text) != "" && slicesContainAny(strings.Fields(voiceWords(text)), "confirm", "confirmed", "cancel") {
		return "", badAnswer("changes that say confirm or cancel can't be read back clearly: ask the person to type them on the card")
	}
	if kind == "changes" && len([]rune(text)) > voiceChangesMax {
		return "", badAnswer(fmt.Sprintf("changes over %d characters are too long to read back: ask the person to type them on the card", voiceChangesMax))
	}
	pend := voicePending{
		voiceProof: voiceProof{Request: firstRunes(m.Text, 500), RequestID: m.ID, Card: ts, Title: voiceTitle(p)},
		Kind:       kind, Choice: choice, Text: text, At: time.Now(), FaceID: voiceNeedsFaceID(p, kind),
	}
	pend.Readback = voiceReadback(p, kind, choice, text, m.Sender)
	if why := a.voice.put(m.Desk, m.Sender, pend, m.saidAt()); why != "" {
		return "", &answerError{409, why}
	}
	slog.Info("factory.voice_card_readback", "card", ts, "kind", kind, "choice", choice, "desk", m.Desk)
	return pend.Readback, nil
}

// confirmByVoice carries out the person's pending action when their spoken message confirms it, and says what happened
// for the desk to pass on; "" when nothing was pending. Any spoken message ends what was pending.
// shownAfter is how long after the page armed the read-back the confirm's transcript reached the page; -1 when the page
// sent none.
func (a *answers) confirmByVoice(ctx context.Context, desk string, line InboxLine, shown string, shownAfter time.Duration) string {
	confirm, cancel := voiceConfirmWord(line.Text)
	// other words end only the spoken path (nothing said in between): the card stays on screen for the tap until it
	// lapses
	ended, wasPending := a.voice.spoke(desk, line.Sender, line.ID, !confirm && !cancel)
	if !confirm && !cancel {
		if !wasPending {
			return ""
		}
		slog.Info("factory.voice_card_spoken_ended", "card", ended.Card)
		return fmt.Sprintf("Nothing was answered on %q by voice; it can still be answered with a tap on Confirm.", ended.Title)
	}
	user, _ := ctx.Value(gateUserKey{}).(gateUser)
	if confirm && user.App != "" {
		if p, ok := a.voice.peek(desk, line.Sender); ok {
			return fmt.Sprintf("Nothing was answered on %q yet: answer the card directly.", p.Title)
		}
		return ""
	}
	if confirm && !voiceSpokenConfirm(line.Sender) {
		// spoken confirm is off: the read-back stays on screen for the tap it asks for
		if p, ok := a.voice.peek(desk, line.Sender); ok {
			return fmt.Sprintf("Nothing was answered on %q yet: tap Confirm on screen.", p.Title)
		}
		return ""
	}
	if confirm {
		pend, ok := a.voice.peek(desk, line.Sender)
		if !ok {
			return ""
		}
		var why string
		switch {
		case shown != pend.ID:
			// the call view names the read-back that was on screen, armed, when the person began to speak
			why = "that card was not on screen when you spoke"
		case !pend.Armed:
			why = "the card was not on screen long enough yet"
		case pend.Spent:
			why = "its spoken confirm already ended"
		case shownAfter < voiceConfirmFrom:
			why = "the confirm came before the countdown ended"
		case shownAfter > voiceConfirmUntil || time.Since(pend.ArmedAt) > voiceConfirmLate:
			why = "the confirm came after its time"
		case line.Device && time.Since(pend.ArmedAt) < voiceConfirmFrom:
			// a device key's own measure is not taken alone: the service's clock must agree the countdown ran
			why = "the confirm came before the countdown ended"
		case line.Device && !a.deviceMayConfirm(ctx, pend, line.Sender):
			why = "Post on a phone or Mac can only approve, choose or ask for changes on this card by a tap"
		}
		if why == "" && a.needsFaceID(ctx, pend) {
			// the spoken confirm is heard, but only Face ID or Touch ID in Post carries it out: Post asks for it at once,
			// and its signed confirm takes the read-back (factoryVoiceConfirm); the web call has neither
			if !line.Device {
				a.voice.spend(desk, line.Sender, pend.ID)
				slog.Info("factory.voice_card_spoken_refused", "card", pend.Card, "why", "needs Face ID")
				return fmt.Sprintf("%q needs Face ID, so nothing was answered on it yet: confirm it in the Post app, or tap it in Factory.", pend.Title)
			}
			a.voice.hear(desk, line.Sender, pend.ID, firstRunes(line.Text, 100), line.ID)
			slog.Info("factory.voice_card_heard", "card", pend.Card)
			return fmt.Sprintf("Heard. Nothing is answered on %q until Face ID or Touch ID in Post signs it.", pend.Title)
		}
		if why != "" {
			// the read-back stays for the tap; no later spoken confirm counts for it
			a.voice.spend(desk, line.Sender, pend.ID)
			slog.Info("factory.voice_card_spoken_refused", "card", pend.Card, "why", why)
			return fmt.Sprintf("%s, so nothing was answered on %q yet. Tap Confirm on screen.", strings.ToUpper(why[:1])+why[1:], pend.Title)
		}
		if pend, ok = a.voice.takeSpoken(desk, line.Sender, pend.ID); !ok {
			return ""
		}
		return a.carryOut(ctx, desk, line.Sender, pend, firstRunes(line.Text, 100), line.ID)
	}
	if cancel {
		// the person called it off: the read-back goes, the tap with it
		pend, ok := a.voice.take(desk, line.Sender)
		if !ok {
			return ""
		}
		slog.Info("factory.voice_card_dropped", "card", pend.Card, "cancel", true)
		return fmt.Sprintf("Cancelled, so nothing was answered on %q.", pend.Title)
	}
	return ""
}

// carryOut answers the card as the person did by voice: confirm is their spoken word, or "tap" for the Confirm button.
func (a *answers) carryOut(ctx context.Context, desk, sender string, pend voicePending, confirm, confirmID string) string {
	proof := pend.voiceProof
	proof.Confirm, proof.ConfirmID = confirm, confirmID
	ctx = withCardPress(withVoiceProof(ctx, proof))
	// the card as it is now: still voice-answerable, and showing what was read back
	p, ok, err := a.post(ctx, pend.Card)
	if err != nil || !ok || voiceTapOnly(p, pend.Kind, sender) != "" {
		return fmt.Sprintf("Nothing was answered on %q: it can't be answered by voice now.", pend.Title)
	}
	if voiceNeedsFaceID(p, pend.Kind) && deviceProofFrom(ctx) == nil {
		return fmt.Sprintf("Nothing was answered on %q: it needs Face ID in the Post app, or a tap in Factory.", pend.Title)
	}

	summary, err := a.answerPost(ctx, pend.Kind, pend.Card, pend.Text, pend.Choice, sender, nil, "", "")
	if err != nil {
		slog.Info("factory.voice_card_refused", "card", pend.Card, "why", err.Error())
		return fmt.Sprintf("Nothing was answered on %q: %s.", pend.Title, strings.TrimSuffix(err.Error(), "."))
	}
	slog.Info("factory.voice_card_answer", "card", pend.Card, "kind", pend.Kind, "choice", pend.Choice, "desk", desk)
	if label := choiceLabel(p.Choices, pend.Choice); pend.Kind == "choose" && label != "" {
		summary = fmt.Sprintf("Picked option %s, %s", pend.Choice, label) // the person hears the option, not "Build 2"
	}
	return fmt.Sprintf("Done: %s on %q.", summary, pend.Title)
}

// choiceLabel is a choice's label as the card shows it, without its trade-off ("Grouped | easier to scan"), or "".
func choiceLabel(choices [][2]string, choice string) string {
	for _, c := range choices {
		if c[0] == choice {
			label, _, _ := strings.Cut(c[1], " | ")
			return strings.TrimSpace(label)
		}
	}
	return ""
}

// voicePendingView is a pending read-back as the call view shows it.
type voicePendingView struct {
	ID        string `json:"id"`
	RequestID string `json:"request_id"` // the spoken message it answers
	Spoken    bool   `json:"spoken"`     // a spoken "confirm" may answer it (voiceSpokenConfirm)
	Armed     bool   `json:"armed"`
	Spent     bool   `json:"spent,omitempty"`   // its spoken confirm ended (mistimed, or other words): only the tap answers now
	FaceID    bool   `json:"face_id,omitempty"` // carrying it out takes Face ID or Touch ID in Post (voiceNeedsFaceID)
	Heard     bool   `json:"heard,omitempty"`   // a spoken confirm counted: Post asks for Face ID or Touch ID now
	ArmedAt   string `json:"armed_at,omitempty"`
	Card      string `json:"card"`
	Title     string `json:"title"`
	Kind      string `json:"kind"`
	Choice    string `json:"choice,omitempty"`
	Readback  string `json:"readback"`
	ExpiresAt string `json:"expires_at"`
}

// voicePendingRead is GET /voice/pending: the viewer's read-back waiting on a desk, or null.
func (s *server) voicePendingRead(w http.ResponseWriter, r *http.Request) {
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	x, ok := s.resolveDesk(w, who, r.URL.Query().Get("desk"))
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	p, ok := s.cfg.answers.voice.peek(x.id, who)
	if !ok {
		respond(w, 200, map[string]any{"pending": nil})
		return
	}
	user, _ := gateUserFrom(r)
	view := voicePendingView{ID: p.ID, RequestID: p.RequestID, Spoken: user.App == "" && voiceSpokenConfirm(who), Armed: p.Armed, Spent: p.Spent, Card: p.Card, Title: p.Title, Kind: p.Kind, Choice: p.Choice,
		Readback: p.Readback, ExpiresAt: p.At.Add(voicePendingTTL).UTC().Format(time.RFC3339), Heard: p.Heard,
		FaceID: p.FaceID}
	if p.Armed {
		view.ArmedAt = p.ArmedAt.UTC().Format(time.RFC3339Nano)
	}
	respond(w, 200, map[string]any{"pending": view})
}

// factoryVoiceArm is POST /factory/voice/pending/arm {"id"}: the call view has shown this read-back for 2 s, so the
// person's next words may confirm it, for the next 10 seconds.
func (s *server) factoryVoiceArm(w http.ResponseWriter, r *http.Request) {
	if !factoryDesk(w, r) {
		return
	}
	fields := factoryBody(w, r, 1024, true, "id")
	if fields == nil {
		factoryError(w, 422, `body must be {"id"}`)
		return
	}
	person, _ := factorySender(r)
	x, ok := s.resolveDesk(w, person, r.URL.Query().Get("desk"))
	if !ok {
		return
	}
	if !s.cfg.answers.voice.arm(x.id, person, fields.text("id")) {
		factoryError(w, 409, "That read-back is no longer waiting")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// factoryVoiceConfirm is POST /factory/voice/pending/confirm {"id"}: the person tapped Confirm on the read-back shown.
func (s *server) factoryVoiceConfirm(w http.ResponseWriter, r *http.Request) {
	if !factoryDesk(w, r) {
		return
	}
	fields := factoryBody(w, r, 1024, true, "id")
	if fields == nil {
		factoryError(w, 422, `body must be {"id"}`)
		return
	}
	person, _ := factorySender(r)
	x, ok := s.resolveDesk(w, person, r.URL.Query().Get("desk"))
	if !ok {
		return
	}
	ctx := context.WithoutCancel(r.Context())
	user, _ := gateUserFrom(r)
	if shown, ok := s.cfg.answers.voice.peek(x.id, person); ok && shown.ID == fields.text("id") && !user.Voice && s.cfg.answers.needsFaceID(ctx, shown) {
		// the web call's tap signs nothing: a card that needs Face ID keeps its read-back for Post
		factoryError(w, 403, "This card needs Face ID: confirm it in the Post app, or tap it in Factory")
		return
	}
	pend, ok := s.cfg.answers.voice.takeID(x.id, person, fields.text("id"))
	if !ok {
		factoryError(w, 409, "That read-back is no longer waiting")
		return
	}
	if user.Voice {
		// the phone confirms only what it may answer directly: an approve, choice or changes on a card voice may approve;
		// the gate checked Face ID or Touch ID signed this confirm, which is what a card that needs it rests on
		if p, found, err := s.cfg.answers.post(ctx, pend.Card); err != nil || !found || !phoneKinds[pend.Kind] || voiceTapOnly(p, "approve", person) != "" {
			factoryError(w, 403, "Post on a phone or Mac can only approve, choose or ask for changes; do this in Factory")
			return
		}
		ctx = withDeviceProof(ctx, deviceProof{Device: user.DeviceKind + ": " + user.Device}) // the ledger line names the device
	}
	confirm, confirmID := "tap", ""
	if pend.Heard && user.Voice {
		// the person said "confirm" and Post's Face ID or Touch ID signed it: the ledger line keeps both
		confirm, confirmID = pend.Confirm, pend.ConfirmID
	}
	result := s.cfg.answers.carryOut(ctx, x.id, person, pend, confirm, confirmID)
	// the desk hears what a tap did, as it does for a spoken confirm, so Post can say it
	if s.cfg.store != nil {
		if err := s.cfg.store.addMessage(ctx, x.id, InboxLine{ID: newID(), At: time.Now().In(ist), Sender: deskLinesSender,
			Text: voiceTapLine + " The service already did this; tell them: " + result}); err != nil {
			slog.Error(fmt.Sprintf("tell desk %s of a tapped confirm: %v", x.id, err))
		}
	}
	factoryJSON(w, 200, map[string]string{"result": result})
}

// factoryVoiceCancel is POST /factory/voice/pending/cancel: the call ended, or the person tapped Cancel, so the
// read-back no longer stands.
func (s *server) factoryVoiceCancel(w http.ResponseWriter, r *http.Request) {
	if !factoryDesk(w, r) {
		return
	}
	person, _ := factorySender(r)
	x, ok := s.resolveDesk(w, person, r.URL.Query().Get("desk"))
	if !ok {
		return
	}
	s.cfg.answers.voice.mu.Lock()
	s.cfg.answers.voice.markDropped(person)
	s.cfg.answers.voice.mu.Unlock()
	if p, ok := s.cfg.answers.voice.take(x.id, person); ok {
		slog.Info("factory.voice_card_dropped", "card", p.Card, "cancel", true)
	}
	w.WriteHeader(http.StatusNoContent)
}
