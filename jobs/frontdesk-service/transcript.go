package frontdesk

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	maxField = 64 << 10
	// maxPageJSON bounds one page's encoded text and tool fields, since the dashboard rejects a response over 32 MB.
	maxPageJSON = 16 << 20
	maxSummary  = 100 // runes
	// The prompt the watchdog starts Front desk with; Admin did not type it.
	startupPrompt = "Use the front-desk skill"
	// recoveryPrompt opens the prompt jobs/watchdog/chat-check resumes a session with: a system line, not the person's
	// words
	recoveryPrompt = "Automatic recovery resumed this session because it or its chat plugin had failed; the conversation is the same."
	// restartPrompt opens the prompt chat-check starts a desk with when its launch settings changed (a Restart now from
	// Settings › AI subscriptions): also a system line
	restartPrompt = "Restarted with changed settings, such as the AI account it runs on; the conversation is the same."
)

type Conversation struct {
	// Running is true while Front desk is busy, whether or not its turn has produced anything yet.
	Running  bool   `json:"running"`
	Total    int    `json:"total"`
	Offset   int    `json:"offset"`
	PageSize int    `json:"page_size"`
	Items    []Item `json:"items"`
	// Next is the offset of the next page, after the last item read (including any skipped by a filter).
	Next *int `json:"next,omitempty"`
	// Threads is the state of every thread of the main chat but the done ones, by task, loaded or not (labelThreads).
	Threads map[string]string `json:"threads,omitzero"`
	// Counts is how many done threads and messages in no thread the main chat holds, loaded or not, for the page's
	// filters; with Threads, every filter's count.
	Counts *ChatCounts `json:"counts,omitempty"`
}

// ChatCounts is what Threads leaves out: the done threads, and the messages that belong to no thread.
type ChatCounts struct {
	Done          int `json:"done"`
	Uncategorized int `json:"uncategorized"`
}

type ItemRef struct {
	Card  string `json:"card"`
	Title string `json:"title"`
	Task  string `json:"task,omitempty"` // the card's task, whose thread the page offers to reply in
}

// CardRef is a snapshot of an open card supplied by the service.
type CardRef struct {
	Card    string   `json:"card"`
	Task    string   `json:"task"`
	Title   string   `json:"title"`
	Note    string   `json:"note"`
	Files   []string `json:"files"`
	Session string   `json:"session"`
	Chat    bool     `json:"chat,omitempty"` // the words were said in this card's chat, and no worker is running to hear them
}

// Item is a conversation entry with its uploads, reply attachments and thread metadata.
type Item struct {
	Ref    *ItemRef   `json:"ref,omitempty"`
	ID     string     `json:"id"`
	At     time.Time  `json:"at"`
	Sender string     `json:"sender"`
	Role   string     `json:"role"`
	Text   string     `json:"text"`
	Files  []FileInfo `json:"files,omitempty"`
	Area   string     `json:"area,omitempty"`
	// Task is the thread the item belongs to (chat_threads.go); Thread sums up the thread on its first message in the main chat.
	Task     string      `json:"task,omitempty"`
	Thread   *ThreadInfo `json:"thread,omitempty"`
	State    string      `json:"state,omitempty"`
	WorkedMS *int64      `json:"worked_ms,omitempty"`
	Steps    []Step      `json:"steps,omitempty"`
	// Received is what other sessions and the system sent that started or reached this turn; the page folds it under the turn.
	Received []Received `json:"received,omitempty"`
	// Media is what Front desk sent with this reply through SendUserFile.
	Media  []Media      `json:"media,omitempty"`
	Linked []LinkedFile `json:"linked,omitempty"`
	// Views are the tables, charts, lists and cards the reply carries (views.go); Text keeps their blocks.
	Views []View `json:"views,omitempty"`
	// Turn is the turn's first reply line, which does not change while the turn runs; Running marks the turn in progress,
	// whose text may still be empty. Both are set on Front desk replies only.
	Turn    string `json:"turn,omitempty"`
	Running bool   `json:"running,omitempty"`
	Quiet   bool   `json:"quiet,omitempty"`
	// Answers is the id of the person's page message a Front desk reply answers: the newest of the people's messages that
	// started its turn, "" when no person's message did. The transcript holds the link, so every read sends it.
	Answers string `json:"answers,omitempty"`
	// Auto marks a line of an automatic event, which the page folds into one run with the events next to it: a line no person wrote (isPerson), and the desk's reply to a turn no
	// person started, unless the reply opens with [notify], the one mark that puts it before the person (setAuto).
	Auto bool `json:"auto,omitempty"`
	// Said marks a reply the desk posted with desk say (desk_say.go), outside its turn's own reply: it answers no message.
	Said bool `json:"said,omitempty"`
	// Spoken marks a person's message said in a voice call (InboxLine.Spoken), which the page labels as spoken.
	Spoken bool `json:"spoken,omitempty"`
	// CardTurn marks a spoken message the service answered with a read-back's state (InboxLine.VoiceResult), which the
	// voice seed leaves out (voice_seed.go, cardTurns).
	CardTurn bool `json:"card_turn,omitempty"`
	// Crosstalk is the request an agent's answer answers: where its transcript opens. A desk reply has it when it answers
	// that agent's answer and nothing else (setCrosstalk).
	Crosstalk *CrosstalkRef `json:"crosstalk,omitempty"`
	// SetsState is the thread state a desk reply set with its [state: ...] tag (thread_state.go), "" when it set none.
	SetsState string `json:"sets_state,omitempty"`
	// Queued marks a message from the page still waiting for Front desk's turn to end; it can be edited or deleted.
	Queued bool `json:"queued,omitempty"`
	// Started is the tasks whose workers the reply's turn started (startedBy, conversation_close.go): the page lists them
	// under the reply.
	Started []string `json:"started,omitempty"`
	// Hidden marks a reply its desk tidied away, and Earlier holds the words a replaced reply had, oldest first, before
	// its words of EditedAt (chat_tidy.go): the page folds both into "Earlier (N)".
	Hidden   bool      `json:"hidden,omitempty"`
	Earlier  []string  `json:"earlier,omitempty"`
	EditedAt time.Time `json:"edited_at,omitzero"`
	// card is a reply's [card: ...] tag, which resolveTasks turns into Task; tagged marks a reply that named its thread
	// itself, which no turn rule moves; asked is the ids of the page messages that started a Front desk turn (joinAskedTurns).
	card     string
	tagged   bool
	asked    []string
	typed    bool // a person typed into the session itself during its turn
	mixed    bool // something other than the messages in asked reached the turn, or it did not end
	openCard bool
	part     bool   // its turn went on after it, or has not ended: a session's message split the turn, or it is still going
	asks     string // the [ask: ...] lines replyText took out of a desk reply (ask_lines.go)
	notify   bool
}

