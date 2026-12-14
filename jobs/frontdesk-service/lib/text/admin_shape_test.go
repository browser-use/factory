package text

import (
	"strings"
	"testing"
)

func TestAdminShape(t *testing.T) {
	long := strings.Repeat("word ", AdminMaxWords) + "end."
	for _, c := range []struct {
		text, refuse string
	}{
		{"Hi Alex, the export button was hidden in the compact layout. We fixed it. Could you try exporting a sample drawing?", ""},
		{"Thanks Alex, I am looking at the color picker now. I will update you soon.", ""},
		{"Hi Alex, there are 10 sample drawings in the gallery. I can show you where they are.\n\nThe export button moved on 1 January 2000. Look for it under File.", ""},
		{"Hi, to show the grid:\n1. Open Settings.\n2. Click Show grid.", ""},
		{"*Better caption for exports*\nYou asked about exporting a drawing.", "headline"},
		{"Hi Alex, sorry.\n*What happened:* the drawing grid is hidden.", "bold label"},
		{long, "words"},
		{"One here now. Two here now. Three here now. Four here now.", "4 sentences"},
		{"Hi.\n\n> " + long, ""},
		{"Hi:\n- *Status:* Everything works now.", "bold label"},
		{"- *Status update*\n  Everything works now.", "headline"},
		{"- " + strings.Repeat("word ", AdminMaxWords), ""},
		{"Hi, steps:\n- One is here now. Two is here now. Three is here now.\n  Four is here now.", "4 sentences"},
		{"Hi, \"" + long + "\" is the error.\n> an unmatched \" quote", ""},
	} {
		err := AdminShape(c.text)
		if c.refuse == "" && err != nil {
			t.Errorf("%q refused: %v", c.text, err)
		}
		if c.refuse != "" && (err == nil || !strings.Contains(err.Error(), c.refuse)) {
			t.Errorf("%q: got %v, want a refusal naming %q", c.text, err, c.refuse)
		}
	}
}
