package frontdesk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// The Front desk page lists every post ask (ask.go) sent to Admin that still waits for an answer, and answers it
// (answers.go). Admin sees and answers them all; a teammate those of the tasks their own desk asked for.

// Approval is one open post. ID is the post's id, seconds and microseconds as ask minted it.
type Approval struct {
	Shas      []string         `json:"shas,omitempty"`
	ID        string           `json:"id"`
	Passkey   bool             `json:"passkey,omitempty"`
	StepUp    string           `json:"step_up,omitempty"`
	Kind      string           `json:"kind"`            // approval, legacy ask, or todo without choices
	Drawn     bool             `json:"drawn,omitempty"` // its stored page is served from the post: GET /approvals/{ts}/page
	Title     string           `json:"title,omitempty"`
	Recommend string           `json:"recommend,omitempty"` // the number of the recommended choice
	Why       string           `json:"why,omitempty"`
	Feature   string           `json:"feature"`
	Task      string           `json:"task,omitempty"` // the task it belongs to, when the service has one
	Loop      string           `json:"loop,omitempty"` // the name of the asking desk when it is a further desk; not stored
	Desk      string           `json:"desk,omitempty"` // the asking desk's id, so the page shows a card on its desk; not stored
	Text      string           `json:"text"`
	At        time.Time        `json:"at"`
	Images    []TaskImage      `json:"images"`
	Explainer bool             `json:"explainer,omitempty"`
	Version   int              `json:"version,omitempty"` // which card of its task this is, from 1
	Changes   string           `json:"changes,omitempty"` // what changed since the version before
	Choices   []ApprovalChoice `json:"choices,omitempty"`
	Versions  []CardVersion    `json:"versions,omitempty"`  // the cards this one replaced, oldest first
	ChatFrom  string           `json:"chat_from,omitempty"` // who said the last word in the chat beside it: person or worker
	ChatAt    time.Time        `json:"chat_at,omitzero"`
	// ChangesRequested is set while a chat message points at this card; the card closes when its replacement is posted.
	ChangesRequested bool `json:"changes_requested,omitempty"`
	// Answer and AnsweredAt are set in the All list only: how the card was closed, and when.
	Answer     string    `json:"answer,omitempty"`
	AnsweredAt time.Time `json:"answered_at,omitzero"`
	// AnsweredBy is who answered, as the dashboard backend verified them; empty when that was not recorded. Choice is the
	// number they picked. ReplacedBy is the newer card of a replaced one.
	AnsweredBy string `json:"answered_by,omitempty"`
	Choice     string `json:"choice,omitempty"`
	ReplacedBy string `json:"replaced_by,omitempty"`
	// ApproveLabel is the text of the Approve button; empty shows Approve.
	ApproveLabel string `json:"approve_label,omitempty"`
	// VoiceDecides says voice and the Post apps may answer it (voiceTapOnly), approving some only with Face ID or Touch ID
	// (voiceNeedsFaceID): the app shows its buttons only then, and every answer is still checked.
	VoiceDecides bool `json:"voice_decides,omitempty"`
	// SharedWith is the teammate an admin handed it over to (share.go) and HandedBy that admin; HandOverBlocked is why it
	// can't be handed over.
	SharedWith      []string `json:"shared_with,omitempty"`
	HandedBy        string   `json:"handed_by,omitempty"`
	HandOverBlocked string   `json:"hand_over_blocked,omitempty"`
	// Waiting says the card counts as waiting on its viewer (waitsOn); not stored.
	Waiting      bool          `json:"waits_on_you,omitempty"`
	StepUpSource *stepUpSource `json:"step_up_source,omitempty"`
}

// ApprovalChoice is one Build button of a post that offers variants.
type ApprovalChoice struct {
	Letter string `json:"letter"`
	Label  string `json:"label"`
}

var slackTS = regexp.MustCompile(`^[0-9]{1,12}\.[0-9]{1,8}$`)