// Received is one message from another session or the system. Kind is "message" (a session's message, Name is the
// sender), "notice" (a task or channel notification) or "scheduled" (a scheduled prompt).
type Received struct {
	ID   string    `json:"id"`
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
	Name string    `json:"name"`
	Text string    `json:"text"`
}

type Step struct {
	Text      string      `json:"text,omitempty"`
	ToolCalls []*ToolCall `json:"tool_calls"`
}

type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Summary   string `json:"summary"`
	Input     string `json:"input"`
	Output    string `json:"output"`
	Truncated bool   `json:"truncated"`
}

// saidAt is when the sender said l: Said, or At on a line saved before Said existed.
func (l InboxLine) saidAt() time.Time {
	if l.Said.IsZero() {
		return l.At
	}
	return l.Said
}

// InboxLine is one line of Front desk's inbox, written by POST /messages.
type InboxLine struct {
	Ref *CardRef  `json:"ref,omitempty"`
	ID  string    `json:"id"`
	At  time.Time `json:"at"`
	// Said is when the sender said it, which stays put when At moves on (a queued message released, a side chat handing a
	// message over); zero on lines saved before it existed.
	Said   time.Time `json:"said,omitzero"`
	Sender string    `json:"sender"`
	Text   string    `json:"text"`
	Files  []FileRef `json:"files,omitempty"`
	// Queued holds the message until the desk's current turn ends (channel.go); it is cleared when the message is released.
	Queued bool `json:"queued,omitempty"`
	// Side is set on a message a side chat handed to its desk (side_handoff.go).
	Side *SideHandoff `json:"side,omitempty"`
	// Task is set on a reply the person typed in that task's thread (chat_threads.go).
	Task     string `json:"task,omitempty"`
	ChatOnly bool   `json:"chat_only,omitempty"`
	// Spoken is set on words the person said in a voice call (factory_voice.go): a speech transcript, which may be misheard,
	// so it never answers a card or approves anything by itself (typedAnswer, approvingMessage); a desk's answer naming it
	// only gets a read-back, which the person's next spoken "confirm" carries out (voice_cards.go).
	Spoken bool `json:"spoken,omitempty"`
	// VoiceResult is what the service did with a read-back this spoken message answered, for the desk to say.
	VoiceResult string `json:"voice_result,omitempty"`
	// VoiceLookup is the answer the call already said to this spoken message, from the task records (voice_lookup.go).
	VoiceLookup string `json:"voice_lookup,omitempty"`
	// Device marks spoken words a phone or Mac key sent over a read-back (factory_writes.go): its spoken confirm may do
	// only what its tap may, on the service's clock too (voice_cards.go). Never stored.
	Device bool `json:"-"`
	// Crosstalk is set on an agent's answer that came through crosstalk (crosstalk_wiring.go).
	Crosstalk *CrosstalkRef `json:"crosstalk,omitempty"`
}

// line is the part of a Claude transcript line this service reads.
type line struct {
	Type             string  `json:"type"`
	UUID             string  `json:"uuid"`
	Timestamp        string  `json:"timestamp"`
	IsSidechain      bool    `json:"isSidechain"`
	IsMeta           bool    `json:"isMeta"`
	IsCompactSummary bool    `json:"isCompactSummary"`
	PromptSource     string  `json:"promptSource"`
	Origin           *origin `json:"origin"`
	Message          struct {
		Content    json.RawMessage `json:"content"`
		StopReason string          `json:"stop_reason"`
	} `json:"message"`
	Attachment struct {
		Type   string  `json:"type"`
		Prompt string  `json:"prompt"`
		Origin *origin `json:"origin"`
	} `json:"attachment"`

	at  time.Time
	dec *decodedContent
}

// decodedContent is a line's message content decoded once, when the line is read: the builder walks every line on every
// build, and decoding the same large tool outputs again each time was most of the service's own CPU.
type decodedContent struct {
	text     string
	textOK   bool
	blocks   []block
	blocksOK bool
}

