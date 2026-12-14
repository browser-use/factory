package frontdesk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// card_shares is who an admin handed a card over to: that one teammate answers that one card as he can, nothing else, and
// the card leaves every other desk's list until it is answered or taken back.
const shareSchema = `
CREATE TABLE IF NOT EXISTS card_shares (
	id        TEXT NOT NULL, -- the grant, named on the ledger line of the answer it allowed
	ts        TEXT NOT NULL, -- the card
	teammate  TEXT NOT NULL, -- the teammate's verified sender (their email)
	shared_by TEXT NOT NULL,
	at        TEXT NOT NULL,
	PRIMARY KEY (ts, teammate)
);`

// shares is a card's grants: each teammate it is shared with, the id of the grant that lets them answer it, and the admin
// who shared it.
func (s *store) shares(ctx context.Context, ts string) ([][3]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT teammate, id, shared_by FROM card_shares WHERE ts = ? ORDER BY at, teammate`, ts)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out [][3]string
	for rows.Next() {
		var t, id, by string
		if err := rows.Scan(&t, &id, &by); err != nil {
			return nil, err
		}
		out = append(out, [3]string{t, id, by})
	}
	return out, rows.Err()
}

// sharedWith is the teammates a card is shared with; none when they can't be read.
func (s *store) sharedWith(ctx context.Context, ts string) []string {
	list, _ := s.shares(ctx, ts)
	var out []string
	for _, g := range list {
		out = append(out, g[0])
	}
	return out
}

// shareGrant is the grant that lets this sender answer this card and the admin who handed it over, or "" when there is
// none (compared by desk id, so an email's case doesn't matter). A card of a kind that stays with an admin has none, even
// when a share from before hand-overs names it.
func (s *store) shareGrant(ctx context.Context, p postLine, sender string) (grant, by string) {
	if s == nil || p.handOverBlocked() != "" {
		return "", ""
	}
	ts := p.TS
	id, ok := deskIDOf(sender)
	if !ok || id == primaryAdminLogin {
		return "", ""
	}
	// only the newest row counts: a share from before hand-overs may name several teammates
	list, _ := s.shares(ctx, ts)
	if len(list) == 0 {
		return "", ""
	}
	if g := list[len(list)-1]; func() bool { tid, _ := deskIDOf(g[0]); return tid == id }() {
		return g[1], g[2]
	}
	return "", ""
}

// sharedAmong says whether a card shared with these teammates is shared with this sender, as shareGrant compares them.
func sharedAmong(teammates []string, sender string) bool {
	id, ok := deskIDOf(sender)
	return ok && id != primaryAdminLogin && slices.ContainsFunc(teammates, func(t string) bool {
		tid, _ := deskIDOf(t)
		return tid == id
	})
}

// sharedTo says whether this card is handed over to this sender.
func (s *store) sharedTo(ctx context.Context, p postLine, sender string) bool {
	grant, _ := s.shareGrant(ctx, p, sender)
	return grant != ""
}

// handOver records that an admin handed a card over to one teammate, in place of any earlier hand-over of it.
func (s *store) handOver(ctx context.Context, ts, by, teammate string) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM card_shares WHERE ts = ? AND teammate != ?`, ts, teammate); err != nil {
		return err
	}
	at := time.Now().In(ist).Format(time.RFC3339)
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO card_shares (id, ts, teammate, shared_by, at) VALUES (?, ?, ?, ?, ?)`,
		randomHex(), ts, teammate, by, at); err != nil {
		return err
	}
	return tx.Commit()
}

// takeBack ends a card's hand-over: it is back on its own desk.
func (s *store) takeBack(ctx context.Context, ts string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM card_shares WHERE ts = ?`, ts)
	return err
}

// keptKinds are the --why kinds a teammate's word never decides (AGENTS.md, Who decides), with the reason the card shows.
var keptKinds = map[string]string{
	"message":    "Customer messages stay with you",
	"money":      "Money cards stay with you",
	"delete":     "Deletes stay with you",
	"security":   "Security cards stay with you",
	"one-way":    "One-way steps stay with you",
	"admin-word": "Cards that need an admin stay with you",
}

// handOverBlocked is why a card stays with the admin who holds it, or "" when it can be handed over: releases, passkey and
// exe.dev sign-ins, data erasure, staged roll-outs and the kinds only an admin decides.
func (p postLine) handOverBlocked() string {
	switch {
	case p.Passkey:
		return "Passkey cards stay with you"
	case p.StepUp != "":
		return "exe.dev sign-ins stay with you"
	}
	return keptKinds[p.Decides]
}