type postLine struct {
	Shas         []string    `json:"shas,omitempty"`
	Passkey      bool        `json:"passkey,omitempty"`
	StepUp       string      `json:"step_up,omitempty"`
	TS           string      `json:"ts"`
	Feature      string      `json:"feature"`
	Task         string      `json:"task"`
	Needs        bool        `json:"needs,omitempty"`
	Todo         bool        `json:"todo"`
	Title        string      `json:"title"`
	Recommend    string      `json:"recommend"`
	Why          string      `json:"why"`               // the recommendation's reason
	Decides      string      `json:"decides,omitempty"` // the --why category (ask --why): who decides
	Note         string      `json:"note"`
	Said         string      `json:"said"`
	Critical     bool        `json:"critical"`
	At           float64     `json:"at"`
	Images       []string    `json:"images"`
	Explainer    bool        `json:"explainer,omitempty"`
	Changes      string      `json:"changes"`
	Choices      [][2]string `json:"choices"`
	ApproveLabel string      `json:"approve_label"`
	Desk         string      `json:"desk,omitempty"`

	Page   string   `json:"page,omitempty"`
	Frame  string   `json:"frame,omitempty"`
	Words  []string `json:"words,omitempty"`
	Source string   `json:"source,omitempty"`

	StepUpSource *stepUpSource `json:"step_up_source,omitempty"`
}

// isTodo says whether the post is a to-do, whose one answer is Done; a --todo with choices is a decision.
func (p postLine) isTodo() bool { return p.Todo && len(p.Choices) == 0 }

// taskName is the name the post was filed under: its task, or its feature when it has none (older posts).
func (p postLine) taskName() string {
	if p.Task != "" {
		return p.Task
	}
	return p.Feature
}

// ledgerLine is the part of a ledger line that closes a post.
type ledgerLine struct {
	ApprovalStatement *approvalStatement `json:"approval_statement,omitempty"`
	ID                string             `json:"id"`
	Press             string             `json:"press"` // a stage line's press (stages.go)
	Revoked           string             `json:"revoked"`
	Sender            string             `json:"sender"`
	At                string             `json:"at"`
	SlackTS           string             `json:"slack_ts"`
	Scope             struct {
		Kind    string `json:"kind"`
		Feature string `json:"feature"`
		Choice  string `json:"choice"`
		Card    string `json:"card"`
	} `json:"scope"`
}

// ledgerAnswers reports whether the approvals ledger answers a post: a line naming it by its Slack ts or its scope card.
// The ledger is the record of an approver's word, so a post it answers is closed even when no click on the card recorded it.
// A teammate's scope card closes only a card they could answer themselves, which askedBy says.
func ledgerAnswers(lines []ledgerLine, p postLine, askedBy func(task, sender string) bool) (ledgerLine, bool) {
	for _, l := range lines {
		if p.Passkey && l.ApprovalStatement == nil {
			continue
		}
		if l.SlackTS == p.TS || l.Scope.Card == p.TS && (l.Sender == "" || isAdmin(l.Sender) || askedBy(p.taskName(), l.Sender)) {
			return l, true
		}
	}
	return ledgerLine{}, false
}

// openApprovals lists the posts no answer names, newest first.
func (s *server) openApprovals(ctx context.Context) []Approval {
	list := openApprovals(ctx, s.cfg.store)
	changed := map[string]bool{}
	if s.cfg.store != nil {
		err := s.cfg.store.readRows(ctx, `SELECT DISTINCT json_extract(line, '$.ref.card'), '' FROM messages
			WHERE json_extract(line, '$.ref.card') IS NOT NULL`, func(card, _ string) { changed[card] = true })
		if err != nil {
			slog.Error(fmt.Sprintf("cards with changes asked: %v", err))
		}
	}
	for i := range list {
		list[i].ChangesRequested = changed[list[i].ID]
	}
	return list
}

// openCards is the tasks that have a post open for Admin; it fails when a card read failed.
func openCards(ctx context.Context, st *store) (map[string]bool, error) {
	out := map[string]bool{}
	open, _, idx, ok := unansweredPosts(ctx, st)
	if !ok {
		return nil, errors.New("open cards read failed")
	}
	for _, p := range open {
		if id := idx.taskID(p.Task); id != "" {
			out[id] = true
		}
	}
	return out, nil
}