// decode returns the line's content decoded; the result is kept, and the raw bytes are dropped once it is.
func (l *line) decode() *decodedContent {
	if l.dec != nil {
		return l.dec
	}
	d := &decodedContent{}
	raw := l.Message.Content
	d.textOK = json.Unmarshal(raw, &d.text) == nil
	if !d.textOK {
		d.text = ""
	}
	d.blocksOK = json.Unmarshal(raw, &d.blocks) == nil
	for i := range d.blocks {
		if d.blocks[i].Type == "tool_result" {
			d.blocks[i].flat = flatten(d.blocks[i].Content)
			d.blocks[i].Content = nil
		}
	}
	l.dec = d
	l.Message.Content = nil
	return d
}

type origin struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Body string `json:"body"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`

	flat string // a tool result's content as text, decoded once with the line
}

// finder finds the transcripts of one session name in the projects directory.
type finder struct{ dir, name string }

func newFinder(dir string) *finder { return newNamedFinder(dir, frontDesk) }

// newNamedFinder finds the sessions that were ever named name, which is a desk's session name.
func newNamedFinder(dir, name string) *finder { return &finder{dir: dir, name: name} }

// transcripts returns every session that was ever named as the finder's desk, across restarts and working directories.
func (f *finder) transcripts() []string { return sessionNames.named(f.dir, f.name) }

// nameIndex is every transcript's session names, shared by all desks: the files total gigabytes, so each is read once,
// then only as it grows, rather than once per desk.
type nameIndex struct {
	mu    sync.Mutex
	files map[string]*sessionFile
}

// sessionFile is what one transcript has been named so far.
type sessionFile struct {
	mu     sync.Mutex
	offset int64 // the end of the last whole line read
	size   int64 // the file's size and mtime when it was last read: unchanged means there is nothing new to read
	mod    time.Time
	seen   map[string]bool
}

var sessionNames = nameIndex{files: map[string]*sessionFile{}}

// named lists the transcripts in dir that were ever named name, reading only what was added since the last call.
func (x *nameIndex) named(dir, name string) []string {
	paths, _ := filepath.Glob(filepath.Join(dir, "*", "*.jsonl"))
	var found []string
	for _, p := range paths {
		x.mu.Lock()
		n := x.files[p]
		if n == nil {
			n = &sessionFile{}
			x.files[p] = n
		}
		x.mu.Unlock()
		if n.has(p, name) {
			found = append(found, p)
		}
	}
	return found
}

// has brings the names up to date with the file and says whether name is one of them.
func (n *sessionFile) has(path, name string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	fi, err := os.Stat(path)
	if err != nil {
		return n.seen[name]
	}
	if fi.Size() < n.size {
		n.offset, n.size, n.seen = 0, 0, nil // the file was replaced, so what was learned about it no longer holds
	}
	if fi.Size() != n.size || !fi.ModTime().Equal(n.mod) {
		if n.scan(path) { // a file that could not be opened is tried again next time
			n.size, n.mod = fi.Size(), fi.ModTime()
		}
	}
	return n.seen[name]
}

// nameMarker skips the JSON parse on lines that cannot name a session; inside a JSON string its quotes would be escaped.
var nameMarker = []byte(`"agent-name"`)

// markerEdge copies the end of a piece that could hold the start of a marker the next piece ends.
func markerEdge(piece []byte) []byte {
	return append([]byte(nil), piece[max(0, len(piece)-len(nameMarker)+1):]...)
}

// scan reads the whole lines after offset and records each session name they give.
func (n *sessionFile) scan(path string) bool {
	file, err := os.Open(path) //nolint:gosec // The transcript path comes from the configured projects directory.
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	if _, err := file.Seek(n.offset, io.SeekStart); err != nil {
		return false
	}
	r := bufio.NewReader(file)
	for {
		// a line longer than the buffer (a tool result or a reply) is read in pieces, uncopied unless it has the marker
		raw, err := r.ReadSlice('\n')
		size, marked, edge := len(raw), bytes.Contains(raw, nameMarker), markerEdge(raw)
		for errors.Is(err, bufio.ErrBufferFull) {
			raw, err = r.ReadSlice('\n')
			size += len(raw)
			marked = marked || bytes.Contains(append(edge, raw[:min(len(raw), len(nameMarker)-1)]...), nameMarker) ||
				bytes.Contains(raw, nameMarker)
			edge = markerEdge(raw)
		}
		if err != nil { // a partial last line is read again next time
			return true
		}
		start := n.offset
		n.offset += int64(size)
		if !marked {
			continue
		}
		if size > len(raw) { // read in pieces: read the whole line again
			raw = make([]byte, size)
			if _, err := file.ReadAt(raw, start); err != nil {
				n.offset = start
				return true
			}
		}
		var l struct {
			Type      string `json:"type"`
			AgentName string `json:"agentName"`
		}
		if json.Unmarshal(raw, &l) == nil && l.Type == "agent-name" {
			if n.seen == nil {
				n.seen = map[string]bool{}
			}
			n.seen[l.AgentName] = true
		}
	}
}

type transcriptCache struct {
	mu    sync.Mutex
	files map[string]*parsedTranscript
}

type parsedTranscript struct {
	lines  []line
	tail   []byte // the last bytes read, to notice a file that was replaced in place
	offset int64
}

const transcriptTail = 4096

var transcripts = transcriptCache{files: map[string]*parsedTranscript{}}

