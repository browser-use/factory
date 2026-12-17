package frontdesk

const secondaryAdminFixture = "bob@staff.example.com"
const stepUpHost = "factory-host"

func init() {
	admins = append(admins, secondaryAdminFixture)
	factoryCheck = "factory-check@staff.example.com"
	slackPrimaryUser = "UFIXTUREADMIN"
	slackFactoryBot = "UFIXTUREBOT"
	ourSlackTeam = "TFIXTURETEAM"
	slackAdmins[slackPrimaryUser] = primaryAdminLogin
	slackConfig.BotAPI = "https://factory.services.example.com/api/"
	slackConfig.ReadAPI = "https://slack-read.services.example.com/api/"
	slackConfig.Workspace = "your-org"
	slackConfig.LogName = "Admin"
	sideChatBlockedHosts = []string{"factory.services.example.com", "admin-direct-slack.services.example.com", "slack-read.services.example.com"}
	slackConfig.BotUser = slackFactoryBot
	slackConfig.BotID = "BFIXTUREBOT"
	slackConfig.ReaderUser = slackPrimaryUser
	slackConfig.AlwaysChannels = map[string]string{"CFIXTUREART": "design-review", "CFIXTUREISSUES": "issues"}
	teammateWalls = map[string]string{"bob": "CFIXTUREBOB", "alice": "CFIXTUREALICE", "carol": "CFIXTUREDESIGN"}
}
