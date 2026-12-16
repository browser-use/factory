package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type config struct {
	environment, origin, rpID, table    string
	googleClient, googleParam           string
	googleSecret                        string
	vercel                              vercelSettings
	localOIDCOff                        bool
	extraOrigins                        []string
	previews                            bool // staging only: factory-ui branch previews may sign in factory-test (preview.go)
	previewOrigins                      []string
	admins                              map[string]bool
	deadline                            time.Time
	approvalKey                         string
	approverEmail, approverLogin        string
	postPushTopic                       string
	frontdeskURL                        *url.URL
	frontdeskTokenParam, frontdeskToken string
	testMintKeyParam, testMintKey       string
	linkKey                             []byte // signin-key from the state directory: sign-in links are on (signinlink.go)
	testSignInEmail                     string
}

const defaultFactoryHost = "factory.example.com"
const defaultTestSignInEmail = "factory-test@example.com"

var vercelEnvironment = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

var vercelTeamSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
var dnsLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var approverLoginPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

func readConfig(local bool) (config, error) {
	cfg := config{
		environment: os.Getenv("GATE_ENV"), origin: os.Getenv("GATE_ORIGIN"), table: os.Getenv("GATE_TABLE"),
		googleClient: os.Getenv("GATE_GOOGLE_CLIENT_ID"), googleParam: os.Getenv("GATE_GOOGLE_SECRET_PARAM"),
		vercel: vercelSettings{
			team: os.Getenv("GATE_VERCEL_TEAM"), project: os.Getenv("GATE_VERCEL_PROJECT"), environment: os.Getenv("GATE_VERCEL_ENVIRONMENT"),
			teamID: os.Getenv("GATE_VERCEL_TEAM_ID"), projectID: os.Getenv("GATE_VERCEL_PROJECT_ID"),
		},
		admins:      make(map[string]bool),
		approvalKey: os.Getenv("GATE_APPROVAL_KEY"), frontdeskTokenParam: os.Getenv("GATE_FRONTDESK_EXE_TOKEN_PARAM"),
		postPushTopic: os.Getenv("GATE_POST_PUSH_TOPIC"),
	}
	if local && cfg.environment == "" {
		cfg.environment = "production"
	}
	if cfg.environment != "staging" && cfg.environment != "production" {
		return cfg, errors.New("GATE_ENV must be staging or production")
	}
	cfg.testSignInEmail = defaultTestSignInEmail
	if raw := os.Getenv("GATE_TEST_SIGNIN_EMAIL"); raw != "" {
		cfg.testSignInEmail = emailAddress(raw)
		if cfg.testSignInEmail == "" {
			return cfg, errors.New("invalid GATE_TEST_SIGNIN_EMAIL")
		}
	}
	if email, login := os.Getenv("GATE_APPROVER_EMAIL"), os.Getenv("GATE_APPROVER_LOGIN"); email != "" || login != "" {
		cfg.approverEmail, cfg.approverLogin = emailAddress(email), login
		if cfg.approverEmail == "" || !approverLoginPattern.MatchString(login) || cfg.approverEmail == cfg.testSignInEmail {
			return cfg, errors.New("GATE_APPROVER_EMAIL and GATE_APPROVER_LOGIN must identify a non-test approver")
		}
	}
	if cfg.environment == "staging" {
		cfg.testMintKeyParam = os.Getenv("GATE_TEST_MINT_KEY_PARAM")
	}
	switch os.Getenv("GATE_PREVIEW_TEST_SIGNIN") {
	case "":
	case "on":
		if cfg.environment != "staging" || cfg.testMintKeyParam == "" {
			return cfg, errors.New("GATE_PREVIEW_TEST_SIGNIN is staging only and needs GATE_TEST_MINT_KEY_PARAM")
		}
		if !dnsLabel.MatchString(cfg.vercel.project) || !dnsLabel.MatchString(cfg.vercel.team) {
			return cfg, errors.New("GATE_PREVIEW_TEST_SIGNIN needs DNS labels for GATE_VERCEL_PROJECT and GATE_VERCEL_TEAM")
		}
		cfg.previews = true
		previewOrigin := branchPreviewOrigin(cfg.vercel)
		for _, raw := range commaList(os.Getenv("GATE_PREVIEW_ORIGINS")) {
			origin, _, err := normalizeOrigin(raw)
			if err != nil || !previewOrigin.MatchString(origin) {
				return cfg, errors.New("GATE_PREVIEW_ORIGINS must contain only HTTPS branch aliases for the configured Vercel project and team")
			}
			cfg.previewOrigins = append(cfg.previewOrigins, origin)
		}
		if len(cfg.previewOrigins) == 0 {
			return cfg, errors.New("GATE_PREVIEW_TEST_SIGNIN needs GATE_PREVIEW_ORIGINS")
		}
	default:
		return cfg, errors.New("GATE_PREVIEW_TEST_SIGNIN must be on or unset")
	}
	var err error
	if raw := os.Getenv("GATE_FRONTDESK_URL"); raw != "" {
		cfg.frontdeskURL, err = url.Parse(raw)
		if err != nil || cfg.frontdeskURL.Hostname() == "" || cfg.frontdeskURL.User != nil ||
			(cfg.frontdeskURL.Scheme != "https" && (!local || cfg.frontdeskURL.Scheme != "http")) ||
			raw != cfg.frontdeskURL.Scheme+"://"+cfg.frontdeskURL.Host+cfg.frontdeskURL.Path ||
			cfg.frontdeskURL.EscapedPath() != cfg.frontdeskURL.Path {
			return cfg, errors.New("GATE_FRONTDESK_URL must be an HTTPS origin with an optional clean path prefix (HTTP is allowed with -listen)")
		}
		prefix := strings.TrimSuffix(cfg.frontdeskURL.Path, "/")
		if prefix != "" && (prefix == "/" || path.Clean(prefix) != prefix) {
			return cfg, errors.New("GATE_FRONTDESK_URL path prefix must be clean, like /frontdesk")
		}
		cfg.frontdeskURL.Path = prefix
		cfg.frontdeskURL.RawPath = strings.TrimSuffix(cfg.frontdeskURL.RawPath, "/")
	} else if !local {
		return cfg, errors.New("GATE_FRONTDESK_URL is required without -listen")
	}
	baseDomain := strings.ToLower(os.Getenv("GATE_RP_BASE_DOMAIN"))
	if baseDomain == "" {
		baseDomain = defaultFactoryHost
	}
	labels := strings.Split(baseDomain, ".")
	if len(labels) < 2 || len(baseDomain) > 253 {
		return cfg, errors.New("GATE_RP_BASE_DOMAIN must be a DNS hostname")
	}
	for _, label := range labels {
		if !dnsLabel.MatchString(label) {
			return cfg, errors.New("GATE_RP_BASE_DOMAIN must be a DNS hostname")
		}
	}
	cfg.origin, cfg.rpID, err = normalizeOrigin(cfg.origin)
	if err != nil || !withinHost(cfg.rpID, baseDomain) {
		return cfg, errors.New("GATE_ORIGIN must be an HTTPS origin at or below GATE_RP_BASE_DOMAIN")
	}
	for _, origin := range commaList(os.Getenv("GATE_EXTRA_ORIGINS")) {
		canonical, host, err := normalizeOrigin(origin)
		if err != nil || !withinHost(host, cfg.rpID) {
			return cfg, fmt.Errorf("extra origin %q must be HTTPS and within the Factory RP ID", origin)
		}
		cfg.extraOrigins = append(cfg.extraOrigins, canonical)
	}
	for _, origin := range cfg.previewOrigins {
		_, host, _ := normalizeOrigin(origin)
		if withinHost(host, cfg.rpID) {
			return cfg, errors.New("GATE_PREVIEW_ORIGINS must be outside the WebAuthn RP ID")
		}
	}
	for _, admin := range commaList(os.Getenv("GATE_ADMINS")) {
		email := emailAddress(admin)
		if email == "" {
			return cfg, errors.New("invalid GATE_ADMINS email")
		}
		cfg.admins[email] = true
	}
	cfg.deadline, err = time.Parse(time.RFC3339, os.Getenv("GATE_PASSKEY_DEADLINE"))
	if err != nil {
		return cfg, errors.New("GATE_PASSKEY_DEADLINE must be RFC3339")
	}
	if len(cfg.admins) == 0 {
		return cfg, errors.New("GATE_ADMINS is required")
	}
	if cfg.googleClient == "" && !local {
		return cfg, errors.New("GATE_GOOGLE_CLIENT_ID is required")
	}
	if local {
		cfg.googleSecret = os.Getenv("GATE_LOCAL_GOOGLE_SECRET")
		if cfg.googleClient != "" && cfg.googleSecret == "" {
			return cfg, errors.New("GATE_LOCAL_GOOGLE_SECRET is required with GATE_GOOGLE_CLIENT_ID and -listen")
		}
	} else if cfg.table == "" || cfg.googleParam == "" {
		return cfg, errors.New("GATE_TABLE and GATE_GOOGLE_SECRET_PARAM are required")
	}
	vercelConfigured := cfg.vercel.team != "" || cfg.vercel.project != "" || cfg.vercel.environment != "" ||
		cfg.vercel.teamID != "" || cfg.vercel.projectID != ""
	cfg.localOIDCOff = local && !cfg.previews && (os.Getenv("GATE_LOCAL_OIDC") == "off" || !vercelConfigured)
	if !cfg.localOIDCOff {
		if !vercelTeamSlug.MatchString(cfg.vercel.team) || cfg.vercel.project == "" || strings.Contains(cfg.vercel.project, ":") {
			return cfg, errors.New("GATE_VERCEL_TEAM must be a team slug and GATE_VERCEL_PROJECT must be a project name")
		}
		// Only the production gate trusts Vercel's production environment; staging trusts a preview or custom
		// environment.
		production := cfg.environment == "production"
		if !vercelEnvironment.MatchString(cfg.vercel.environment) || (cfg.vercel.environment == "production") != production {
			return cfg, fmt.Errorf("GATE_VERCEL_ENVIRONMENT %q does not fit the %s gate", cfg.vercel.environment, cfg.environment)
		}
		if cfg.previews && cfg.vercel.environment == previewEnvironment {
			return cfg, errors.New("GATE_PREVIEW_TEST_SIGNIN needs GATE_VERCEL_ENVIRONMENT to be the staging environment, not preview")
		}
	}
	return cfg, nil
}

func withinHost(host, parent string) bool {
	return host == parent || strings.HasSuffix(host, "."+parent)
}

func normalizeOrigin(raw string) (origin, host string, err error) {
	parsed, err := url.Parse(raw)
	if err != nil || raw != "https://"+parsed.Host || strings.HasSuffix(parsed.Host, ":") {
		return "", "", errors.New("invalid HTTPS origin")
	}
	host = strings.ToLower(parsed.Hostname())
	if host == "" || strings.ContainsAny(parsed.Host, "[]") || strings.Contains(host, ":") || strings.HasSuffix(host, ".") {
		return "", "", errors.New("invalid HTTPS origin")
	}
	origin = "https://" + host
	if port := parsed.Port(); port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return "", "", errors.New("invalid HTTPS origin")
		}
		if number != 443 {
			origin += ":" + strconv.FormatUint(number, 10)
		}
	}
	return origin, host, nil
}

func commaList(raw string) []string {
	var result []string
	for part := range strings.SplitSeq(raw, ",") {
		if part = strings.TrimSpace(part); part != "" {
			result = append(result, part)
		}
	}
	return result
}
