package frontdesk

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const askUsage = `frontdesk-service ask [--fyi [--live] | --todo] [--critical] [--why <category>] [--title "<plain words>"] [--preview] [--task <id>] [--reviewed <note>]... [--choices "1: <label> | <trade-off>" "2: <label> | <trade-off>"...] [--recommend <number> "<why>"] [--quote "<text>"] [--replaces <ts> --changes "<line>"]... [--passkey] [--keep] <feature> "<what to look at>" <file>...

A card on the Front desk page, for the person whose desk asked for the task (otherwise Admin) (images, videos, PDFs and HTML pages), with its options, and a notification for it. Every card also has File as an issue (files a todo Factory Issue whose worker starts in priority order, never an approval) and Close (a cancelled answer: the card closes and its owner and worker are told not to proceed). It prints the card's id.

Every card but --fyi can carry one self-contained HTML page, shown above its options or a to-do's Done; make it with frontdesk-service card-page <spec.json> <out.html> (card-page -h), which draws it in the card look. A card with --quote carries none: card-page shows that text exactly. Only --fyi carries a PDF. Without a page, ask calls card-page at post time with the fields below. The question is --title; the note is its lead, in Markdown; the options are --choices, two to nine, each "<n>: <label> | <one line of trade-off>", numbered 1, 2, 3... in order so the keys 1 to 9 press them; and --recommend <number> "<why>" names one option. Without --recommend, option 1 is recommended with no reason. A card without --choices has one option, 1 Approve. The recommended button is the primary one. A choice is recorded as an approval whose quote is "Build 2" and whose scope has choice "2". --quote "<text>" shows text exactly as written, such as a message to send. Attachments on a generated page sit above the options, captioned by file name.
--preview marks the posted files for link previews: Slack then shows --title (needed), the kind and the date with a picture to anyone with the link; the page stays behind sign-in. The rule refuses it for customer and sales tasks, test desks, a task with no asker, and a title naming an email, a domain or an amount, and the card is still posted (frontdesk-service preview marks a page later).
--critical is the only post allowed while ~/factory-notes/factory-switch.json says off: for a critical production or security issue.
--passkey requires Admin to approve or choose on the dashboard with a passkey. A decision card on Admin's desk with --why money, delete, security, one-way or admin-word gets it without the flag.
--step-up <integration>@<vm> puts an exe.dev approval on a --todo without --choices. The button gets a fresh link, or closes the card if exe.dev already approved it. Once its exe.dev wait returns, the worker can still close it with answer done <ts> -text "<what exe.dev approved, e.g. for 1 hour>" (no -message needed), or answer resolved if it no longer needs it.
--fyi is information, not a card: a message in the task's thread with its note (at most 1500 characters are kept) and files (PDFs, Markdown and text too), where a click opens them (a proposal is one decision card with its page). --live marks a production report. An --fyi with --task is that task's result and is pushed (kind done), as is --critical; none makes a bell item. It takes no --choices, --replaces or --keep.
--todo is a thing only the person can do (a check, a sign-in): one Done button. --title "<plain words>" names the card. A --todo with --choices is a decision card.
--why <category> names who decides: taste, message, money, delete, security, one-way or admin-word. A decision card without --why uses taste.
Answers go to the session that owns the task; an Internal dashboard task's answer goes to its inbox.

Without --title, a decision card or to-do uses the note’s first line, up to 70 characters. A decision card may carry one HTML page and --fyi any number, each one self-contained file (inline CSS, images as data: URIs, no scripts, no network), such as a report from ~/factory-live/templates/artifacts/. Every HTML page posted, drawn or attached, also gets a WebP of its first screen as its preview; a failed render never blocks the post.
An open card is notified again until it is answered, as often as its person chose in Settings (every hour unless they chose otherwise; never sends only the first), so nothing is reposted to remind. A new decision card replaces the task’s open decision cards unless --keep leaves them open. For automatic replacement, --changes defaults to "replaced by a newer card". --replaces <ts> (needs --changes "<what changed>", which the task page shows beside that version) closes an earlier card that this one replaces, and the chat beside the card carries over to the new one. Answer that chat with frontdesk-service chat <ts> -reply "<plain words>".
Every video (an MP4 or WebM file) must first be reviewed by Codex (skill frontend-ui-fix): --reviewed names the note, which has to list each video's sha256; a note ending VERDICT: FAIL is refused: fix the video and review it again.
Each file is saved to the Front desk service for the task whose id is the feature, or <id> with --task, and shows in that task's detail; a name that matches no task saves nothing, and a card none of whose files were kept is not posted (an --fyi still is).`

// asker posts cards; its paths are under one home, so a test can point it anywhere.
type asker struct {
	registrations                   []Registration
	home, state, socket, switchPath string
	root                            string // the software-factory checkout whose card design pages are drawn in
	renderHost                      string // renders an HTML page's first screen; empty renders none
	out, errOut                     io.Writer
}

func newAsker(registrations []Registration, home string, out, errOut io.Writer) *asker {
	return &asker{registrations: registrations, home: home, state: filepath.Join(home, ".local", "state", "approvals"), socket: filepath.Join(home, ".local", "state", "front-desk", "admin.sock"),
		switchPath: filepath.Join(home, "factory-notes", "factory-switch.json"), root: env("CARD_ROOT", filepath.Join(home, "factory-live")), renderHost: os.Getenv("FRONTDESK_RENDER_SSH"), out: out, errOut: errOut}
}