func readTranscript(path string) []line {
	transcripts.mu.Lock()
	defer transcripts.mu.Unlock()
	f, err := os.Open(path) //nolint:gosec // The transcript path comes from the configured projects directory.
	if err != nil {
		delete(transcripts.files, path)
		return nil
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil
	}
	cached := transcripts.files[path]
	if cached == nil {
		cached = &parsedTranscript{}
	}
	// Size alone cannot tell an append from a rewrite, so the bytes just before the offset must still match.
	same := fi.Size() >= cached.offset
	if same && len(cached.tail) > 0 {
		buf := make([]byte, len(cached.tail))
		_, err := f.ReadAt(buf, cached.offset-int64(len(buf)))
		same = err == nil && bytes.Equal(buf, cached.tail)
	}
	if !same {
		cached = &parsedTranscript{}
	}
	if _, err := f.Seek(cached.offset, io.SeekStart); err != nil {
		return nil
	}
	r := bufio.NewReader(f)
	for {
		raw, err := r.ReadBytes('\n')
		if err != nil {
			transcripts.files[path] = cached
			// Callers only read these lines; cap the slice so an append cannot change the cache.
			lines := cached.lines[:len(cached.lines):len(cached.lines)]
			if l, ok := parseTranscriptLine(raw); ok {
				lines = append(lines, l)
			}
			return lines
		}
		cached.tail = append(cached.tail, raw...)
		if len(cached.tail) > transcriptTail {
			cached.tail = cached.tail[len(cached.tail)-transcriptTail:]
		}
		cached.offset += int64(len(raw))
		if l, ok := parseTranscriptLine(raw); ok {
			cached.lines = append(cached.lines, l)
		}
	}
}

func parseTranscriptLine(raw []byte) (line, bool) {
	var l line
	if json.Unmarshal(raw, &l) != nil || l.IsSidechain {
		return line{}, false
	}
	if l.Type != "user" && l.Type != "assistant" && l.Type != "attachment" {
		return line{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, l.Timestamp)
	if err != nil {
		return line{}, false
	}
	l.at = at.In(ist)
	if l.Type == "user" || l.Type == "assistant" {
		l.decode()
	}
	return l, true
}

// buildChat returns the items newest first. A reply's words come only from the transcript, so a reply shows once, in
// its own turn. Dashboard
// messages come from the inbox, which holds their exact sender, so their Monitor notifications in the transcript are not items. With all, it also keeps the system senders' lines and the quiet replies to them,
// which the threaded chat leaves out: the one chronological list (view=all) folds them instead.
func buildChat(paths []string, inbox []InboxLine, resolved map[string]bool, login string, busy bool, all bool) []Item {
	var files [][]line
	for _, p := range paths {
		if lines := readTranscript(p); len(lines) > 0 {
			files = append(files, lines)
		}
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i][0].at.Before(files[j][0].at) })

	b := &builder{login: login, calls: map[string]*ToolCall{}, seen: map[string]bool{}, all: all}
	for _, lines := range files {
		for i := range lines {
			b.add(&lines[i])
		}
	}
	// a message that arrived after the last transcript line has not started its turn yet, so the last turn is not running
	for _, m := range inbox {
		if m.Queued { // not sent to Front desk yet, so it starts no turn
			continue
		}
		if m.At.After(b.end) {
			busy = false
		}
	}
	// Front desk stays busy for a few seconds after its last message ends the turn; the page shows it as done at once.
	b.midTurn = !b.ended
	b.endTurn(busy && !b.ended)

	items := b.items
	var queued []Item
	for _, m := range inbox {
		if hiddenLine(m.Sender, all) { // the desk reads it; the view does not show it
			continue
		}
		it := Item{ID: m.ID, At: m.At.In(ist), Sender: m.Sender, Role: "user", Text: m.Text, Files: infos(m.Files), Queued: m.Queued, Task: m.Task, Crosstalk: m.Crosstalk, Spoken: m.Spoken, CardTurn: m.VoiceResult != ""}
		if m.Sender == deskLinesSender {
			if t := deskLineTask.FindStringSubmatch(m.Text); t != nil {
				it.Task = t[1]
			}
		}
		if m.Ref != nil {
			it.Ref = &ItemRef{Card: m.Ref.Card, Title: m.Ref.Title, Task: m.Ref.Task}
		}
		it.Auto = !isPerson(it)
		if m.Sender != login && !resolved[m.ID] {
			it.State = "queued_for_admin"
		}
		if m.Queued { // waiting messages stay last, in the order they go
			queued = append(queued, it)
			continue
		}
		items = append(items, it)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].At.Before(items[j].At) })
	items = append(items, queued...)
	slices.Reverse(items)
	setAnswers(items)
	setAuto(items)
	setCrosstalk(items)
	return items
}

// setAuto marks the desk's replies to automatic events (Item.Auto): a turn's reply whose turn no person's message started,
// neither from the page (Answers) nor typed into the session, and which does not open with [notify]. A reply posted with
// desk say is the desk speaking to the person, so it is never one. Its words are never weighed: an empty reply to a
// Codex line folds with the line, and a long one too.
func setAuto(items []Item) {
	for i, it := range items {
		if it.Role == "front-desk" && !it.Said && it.Answers == "" && !it.typed && !it.notify {
			items[i].Auto = true
		}
	}
}

