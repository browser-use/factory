package slack

import (
	"context"
	"net/url"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

// Config binds the Slack integration to a workspace and the caller's policies.
// API roots must end in a slash and must not contain credentials. Configure
// StateDir and ValidateText for writes, ValidTimestamp for the write CLIs and
// deletes, and Location for the feed. An unset PreviewID disables unfurls.
type Config struct {
	Host                                  factory.Host
	BotAPI, ReadAPI                       string
	BotUser, BotID, ReaderUser, Workspace string
	AlwaysChannels                        map[string]string
	Admins                                map[string]string // Slack user id -> desk id: an admin, whose tag of the bot is their request
	LogAccount, LogName                   string
	Location                              *time.Location
	SharedRefusal                         error
	StateDir                              func() string
	ValidateText                          func(string) error
	ValidTimestamp                        func(string) bool
	PreviewID                             func(string) string
}

// NewReader creates a reader for the configured read integration.
func (c Config) NewReader() *Reader {
	return &Reader{api: c.ReadAPI, sleep: time.Sleep}
}

// ValidChannel reports whether an id is a channel, group or person (a DM).
func ValidChannel(id string) bool { return channelPattern.MatchString(id) }

// FeedOptions binds the feed's files and the work triggered by a look.
type FeedOptions struct {
	Dir, Jobs string
	Off       func() bool
	Heard     func(context.Context, []Line) error
	Failed    func(context.Context, string, error) error
	Collect   func(context.Context, time.Time, float64, map[string]bool) (Batch, func(context.Context) error, error)
}

type ReadCall func(context.Context, string, url.Values) (map[string]any, error)

func (f *Feed) CollectWith(ctx context.Context, at time.Time, floor float64, sent map[string]bool, read, bot ReadCall) (Batch, error) {
	collector := *f
	collector.now = func() time.Time { return at }
	collector.read = &Reader{call: read}
	collector.bot = &Reader{call: bot}
	return collector.collect(ctx, floor, sent)
}

func (c Config) NewBotReader() *Reader {
	return &Reader{api: c.BotAPI, sleep: time.Sleep}
}

// NewFeed creates a feed; it does not read Slack until Tick or Follow is called.
func (c Config) NewFeed(options FeedOptions) *Feed {
	return &Feed{cfg: c, options: options, read: c.NewReader(), bot: c.NewBotReader(),
		now: time.Now, names: map[string]string{}}
}
