package frontdesk

import (
	"os"
	"strings"
)

var (
	primaryAdminLogin = env("FRONTDESK_ADMIN_LOGIN", "admin")
	staffSuffix       = "@" + env("FRONTDESK_STAFF_DOMAIN", "staff.example.com")
	publicOrigin      = strings.TrimRight(env("FRONTDESK_PUBLIC_ORIGIN", "https://factory.example.com"), "/")
	frontDeskPage     = publicOrigin + "/factory"
	pushSubject       = publicOrigin
	githubOrg         = os.Getenv("FRONTDESK_GITHUB_ORG")
	cloudRepo         = os.Getenv("FRONTDESK_CLOUD_REPO")
	factoryRepo       = os.Getenv("FRONTDESK_FACTORY_REPO")
	infraRepo         = os.Getenv("FRONTDESK_INFRA_REPO")
	observabilityRepo = os.Getenv("FRONTDESK_OBSERVABILITY_REPO")
	crosstalkURL      = env("FRONTDESK_CROSSTALK_URL", "")
	llmOrigin         = strings.TrimRight(env("FRONTDESK_LLM_URL", ""), "/")
	reflectionURL     = env("FRONTDESK_STEP_UP_URL", "")
	sweepVM           = env("FRONTDESK_VM_SWEEP", "")
	buildVM           = env("FRONTDESK_VM_BUILD", "")
	apnsPostTopic     = env("FRONTDESK_APNS_POST_TOPIC", "com.example.post")
	apnsAppTopic      = env("FRONTDESK_APNS_APP_TOPIC", "app.example.personal")
)

func configList(name string) []string {
	return strings.Fields(strings.ReplaceAll(os.Getenv(name), ",", " "))
}

func configMap(name string) map[string]string {
	values := map[string]string{}
	for _, entry := range configList(name) {
		if key, value, ok := strings.Cut(entry, "="); ok && key != "" && value != "" {
			values[key] = value
		}
	}
	return values
}

func configuredSlackAdmins() map[string]string {
	values := configMap("FRONTDESK_SLACK_ADMINS")
	if slackPrimaryUser != "" {
		values[slackPrimaryUser] = primaryAdminLogin
	}
	return values
}

func configuredPermanentVMs() map[string]bool {
	protected := map[string]bool{}
	for _, name := range append(configList("FRONTDESK_VM_PROTECTED"), localHost, sweepVM, buildVM) {
		if name != "" {
			protected[name] = true
		}
	}
	return protected
}