// openCardsByTask is each task's newest open card, with the fields a wait line shows: id, title and text.
func (s *store) openCardsByTask(ctx context.Context) map[string]Approval {
	out := map[string]Approval{}
	open, _, idx, _ := unansweredPosts(ctx, s)
	for _, p := range open {
		id := idx.taskID(p.Task)
		if c, ok := out[id]; id == "" || ok && !time.Unix(int64(p.At), 0).After(c.At) {
			continue
		}
		out[id] = Approval{ID: p.TS, Task: id, Title: p.Title, Text: p.Note, At: time.Unix(int64(p.At), 0).UTC()}
	}
	return out
}

// unansweredPosts is the posted cards no answer names, with every post and the index that resolved them; ok is false when
// a read failed, which it logs. It reads no images or chats, so a check for open cards stays cheap.
func unansweredPosts(ctx context.Context, st *store) (open, posts []postLine, idx cardIndex, ok bool) {
	if st == nil {
		return nil, nil, idx, false
	}
	ledger := st.ledgerLines(ctx)
	posts, err := cardPosts(ctx, st.db)
	if err != nil {
		slog.Error("open cards", "err", err)
		return nil, nil, idx, false
	}
	answered, err := st.cardAnswerRecords(ctx)
	if err != nil {
		slog.Error("open cards", "err", err)
		return nil, nil, idx, false
	}
	if idx, err = st.cardIndex(ctx); err != nil {
		slog.Error("open cards", "err", err)
		return nil, nil, idx, false
	}
	for _, p := range posts {
		if _, done := answered[p.TS]; p.TS == "" || done {
			continue
		}
		if _, ok := ledgerAnswers(ledger, p, func(task, sender string) bool { return idx.askedBy(st, task, sender) }); ok {
			continue
		}
		open = append(open, p)
	}
	return open, posts, idx, true
}

