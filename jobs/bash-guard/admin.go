package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const adminRule = "Only the designated Factory admin session may run this command. Send that session the plan and how to undo it."

var (
	// AWS CLI options before the service or operation that take a value.
	awsValueFlags = set("--profile", "--region", "--output", "--query", "--color", "--ca-bundle", "--cli-binary-format",
		"--cli-read-timeout", "--cli-connect-timeout")
	awsReadPrefixes = []string{"describe-", "list-", "get-", "lookup-", "filter-", "head-", "search-", "batch-get-",
		"simulate-"}
	awsReads = set("help", "ls", "tail", "wait", "start-query", "stop-query")
	// Operation name parts that mark a read returning secrets, keys or credentials.
	awsSecretWords = []string{"secret-value", "credential", "password", "token"}
	vercelReads    = set("ls", "list", "inspect", "logs", "whoami", "help", "--version", "-v", "--help", "-h")
	vercelGlobal   = set("--scope", "--token", "-S", "-t", "--cwd", "-A", "--local-config", "-Q", "--global-config")
	exeChanges     = set("new", "rm", "cp", "resize")
	exeHostname    = regexp.MustCompile(`(?m)^hostname exe\.dev\.?$`)
	// exe.dev commands that change the account in every subcommand except these reads.
	exeManaged = set("integrations", "int", "share", "team", "ssh-key")
	exeReads   = set("list", "ls", "show", "test", "catalog", "databases", "members", "usage", "vm", "help")
)

// checkAdmin returns why the shell text needs the admin session, or "". Commands on other SSH hosts are out of scope.
func checkAdmin(text string) string {
	cmds, ok := tryParse(text)
	if !ok {
		return ""
	}
	for _, c := range cmds {
		name, args := resolve(c.words)
		switch {
		case name == "eval":
			if reason := checkAdmin(join(args)); reason != "" {
				return reason
			}
		case shells[name]:
			for i, a := range args {
				if shellC.MatchString(a.text) && i+1 < len(args) {
					if reason := checkAdmin(args[i+1].text); reason != "" {
						return reason
					}
				}
			}
		case name == "aws":
			if reason := judgeAWS(args); reason != "" {
				return reason
			}
		case name == "npx" && len(args) > 0:
			if reason := checkAdmin(join(args[afterFlags(args, "p"):])); reason != "" {
				return reason
			}
		case name == "vercel" || strings.HasPrefix(name, "vercel@"):
			if reason := judgeVercel(args); reason != "" {
				return reason
			}
		case name == "ssh":
			host := afterFlags(args, sshValueFlags)
			if reason := judgeExe(args[:host], args[host:]); reason != "" {
				return reason
			}
		}
	}
	return ""
}

func judgeAWS(args []*word) string {
	var positional []*word
	decrypt := false
	for i := 0; i < len(args); i++ {
		a := args[i].text
		switch {
		case a == "--endpoint-url" || strings.HasPrefix(a, "--endpoint-url="):
			endpoint := strings.TrimPrefix(a, "--endpoint-url=")
			if a == "--endpoint-url" && i+1 < len(args) {
				i++
				endpoint = args[i].text
			}
			if strings.Contains(endpoint, ".r2.cloudflarestorage.com") {
				return "" // R2, with its own keys
			}
		case a == "--with-decryption":
			decrypt = true
		case awsValueFlags[a]:
			i++
		case !strings.HasPrefix(a, "-"):
			positional = append(positional, args[i])
		}
	}
	if len(positional) < 2 {
		return ""
	}
	service, op := positional[0].text, positional[1].text
	switch {
	case decrypt:
		return "`--with-decryption` reads secret values"
	case !positional[0].literal || !positional[1].literal:
		return "an AWS service or operation from a variable cannot be checked"
	case awsReads[op] || service == "sso" && op == "login":
		return ""
	}
	for _, w := range awsSecretWords {
		if strings.Contains(op, w) {
			return "`" + op + "` reads a secret, key or credential"
		}
	}
	for _, p := range awsReadPrefixes {
		if strings.HasPrefix(op, p) {
			return ""
		}
	}
	return "`aws " + service + " " + op + "` changes AWS or reads secrets"
}

func judgeVercel(args []*word) string {
	for i := 0; i < len(args); i++ {
		a := args[i].text
		switch {
		case vercelGlobal[a]:
			i++
		case vercelReads[a]:
			return ""
		case a == "env":
			if i+1 < len(args) && (args[i+1].text == "ls" || args[i+1].text == "list") {
				return ""
			}
			return "`vercel env` reads or changes environment secrets"
		case !strings.HasPrefix(a, "-"):
			return "`vercel " + a + "` changes Vercel"
		}
	}
	return "`vercel` without a command deploys"
}

// judgeExe checks an ssh call to exe.dev by its remote command, which ssh joins with spaces.
func judgeExe(options, rest []*word) string {
	if len(rest) < 2 {
		return ""
	}
	if strings.ContainsRune(rest[0].text, '\\') {
		return "an ssh destination with an escape cannot be checked"
	}
	if !exeHost(append(options, rest[0])) {
		return ""
	}
	for _, w := range rest[1:] {
		if !w.literal || strings.ContainsRune(w.text, '\\') {
			return "an exe.dev command from a variable or escape cannot be checked"
		}
	}
	words := strings.Fields(join(rest[1:]))
	if len(words) == 0 {
		return ""
	}
	sub := ""
	for _, w := range words[1:] {
		if !strings.HasPrefix(w, "-") {
			sub = w
			break
		}
	}
	switch {
	case exeChanges[words[0]]:
		return "`" + words[0] + "` changes exe.dev VMs"
	case exeManaged[words[0]] && sub != "" && !exeReads[sub]:
		return "`" + words[0] + " " + sub + "` changes the exe.dev account"
	}
	return ""
}

// exeHost reports whether ssh resolves these options and destination to exe.dev, by its config, aliases and URIs included.
func exeHost(args []*word) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	texts := []string{"-G"}
	for _, a := range args {
		texts = append(texts, a.text)
	}
	cmd := exec.CommandContext(ctx, "ssh", texts...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return true // a slow config may still resolve to exe.dev, so the check fails closed
	}
	return err == nil && exeHostname.Match(out)
}

// factoryMain reports whether the Claude session with this id is the designated admin session.
func factoryMain(session string) bool {
	if session == "" {
		return false
	}
	admin := os.Getenv("FACTORY_ADMIN_AGENT")
	if admin == "" {
		admin = "Factory main"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "agents", "--json")
	cmd.WaitDelay = time.Second // a child holding stdout open must not outlast the timeout
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	var agents []struct {
		Name      string `json:"name"`
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(out, &agents) != nil {
		return false
	}
	for _, a := range agents {
		if a.SessionID == session && a.Name == admin {
			return true
		}
	}
	return false
}
