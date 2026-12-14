package frontdesk

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Every session, Front desk and teammates' desks included, is denied the claude.ai Slack connector: the managed settings
// apply to all of them and nothing can override them. Factory posts go through the bot.
func TestManagedSettingsDenySlackConnector(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "claude", "managed-settings.json"))
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("config/ is not here: the deploy job tests an export of jobs/ only")
	}
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Permissions struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(settings.Permissions.Deny, "mcp__claude_ai_Slack") {
		t.Fatalf("managed settings deny %v", settings.Permissions.Deny)
	}
}