// setCrosstalk gives a Front desk reply the request of the Codex line it answers, so the page links both to the turn
// that did the work. The link must never be wrong, so a reply gets it only
// when that line alone reached its turn, the turn ended, and no other reply names the line, as the parts of a split turn do.
func setCrosstalk(items []Item) {
	refs, replies := map[string]*CrosstalkRef{}, map[string]int{}
	for _, it := range items {
		if it.Crosstalk != nil {
			refs[it.ID] = it.Crosstalk
		}
		for _, id := range it.asked {
			replies[id]++
		}
	}
	for i, it := range items {
		if it.Role != "front-desk" || it.Said || it.mixed || len(it.asked) != 1 || replies[it.asked[0]] != 1 ||
			it.Text == "" || quietDeskReply(it) {
			continue
		}
		items[i].Crosstalk = refs[it.asked[0]]
	}
}

// setAnswers links each Front desk reply to the person's message it answers: the newest of the people's page messages
// that started its turn.
func setAnswers(items []Item) {
	person := map[string]bool{}
	for _, it := range items {
		if isPerson(it) {
			person[it.ID] = true
		}
	}
	for i, it := range items {
		for _, id := range slices.Backward(it.asked) {
			if it.Role == "front-desk" && !it.Said && person[id] {
				items[i].Answers = id
				break
			}
		}
	}
}

// systemSenders write lines to a desk's inbox for the desk to act on. The threaded chat shows neither their lines nor the desk's quiet replies to them; the
// lines stay in the inbox and the transcript, and a reply in plain words still shows.
const githubSender = "github"

var systemSenders = map[string]bool{githubSender: true, deskCheckSender: true, askLineSender: true, scheduleSender: true}

// deskOnlySenders only wake or instruct the desk, so no view shows their lines or the quiet replies to them, the one
// chronological list (view=all) included. GitHub lines tell the person something, so that list keeps them.
var deskOnlySenders = map[string]bool{deskCheckSender: true, askLineSender: true, scheduleSender: true}

// hiddenLine says whether a view leaves out a line from sender: the threaded chat every system line, the full list (all)
// only the desk-only ones.
func hiddenLine(sender string, all bool) bool {
	return deskOnlySenders[sender] || systemSenders[sender] && !all
}

// quietSoFar reports whether a reply is quiet, or, while it is still being written, may become so.
func quietSoFar(text string, running bool) bool {
	_, text = splitState(text)
	_, _, text = splitTask(text)
	tags, rest := splitReplyTags(text)
	if strings.Contains(tags, "[quiet]") {
		return true
	}
	if running {
		if unfinishedTaskTag(rest) {
			return true
		}
		so := strings.TrimRight(rest, " \t\r\n")
		return len(so) <= len("[quiet]") && so == "[quiet]"[:len(so)]
	}
	return false
}

// builder walks a transcript in order. A turn runs from whatever started it to the next thing that starts one. Its last
// text is the reply; earlier text and the tool calls become steps. A turn with no text carries its steps to the next reply.
type builder struct {
	login string
	items []Item
	calls map[string]*ToolCall
	seen  map[string]bool

	ended      bool // the last line is an assistant message that ended its turn
	steps      []pendingStep
	received   []Received // what reached the turn being read
	turn       string
	system     bool     // a line the view hides (hiddenLine) reached the turn being read
	other      bool     // so did a line from anyone else
	asked      []string // the ids of the page messages that reached the turn being read
	absorbed   []absorbedMessage
	mixed      bool     // something else reached it too
	typed      bool     // a person typed into the session itself during the turn being read
	between    bool     // it came after the turn ended, so it may belong to the next
	started    []string // the tasks whose workers it started
	midTurn    bool     // the line being read arrived before the desk ended its turn
	all        bool     // keep what the threaded chat leaves out: system lines and the quiet replies to them (view=all)
	start, end time.Time
	workedMS   int64
}

type pendingStep struct {
	id    string
	at    time.Time
	text  string
	calls []*ToolCall
}

func (b *builder) add(l *line) {
	if l.UUID != "" {
		if b.seen[l.UUID] {
			return
		}
		b.seen[l.UUID] = true
	}
	switch l.Type {
	case "assistant":
		b.addAssistant(l)
		b.ended = l.Message.StopReason == "end_turn"
	case "attachment":
		// A message that arrived mid-turn.
		if a := l.Attachment; a.Type == "queued_command" {
			switch {
			case a.Origin != nil && (a.Origin.Kind == "peer" || a.Origin.Kind == "human"):
				b.midTurn, b.ended = !b.ended, false
				b.addMessage(l, a.Origin, a.Prompt)
			default: // a page message, which carries its channel's origin, or a notice
				b.mixed, b.between = true, b.ended
				if a.Origin == nil && !b.start.IsZero() {
					b.addNotice(l, a.Prompt)
				} else if a.Origin != nil && a.Origin.Kind == "channel" && !b.ended {
					b.askedMidTurn(a.Prompt)
				}
			}
		}
	case "user":
		b.midTurn, b.ended = !b.ended, false
		b.addUser(l)
	}
}

func (b *builder) addAssistant(l *line) {
	d := l.decode()
	if !d.blocksOK {
		return
	}
	blocks := d.blocks
	if b.start.IsZero() {
		b.start = l.at
	}
	b.end = l.at
	if b.turn == "" {
		b.turn = l.UUID
	}
	for _, bl := range blocks {
		switch bl.Type {
		case "text":
			if strings.TrimSpace(bl.Text) != "" {
				b.steps = append(b.steps, pendingStep{id: l.UUID, at: l.at, text: bl.Text})
			}
		case "tool_use":
			if b.calls[bl.ID] != nil {
				continue
			}
			call := newToolCall(bl)
			b.calls[bl.ID] = call
			if len(b.steps) == 0 {
				b.steps = append(b.steps, pendingStep{})
			}
			last := &b.steps[len(b.steps)-1]
			last.calls = append(last.calls, call)
		}
	}
}

