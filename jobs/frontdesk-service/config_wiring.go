package frontdesk

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/factoryconfig"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/release"
	"github.com/browser-use/factory/jobs/frontdesk-service/plugins/slack"
)

const configUsage = `usage: config set <key=value | key:=json>... | config unset <key>... | config secret <name> | config check
  set     sets fields of factory.config, such as release.deploy.command=./deploy.sh or
          health.watch_minutes:=30; each call must leave the file valid, so set a section in one call
  unset   removes fields or whole sections
  secret  stores the secret on stdin in a file only you can read and prints its path, for a *_file field
  check   checks every configured connection and prints the fix for each problem`

// configCommand is the setup wizard's tool: it edits factory.config one checked step at a time
// and verifies each connection it names. Every step can be run again.
func configCommand(home string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch {
	case len(args) > 1 && args[0] == "set":
		err = factoryconfig.Set(home, args[1:])
	case len(args) > 1 && args[0] == "unset":
		err = factoryconfig.Unset(home, args[1:])
	case len(args) == 2 && args[0] == "secret":
		if f, ok := stdin.(*os.File); ok && isTerminal(f) {
			stdin, err = readHidden(ctx, f, stderr)
		}
		var path string
		if err != nil {
			break
		}
		if path, err = factoryconfig.WriteSecret(home, args[1], stdin); err == nil {
			_, _ = fmt.Fprintln(stdout, path)
		}
	case len(args) == 1 && args[0] == "check":
		if configCheck(ctx, home, stdout) > 0 {
			return 1
		}
		return 0
	default:
		_, _ = fmt.Fprintln(stderr, configUsage)
		return 1
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// configCheck prints an ok line for each working connection and a FIX line, with what to do, for
// each problem, as quickstart.sh check does; it returns the number of problems.
func configCheck(ctx context.Context, home string, out io.Writer) (problems int) {
	ok := func(what string) { _, _ = fmt.Fprintf(out, "  ok    %s\n", what) }
	fix := func(what, how string) {
		_, _ = fmt.Fprintf(out, "  FIX   %s\n        %s\n", what, how)
		problems++
	}
	cfg, err := factoryconfig.Load(home)
	if err != nil {
		fix(err.Error(), "fix or remove "+factoryconfig.Path(home)+", then set it up again with frontdesk-service config set")
		return problems
	}
	if cfg.Release == nil && cfg.Health == nil && cfg.Slack == nil {
		_, _ = fmt.Fprintln(out, "Nothing configured: releases, health and Slack are off.")
		return 0
	}
	if cfg.Release != nil || cfg.Health != nil {
		_, _ = fmt.Fprintln(out, "Releases and health")
		var log bytes.Buffer
		r, err := release.NewRunner(home, &log)
		if err == nil {
			err = r.Check(ctx)
		}
		for line := range strings.Lines(log.String()) {
			_, text, _ := strings.Cut(strings.TrimSpace(line), " ") // without the log time
			switch {
			case err != nil: // shown, but not as passed
				_, _ = fmt.Fprintf(out, "        %s\n", text)
			case strings.HasPrefix(text, "note: "):
				_, _ = fmt.Fprintf(out, "  NOTE  %s\n", strings.TrimPrefix(text, "note: "))
			default:
				ok(text)
			}
		}
		if err != nil {
			fix(err.Error(), "set the missing or wrong fields with frontdesk-service config set")
		}
	}
	if cfg.Slack != nil {
		_, _ = fmt.Fprintln(out, "Slack")
		slackCheck(ctx, *cfg.Slack, ok, fix)
	}
	if problems == 0 {
		_, _ = fmt.Fprintln(out, "All set.")
	}
	return problems
}

func slackCheck(ctx context.Context, s factoryconfig.Slack, ok func(string), fix func(string, string)) {
	token, err := s.Token()
	if err != nil {
		fix(err.Error(), "run frontdesk-service config secret slack-bot and paste the bot token when it asks, then frontdesk-service config set slack.token_file=<the path it printed>")
		return
	}
	slack.UseToken(slackAPI, token)
	id, err := ownSlackIdentity(ctx, "", token) // live: a revoked token must fail here
	if id.User == "" {
		fix(fmt.Sprintf("Slack: %v", err), "use the app's Bot User OAuth Token (xoxb-...) from its OAuth & Permissions page")
		return
	}
	ok(fmt.Sprintf("Slack bot %s in %s.slack.com", id.User, id.Workspace))
	reader := (slack.Config{ReadAPI: slackAPI}).NewReader().WithCancelableWait()
	names := make([]string, 0, len(s.Channels))
	for name := range s.Channels {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		channel := s.Channels[name]
		answer, err := reader.Call(ctx, "conversations.info", url.Values{"channel": {channel}})
		info, _ := answer["channel"].(map[string]any)
		switch {
		case err != nil:
			fix(fmt.Sprintf("channel %s (%s): %v", name, channel, err), "check the channel id, and that the app has channels:read and groups:read")
		case info["is_member"] != true:
			fix(fmt.Sprintf("channel %s (%s): the bot is not in it", name, channel), "in Slack, type /invite @"+id.User+" in that channel (or add the app from its details)")
		default:
			ok(fmt.Sprintf("channel %s: #%s", name, jstr(info, "name")))
		}
	}
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// readHidden asks for a secret on the terminal with echo off, so it shows neither on screen nor in
// scrollback, and returns the line typed or pasted. Echo is always turned back on, and Ctrl-C stops
// the wait at once without saving anything.
func readHidden(ctx context.Context, tty *os.File, prompt io.Writer) (io.Reader, error) {
	stty := func(arg string) error {
		cmd := exec.CommandContext(context.WithoutCancel(ctx), "stty", arg) //nolint:gosec // a fixed stty mode
		cmd.Stdin = tty
		return cmd.Run()
	}
	if err := stty("-echo"); err != nil {
		return nil, fmt.Errorf("cannot hide what you paste (stty: %w); pipe the secret in instead", err)
	}
	defer func() { _ = stty("echo") }()
	_, _ = fmt.Fprint(prompt, "Paste the secret, then press Enter: ")
	read := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(tty).ReadString('\n')
		read <- line
	}()
	select {
	case line := <-read:
		_, _ = fmt.Fprintln(prompt)
		return strings.NewReader(line), nil
	case <-ctx.Done():
		_, _ = fmt.Fprintln(prompt)
		return nil, errors.New("stopped; nothing saved")
	}
}
