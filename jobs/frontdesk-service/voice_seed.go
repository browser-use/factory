package frontdesk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Each new voice call starts with the last turns of the person's chat with this desk as short-term context (task
// voice-seed-context), so the voice remembers the previous call. By default only turns already said in a voice call go
// back to the engine: the person's spoken messages and the desk replies the call handed to the engine to say, so no text
// reaches a provider that was not said through one before. With Settings › General › "Use recent chat as context"
// (context "chat") the last turns of the whole chat go, text only.
// Seeded turns are context for the engine alone: nothing of them reaches the desk, so they never approve anything.
const (
	maxSeedTurns = 20
	// a turn is cut where the page cuts a spoken reply (voiceCall.ts SPOKEN_REPLY_MAX), in UTF-16 units as the page counts
	maxSeedTurnText = 1500
	// bytes: under GPT-Live's 8,192 seed tokens even at a token a byte
	maxSeedText = 8000
	seedCut     = ". The rest is in the chat."
	// how far back the chat is read for turns
	seedChatItems = maxPageSize
)

// seedTurn is one turn a call starts with: the person's ("user") or the desk's ("desk").
type seedTurn struct {
	Role string
	Text string
}

// seedItem is the part of a chat item (Item) the seed reads.
type seedItem struct {
	Sender   string `json:"sender"`
	ID       string `json:"id"`
	Role     string `json:"role"`
	Text     string `json:"text"`
	Answers  string `json:"answers"`
	Spoken   bool   `json:"spoken"`
	Hidden   bool   `json:"hidden"`
	Running  bool   `json:"running"`
	CardTurn bool   `json:"card_turn"`
}

// pickSeed chooses the turns from a desk's chat, newest first as the chat lists them, and returns at most maxSeedTurns of
// them, oldest first, within maxSeedText. Without chat, only voice turns: spoken messages, and a reply to one only when
// its text now, as a call says it, has the hash the call stored for what it said (said, by spoken message), so a reply
// the call never said, or one edited or restored since, stays out.
func pickSeed(items []seedItem, chat bool, said map[string]string) []seedTurn {
	cards := cardTurns(items)
	var out []seedTurn
	size := 0
	for _, it := range items {
		if it.Hidden || it.Running || it.Role != "user" && it.Role != "front-desk" || !chat && it.Role == "user" && !it.Spoken ||
			it.Role == "user" && !isPerson(Item{Role: it.Role, Sender: it.Sender}) || cards[it.ID] {
			continue
		}
		text := spokenText(it.Text)
		if text == "" || !chat && it.Role == "front-desk" && (said[it.Answers] == "" || said[it.Answers] != textHash(text)) {
			continue
		}
		if size += len(text); size > maxSeedText {
			break
		}
		role := "user"
		if it.Role == "front-desk" {
			role = "desk"
		}
		out = append(out, seedTurn{Role: role, Text: text})
		if len(out) == maxSeedTurns {
			break
		}
	}
	slices.Reverse(out)
	return out
}

// voiceSeed reads the desk's chat as the person reads it, through the service's own conversation route, and picks the
// call's first turns. Any failure starts the call without them.
func (s *server) voiceSeed(r *http.Request, service http.Handler, chat bool) []seedTurn {
	q := url.Values{"view": {"all"}, "page_size": {strconv.Itoa(seedChatItems)}, "as": {factoryViewer(r)}}
	if desk := r.URL.Query().Get("desk"); desk != "" {
		q.Set("desk", desk)
	}
	reply := &factoryReply{header: http.Header{}}
	service.ServeHTTP(reply, factoryRequest(r, http.MethodGet, "/conversation?"+q.Encode(), nil, ""))
	var page struct {
		Items []seedItem `json:"items"`
	}
	if reply.status != 0 && reply.status != http.StatusOK || json.Unmarshal(reply.body.Bytes(), &page) != nil {
		slog.Warn("factory.voice_seed_failed", "status", reply.status)
		return nil
	}
	var said map[string]string
	if !chat {
		said = s.repliesSaid(r.Context(), page.Items)
	}
	return pickSeed(page.Items, chat, said)
}

// repliesSaid is the hash of what calls said back to the spoken messages among items, from their stored turns (voice
// timing): the page stores the SHA-256 of the reply text it handed its engine, never the words.
func (s *server) repliesSaid(ctx context.Context, items []seedItem) map[string]string {
	said := map[string]string{}
	var ids []string
	for _, it := range items {
		if it.Spoken {
			ids = append(ids, it.ID)
		}
	}
	if len(ids) == 0 || s.cfg.store == nil {
		return said
	}
	raw, _ := json.Marshal(ids) //nolint:errchkjson // strings
	rows, err := s.cfg.store.db.QueryContext(ctx, `SELECT message, said FROM voice_turns
		WHERE message IN (SELECT value FROM json_each(?)) AND said != ''`, string(raw))
	if err != nil {
		return said
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var message, hash string
		if rows.Scan(&message, &hash) == nil {
			said[message] = hash
		}
	}
	if rows.Err() != nil {
		return map[string]string{}
	}
	return said
}

