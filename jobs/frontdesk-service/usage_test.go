package frontdesk

import (
	"os"
	"regexp"
	"slices"
	"testing"
)

// TestUsageListsEveryCommand keeps the usage a bare run prints in step with the words main answers.
func TestUsageListsEveryCommand(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	words := regexp.MustCompile(`os\.Args\[1\] [!=]= "([a-z-]+)"`).FindAllSubmatch(src, -1)
	if len(words) < 10 {
		t.Fatalf("found only %d commands in main.go", len(words))
	}
	for _, w := range words {
		if !slices.Contains(commands, string(w[1])) {
			t.Errorf("command %q is missing from commands", w[1])
		}
	}
}