type askFlags struct {
	critical, fyi, live, todo, keep, titled bool
	preview                                 bool
	passkey                                 bool
	stepUp                                  *stepUpSource
	title, changes, task                    string
	quote                                   string
	why                                     string
	replaces, reviewed, choiceArgs          []string
	choicesGiven                            bool
	recommend                               []string // number, why
	feature, note                           string
	files                                   []string
}

var (
	choiceItem = regexp.MustCompile(`^[A-Za-z0-9]{1,3}:`) // wider than a valid number, so parseChoices names a bad one
	dashes     = regexp.MustCompile(`[-_]+`)
)

const askCategories = "taste|message|money|delete|security|one-way|admin-word"

// passkeyWhy are the --why categories whose decision cards on Admin's desk are signed with his passkey.
var passkeyWhy = []string{"money", "delete", "security", "one-way", "admin-word"}

const askWhyError = "--why takes one category: " + askCategories

// parseAsk reads the flags wherever they are and leaves the feature, the note and the files.
func parseAsk(args []string) (askFlags, error) {
	var f askFlags
	args = slices.Clone(args)
	has := func(name string) bool { // every copy goes
		n := len(args)
		args = slices.DeleteFunc(args, func(a string) bool { return a == name })
		return len(args) != n
	}
	var missing error
	take := func(name string, n int) []string {
		i := slices.Index(args, name)
		if i < 0 {
			return nil
		}
		if i+n >= len(args) {
			missing = fmt.Errorf("%s needs %d value(s)", name, n)
			args = args[:i]
			return nil
		}
		v := slices.Clone(args[i+1 : i+1+n])
		args = slices.Delete(args, i, i+1+n)
		return v
	}
	f.critical = has("--critical")
	if v := take("--why", 1); v != nil {
		if !slices.Contains(strings.Split(askCategories, "|"), v[0]) {
			return f, errors.New(askWhyError)
		}
		f.why = v[0]
	}
	if slices.Contains(args, "--why") {
		return f, errors.New(askWhyError)
	}
	f.passkey = has("--passkey")
	if slices.Contains(args, "--step-up") {
		values := take("--step-up", 1)
		if values == nil {
			return f, errors.New("--step-up needs <integration>@<vm>")
		}
		integration, vm, _ := strings.Cut(values[0], "@")
		source := stepUpSource{Integration: integration, VM: vm}
		if !source.valid() {
			return f, errors.New("--step-up needs <integration>@<vm> with lowercase exe.dev names, not an approval URL")
		}
		if slices.Contains(args, "--step-up") {
			return f, errors.New("--step-up is given once")
		}
		f.stepUp = &source
	}
	f.preview = has("--preview")
	for v := take("--replaces", 1); v != nil; v = take("--replaces", 1) {
		f.replaces = append(f.replaces, v[0])
	}
	if v := take("--changes", 1); v != nil {
		f.changes = v[0]
	}
	f.keep = has("--keep")
	if v := take("--title", 1); v != nil {
		f.title, f.titled = v[0], true
	}
	take("--ask-first", 1) // no longer limits sharing; still taken so a post made by the older rules stays the same card
	if v := take("--task", 1); v != nil {
		f.task = v[0]
	}
	for v := take("--reviewed", 1); v != nil; v = take("--reviewed", 1) {
		f.reviewed = append(f.reviewed, v[0])
	}
	if take("--known-issues", 1) != nil {
		missing = errors.New("--known-issues is gone: a video's Codex review must pass (skill frontend-ui-fix)")
	}
	if v := take("--quote", 1); v != nil {
		f.quote = v[0]
	}
	f.recommend = take("--recommend", 2)
	if slices.Contains(args, "--recommend") {
		missing = errors.New("--recommend is given once: one number and why")
	}
	if i := slices.Index(args, "--choices"); i >= 0 {
		j := i + 1
		for j < len(args)-2 && choiceItem.MatchString(args[j]) { // leaves the feature and the note
			j++
		}
		f.choiceArgs, f.choicesGiven = slices.Clone(args[i+1:j]), true
		args = slices.Delete(args, i, j)
	}
	f.fyi, f.live, f.todo = has("--fyi"), has("--live"), has("--todo")
	if f.stepUp != nil && (!f.todo || f.choicesGiven || f.passkey || f.fyi) {
		return f, errors.New("--step-up needs a --todo without --choices, --passkey, --fyi")
	}
	if f.passkey && (f.fyi || f.todo && !f.choicesGiven) {
		return f, errors.New("--passkey requires a decision card")
	}
	if missing != nil {
		return f, missing
	}
	if len(args) < 2 || strings.HasPrefix(args[0], "--") {
		return f, errors.New("usage: " + strings.SplitN(askUsage, "\n", 2)[0])
	}
	f.feature, f.note, f.files = args[0], args[1], args[2:]
	if !f.titled && !f.fyi {
		line, _, _ := strings.Cut(f.note, "\n")
		text := []rune(line)
		f.title = string(text[:min(len(text), 70)])
	}
	return f, nil
}