// textHash is the hex SHA-256 of text, as the page's sha256Hex (voiceCall.ts) makes it.
func textHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

var (
	mdFence = regexp.MustCompile("```[\\s\\S]*?```")
	// a Markdown image, as the page's PICTURE (voiceCall.ts): a call never says one
	mdPicture = regexp.MustCompile(`!\[(?:[^[\]\n]|\[[^[\]\n]*\])*\]\([^)]*\)`)
	mdLink    = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	mdMarks   = regexp.MustCompile("[*_`#>|]")
	// JavaScript's \s, which spokenReply collapses
	spaces = regexp.MustCompile(`[\t\n\v\f\r \x{00A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}]+`)
)

// spokenText is a turn as a voice call says it, as the page's spokenReply (voiceCall.ts) makes it: no Markdown marks,
// links as their words, and the first part of a long text, counted in UTF-16 units as the page counts.
func spokenText(text string) string {
	text = mdFence.ReplaceAllString(text, " ")
	text = mdPicture.ReplaceAllString(text, " ")
	text = mdLink.ReplaceAllString(text, "$1")
	text = mdMarks.ReplaceAllString(text, "")
	text = strings.Trim(spaces.ReplaceAllString(text, " "), " ")
	units := utf16.Encode([]rune(text))
	if len(units) <= maxSeedTurnText {
		return text
	}
	units = units[:maxSeedTurnText-len(seedCut)]
	// a pair the cut splits loses its first half too, so no broken character is sent
	if n := len(units); units[n-1] >= 0xD800 && units[n-1] < 0xDC00 {
		units = units[:n-1]
	}
	cut := string(utf16.Decode(units))
	if i := strings.LastIndexByte(cut, ' '); i >= 0 {
		cut = cut[:i]
	}
	return cut + seedCut
}

// gptLiveInput is the seed as GPT-Live's session input: prior text messages.
func gptLiveInput(seed []seedTurn) []any {
	out := make([]any, 0, len(seed))
	for _, t := range seed {
		role, kind := "user", "input_text"
		if t.Role == "desk" {
			role, kind = "assistant", "output_text"
		}
		out = append(out, map[string]any{"type": "message", "role": role, "content": []any{map[string]any{"type": kind, "text": t.Text}}})
	}
	return out
}

// geminiSeed is the seed as the message the page sends Gemini right after its setup: earlier turns that start no answer.
func geminiSeed(seed []seedTurn, speakFirst bool) json.RawMessage {
	if len(seed) == 0 && !speakFirst {
		return nil
	}
	turns := make([]any, 0, len(seed)+1)
	for _, t := range seed {
		role := "user"
		if t.Role == "desk" {
			role = "model"
		}
		turns = append(turns, map[string]any{"role": role, "parts": []any{map[string]any{"text": t.Text}}})
	}
	if speakFirst {
		turns = append(turns, map[string]any{"role": "user", "parts": []any{map[string]any{"text": "Catch me up."}}})
	}
	raw, _ := json.Marshal(map[string]any{"clientContent": map[string]any{"turns": turns, "turnComplete": speakFirst}}) //nolint:errchkjson // only strings, maps and slices
	return raw
}

// cardTurns are the chat items about card actions in a call, which the seed leaves out: the desk handles card actions, not the voice engine.
// They are the read-backs (voice_cards.go) and the requests they answer (every spoken turn since the desk last replied); the
// spoken turns the service answered with a read-back's state (CardTurn) and its tapped-Confirm lines; and the desk's
// replies to those and to read-backs, linked to one or up to the person's next spoken turn (a tapped-Confirm line comes from the
// desk-lines sender, so nothing links a reply to it; the desk's replies after a tap are left out even past a spoken
// turn said before them). Lines that are no spoken turn change nothing here, and pickSeed leaves out lines from no person, such as
// the service's card-answered lines.
func cardTurns(items []seedItem) map[string]bool {
	out := map[string]bool{}
	card, tapped, tapReplied := false, false, false
	var turn []string                           // the spoken turns since the desk last replied, one of which asked for the read-back
	for _, it := range slices.Backward(items) { // oldest first
		switch {
		case it.Hidden || it.Running:
		case it.Role == "front-desk" && isVoiceReadback(it.Text):
			out[it.ID], out[it.Answers], card = true, true, true
			for _, id := range turn {
				out[id] = true
			}
			turn = nil
		case it.Role == "front-desk":
			if card || tapped {
				out[it.ID] = true
			}
			turn, tapReplied = nil, tapped
		case it.Role == "user" && strings.HasPrefix(it.Text, voiceTapLine):
			out[it.ID], card, tapped, tapReplied = true, true, true, false
		case it.Role == "user" && it.Spoken:
			card, turn = it.CardTurn, append(turn, it.ID)
			tapped = tapped && !tapReplied
			if card {
				out[it.ID] = true
			}
		}
	}
	delete(out, "")
	for _, it := range items {
		if it.Role == "front-desk" && out[it.Answers] {
			out[it.ID] = true
		}
	}
	return out
}