// openApprovals lists the posted cards no answer names, newest first, from the card records; with no store there are none.
func openApprovals(ctx context.Context, st *store) []Approval {
	open, posts, idx, ok := unansweredPosts(ctx, st)
	if !ok {
		return []Approval{}
	}
	st.withImages(ctx, &idx)
	numbers := idx.postNumbers(posts)
	out := []Approval{}
	for _, p := range open {
		out = append(out, cardOf(p, numbers, idx))
	}
	st.addCardChats(ctx, out, posts, numbers, idx)
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

// cardOf is one post as the page shows it.
func cardOf(p postLine, numbers map[string]int, idx cardIndex) Approval {
	a := Approval{ID: p.TS, Passkey: p.Passkey, StepUp: p.StepUp, StepUpSource: p.StepUpSource, Kind: "approval", Feature: p.Feature, Text: p.Note, Images: []TaskImage{},
		At: time.Unix(int64(p.At), 0).UTC()}
	if p.Passkey {
		a.Shas = p.Shas
	}
	a.Title = p.Title
	if p.isTodo() {
		a.Kind = "todo"
	} else if p.Needs {
		a.Kind = "ask"
	}
	a.Drawn = p.hasInlinePage()
	a.Recommend, a.Why, a.ApproveLabel = p.Recommend, p.Why, p.ApproveLabel
	for _, c := range p.Choices {
		a.Choices = append(a.Choices, ApprovalChoice{Letter: c[0], Label: c[1]})
	}
	a.Task = idx.taskID(p.Task)
	a.Desk = cmp.Or(p.Desk, idx.askers[idx.taskID(cmp.Or(a.Task, a.Feature))])
	a.VoiceDecides = voiceTapOnly(p, "approve", a.Desk) == ""
	a.Images = idx.imagesByID(p.Images)
	a.Explainer = p.Explainer
	a.Version, a.Changes = numbers[p.TS], p.Changes
	a.HandOverBlocked = p.handOverBlocked()
	if a.HandOverBlocked == "" { // a share from before hand-overs of a kind that stays with an admin counts for nothing
		a.SharedWith, a.HandedBy = idx.shares[p.TS], idx.handedBy[p.TS]
	}
	return a
}

// answerLine is the part of an answer log's line that says how a post was closed.
type answerLine struct {
	TS   string  `json:"ts"`
	Kind string  `json:"kind"`
	At   float64 `json:"at"`
	// from the card record only
	By     string `json:"-"`
	Sender string `json:"-"`
	Choice string `json:"-"`
}

// allCards is every post ever sent, newest first, each with its answer. A post that is not open and has no answer yet was
// approved in the ledger, and the sweep (answers.go) has not written that down yet.
func (s *server) allCards(ctx context.Context) []Approval {
	return allCardsOf(ctx, s.openApprovals(ctx), s.cfg.store, s.cfg.store.ledgerLines(ctx))
}

// allCardsOf is allCards from the card records, given the open cards. An answer recorded before the records kept who gave it
// takes them, and the choice, from the ledger line that names the card.
func allCardsOf(ctx context.Context, openList []Approval, st *store, ledger []ledgerLine) []Approval {
	open := map[string]Approval{}
	for _, a := range openList {
		open[a.ID] = a
	}
	out := []Approval{}
	if st == nil {
		return out
	}
	posts, err := cardPosts(ctx, st.db)
	if err != nil {
		slog.Error(fmt.Sprintf("all cards: %v", err))
		return out
	}
	answers, err := st.cardAnswerRecords(ctx)
	if err != nil {
		slog.Error(fmt.Sprintf("all cards: %v", err))
		return out
	}
	idx, err := st.cardIndex(ctx)
	if err != nil {
		slog.Error(fmt.Sprintf("all cards: %v", err))
		return out
	}
	st.withImages(ctx, &idx)
	numbers := idx.postNumbers(posts)
	byCard := map[string]ledgerLine{}
	for _, l := range ledger {
		if _, ok := byCard[l.SlackTS]; !ok && l.SlackTS != "" {
			byCard[l.SlackTS] = l
		}
	}
	answered := []Approval{}
	for _, p := range posts {
		if p.TS == "" {
			continue
		}
		if a, ok := open[p.TS]; ok {
			out = append(out, a)
			continue
		}
		a := cardOf(p, numbers, idx)
		a.Answer = "approved"
		l, ok := answers[p.TS]
		if ok {
			a.Answer = l.Kind
			if l.At > 0 {
				a.AnsweredAt = time.Unix(int64(l.At), 0).UTC()
			}
			if l.Kind == "replaced" {
				a.ReplacedBy = l.By
			}
		}
		a.AnsweredBy, a.Choice = l.Sender, l.Choice
		if e, found := byCard[p.TS]; a.AnsweredBy == "" && a.Answer == "approved" && found {
			a.AnsweredBy, a.Choice = e.Sender, cmp.Or(a.Choice, e.Scope.Choice)
		}
		answered = append(answered, a)
	}
	// the earlier versions and the chat, which an answered card shows read only
	st.addCardChats(ctx, answered, posts, numbers, idx)
	out = append(out, answered...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

// cardIndex holds what a card list reads from the store, in a fixed number of queries.
type cardIndex struct {
	tasks    map[string]string
	askers   map[string]string
	images   map[string]TaskImage
	shares   map[string][]string
	handedBy map[string]string
}

func (s *store) cardIndex(ctx context.Context) (cardIndex, error) {
	x := cardIndex{tasks: map[string]string{}, askers: map[string]string{}, images: map[string]TaskImage{}, shares: map[string][]string{}, handedBy: map[string]string{}}
	// Aliases load last, so an alias wins over a task of the same name, as in taskID.
	err := s.readRows(ctx, "SELECT id, id FROM tasks", func(k, v string) { x.tasks[k] = v })
	if err == nil {
		err = s.readRows(ctx, "SELECT alias, task_id FROM aliases", func(k, v string) { x.tasks[k] = v })
	}
	if err == nil {
		err = s.readRows(ctx, "SELECT task_id, asker FROM task_askers", func(k, v string) { x.askers[k] = v })
	}
	if err == nil {
		// one teammate a card: the newest row wins over a share from before hand-overs that named several (shareGrant)
		// the teammate and the admin come from the same row, so a hand-over replaced meanwhile can't mix them
		err = s.readRows(ctx, "SELECT ts, teammate || char(31) || shared_by FROM card_shares ORDER BY at, teammate", func(k, v string) {
			teammate, by, _ := strings.Cut(v, "\x1f")
			x.shares[k], x.handedBy[k] = []string{teammate}, by
		})
	}
	return x, err
}

// withImages adds every kept image to the index, which a card list numbers and shows posts by; a check for open cards
// needs none. A failed read keeps every card and shows each one without images.
func (s *store) withImages(ctx context.Context, x *cardIndex) {
	if err := s.readImages(ctx, x.images); err != nil {
		slog.Error(fmt.Sprintf("card images: %v", err))
		clear(x.images)
	}
}

// readImages adds every image the service keeps to images, by id.
func (s *store) readImages(ctx context.Context, images map[string]TaskImage) error {
	rows, err := s.db.QueryContext(ctx, "SELECT id, label, about, kind, type, at FROM task_images")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var im TaskImage
		var typ, at string
		if err := rows.Scan(&im.ID, &im.Label, &im.About, &im.Kind, &typ, &at); err != nil {
			return err
		}
		im.Media = imageTypes[typ]
		im.At, _ = parseStored(at)
		images[im.ID] = im
	}
	return rows.Err()
}

// readRows calls add with both columns of every row the query returns.
func (s *store) readRows(ctx context.Context, query string, add func(k, v string)) error {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return err
		}
		add(k, v)
	}
	return rows.Err()
}

