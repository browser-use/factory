package frontdesk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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

// slackAPI is Slack's own Web API root, used with an install's own bot token (a var for tests).
var slackAPI = "https://slack.com/api/"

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
	// the paths that still read the settings directly see the same app
	factoryBotAPI, slackReadAPI, slackWorkspace, slackFactoryBot = slackConfig.BotAPI, slackConfig.ReadAPI, slackConfig.Workspace, slackConfig.BotUser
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
	if cfg.BotUser != "" && cfg.BotID != "" && cfg.Workspace != "" && ourSlackTeam != "" {
		return nil
	}
	id, err := ownSlackIdentity(context.Background(), filepath.Join(slackStateDir(home), "own-app.json"), token)
	if id.User == "" {
		return err
	}
	if err != nil { // the identity is good; only keeping it failed, so the next start asks again
		log.Printf("slack: keeping the bot identity: %v", err)
	}
	for _, field := range []struct {
		to   *string
		from string
	}{
		{&cfg.BotUser, id.User}, {&cfg.BotID, id.BotID}, {&cfg.Workspace, id.Workspace}, {&ourSlackTeam, id.Team},
	} {
		if *field.to == "" {
			*field.to = field.from
		}
	}
	return nil
}

// slackIdentity is who the install's own bot is, from auth.test, kept per token so each command
// does not ask Slack again.
type slackIdentity struct {
	Token     string `json:"token_sha256"`
	User      string `json:"user"`
	BotID     string `json:"bot_id"`
	Team      string `json:"team"`
	Workspace string `json:"workspace"`
}

func ownSlackIdentity(ctx context.Context, path, token string) (slackIdentity, error) {
	sum := sha256.Sum256([]byte(token))
	key := hex.EncodeToString(sum[:])
	var id slackIdentity
	if path == "" { // asked live, and kept nowhere
		return slackAuth(ctx, key)
	}
	// trusted only when no one else can have written it
	if info, err := os.Stat(path); err == nil && info.Mode().Perm()&0o077 == 0 {
		if raw, err := os.ReadFile(path); err == nil && json.Unmarshal(raw, &id) == nil && id.Token == key { //nolint:gosec // our own state file
			return id, nil
		}
	}
	id, err := slackAuth(ctx, key)
	if err != nil {
		return id, err
	}
	raw, err := json.Marshal(id)
	if err != nil {
		return id, err
	}
	// the identity is good even if it cannot be kept; the next start asks again
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return id, err
	}
	// a new private file renamed into place: nobody holding the old file can change the new one
	tmp, err := os.CreateTemp(filepath.Dir(path), ".own-app-*")
	if err != nil {
		return id, err
	}
	_, err = tmp.Write(raw)
	if err = errors.Join(err, tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return id, err
}

// slackAuth asks Slack who the token is, with auth.test; key is the token's hash, kept with the answer.
func slackAuth(ctx context.Context, key string) (slackIdentity, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	answer, err := (slack.Config{ReadAPI: slackAPI}).NewReader().WithCancelableWait().Call(ctx, "auth.test", nil)
	if err != nil {
		return slackIdentity{}, fmt.Errorf("auth.test: %w", err)
	}
	u, err := url.Parse(jstr(answer, "url"))
	if err != nil {
		return slackIdentity{}, fmt.Errorf("auth.test: %w", err)
	}
	workspace, ok := strings.CutSuffix(u.Hostname(), ".slack.com")
	if !ok || jstr(answer, "user_id") == "" || jstr(answer, "bot_id") == "" {
		return slackIdentity{}, errors.New("auth.test: the token is not a bot token")
	}
	return slackIdentity{Token: key, User: jstr(answer, "user_id"), BotID: jstr(answer, "bot_id"), Team: jstr(answer, "team_id"), Workspace: workspace}, nil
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
