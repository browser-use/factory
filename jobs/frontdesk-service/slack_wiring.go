package frontdesk

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/lib/factoryconfig"
	"github.com/browser-use/factory/jobs/frontdesk-service/lib/slackdata"
	sharedtext "github.com/browser-use/factory/jobs/frontdesk-service/lib/text"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/slack"
)

var (
	factoryBotAPI    = env("FRONTDESK_SLACK_BOT_API", "")
	slackReadAPI     = env("FRONTDESK_SLACK_READ_API", "")
	slackWorkspace   = env("FRONTDESK_SLACK_WORKSPACE", "")
	slackPrimaryUser = env("FRONTDESK_SLACK_PRIMARY_USER", "")
	slackFactoryBot  = env("FRONTDESK_SLACK_BOT_USER", "")
	ourSlackTeam     = env("FRONTDESK_SLACK_TEAM_ID", "")
)

var slackPreviewLink = regexp.MustCompile(`^` + regexp.QuoteMeta(artifactLinkBase) + `([0-9a-f]{24})$`)

var slackConfig = slack.Config{
	Host:   defaultSlackStateHost{},
	BotAPI: factoryBotAPI, ReadAPI: slackReadAPI, Workspace: slackWorkspace,
	BotUser: slackFactoryBot, BotID: env("FRONTDESK_SLACK_BOT_ID", ""), ReaderUser: slackPrimaryUser,
	AlwaysChannels: configMap("FRONTDESK_SLACK_CHANNELS"),
	Admins:         slackAdmins,
	LogAccount:     primaryAdminLogin, LogName: env("FRONTDESK_ADMIN_NAME", primaryAdminLogin), Location: ist,
	SharedRefusal: errors.New("the factory bot does not post in shared channels"),
	StateDir: func() string {
		home, _ := os.UserHomeDir()
		return slackStateDir(home)
	},
	ValidateText: sharedtext.AdminShape, ValidTimestamp: slackTS.MatchString,
	PreviewID: func(link string) string {
		if match := slackPreviewLink.FindStringSubmatch(link); match != nil {
			return match[1]
		}
		return ""
	},
}

// slackAPI is Slack's own Web API root, used with an install's own bot token.
const slackAPI = "https://slack.com/api/"

// init points Slack at the install's own app when factory.config has a slack section and no
// integration root is set in the environment: the bot token from its file carries every call.
func init() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	if err := useOwnSlackApp(&slackConfig, home); err != nil {
		log.Printf("slack: %v", err)
	}
}

func useOwnSlackApp(cfg *slack.Config, home string) error {
	fc, err := factoryconfig.Load(home)
	if err != nil || fc.Slack == nil {
		return err
	}
	token, err := fc.Slack.Token()
	if err != nil {
		return err
	}
	for _, api := range []*string{&cfg.BotAPI, &cfg.ReadAPI} {
		if *api == "" {
			*api = slackAPI
		}
	}
	slack.UseToken(slackAPI, token)
	return nil
}

func slackStateDir(home string) string { return filepath.Join(home, ".local", "state", "slack") }

func slackHost(home string) pluginHost {
	return pluginHost{home: home, stateDir: slackStateDir(home), jobsDir: filepath.Join(home, ".claude", "jobs")}
}

type slackLine = slack.Line
type slackMessage = slack.Message

var (
	mrkdwn  = slack.Mrkdwn
	slackDo = slack.Do
	jstr    = slackdata.String
	tsFloat = slackdata.Timestamp
)

func slackTeamMember(ctx context.Context, user string) (bool, error) {
	if ourSlackTeam == "" {
		return false, nil
	}
	response, err := slackConfig.NewReader().Call(ctx, "users.info", url.Values{"user": {user}})
	if err != nil {
		return false, err
	}
	member, _ := response["user"].(map[string]any)
	stranger, _ := member["is_stranger"].(bool)
	return !stranger && member["team_id"] == ourSlackTeam, nil
}

func botPost(ctx context.Context, channel, text, thread string, broadcast bool) (string, error) {
	return slackConfig.BotPost(ctx, channel, text, thread, broadcast)
}

func slackCommands(home string) pluginBinding {
	descriptor, runtime := slack.Plugin(slackConfig, slackHost(home))
	descriptor.Routes, descriptor.Ticks = nil, nil
	socket := filepath.Join(home, ".local", "state", "front-desk", "admin.sock")
	return pluginBinding{descriptor: descriptor, command: func(name string, args []string, emit func(factory.CommandOutput) (int, error)) int {
		return runtime.Command(name, args, emit, func(path string, timeout time.Duration, out io.Writer) error {
			return getAdminWithin(socket, path, timeout, out)
		})
	}}
}

func slackAdminRoutesWith(process *pluginSupervisor) pluginRegistry {
	descriptor, runtime := slack.Plugin(slackConfig, pluginHost{})
	descriptor.Routes = descriptor.Routes[:1]
	descriptor.Commands, descriptor.Ticks = nil, nil
	route := runtime.ReadRoute()
	if process != nil {
		route = slackProcessRoute(process)
	}
	return pluginRegistry{{descriptor: descriptor, route: route}}
}

func slackFeedPlugin(home, switchPath string, heard func(context.Context, []slackLine) error, processes ...*pluginSupervisor) (pluginRegistry, *slack.Feed) {
	host := slackHost(home)
	host.path, host.source = tasksDB(home), "Slack feed"
	descriptor, runtime := slack.Plugin(slackConfig, host)
	descriptor.Commands, descriptor.Routes = nil, nil
	options := slack.FeedOptions{
		Dir: slackStateDir(home), Jobs: filepath.Join(home, ".claude", "jobs"),
		Off: func() bool { return factoryOff(switchPath) }, Heard: heard,
	}
	if len(processes) != 0 && processes[0] != nil {
		options.Collect = func(ctx context.Context, at time.Time, floor float64, sent map[string]bool) (slack.Batch, func(context.Context) error, error) {
			return collectSlackBatch(processes[0], ctx, at, floor, sent)
		}
	}
	feed := runtime.Feed(options, factory.CheckedAlert{
		Key: "slack-feed:look", Title: "Slack feed failing", Links: []string{"Front desk=" + frontDeskPage},
	})
	return pluginRegistry{{descriptor: descriptor, run: feed.Run}}, feed
}

func slackBatch(reply, core func(context.Context, []slackLine) error) func(context.Context, []slackLine) error {
	return func(ctx context.Context, lines []slackLine) error {
		return errors.Join(reply(ctx, lines), core(ctx, lines))
	}
}

func slackConsumers(acks *issueAcks, requests *slackRequests) func(context.Context, []slackLine) error {
	return slackBatch(func(ctx context.Context, lines []slackLine) error {
		return requests.heard(ctx, lines)
	}, acks.heard)
}

func (s *server) slackDeskRoutes() pluginRegistry {
	host := pluginHost{stateDir: s.cfg.slackDir}
	descriptor, runtime := slack.Plugin(slackConfig, host)
	descriptor.Routes = descriptor.Routes[1:]
	descriptor.Commands, descriptor.Ticks = nil, nil
	route := runtime.LogRoute(s.cfg.slackDir)
	if s.cfg.slackProcess != nil {
		route = slackProcessRoute(s.cfg.slackProcess)
	}
	return pluginRegistry{{descriptor: descriptor, route: slackLogAccess(route)}}
}

func slackLogAccess(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if who, ok := viewer(r); !ok || who != primaryAdminLogin {
			fail(w, 403, "the Slack page is Admin's only")
			return
		}
		next(w, r)
	}
}