// taskID is the task a name or alias stands for, or "" when the service has none.
func (x cardIndex) taskID(name string) string {
	return x.tasks[name]
}

// askedBy is store.askedBy from the index.
func (x cardIndex) askedBy(st *store, name, sender string) bool {
	own, ok := deskIDOf(sender)
	return ok && st.ownerOf(x.askers[x.taskID(name)]) == own
}

// imagesByID is the kept images with these ids, in the order given.
func (x cardIndex) imagesByID(ids []string) []TaskImage {
	out := []TaskImage{}
	for _, id := range ids {
		if im, ok := x.images[id]; ok && !im.At.IsZero() {
			out = append(out, im)
		}
	}
	return out
}

// postNumbers numbers each task's posts from 1, skipping a post whose images are all gone.
func (x cardIndex) postNumbers(posts []postLine) map[string]int {
	return cardNumbers(posts, func(name string) string {
		return cmp.Or(x.taskID(name), name)
	}, func(id string) bool {
		_, ok := x.images[id]
		return ok
	})
}

// taskID is the task a name or alias stands for, or "" when the service has none; it never creates one.
func (s *store) taskID(ctx context.Context, name string) string {
	var id string
	if s.db.QueryRowContext(ctx, "SELECT task_id FROM aliases WHERE alias = ?", name).Scan(&id) == nil {
		return id
	}
	if s.db.QueryRowContext(ctx, "SELECT id FROM tasks WHERE id = ?", name).Scan(&id) == nil {
		return id
	}
	return ""
}

// approvalsFor is the set of cards visible to this viewer.
func (s *server) approvalsFor(ctx context.Context, who string) []Approval {
	return s.cardsSeenBy(who, s.openApprovals(ctx))
}

func (s *server) cardsSeenBy(who string, list []Approval) []Approval {
	list = slices.DeleteFunc(list, func(a Approval) bool {
		if len(a.SharedWith) > 0 { // handed over: it left every other desk until it is answered or taken back (share.go)
			return !sharedAmong(a.SharedWith, who)
		}
		return !s.answerable(who, a.Desk)
	})
	for i := range list {
		list[i].Waiting = s.waitsOn(who, list[i])
	}
	return s.withLoops(list)
}