func (b *builder) addUser(l *line) {
	d := l.decode()
	text := d.text
	if !d.textOK {
		if !d.blocksOK {
			return
		}
		sawText := false
		for _, bl := range d.blocks {
			switch bl.Type {
			case "tool_result":
				if call := b.calls[bl.ToolUseID]; call != nil {
					call.setOutput(bl.flat)
					b.started = append(b.started, startedBy(call, bl.flat)...)
				}
				if !b.start.IsZero() {
					b.end = l.at
				}
			case "text":
				text, sawText = text+bl.Text, true
			case "image":
				text, sawText = text+"[image]", true
			}
		}
		if !sawText {
			return
		}
	}
	switch {
	case l.IsCompactSummary:
		b.endTurn(false)
	case l.Origin != nil && (l.Origin.Kind == "peer" || l.Origin.Kind == "human") && (l.Origin.Kind == "peer" || !l.IsMeta):
		b.addMessage(l, l.Origin, text)
	case l.PromptSource == "system" || l.Origin != nil: // a scheduled prompt or a task notification
		b.endTurn(false)
		b.start, b.end = l.at, l.at
		b.addNotice(l, text)
	default: // text injected into the running turn, such as a loaded skill
		b.mixed = true
	}
}

func (b *builder) addMessage(l *line, o *origin, text string) {
	b.endTurn(false)
	b.start, b.end = l.at, l.at
	b.mixed = true
	if strings.HasPrefix(text, startupPrompt) || strings.HasPrefix(text, "<command-") || strings.HasPrefix(text, "<local-command-") {
		return
	}
	if strings.HasPrefix(text, recoveryPrompt) || strings.HasPrefix(text, restartPrompt) {
		b.addNotice(l, text)
		return
	}
	sender := b.login
	if o.Kind == "peer" {
		sender = o.Name
		text = peerBody(o, text)
	}
	if strings.TrimSpace(text) == "" {
		return
	}
	if o.Kind == "peer" {
		b.received = append(b.received, Received{ID: l.UUID, At: l.at, Kind: "message", Name: sender, Text: capText(text)})
		return
	}
	b.typed = true
	b.items = append(b.items, Item{ID: l.UUID, At: l.at, Sender: sender, Role: "user", Text: text})
}

var (
	pageSender   = regexp.MustCompile(`^<channel source="plugin:frontdesk:frontdesk" sender="([^"]*)"`)
	pageID       = regexp.MustCompile(`^<channel source="plugin:frontdesk:frontdesk" sender="[^"]*" id="([^"]*)"`)
	replyTags    = regexp.MustCompile(`^(?:[ \t]*\[(?:quiet|notify|(?:task|card|area|state):[^[\]\n]*)\][ \t]*(?:\r?\n)?)+`)
	noticeParts  = regexp.MustCompile(`(?s)<(summary|event|result)>\n?(.*?)\n?</(?:summary|event|result)>`)
	channelInbox = regexp.MustCompile(`<channel [^>]*inbox="([^"]+)"`)
)

// askedMidTurn records a person's page message the running turn took in while it worked (Claude Code absorbs it into the
// turn, so no line of its own starts one): the turn's reply answers it, and a voice call finds that reply by it.
// absorbedMessage is a person's page message taken into the running turn, with the number of steps the turn had then:
// only text the desk wrote after it answers it.
type absorbedMessage struct {
	id    string
	after int
	pos   int // where it falls among b.asked, which keeps the order the messages came in
}

func (b *builder) askedMidTurn(text string) {
	text = strings.TrimSpace(text)
	m := pageSender.FindStringSubmatch(text)
	if m == nil || systemSenders[m[1]] {
		return
	}
	if id := pageID.FindStringSubmatch(text); id != nil {
		b.absorbed = append(b.absorbed, absorbedMessage{id: id[1], after: len(b.steps), pos: len(b.asked)})
		b.other = true // a person's words reached the turn: its reply shows even when quiet
	}
}

// addNotice records a task notification, channel event or scheduled prompt the turn is reading.
func (b *builder) addNotice(l *line, text string) {
	text = strings.TrimSpace(text)
	// a page message shows from the inbox as the sender's own message, so it is not a notice the turn received
	if m := pageSender.FindStringSubmatch(text); m != nil {
		b.system = b.system || hiddenLine(m[1], b.all)
		b.other = b.other || !hiddenLine(m[1], b.all)
		if id := pageID.FindStringSubmatch(text); id != nil && !systemSenders[m[1]] {
			b.asked = append(b.asked, id[1])
		} else {
			b.mixed = true
		}
		return
	}
	b.mixed = true
	if text == "" || strings.HasPrefix(text, startupPrompt) || strings.HasPrefix(text, `<channel source="plugin:frontdesk:frontdesk"`) {
		return
	}
	r := Received{ID: l.UUID, At: l.at, Kind: "notice", Name: "Channel event", Text: capText(text)}
	switch {
	case strings.HasPrefix(text, "<task-notification>"):
		r.Name = "Task notification"
		var rest []string
		for _, m := range noticeParts.FindAllStringSubmatch(text, -1) {
			if m[1] == "summary" {
				r.Name = m[2]
			} else {
				rest = append(rest, m[2])
			}
		}
		if len(rest) > 0 {
			r.Text = capText(strings.Join(rest, "\n"))
		}
	case strings.HasPrefix(text, recoveryPrompt), strings.HasPrefix(text, restartPrompt):
		r.Name = "Automatic recovery"
	case strings.HasPrefix(text, "<channel "):
		if m := channelInbox.FindStringSubmatch(text); m != nil {
			r.Name = "Channel event: " + m[1]
		}
	default:
		r.Kind, r.Name = "scheduled", "Scheduled check"
	}
	if r.ID == "" {
		r.ID = "notice-" + l.at.Format(time.RFC3339Nano)
	}
	b.received = append(b.received, r)
}