// teammateEmail is the registered email of a teammate's desk, named by its email or its desk id (as GET /desks lists it);
// "" when there is no such desk.
func (d *desks) teammateEmail(sender string) string {
	id, ok := deskIDOf(sender)
	if !strings.Contains(sender, "@") {
		id, ok = strings.ToLower(sender), deskName.MatchString(strings.ToLower(sender))
	}
	if !ok || id == primaryAdminLogin {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if i := d.find(id); i >= 0 && wordCounts(d.records[i].Email) &&
		(!strings.Contains(sender, "@") || strings.EqualFold(d.records[i].Email, strings.TrimSpace(sender))) {
		return d.records[i].Email
	}
	return ""
}

// shareCard is POST /approvals/{ts}/share {"sender", "teammates": [one email or desk id]}: an admin hands a card over to a
// teammate who has a desk and may see its task. The card leaves the admin's desk and waits on that teammate alone; it reaches
// their daily Slack thread (teammate_thread.go). A kind only an admin decides is refused (handOverBlocked).
func (s *server) shareCard(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sender    string   `json:"sender"`
		Teammates []string `json:"teammates"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		fail(w, 400, "body must be {\"sender\", \"teammates\"}")
		return
	}
	if len(body.Teammates) != 1 {
		fail(w, 400, "name one teammate")
		return
	}
	ctx := context.WithoutCancel(r.Context())
	ts := r.PathValue("ts")
	p, ok := s.handOverCard(ctx, w, ts, body.Sender)
	if !ok {
		return
	}
	if why := p.handOverBlocked(); why != "" {
		fail(w, 409, why)
		return
	}
	teammate := strings.TrimSpace(body.Teammates[0])
	switch {
	case s.desks.teammateEmail(teammate) == "":
		fail(w, 400, fmt.Sprintf("%q is not a teammate with a desk", teammate))
		return
	default:
		teammate = s.desks.teammateEmail(teammate)
		if !s.seesTask(ctx, teammate, p.taskName()) {
			fail(w, 403, "this card's task is not one that teammate may see")
			return
		}
	}
	if err := s.cfg.store.handOver(ctx, ts, body.Sender, teammate); err != nil {
		fail(w, 502, "the hand-over was not recorded")
		return
	}
	respond(w, 200, map[string]any{"ok": true, "ts": ts, "shared_with": s.cfg.store.sharedWith(ctx, ts)})
}

// takeBackCard is POST /approvals/{ts}/take-back {"sender"}: an admin, or the test login that handed it over, takes an open
// card back onto its own desk.
func (s *server) takeBackCard(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sender string `json:"sender"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		fail(w, 400, "body must be {\"sender\"}")
		return
	}
	ctx := context.WithoutCancel(r.Context())
	ts := r.PathValue("ts")
	if _, ok := s.handOverCard(ctx, w, ts, body.Sender); !ok {
		return
	}
	if err := s.cfg.store.takeBack(ctx, ts); err != nil {
		fail(w, 502, "the card was not taken back")
		return
	}
	respond(w, 200, map[string]any{"ok": true, "ts": ts})
}

// handOverCard verifies that an admin can hand over or take back the open card.
func (s *server) handOverCard(ctx context.Context, w http.ResponseWriter, ts, sender string) (postLine, bool) {
	switch {
	case !isAdmin(sender):
		fail(w, 403, "only an admin can hand over a card")
		return postLine{}, false
	case !slackTS.MatchString(ts):
		fail(w, 400, "not a post")
		return postLine{}, false
	case s.cfg.store == nil:
		fail(w, 503, "no store")
		return postLine{}, false
	}
	p, found, err := s.cfg.answers.post(ctx, ts)
	switch {
	case err != nil:
		fail(w, 502, "the card could not be read")
		return postLine{}, false
	case !found:
		fail(w, 404, "no such card")
		return postLine{}, false
	case !s.seesTask(ctx, sender, p.taskName()):
		fail(w, 403, "this card is not visible to you")
		return postLine{}, false
	}
	if done, err := s.cfg.answers.closedIDs(ctx); err != nil || done[ts] {
		fail(w, 409, "this card is already answered")
		return postLine{}, false
	}
	return p, true
}

func firstLine(s string) string { l, _, _ := strings.Cut(strings.TrimSpace(s), "\n"); return l }