// waitsOn is the one rule behind every "waiting on you" count, on each page and the app badge: an admin, who is sent every
// desk's cards, counts his own desk's (and those of no known desk, which show there); anyone else is sent only cards that
// are theirs. A card handed over waits on its teammate alone.
func (s *server) waitsOn(who string, a Approval) bool {
	if len(a.SharedWith) > 0 {
		return sharedAmong(a.SharedWith, who)
	}
	if !isAdmin(who) {
		return true
	}
	own, _ := deskIDOf(who)
	if a.Desk == own {
		return true
	}
	_, known := s.desks.lookup(a.Desk)
	return !known
}

// waitingOn is how many open cards wait on a viewer: the number on their app badge.
func (s *server) waitingOn(ctx context.Context, who string) int {
	n := 0
	for _, a := range s.approvalsFor(ctx, who) {
		if a.Waiting {
			n++
		}
	}
	return n
}

// withLoops names each card's loop when its asking desk is a further desk.
func (s *server) withLoops(list []Approval) []Approval {
	for i := range list {
		list[i].Loop = s.desks.loopOf(list[i].Desk)
	}
	return list
}

// answerableBy says whether a card of this task is this viewer's to answer: every card is an admin's, and a teammate's are
// those of the tasks their own desk asked for.
func (s *server) answerableBy(ctx context.Context, who, task string) bool {
	asker, err := s.cfg.store.askerOfStrict(ctx, task)
	return err == nil && s.answerable(who, asker)
}

// answerable is answerableBy for a task whose asker is already read.
func (s *server) answerable(who, asker string) bool {
	if isAdmin(who) {
		return true
	}
	own, ok := deskIDOf(who)
	return ok && s.desks.owns(who, own) && s.cfg.store.ownerOf(asker) == own
}

func (s *server) cardRef(ctx context.Context, a Approval, dir string) (*CardRef, error) {
	title, _, _ := strings.Cut(strings.TrimSpace(a.Text), "\n")
	if a.Title != "" {
		title = a.Title
	}
	ref := &CardRef{Card: a.ID, Task: a.Task, Title: title, Note: a.Text, Files: []string{}}
	if s.cfg.store == nil {
		return ref, nil
	}
	_ = s.cfg.store.db.QueryRowContext(ctx, "SELECT session FROM tasks WHERE id = ?", a.Task).Scan(&ref.Session)
	for _, image := range a.Images {
		data, err := s.cfg.store.blobs.get(imageKey(image.ID))
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		typ, _ := s.cfg.store.imageType(ctx, image.ID)
		ext := cardMediaExtension(image.Media, typ)
		path := filepath.Join(dir, fmt.Sprintf("card-%d%s", len(ref.Files), ext))
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return nil, err
		}
		ref.Files = append(ref.Files, path)
	}
	return ref, nil
}

func cardMediaExtension(media, contentType string) string {
	typ, _, _ := strings.Cut(contentType, ";")
	switch strings.TrimSpace(strings.ToLower(typ)) {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "application/pdf":
		return ".pdf"
	case "text/html":
		return ".html"
	}
	switch media {
	case "image":
		return ".img"
	case "video":
		return ".video"
	case "pdf":
		return ".pdf"
	case "html":
		return ".html"
	default:
		return ".bin"
	}
}

func (s *server) waitingApprovals(ctx context.Context, who string) []Approval {
	return slices.DeleteFunc(s.approvalsFor(ctx, who), func(a Approval) bool { return !a.Waiting })
}

func (s *server) listApprovals(w http.ResponseWriter, r *http.Request) {
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	var list []Approval
	if r.URL.Query().Get("waiting") == "1" { // only the cards waiting on the viewer (a device key's read, factory_reads.go)
		list = s.waitingApprovals(r.Context(), who)
	} else {
		list = s.approvalsFor(r.Context(), who)
	}
	respond(w, 200, map[string]any{"as_of": time.Now().UTC(), "approvals": list})
}