func capText(s string) string {
	s, _ = capField(s)
	return s
}

var peerWrapper = regexp.MustCompile(`(?s)<cross-session-message[^>]*>\n?(.*?)\n?</cross-session-message>`)

func peerBody(o *origin, text string) string {
	if o.Body != "" {
		return o.Body
	}
	if m := peerWrapper.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return text
}

// endTurn closes the turn. While Front desk is busy the last turn is still running, so it is listed even before its
// first text, with the steps so far.
func (b *builder) endTurn(running bool) {
	if b.start.IsZero() {
		return
	}
	// a line that splits a turn the desk has not ended (a card answered, a worker's message absorbed mid-turn) leaves the
	// page messages that started it with the rest of the turn: they, not that line, say where its reply goes
	answered := 0 // how many of b.absorbed this part's reply answers
	defer func() {
		b.system, b.other = false, false
		if !b.midTurn {
			b.asked, b.typed, b.mixed, b.between, b.started = nil, false, b.between, false, nil
			b.absorbed = nil
			return
		}
		// the rest of the turn answers the messages this part did not; the steps it keeps are all after them
		b.absorbed = b.absorbed[answered:]
		for i := range b.absorbed {
			b.absorbed[i].after = min(b.absorbed[i].after, len(b.steps))
		}
	}()
	worked := b.end.Sub(b.start).Milliseconds()
	b.workedMS += worked
	first, last := b.start, b.end
	b.start, b.end = time.Time{}, time.Time{}

	reply := -1
	for i, s := range b.steps {
		if s.text != "" {
			reply = i
		}
	}
	received := b.received
	b.received = nil
	// a silent turn shows only when a session wrote to it: scheduled and notification turns would fill the chat
	shown := reply >= 0 || running && len(b.steps) > 0
	for _, r := range received {
		shown = shown || r.Kind == "message"
	}
	if !shown {
		b.turn = "" // steps carry to the next reply, but the next turn is its own turn
		return
	}
	// a quiet reply to hidden lines alone is not shown, as the lines are not (hiddenLine), even while it is written;
	// steps carried from an earlier silent turn go on to the next reply
	if b.system && !b.other && len(received) == 0 && reply >= 0 && quietSoFar(b.steps[reply].text, running) {
		b.steps = slices.DeleteFunc(b.steps, func(s pendingStep) bool { return !s.at.Before(first) })
		b.workedMS -= worked
		b.turn = ""
		return
	}
	if b.turn == "" && len(received) > 0 {
		b.turn = received[0].ID
	}
	// an absorbed message is answered only by text written after it: earlier words in the turn may be progress
	asked := b.asked
	for _, a := range b.absorbed {
		if reply < a.after {
			break
		}
		at := min(a.pos+answered, len(asked))
		asked = slices.Insert(slices.Clip(asked), at, a.id)
		answered++
	}
	it := Item{Sender: frontDesk, Role: "front-desk", Turn: b.turn, Running: running, Received: received, asked: asked, typed: b.typed, mixed: b.mixed || b.midTurn, Started: b.started,
		part: b.midTurn}
	if reply >= 0 {
		it.ID, it.At = b.steps[reply].id, b.steps[reply].at
		replyText(&it, b.steps[reply].text)
		if running && unfinishedTaskTag(it.Text) {
			it.Text = "" // the tag is still being written: the running turn shows without words until it lands
		}
	} else {
		it.ID, it.At = b.turn, last
	}
	if !running {
		worked := b.workedMS
		it.WorkedMS = &worked
	}
	for i, s := range b.steps {
		text := s.text
		if i == reply {
			text = ""
		}
		if text == "" && len(s.calls) == 0 {
			continue
		}
		calls := s.calls
		if calls == nil {
			calls = []*ToolCall{}
		}
		it.Steps = append(it.Steps, Step{Text: text, ToolCalls: calls})
		for _, c := range calls {
			it.Media = append(it.Media, sentFiles(c)...)
		}
	}
	b.items = append(b.items, it)
	b.steps, b.workedMS, b.turn = nil, 0, ""
}

var areaTag = regexp.MustCompile(`^\[area:\s*([^\]\n]+?)\s*\][ \t]*(?:\n|$)`)

func splitArea(text string) (area, rest string) {
	m := areaTag.FindStringSubmatchIndex(text)
	if m == nil || strings.TrimSpace(text[m[1]:]) == "" {
		return "", text
	}
	return text[m[2]:m[3]], text[m[1]:]
}

func newToolCall(bl block) *ToolCall {
	input, cut := capField(string(bl.Input))
	return &ToolCall{ID: bl.ID, Name: bl.Name, Summary: summarize(bl.Name, bl.Input), Input: input, Truncated: cut}
}