type choice [2]string // number, label

// parseChoices reads "<n>: <label> | <trade-off>" items: the choices and each one's line of trade-off.
func parseChoices(items []string) ([]choice, []string, error) {
	var out []choice
	var lines []string
	for _, item := range items {
		number, rest, ok := strings.Cut(item, ":")
		label, line, _ := strings.Cut(rest, "|")
		number, label, line = strings.TrimSpace(number), strings.TrimSpace(label), strings.TrimSpace(line)
		if !ok || number != strconv.Itoa(len(out)+1) { // in order, so each button's number is its key on the card page
			return nil, nil, fmt.Errorf("--choices numbers its items in order, '1: <label> | <trade-off>' '2: <label> | <trade-off>'..., got %q", item)
		}
		if label == "" || line == "" {
			return nil, nil, fmt.Errorf("each --choices item is '<n>: <label> | <one line of trade-off>', got %q", item)
		}
		out, lines = append(out, choice{number, label}), append(lines, line)
	}
	if len(out) < 2 || len(out) > 9 {
		return nil, nil, errors.New("--choices needs two to nine choices")
	}
	if slices.ContainsFunc(out, func(c choice) bool { return utf8.RuneCountInString(c[1]) > 200 }) || slices.ContainsFunc(lines, func(l string) bool { return utf8.RuneCountInString(l) > 200 }) {
		return nil, nil, errors.New("a --choices label or trade-off is at most 200 characters")
	}
	return out, lines, nil
}

func hasExt(path string, exts ...string) bool {
	return slices.Contains(exts, strings.ToLower(filepath.Ext(path)))
}

// factoryOff: no file means on; a file that cannot be read counts as off, the safe side.
func factoryOff(path string) bool {
	raw, err := os.ReadFile(path) //nolint:gosec // The switch path comes from operator configuration.
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	var s struct {
		State *string `json:"state"`
	}
	return err != nil || json.Unmarshal(raw, &s) != nil || s.State == nil || *s.State != "on"
}

