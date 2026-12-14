package frontdesk

import (
	"path/filepath"
	"testing"
)

// A reply shows once, in its own turn, while the next turn runs.
func TestReplyShowsOnceWhenALineStartsTheNextTurn(t *testing.T) {
	reply := "Got it: keep the blue sticker."
	path := writeLines(t, filepath.Join(t.TempDir(), "a.jsonl"),
		user(t, "u1", 0, "human", "keep the blue sticker"),
		jl(t, map[string]any{"type": "assistant", "uuid": "a1", "timestamp": ts(2),
			"message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": reply}}}}),
		jl(t, map[string]any{"type": "user", "uuid": "c1", "timestamp": ts(4), "origin": map[string]any{"kind": "channel"},
			"message": map[string]any{"role": "user", "content": `<channel source="plugin:frontdesk:frontdesk" sender="factory-cards" id="msg_stall">stall report</channel>`}}),
	)
	items := buildChat([]string{path}, nil, nil, login, true, true)
	shown := 0
	for _, it := range items {
		if it.Text == reply {
			shown++
			if it.Running || it.ID != "a1" {
				t.Errorf("the reply shows in the wrong turn: %+v", it)
			}
		}
	}
	if shown != 1 {
		t.Fatalf("reply shown %d times: %+v", shown, items)
	}
}
