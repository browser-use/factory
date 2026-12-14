package frontdesk

import (
	"slices"
	"testing"
	"time"
)

// The voice seed leaves out card turns: read-backs and the requests they answer, the spoken turns the service answered
// with a read-back's state, the tapped-Confirm lines and the desk's replies to them; other turns stay, a "No." that
// answers no read-back included.
func TestVoiceSeedLeavesOutCardTurns(t *testing.T) {
	items := []seedItem{ // oldest first here; the chat lists them newest first
		{ID: "m1", Role: "user", Text: "Which birds visit the feeder?", Spoken: true},
		{ID: "r1", Role: "front-desk", Text: "Finches come by most mornings.", Answers: "m1"},
		{ID: "m3", Role: "user", Text: voiceTapLine + " The service already did this; tell them: Done: Window shelf."},
		{ID: "s3", Role: "user", Sender: deskLinesSender, Text: "card answered · feeder-location · Window shelf"}, // a system line
		{ID: "m3s", Role: "user", Text: "I saw one yesterday.", Spoken: true, Sender: primaryAdminLogin},          // said before the desk replied to the tap
		{ID: "r3", Role: "front-desk", Text: "The feeder location is recorded."},                                  // nothing links a reply to the tap line
		{ID: "r3h", Role: "front-desk", Text: "[quiet]", Hidden: true},
		{ID: "r3b", Role: "front-desk", Text: "The location card is closed."},
		{ID: "m4", Role: "user", Text: "Choose the glazed bowl for the birdbath.", Spoken: true},
		{ID: "m4y", Role: "user", Text: "I mean the shallow glazed bowl.", Spoken: true}, // before the desk replied; the reply links it
		{ID: "r4", Role: "front-desk", Text: `Pick option 2, Shallow bowl, on "Birdbath bowl"? Tap Confirm, or say confirm when the countdown ends.`, Answers: "m4y"},
		{ID: "r4z", Role: "front-desk", Text: "The shallow bowl fits the pedestal."}, // unlinked, about the same card
		{ID: "m4x", Role: "user", Text: "How deep is that bowl?", Spoken: true, CardTurn: true},
		{ID: "r4x", Role: "front-desk", Text: "Nothing was answered by voice; tap Confirm to answer it.", Answers: "m4x"},
		{ID: "m4b", Role: "user", Text: "Does it have a drain?", Spoken: true, CardTurn: true},
		{ID: "r4b", Role: "front-desk", Text: "Nothing was answered by voice; tap Confirm to answer it.", Answers: "m4b"},
		{ID: "m4c", Role: "user", Text: "Can we compare the sizes?", Spoken: true, CardTurn: true},
		{ID: "r4c", Role: "front-desk", Text: "Still nothing answered; tap Confirm.", Answers: "m4c"},
		{ID: "m5", Role: "user", Text: "Confirm.", Spoken: true, CardTurn: true},
		{ID: "r5", Role: "front-desk", Text: "Its spoken confirm already ended; tap Confirm.", Answers: "m5"},
		{ID: "m6a", Role: "user", Text: "Select the cedar roof for the nesting box.", Spoken: true},
		{ID: "r6a", Role: "front-desk", Text: `Pick option 1, Cedar roof, on "Nesting box roof"? Tap **Confirm** on screen.`}, // unlinked
		{ID: "m6", Role: "user", Text: "Cancel.", Spoken: true, CardTurn: true},
		{ID: "r6", Role: "front-desk", Text: "Cancelled, nothing was answered.", Answers: "m6"},
		{ID: "m7", Role: "user", Text: "Has the pond thawed?", Spoken: true},
		{ID: "r7", Role: "front-desk", Text: "There is still ice near the bank."}, // unlinked, and no card turn
		{ID: "m8", Role: "user", Text: "I will check again tomorrow.", Spoken: true},
		{ID: "r8", Role: "front-desk", Text: "The forecast calls for warmer weather.", Answers: "m8"},
	}
	for i := range items {
		if items[i].Role == "user" && items[i].Sender == "" {
			items[i].Sender = primaryAdminLogin
		}
	}
	items[2].Sender = deskLinesSender // the tap line
	slices.Reverse(items)
	said := map[string]string{"m1": textHash("Finches come by most mornings."), "m8": textHash("The forecast calls for warmer weather.")}
	for _, it := range items {
		if it.Role == "front-desk" && it.Answers != "" {
			said[it.Answers] = textHash(it.Text)
		}
	}
	for chat, want := range map[bool][]string{
		false: {"Which birds visit the feeder?", "Finches come by most mornings.", "I saw one yesterday.", "Has the pond thawed?", "I will check again tomorrow.", "The forecast calls for warmer weather."},
		true: {"Which birds visit the feeder?", "Finches come by most mornings.", "I saw one yesterday.", "Has the pond thawed?",
			"There is still ice near the bank.", "I will check again tomorrow.", "The forecast calls for warmer weather."},
	} {
		var got []string
		for _, turn := range pickSeed(items, chat, said) {
			got = append(got, turn.Text)
		}
		if !slices.Equal(got, want) {
			t.Errorf("chat %v: seed %q", chat, got)
		}
	}
}

// A spoken message the service answered with a read-back's state is marked in the chat, so the seed can leave it out,
// and a read-back is recognised with the desk's markdown emphasis or line breaks in it.
func TestChatMarksCardTurns(t *testing.T) {
	items := buildChat(nil, []InboxLine{
		{ID: "a", At: time.Now(), Sender: primaryAdminLogin, Text: "confirm", Spoken: true, VoiceResult: "Nothing was answered by voice."},
		{ID: "b", At: time.Now(), Sender: primaryAdminLogin, Text: "what is next", Spoken: true},
	}, nil, primaryAdminLogin, false, true)
	card := map[string]bool{}
	for _, it := range items {
		card[it.ID] = it.CardTurn
	}
	if !card["a"] || card["b"] {
		t.Fatalf("card turns: %v", card)
	}
	for _, text := range []string{"Pick option 1? Tap **Confirm** on screen.", "Pick option 1?\nTap\nconfirm, or say confirm when the countdown ends."} {
		if !isVoiceReadback(text) {
			t.Fatalf("a read-back was not recognised: %q", text)
		}
	}
	if isVoiceReadback("Changes that say confirm or cancel can't be read back clearly; tap the card.") {
		t.Fatal("a refusal that names the words was taken for a read-back")
	}
}