func (s *server) listAllCards(w http.ResponseWriter, r *http.Request) {
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	// every signed-in member reads every answered card; an open one is listed only for who may answer it
	list := slices.DeleteFunc(s.allCards(r.Context()), func(a Approval) bool {
		return a.Answer == "" && !s.answerable(who, a.Desk) && !sharedAmong(a.SharedWith, who)
	})
	respond(w, 200, map[string]any{"as_of": time.Now().UTC(), "approvals": s.withLoops(list)})
}

type cardPressKey struct{}

func withCardPress(ctx context.Context) context.Context {
	return context.WithValue(ctx, cardPressKey{}, true)
}

func cardPressFrom(ctx context.Context) bool {
	pressed, _ := ctx.Value(cardPressKey{}).(bool)
	return pressed
}

func (s *server) answerApproval(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sender            string             `json:"sender"`
		Kind              string             `json:"kind"`
		Text              string             `json:"text"`
		Choice            string             `json:"choice"`
		ApprovalStatement *approvalStatement `json:"approval_statement"`
		// Device names the phone a gate-checked, Face ID signed answer came from (factory_writes.go)
		Device string `json:"device"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		failApprovalAnswer(w, 400, "invalid approval answer body")
		return
	}
	ts := r.PathValue("ts")
	switch {
	case !s.desks.mayAct(body.Sender):
		failApprovalAnswer(w, 403, "this sender cannot answer")
		return
	case !slackTS.MatchString(ts):
		failApprovalAnswer(w, 400, "not a post")
		return
	case !s.mayAnswerCard(context.WithoutCancel(r.Context()), body.Sender, ts):
		failApprovalAnswer(w, 403, "this sender cannot answer")
		return
	case !slices.Contains([]string{"approve", "changes", "backlog", "choose", "done", "cancelled"}, body.Kind):
		failApprovalAnswer(w, 400, "kind must be approve, changes, backlog, choose, done or cancelled")
		return
	case len(body.Text) > maxText:
		failApprovalAnswer(w, 413, "text is too long")
		return
	}
	ctx := context.WithoutCancel(r.Context())
	if body.Device != "" {
		p, ok, err := s.cfg.answers.post(ctx, ts)
		user, _ := gateUserFrom(r)
		if user.App != "" && !ok && err == nil {
			failApprovalAnswer(w, 404, "Approval not found")
			return
		}
		appPasskey := user.App == "act" && p.Passkey && body.ApprovalStatement != nil && (body.Kind == "approve" || body.Kind == "choose")
		if err != nil || !ok || !phoneKinds[body.Kind] ||
			(!appPasskey && (body.ApprovalStatement != nil || voiceTapOnly(p, "approve", body.Sender) != "")) {
			if user.App != "" {
				failApprovalAnswer(w, 403, "Answer this card in Factory")
				return
			}
			failApprovalAnswer(w, 403, "answer this card in Factory")
			return
		}
		ctx = withDeviceProof(ctx, deviceProof{Device: body.Device})
	}
	// A press here can authorize scopes that a word in chat cannot.
	summary, err := s.cfg.answers.answerWithStatement(withCardPress(ctx), body.Kind, ts, body.Text, body.Choice, body.Sender, body.ApprovalStatement)
	respondAnswer(w, ts, summary, err)
}

// respondAnswer is the reply to an answer: what the card now says, 400 or 409 when it was refused, 502 when it failed.
func respondAnswer(w http.ResponseWriter, ts, summary string, err error) {
	var refused *answerError
	switch {
	case err == nil:
		respond(w, 200, map[string]any{"ok": true, "ts": ts, "answered": summary})
	case errors.As(err, &refused):
		failApprovalAnswer(w, refused.code, refused.msg)
	default:
		slog.Error(fmt.Sprintf("answer %s: %v", ts, err))
		failApprovalAnswer(w, 502, "the answer was not recorded")
	}
}

func failApprovalAnswer(w http.ResponseWriter, code int, msg string) {
	respond(w, code, map[string]string{"detail": msg})
}
