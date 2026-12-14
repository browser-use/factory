package frontdesk

import (
	"fmt"
	"testing"
	"time"
)

// New card records use one stored kind, including callers still sending legacy kinds.
func TestNewCardsHaveOneStoredKind(t *testing.T) {
	st := testStore(t)
	for i, kind := range []string{"", "approval", "ask", "todo"} {
		ts := fmt.Sprintf("1.%d", i)
		if err := st.recordCard(t.Context(), ts, cardWrite{Action: "posted", Task: "fixture", Kind: kind}, time.Now()); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := st.db.QueryRowContext(t.Context(), "SELECT kind FROM cards WHERE ts = ?", ts).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != "approval" {
			t.Errorf("input kind %q: stored %q, want approval", kind, got)
		}
	}
}