// ask posts one card; the error is what the caller is told when nothing is posted.
func (a *asker) ask(args []string) error {
	f, err := parseAsk(args)
	if err != nil {
		return err
	}
	if factoryOff(a.switchPath) && !f.critical {
		return errors.New("the factory is off: nothing is posted except --critical")
	}
	switch {
	case f.fyi && f.choicesGiven:
		return errors.New("--fyi posts a message without choices")
	case f.fyi && (len(f.replaces) > 0 || f.keep):
		return errors.New("--fyi posts a message, not a card to replace or keep")
	case f.todo && f.fyi:
		return errors.New("--todo waits for an answer, so it cannot be --fyi")
	case len(f.replaces) > 0 && strings.TrimSpace(f.changes) == "":
		return errors.New(`--replaces needs --changes "<one line: what changed since the version it replaces>"`)
	case f.preview && !f.titled:
		return errors.New("--preview needs --title: the public title a link preview shows")
	case f.preview && len(f.files) == 0 && (f.fyi || f.todo && !f.choicesGiven):
		return errors.New("--preview needs a file: an --fyi or a --todo without --choices posts none to preview")
	}
	note := f.note
	said, _, _ := strings.Cut(note, "\n") // the note's own first line, before the lines added below
	var choices []choice
	var lines []string
	if f.choicesGiven {
		var err error
		if choices, lines, err = parseChoices(f.choiceArgs); err != nil {
			return err
		}
	}
	if len(choices) > 0 && utf8.RuneCountInString(f.feature) > 100 {
		return errors.New("a feature name with --choices is at most 100 characters")
	}
	f.todo = f.todo && len(choices) == 0
	decides := !f.fyi && !f.todo
	options := make([][2]string, len(choices))
	for i, c := range choices {
		options[i] = [2]string{c[1], lines[i]}
	}
	if decides && len(choices) == 0 {
		options = [][2]string{{"Approve", "Goes ahead as described."}}
	}
	recommend := 0
	if decides {
		f.why = cmp.Or(f.why, "taste")
		if f.recommend == nil {
			f.recommend = []string{"1", ""}
		}
		number, err := strconv.Atoi(f.recommend[0])
		if err != nil || number < 1 || number > len(options) {
			return errors.New("--recommend names one of the --choices, or 1 (Approve) on a card without --choices")
		}
		recommend = number - 1
	} else if f.recommend != nil || f.quote != "" {
		return errors.New("--recommend and --quote go on a decision card, not on --fyi or a --todo without --choices")
	}
	pageAt := -1
	for i, p := range f.files {
		if !f.fyi && hasExt(p, ".pdf", ".md", ".txt") {
			return fmt.Errorf("%s: only --fyi carries a PDF, Markdown or text file", p)
		}
		if hasExt(p, ".html", ".htm") {
			if !f.fyi && pageAt >= 0 {
				return fmt.Errorf("%s: a card carries at most one HTML page, shown above its options or its Done", p)
			}
			if err := checkPage(p); err != nil {
				return err
			}
			pageAt = i
		}
	}
	if !f.fyi && pageAt >= 0 {
		raw, err := os.ReadFile(f.files[pageAt])
		if err != nil {
			return err
		}
		// what an Approve records shows on the page ask makes, where no styling of a page could cover it
		if f.quote != "" {
			return fmt.Errorf("%s: a card with --quote shows that text on the page card-page makes, where nothing can cover it: post it without a page", f.files[pageAt])
		}
		// one page for every card, in one look: the one card-page makes
		if !madeByHelper(string(raw)) {
			return fmt.Errorf("%s was not made with frontdesk-service card-page, or was changed after: make the page with frontdesk-service card-page <spec.json> <out.html>, a spec such as %s (all fields: card-page -h), or post without a page and card-page uses the card's words", f.files[pageAt], cardSpecExample)
		}
	}
	if !f.fyi && pageAt > 0 {
		page := f.files[pageAt]
		copy(f.files[1:pageAt+1], f.files[:pageAt])
		f.files[0] = page
	}
	task := cmp.Or(f.task, f.feature)
	var desk string
	if !f.fyi {
		desk = a.deskOf(task)
	}
	quiet := !f.fyi && quietDesk(desk) // nothing said twice: the recommendation, the choices and the first line live in their own fields
	// A gated decision on Admin's desk is signed with a passkey, as if --passkey.
	f.passkey = f.passkey || decides && !quiet && slices.Contains(passkeyWhy, f.why)
	if decides {
		if !quiet && strings.TrimSpace(f.recommend[1]) != "" {
			why := []rune(f.recommend[1])
			why[0] = unicode.ToLower(why[0])
			note = fmt.Sprintf("Recommended: %s, because %s\n", options[recommend][0], string(why)) + note
		}
		f.recommend[0] = strconv.Itoa(recommend + 1) // as the choice is numbered, so the dashboard finds it (not "01" or "+1")
	}
	if len(f.files) > 0 {
		if err := checkReviewed(f.files, f.reviewed); err != nil {
			return err
		}
	}
	if !f.fyi && !f.todo && !f.keep {
		open, err := a.openCardsOf(task)
		if err != nil {
			return fmt.Errorf("the card was not posted: the open cards of %s could not be read: %w", task, err)
		}
		for _, old := range open {
			if !slices.Contains(f.replaces, old) {
				f.replaces = append(f.replaces, old)
			}
		}
		if len(f.replaces) > 0 && strings.TrimSpace(f.changes) == "" {
			f.changes = "replaced by a newer card"
		}
	}
	tmp, err := os.MkdirTemp("", "ask-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	var inlinePage string
	if !f.fyi && pageAt < 0 {
		kind := "Decision"
		if f.todo {
			kind = "To do"
		}
		spec := cardSpec{Kind: kind, Title: f.title, Note: strings.TrimSpace(f.note), Quote: f.quote, StepUp: f.stepUp != nil,
			Media: f.files, Options: options}
		if decides {
			spec.Rec, spec.Why = recommend+1, f.recommend[1]
		}
		page, err := spec.page(a.root, "")
		if err != nil {
			return err
		}
		if f.todo && len(f.files) == 0 {
			inlinePage = page
		} else {
			path := filepath.Join(tmp, spec.Kind+".html")
			if err := os.WriteFile(path, []byte(page), 0o600); err != nil {
				return err
			}
			if err := checkPage(path); err != nil {
				return fmt.Errorf("the card's page: %w", err)
			}
			f.files = []string{path}
		}
	}
	if len(choices) > 0 && !quiet {
		var parts []string
		for _, c := range choices {
			parts = append(parts, "*"+c[0]+"* "+c[1])
		}
		note += "\nChoices: " + strings.Join(parts, ", ")
	}
	// every page gets its first screen, which lists and cards show in its place; they render at once, so several pages
	// wait no longer than one
	screens := make([]string, len(f.files))
	var renders sync.WaitGroup
	for i, p := range f.files {
		if hasExt(p, ".html", ".htm") {
			renders.Go(func() { screens[i] = a.firstScreen(p, filepath.Join(tmp, fmt.Sprintf("%d first screen.png", i))) })
		}
	}
	renders.Wait()
	var saved []string
	if len(f.files) > 0 {
		kind := "approval"
		if f.fyi {
			kind = "fyi"
		}
		saved = a.saveFiles(task, f.files, kind)
		if len(saved) == 0 && !f.fyi {
			// the page is the only place a card's files show, so a card whose files were not kept is not posted
			return fmt.Errorf("the Front desk service kept none of the files for task %q: register the task first (frontdesk-service task <id> -title ...), or pass --task <id>, then post again", task)
		}
		if pageAt >= 0 && !f.fyi && len(saved) != len(f.files) {
			// a card without its page would show the wrong page or none
			return fmt.Errorf("the Front desk service kept %d of the card's %d files: post again", len(saved), len(f.files))
		}
	}
	if len(saved) == len(f.files) {
		for i, png := range screens {
			if png != "" {
				a.savePreview(saved[i], png)
			}
		}
	}
	if !f.fyi {
		// what was said elsewhere about this, from one LLM call; it never stops the card
		note += relatedLine(a.registrations, a.home, strings.TrimSpace(f.feature+": "+f.title), task)
	}
	if factoryOff(a.switchPath) && !f.critical {
		return errors.New("the factory went off while this was being prepared: nothing is posted except --critical")
	}
	ts := fmt.Sprintf("%.6f", float64(time.Now().UnixMicro())/1e6)
	if !f.fyi {
		// the Front desk page lists every post that waits for an answer, with the files the service kept for it
		post := newPost(ts, f, task, note, saved, choices)
		post.Explainer = pageAt >= 0 || f.todo && inlinePage == ""
		post.Page = inlinePage
		if !quiet || !f.titled {
			post.Said = said // an untitled card's notification shows it; a titled one says it in its title
		}
		body, _ := json.Marshal(post) //nolint:errchkjson // Strings, bools and a finite Unix timestamp; choices are string pairs.
		// the record is the card: if it cannot be written, nothing is posted and the asker hears so
		timeout := 10 * time.Second
		if f.stepUp != nil {
			timeout = stepUpPostTimeout
		}
		if err := a.recordCard(ts, cardWrite{Action: "posted", Task: task, Title: f.title, Kind: "approval", Post: string(body)}, timeout); err != nil {
			return fmt.Errorf("the card was not posted: %w", err)
		}
	}
	if f.preview {
		// after the card is recorded, so a mock-up's choices name its kind; the rule may refuse, and the card stands
		for _, id := range saved {
			if err := postLinkPreview(a.socket, id, f.title, io.Discard); err != nil {
				_, _ = fmt.Fprintf(a.errOut, "%s: %v\n", id, err)
			}
		}
	}
	for _, old := range f.replaces {
		if err := a.closeReplaced(old, ts); err != nil {
			_, _ = fmt.Fprintf(a.errOut, "older card %s stays open: %v\n", old, err) // this card is recorded: it stands, and is announced
		}
	}
	if f.fyi {
		severity := "info"
		switch {
		case f.critical:
			severity = "critical"
		case f.live:
			severity = "live"
		case f.task != "":
			severity = "done"
		}
		title := cmp.Or(f.title, strings.TrimSpace(said), f.feature)
		raw, err := json.Marshal(map[string]any{"report": true, "title": title, "body": note,
			"severity": severity, "tag": ts, "task": task, "files": saved})
		if err != nil {
			return err
		}
		code, reply, err := a.admin("notify", "application/json", bytes.NewReader(raw), 10*time.Second)
		if err != nil {
			return fmt.Errorf("report was not posted: %w", err)
		}
		if code != 200 {
			return fmt.Errorf("report was not posted: %d %s", code, bytes.TrimSpace(reply))
		}
	} else {
		a.notify("cards/"+ts+"/notify", nil)
	}
	_, _ = fmt.Fprintln(a.out, ts)
	return nil
}

// askPost is one card's post, as its record holds it.
type askPost struct {
	TS           string        `json:"ts"`
	Passkey      bool          `json:"passkey,omitempty"`
	StepUp       string        `json:"step_up,omitempty"`
	Feature      string        `json:"feature"`
	Task         string        `json:"task"`
	Note         string        `json:"note"`
	Said         string        `json:"said,omitempty"` // the note's own first line, which an untitled card's notification shows
	Critical     bool          `json:"critical,omitempty"`
	Todo         bool          `json:"todo,omitempty"`
	Title        string        `json:"title,omitempty"`
	Changes      string        `json:"changes,omitempty"`
	Recommend    string        `json:"recommend,omitempty"`
	Why          string        `json:"why,omitempty"`     // the recommendation's reason
	Decides      string        `json:"decides,omitempty"` // the --why category: who decides (taste, money, security...)
	At           float64       `json:"at"`
	Images       []string      `json:"images"`
	Explainer    bool          `json:"explainer,omitempty"`
	Choices      []choice      `json:"choices,omitempty"`
	Page         string        `json:"page,omitempty"`
	StepUpSource *stepUpSource `json:"step_up_source,omitempty"`
}

func newPost(ts string, f askFlags, task, note string, saved []string, choices []choice) askPost {
	p := askPost{TS: ts, Passkey: f.passkey, StepUpSource: f.stepUp, Feature: f.feature, Task: task, Note: note, Critical: f.critical, Todo: f.todo, Title: f.title,
		Changes: strings.TrimSpace(f.changes), At: unixNow(), Images: saved, Choices: choices,
		Decides: f.why}
	if p.Images == nil {
		p.Images = []string{}
	}
	if f.recommend != nil {
		p.Recommend, p.Why = f.recommend[0], f.recommend[1]
	}
	return p
}

// closeReplaced marks the card this one replaces as answered: its record first, under the lock the answers hold, so an answer
// cannot slip in beside this. A card answered meanwhile keeps its answer.
func (a *asker) closeReplaced(old, by string) error {
	unlock, err := (&answers{dir: a.state}).lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := a.recordCardOnce(old, cardWrite{Action: "answered", Answer: "replaced", By: by}, 5*time.Second); err != nil { // no retries while holding the lock
		return err
	}
	return nil
}

// openCardsOf asks the service for the open decision cards posted under this name, waiting out a restart of the service.
func (a *asker) openCardsOf(task string) ([]string, error) {
	var buf bytes.Buffer
	var err error
	for try := 0; try < cardTries; try++ {
		if try > 0 {
			time.Sleep(cardRetry)
		}
		buf.Reset()
		if err = getAdmin(a.socket, "cards?task="+url.QueryEscape(task), &buf); err == nil {
			var out []string
			return out, json.Unmarshal(buf.Bytes(), &out)
		}
	}
	return nil, err
}

// recordCard writes the card's record in the service, waiting out a restart of the service. A repeat of a write that did reach
// the service changes nothing.
func (a *asker) recordCard(ts string, c cardWrite, timeout time.Duration) error {
	var err error
	for try := 0; try < cardTries; try++ {
		if try > 0 {
			time.Sleep(cardRetry)
		}
		if err = a.recordCardOnce(ts, c, timeout); err == nil || errors.Is(err, errCardRefused) {
			return err
		}
	}
	return err
}

var errCardRefused = errors.New("refused")

func (a *asker) recordCardOnce(ts string, c cardWrite, timeout time.Duration) error {
	raw, _ := json.Marshal(c) //nolint:errchkjson // Plain struct of strings only.
	path := "cards/" + ts
	if c.Action == "answered" {
		path += "/answered"
	}
	code, reply, err := a.admin(path, "application/json", bytes.NewReader(raw), timeout)
	if err != nil {
		return fmt.Errorf("card record %s %s: %w", ts, c.Action, err)
	}
	if code != 200 {
		return fmt.Errorf("card record %s %s: %w: %d %s", ts, c.Action, errCardRefused, code, bytes.TrimSpace(reply))
	}
	return nil
}

const cardTries = 6

var cardRetry = 5 * time.Second // a restart of the service takes a few seconds

// notify reaches Admin's bell and phone through the service; a failed notification never blocks the post.
func (a *asker) notify(path string, n map[string]any) {
	raw, _ := json.Marshal(n) //nolint:errchkjson // Strings and a string list only.
	if code, reply, err := a.admin(path, "application/json", bytes.NewReader(raw), 10*time.Second); err != nil || code != 200 {
		if err == nil {
			err = fmt.Errorf("%d %s", code, bytes.TrimSpace(reply))
		}
		_, _ = fmt.Fprintf(a.errOut, "notification failed: %v\n", err)
	}
}

// deskOf is the desk that asked for the task, which its cards go to; empty when nobody did through a desk or the service
// cannot say, and then the card keeps Admin's layout.
func (a *asker) deskOf(task string) string {
	var raw bytes.Buffer
	var reply struct {
		Desk string `json:"desk"`
	}
	err := getAdminWithin(a.socket, "tasks/"+url.PathEscape(task)+"/desk", 10*time.Second, &raw)
	if err == nil {
		err = json.Unmarshal(raw.Bytes(), &reply)
	}
	if err != nil {
		_, _ = fmt.Fprintf(a.errOut, "the desk of %s could not be read, so the card keeps Admin's layout: %v\n", task, err)
	}
	return reply.Desk
}

func (a *asker) admin(path, contentType string, body io.Reader, timeout time.Duration) (int, []byte, error) {
	resp, err := adminPost(a.socket, path, contentType, body, timeout)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	reply, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	return resp.StatusCode, reply, nil
}

const maxFile = 10 << 20 // the service's limit for one file

// saveFiles uploads card attachments for the task's detail view and returns their ids.
func (a *asker) saveFiles(task string, files []string, kind string) []string {
	var ids []string
	for _, path := range files {
		stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		label := strings.TrimSpace(dashes.ReplaceAllString(stem, " "))
		if label == "" {
			label = "image"
		}
		r, size := utf8.DecodeRuneInString(label)
		label = string(unicode.ToUpper(r)) + label[size:]
		typ := fileTypes[strings.ToLower(filepath.Ext(path))]
		fi, err := os.Stat(path)
		if err != nil {
			_, _ = fmt.Fprintf(a.errOut, "task image not saved: %v\n", err)
			return nil // the post matters more than the copy, and a card without all its files is not posted
		}
		if typ == "" || fi.Size() > maxFile {
			_, _ = fmt.Fprintf(a.errOut, "task image not saved: %s is not a kept type or is over 10 MiB\n", path)
			continue
		}
		body, err := os.Open(path) //nolint:gosec // The attachment path comes from operator ask command arguments.
		if err != nil {
			_, _ = fmt.Fprintf(a.errOut, "task image not saved: %v\n", err)
			return nil
		}
		id, code, err := a.uploadTaskFile(context.Background(), task, label, "", kind, typ, body)
		_ = body.Close()
		if code == http.StatusNotFound {
			return ids
		}
		if err != nil {
			_, _ = fmt.Fprintf(a.errOut, "task image not saved: %v\n", err)
			if code == 0 || code == http.StatusOK {
				return nil
			}
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

// uploadTaskFile stores a task file through the admin socket and returns its id and HTTP status.
func (a *asker) uploadTaskFile(ctx context.Context, task, label, about, kind, typ string, body io.Reader) (string, int, error) {
	q := url.Values{"label": {label}, "kind": {kind}, "at": {time.Now().Format(time.RFC3339)}}
	if about != "" {
		q.Set("about", about)
	}
	resp, err := adminPostContext(context.WithoutCancel(ctx), a.socket, "tasks/"+quoteAll(task)+"/images?"+q.Encode(), typ, body, 30*time.Second)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	reply, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	code := resp.StatusCode
	if code != http.StatusOK {
		return "", code, fmt.Errorf("%d %s", code, bytes.TrimSpace(reply))
	}
	var saved struct{ ID string }
	err = json.Unmarshal(reply, &saved)
	return saved.ID, code, err
}

// savePreview keeps a page's first screen as its preview; without one the page shows a plain placeholder.
func (a *asker) savePreview(image, png string) {
	if err := a.putPreview(image, png); err != nil {
		_, _ = fmt.Fprintf(a.errOut, "preview not saved: %v\n", err)
	}
}

// putPreview stores png as the preview of the stored page image.
func (a *asker) putPreview(image, png string) error {
	f, err := os.Open(png) //nolint:gosec // The preview path comes from the generated first-screen output.
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	code, reply, err := a.admin("task-images/"+quoteAll(image)+"/preview", "image/png", f, 30*time.Second)
	if err == nil && code != 200 {
		err = fmt.Errorf("%d %s", code, bytes.TrimSpace(reply))
	}
	return err
}

// renderScript draws a page's first screen at phone size in WebKit on the render host, with Playwright's own Node runtime.
const renderScript = `const { webkit } = require(process.env.HOME + "/webkit-check/lib/python3.12/site-packages/playwright/driver/package");
(async () => {
  const chunks = [];
  for await (const c of process.stdin) chunks.push(c);
  const b = await webkit.launch();
  const page = await (await b.newContext({ viewport: { width: 393, height: 852 }, deviceScaleFactor: 2, javaScriptEnabled: false, offline: true, colorScheme: "dark" })).newPage();
  await page.setContent(Buffer.concat(chunks).toString("utf8"));
  await page.waitForTimeout(1000); // WebKit decodes large images after load, and a shot before that leaves them blank
  process.stdout.write(await page.screenshot());
  await b.close();
})().catch(e => { console.error(String(e)); process.exit(1); });`

// firstScreen writes a PNG of the page's first screen to png and returns its path, or "" when it could not be drawn: the
// post matters more than the copy.
func (a *asker) firstScreen(page, png string) string {
	if a.renderHost == "" {
		return ""
	}
	in, err := os.Open(page) //nolint:gosec // The page path comes from operator ask command arguments.
	if err != nil {
		return ""
	}
	defer func() { _ = in.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", a.renderHost, //nolint:gosec // The render host comes from operator configuration and the script is constant.
		"~/webkit-check/lib/python3.12/site-packages/playwright/driver/node -e "+shellQuote(renderScript))
	cmd.Stdin = in
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil && !bytes.HasPrefix(out, []byte("\x89PNG")) {
		err = errors.New("no PNG came back")
	}
	if err != nil {
		_, _ = fmt.Fprintf(a.errOut, "first screen of %s not rendered: %v %s\n", page, err, trimTo(stderr.String(), 200))
		return ""
	}
	if os.WriteFile(png, out, 0o600) != nil {
		return ""
	}
	return png
}

// quoteAll escapes everything but letters, digits and _.-~, for a path segment or a query value.
func quoteAll(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// The page check follows ask.py's regex, whose \s and \b were Unicode-aware; RE2 has no lookahead, so the "not data:"
// parts are checked after each match.
const (
	pyspace = `[\s\x{1c}-\x{1f}\x{85}\p{Z}]` // Python's \s
	pyend   = `(?:[^\p{L}\p{N}_]|$)`         // Python's \b after a word
	pyi     = `[iİı]`                        // with re.I, Python also matches the Turkish dotted and dotless I
)

var (
	base64Data = regexp.MustCompile(`(;base64,)[A-Za-z0-9+/=\s]+`)
	activeTag  = regexp.MustCompile(`(?i)(<(?:scr` + pyi + `pt|l` + pyi + `nk|` + pyi + `frame|object|embed))` + pyend)
	tagStart   = regexp.MustCompile(`(?i)<[a-zİı]`)
	srcAttr    = regexp.MustCompile(`(?i)` + pyspace + `src(?:set)?` + pyspace + `*=`)
	dataValue  = regexp.MustCompile(`(?i)^` + pyspace + `*["']?data:`)
	cssURL     = regexp.MustCompile(`(?i)url\(`)
	localURL   = regexp.MustCompile(`(?i)^` + pyspace + `*["']?(?:data:|#)`)
	importAt   = regexp.MustCompile(`(?i)(@` + pyi + `mport)` + pyend)
	// releaseImg is the one tag a card page may load over the network: a plain <img> whose src is exactly a stored image.
	// The whole tag must match: lowercase, quoted values without quotes or angle brackets, and only these attributes, so no
	// handler, srcset or second src can ride along and no decoy can hide inside another value.
	releaseImg = regexp.MustCompile(`^<img(?:` + imgAttr + `)*` + htmlSpace + `+src=(?:"` + releaseImageID + `"|'` + releaseImageID + `')(?:` + imgAttr + `)*` + htmlSpace + `*/?$`)
	// dashboardSrc is the dashboard's own src match (HtmlPage.tsx SRC and IMAGE_ID), to count the images it would fetch;
	// ASCII case only, as JavaScript's /i (Go's (?i) would also take the long s).
	dashboardSrc     = regexp.MustCompile(jsSpace + `[sS][rR][cC]` + jsSpace + `*=` + jsSpace + `*(?:"([^"'<>]*)"|'([^"'<>]*)')`)
	releaseID        = regexp.MustCompile(`^` + releaseImageID + `$`)
	releaseImagePath = imageLinkBase
	releaseImageID   = regexp.QuoteMeta(releaseImagePath) + `([0-9a-f]{64})`
)

const (
	htmlSpace = `[ \t\n\f\r]`                                                                           // HTML's whitespace between attributes
	jsSpace   = `[\s\v\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]` // JavaScript's \s
	imgAttr   = htmlSpace + `+(?:alt|class|id|title|width|height|loading|decoding|style)=(?:"[^"'<>]*"|'[^"'<>]*')`
	// releaseImages limits how many stored images a page may name.
	releaseImages = 64
)

// releaseImagesIn counts distinct stored images named by a page.
func releaseImagesIn(text string) map[string]bool {
	ids := map[string]bool{}
	for _, m := range dashboardSrc.FindAllStringSubmatch(text, -1) {
		if id := releaseID.FindStringSubmatch(m[1] + m[2]); id != nil {
			ids[id[1]] = true
		}
	}
	return ids
}

// networkFound is the first markup that needs scripts or the network, or "".
func networkFound(text string) string {
	best, found := len(text)+1, ""
	consider := func(at int, s string) {
		if at < best {
			best, found = at, s
		}
	}
	if m := activeTag.FindStringSubmatchIndex(text); m != nil {
		consider(m[2], text[m[2]:m[3]])
	}
	for _, m := range tagStart.FindAllStringIndex(text, -1) { // a src that is not data: inside a tag
		end := strings.IndexByte(text[m[0]:], '>')
		closed := end >= 0
		if !closed {
			end = len(text) - m[0]
		}
		tag := text[m[0] : m[0]+end]
		if closed && releaseImg.MatchString(tag) {
			continue
		}
		for _, s := range slices.Backward(srcAttr.FindAllStringIndex(tag, -1)) {
			if !dataValue.MatchString(tag[s[1]:]) {
				consider(m[0], tag[:s[1]])
				break
			}
		}
	}
	for _, m := range cssURL.FindAllStringIndex(text, -1) {
		if !localURL.MatchString(text[m[1]:]) {
			consider(m[0], text[m[0]:m[1]])
			break
		}
	}
	if m := importAt.FindStringSubmatchIndex(text); m != nil {
		consider(m[2], text[m[2]:m[3]])
	}
	return found
}

// checkPage refuses a page that does not fit the card: too big to keep, or needing scripts or the network to show.
func checkPage(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.Size() > maxFile {
		return fmt.Errorf("%s is over the %d MB limit for a page: shrink or shorten its images and videos (a drawn card's pictures are inside its page)", path, maxFile>>20)
	}
	raw, err := os.ReadFile(path) //nolint:gosec // The page path comes from operator ask command arguments.
	if err != nil {
		return err
	}
	if found := networkFound(base64Data.ReplaceAllString(string(raw), "$1")); found != "" { // image data is not markup
		return fmt.Errorf("%s must be self-contained (inline CSS, images as data: URIs or as a plain <img src=\"%s<id>\"> from image-put, no scripts, no network): found %q", path, releaseImagePath, found)
	}
	if images := releaseImagesIn(string(raw)); len(images) > releaseImages {
		return fmt.Errorf("%s names %d stored images; a card page shows at most %d: split it into more cards", path, len(images), releaseImages)
	}
	return nil
}

// checkReviewed refuses a video that no Codex review note lists by its sha256, and one whose review failed.
func checkReviewed(files, notes []string) error {
	var reviews []string
	for _, n := range notes {
		raw, err := os.ReadFile(n) //nolint:gosec // Review note paths come from operator ask command arguments.
		if err != nil {
			return fmt.Errorf("review note unreadable: %w", err)
		}
		reviews = append(reviews, string(raw))
	}
	failed := false
	for _, path := range files {
		if !strings.HasPrefix(fileTypes[strings.ToLower(filepath.Ext(path))], "video/") { // only videos need a Codex review
			continue
		}
		raw, err := os.ReadFile(path) //nolint:gosec // Media paths come from operator ask command arguments.
		if err != nil {
			return err
		}
		sum := sha256.Sum256(raw)
		digest := hex.EncodeToString(sum[:])
		found := false
		for _, r := range reviews {
			if strings.HasPrefix(r, "# Codex media review") && strings.Contains(r, "\nfile: "+digest+" ") {
				found = true
				lines := strings.Split(strings.TrimRightFunc(r, unicode.IsSpace), "\n")
				failed = failed || lines[len(lines)-1] != "VERDICT: PASS"
			}
		}
		if !found {
			return fmt.Errorf("%s has no Codex review note: review it first (skill frontend-ui-fix) and pass --reviewed <note>", path)
		}
	}
	if failed {
		return errors.New("the Codex review failed: fix what it found and review it again")
	}
	return nil
}
