package slack

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	testBotUser    = "U7654320"
	testBotID      = "B7654320"
	testReaderUser = "U7654321"
)

var (
	testPreviewLink = regexp.MustCompile(`^https://(one|two)\.example\.test/demo/artifacts\?a=([0-9a-f]{24})$`)
	testTimestamp   = regexp.MustCompile(`^[0-9]{1,12}\.[0-9]{1,8}$`)
	testConfig      = Config{
		Host:      testStateHost{},
		Workspace: "example", BotID: testBotID, BotUser: testBotUser, ReaderUser: testReaderUser,
		AlwaysChannels: map[string]string{"C7654321": "project-one", "C7654322": "project-two"},
		LogAccount:     "example-sender", LogName: "Example Sender", Location: time.FixedZone("fixture", 19800),
		SharedRefusal: errors.New("no shared channels; use customer-notify"),
		StateDir: func() string {
			home, _ := os.UserHomeDir()
			return filepath.Join(home, ".local", "state", "slack")
		},
		ValidateText: func(string) error { return nil }, ValidTimestamp: testTimestamp.MatchString,
		PreviewID: func(link string) string {
			if match := testPreviewLink.FindStringSubmatch(link); match != nil {
				return match[2]
			}
			return ""
		},
	}
)

func newTestFeed(home string) *Feed {
	cfg := testConfig
	cfg.Host = testStateHost{dir: filepath.Join(home, ".local", "state", "slack"), jobs: filepath.Join(home, "jobs")}
	return cfg.NewFeed(FeedOptions{Dir: filepath.Join(home, ".local", "state", "slack"), Jobs: filepath.Join(home, "jobs")})
}

func writeLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *Feed) path(name string) string { return filepath.Join(f.options.Dir, name) }