func (c *ToolCall) setOutput(s string) {
	var cut bool
	c.Output, cut = capField(s)
	c.Truncated = c.Truncated || cut
}

// capField cuts s to maxField bytes without splitting a rune.
func capField(s string) (string, bool) {
	if len(s) <= maxField {
		return s, false
	}
	end := maxField
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end], true
}

// flatten renders a tool result, which is a string or a list of blocks; anything but text shows as its type.
func flatten(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []block
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return ""
	}
	parts := make([]string, 0, len(blocks))
	for _, bl := range blocks {
		if bl.Type == "text" {
			parts = append(parts, bl.Text)
		} else {
			parts = append(parts, "["+bl.Type+"]")
		}
	}
	return strings.Join(parts, "\n")
}

// summaryFields lists, per tool, the input fields a summary shows; the first one present wins.
var summaryFields = map[string][]string{
	"Agent":         {"description"},
	"Bash":          {"description", "command"},
	"CronCreate":    {"cron"},
	"CronDelete":    {"id"},
	"Edit":          {"file_path"},
	"EnterWorktree": {"name", "path"},
	"Glob":          {"pattern"},
	"Grep":          {"pattern"},
	"Monitor":       {"description", "command"},
	"NotebookEdit":  {"notebook_path"},
	"Read":          {"file_path"},
	"SendMessage":   {"to"},
	"Skill":         {"skill"},
	"TaskCreate":    {"subject"},
	"TaskStop":      {"task_id"},
	"ToolSearch":    {"query"},
	"WebFetch":      {"url"},
	"WebSearch":     {"query"},
	"Write":         {"file_path"},
}

func summarize(name string, input json.RawMessage) string {
	var fields map[string]any
	if err := json.Unmarshal(input, &fields); err != nil && !errors.Is(err, io.EOF) {
		return clip(name)
	}
	for _, field := range summaryFields[name] {
		if v, ok := fields[field].(string); ok && strings.TrimSpace(v) != "" {
			return clip(name + ": " + strings.Join(strings.Fields(v), " "))
		}
	}
	return clip(name)
}

func clip(s string) string {
	if utf8.RuneCountInString(s) <= maxSummary {
		return s
	}
	return string([]rune(s)[:maxSummary])
}

// replyText reads a desk reply's words as the chat shows them: its [state: ...] tag sets its thread's state, its
// first-line [task: ...] or [card: ...] tag names its thread, an [area: ...] tag its area. A reply of a turn and a said reply (desk_say.go) are read alike.
func replyText(it *Item, text string) {
	it.SetsState, text = splitState(text)
	task, card, rest := splitTask(text)
	it.Task, it.card, it.tagged = task, card, task != "" || card != ""
	it.Area, it.Text = splitArea(rest)
	it.readReplyBody(it.Text)
}

func splitReplyTags(text string) (tags, rest string) {
	tags = replyTags.FindString(text)
	return tags, text[len(tags):]
}

func (it *Item) readReplyBody(text string) {
	text, it.asks = cutAskLines(text)
	tags, text := splitReplyTags(text)
	it.Quiet = strings.Contains(tags, "[quiet]")
	it.notify = strings.Contains(tags, "[notify]")
	it.Text = text
	it.Linked, it.Views = replyVisuals(it.Text)
}

// replyVisuals reads linked files and views the same way for original and tidied replies.
func replyVisuals(text string) ([]LinkedFile, []View) {
	return replyFiles(text), parseViews(text)
}

// LinkedFile is a task file named in a desk reply, with its metadata from the store.
type LinkedFile struct {
	ID    string `json:"id"`
	Media string `json:"media"`
	Label string `json:"label"`
	About string `json:"about,omitempty"`
}

// maxReplyFiles limits how many linked files one reply shows.
const maxReplyFiles = 4

// maxReplyLinks bounds how many link matches one reply is scanned for, so a reply of many links allocates little.
const maxReplyLinks = 4 * maxReplyFiles

// replyFileLink recognizes artifact links on production, on staging or relative to the site.
var replyFileLink = regexp.MustCompile(`(?:^|[\s(\[<"'*])(?:` + regexp.QuoteMeta(publicOrigin) + `)?/factory/artifacts\?a=([^\s)\]<>"']+)`)

// taskImageID matches the id the store assigns to a task file.
var taskImageID = regexp.MustCompile(`^[0-9a-f]{24}$`)

// mdCode is Markdown code, whose links are examples, not attachments.
var mdCode = regexp.MustCompile("```[\\s\\S]*?(?:```|\\z)|(?m:^[ \\t]*~~~[\\s\\S]*?(?:^[ \\t]*~~~|\\z))|(?m:^(?: {4}|\\t).*$)|``[^\\n]*?``|`[^`\\n]*`")

// replyFiles collects distinct task-file links outside code in the order the reply names them.
func replyFiles(text string) []LinkedFile {
	if !strings.Contains(text, "/factory/artifacts?a=") {
		return nil
	}
	var out []LinkedFile
	for _, match := range replyFileLink.FindAllStringSubmatch(mdCode.ReplaceAllString(text, " "), maxReplyLinks) {
		id := strings.TrimRight(match[1], ".,;:!?*")
		if !taskImageID.MatchString(id) || slices.Contains(out, LinkedFile{ID: id}) {
			continue
		}
		out = append(out, LinkedFile{ID: id})
		if len(out) == maxReplyFiles {
			break
		}
	}
	return out
}
