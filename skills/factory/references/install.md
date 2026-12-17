# Install factory

factory runs on an [exe.dev](https://exe.dev) VM: exe.dev's proxy gives it its HTTPS address, `https://<vm>.exe.xyz`. Clone the repository into `~/software-factory` (workers expect it there) and run everything from its root.

## Quickstart

`quickstart.sh` does each step below; every step can be run again.

```sh
./quickstart.sh install          # Go, Node.js 24, bun, jq, gh, Claude Code and Codex if missing (sudo), then ./setup.sh
./quickstart.sh check            # every prerequisite, with the command that fixes each one missing
./quickstart.sh signin claude    # also codex and gh: prints a link (and a code) to open in your browser; no terminal needed
./quickstart.sh start you@example.com   # the Gate, Front desk and the web app as systemd user services
./quickstart.sh agent            # the Front desk agent (Claude Code) that people talk to
./quickstart.sh link teammate@example.com   # a one-time sign-in link for someone else
```

`check` lists three sign-ins: Claude Code (a Claude Max account, for Opus), Codex (ChatGPT) and the GitHub CLI. `./quickstart.sh signin <tool>` runs each one's login as a short-lived user service, so it needs no terminal: it prints a link to open in your browser, and Codex and GitHub add a code to enter there. Claude's page then shows a code to pass back on stdin: `printf '%s\n' '<code>' | ./quickstart.sh signin claude --code`. `start` writes the settings to `~/.config/factory/factory.env` (mode 600; rewritten on every start, so put settings of your own in `~/.config/factory/local.env`), serves the web app on port 8000 and prints your sign-in link. Point exe.dev's proxy at that port once, on your computer: `ssh exe.dev share port <vm> 8000`; the Factory is then at `https://<vm>.exe.xyz`. The address is private to people with access to the VM until you run `ssh exe.dev share set-public <vm>`; the Gate still asks everyone for a passkey. The rest of this guide is what the script does, for doing it by hand.

## Sign-in

The first sign-in is a one-time link. `./quickstart.sh link <email>` (or `dist/factory-gate -state ~/.local/state/factory-gate -mint-link <email>`) prints a link that signs that person in once, within 15 minutes, and leads to adding a passkey; after that, sign-in is the passkey. Only someone who can read the Gate's state directory on the VM can make a link, and a link works only for active staff: the admin, or someone the admin added. Google sign-in still works if you set `GATE_GOOGLE_CLIENT_ID` and `GATE_LOCAL_GOOGLE_SECRET` (register `<origin>/api/gate/callback/google` on the client); it is optional.

## What runs

- `jobs/frontdesk-service`: the core service. Everything outside the core is a plugin with a declared name, routes, ticks and commands (`factory.Plugin`). v1 ships these: `alerts`, `crosstalk` (agent-to-agent messages), `exevms` (VM inventory and cleanup), `github`, `slack` and `usage` (token and spend reports). Add your own under `jobs/frontdesk-service/plugins/` and wire it up in a `<name>_wiring.go` file next to the others (see `usage_wiring.go`).
- `factory-gate`: sign-in (a one-time link or Google, then a passkey) and approvals; signs requests to Front desk. Runs locally with `-listen` or as an AWS Lambda with DynamoDB.
- `factory-ui`: the web app (TanStack Start, React).
- `config/AGENTS.md` and `skills/`: the rules and skills the agents follow.

## By hand

Start all three services on one Linux machine with Go 1.27.4 or later, Node.js 24, npm, `curl`, and `jq`. No AWS, Vercel, GitHub, Slack, or agent VM is needed for this. `./setup.sh` does the build step below in one go.

Build:

```sh
mkdir -p dist
(cd jobs/frontdesk-service && go build -o ../../dist/frontdesk-service ./cmd/frontdesk-service)
(cd factory-gate && go build -o ../dist/factory-gate .)
(cd factory-ui && npm ci && npm run build)
```

Run the Gate first, in its own terminal. Replace `factory.example.com` with your VM's address, `<vm>.exe.xyz`, here and below.

Configure the same admin identity in both services: put the full email address in `GATE_ADMINS`, its local part in `FRONTDESK_ADMIN_LOGIN`, and its exact email domain (without `@`) in `FRONTDESK_STAFF_DOMAIN`. For example, `alice@example.com` requires `alice` and `example.com` in Front desk. An admin whose email domain differs from the staff domain can pass Gate sign-in but will not be recognized by Front desk.

```sh
GATE_ADMINS=alice@example.com GATE_APPROVER_EMAIL=alice@example.com GATE_APPROVER_LOGIN=alice \
  GATE_RP_BASE_DOMAIN=factory.example.com GATE_ORIGIN=https://factory.example.com \
  GATE_FRONTDESK_URL="http://127.0.0.1:${FRONTDESK_PORT:-8420}" \
  GATE_PASSKEY_DEADLINE="$(date -u -d '+1 day' +%FT%TZ)" \
  dist/factory-gate -listen "127.0.0.1:${GATE_PORT:-8430}" -state "$HOME/.local/state/factory-gate"
```

In a second terminal, pin the Gate's public signing key and start Front desk. Front desk creates its service key on first start and keeps its database at `~/.local/state/front-desk/tasks.db`.

```sh
mkdir -p "$HOME/.config/frontdesk-service" && \
  curl -fsS "http://127.0.0.1:${GATE_PORT:-8430}/api/gate/public-key" | \
  jq -er '.public_key' > "$HOME/.config/frontdesk-service/gate-public-key" && \
  CARD_ROOT="$PWD" FRONTDESK_ADMIN_LOGIN=alice FRONTDESK_STAFF_DOMAIN=example.com \
  FRONTDESK_PUBLIC_ORIGIN=https://factory.example.com \
  FRONTDESK_GATE_ENV=production FRONTDESK_GATE_PUBLIC_KEY_FILE="$HOME/.config/frontdesk-service/gate-public-key" \
  FRONTDESK_ADDR="127.0.0.1:${FRONTDESK_PORT:-8420}" dist/frontdesk-service serve
```

In a third terminal, start the web app. It must listen on all interfaces, on the port exe.dev's proxy serves (`ssh exe.dev share port <vm> 8000` on your computer):

```sh
HOST=0.0.0.0 PORT="${WEB_PORT:-8000}" \
  FACTORY_GATE_URL="http://127.0.0.1:${GATE_PORT:-8430}" FACTORY_PUBLIC_ORIGIN=https://factory.example.com \
  node factory-ui/.output/server/index.mjs
```

Check the web app (expect `200`), create a task and a card, and print your sign-in link:

```sh
curl -fsS -o /dev/null -w 'Web app: %{http_code}\n' "http://127.0.0.1:${WEB_PORT:-8000}/auth/gate"
dist/frontdesk-service task quick-start -title 'Quick-start task' -owner alice
CARD_ROOT="$PWD" dist/frontdesk-service ask --todo --title 'Quick-start card' quick-start 'Check the local installation.'
dist/frontdesk-service cards
dist/factory-gate -state "$HOME/.local/state/factory-gate" -mint-link alice@example.com
```

If a port is taken, set `FRONTDESK_PORT`, `GATE_PORT`, or `WEB_PORT` to a free port before running these commands, using the same values in each terminal. The Gate keeps its passkeys, sessions and signing key in `~/.local/state/factory-gate` (private to your user), so a restart keeps everyone signed up and Front desk's pinned key valid. Keep the Gate and Front desk listeners private, and put only the web app behind HTTPS at `GATE_ORIGIN` for browser sign-in and passkeys.

`dist/frontdesk-service` with no arguments lists its commands. See `jobs/frontdesk-service/README.md` for optional GitHub and other integrations and `factory-ui/README.md` for web settings. To run agents, add separate Linux VMs with the model provider credentials and only the repository access their tasks need.

Before you let agents work: read `SECURITY.md`. Run agents in isolated VMs and never let them act on text from public issues or pull requests.

## Settings

| Setting | Value |
|---|---|
| `GATE_ADMINS` | Your admin email, for example `alice@example.com` |
| `FRONTDESK_ADMIN_LOGIN`, `FRONTDESK_STAFF_DOMAIN` | That email's local part (`alice`) and domain (`example.com`) |
| `GATE_ORIGIN`, `FRONTDESK_PUBLIC_ORIGIN`, `FACTORY_PUBLIC_ORIGIN` | The HTTPS origin people open, for example `https://factory.example.com` |
| `GATE_RP_BASE_DOMAIN` | The origin's host name or a parent domain of it (`factory.example.com`); the origin must be at or below it |
| `GATE_APPROVER_EMAIL`, `GATE_APPROVER_LOGIN` | Your admin email and its local part (a letter or digit first, then letters, digits, `.`, `_` or `-`; no `+`); without them the Gate refuses passkey-card approvals |
| `GATE_PASSKEY_DEADLINE` | Until when people can add their first passkey without an admin's approval |
| `GATE_GOOGLE_CLIENT_ID`, `GATE_LOCAL_GOOGLE_SECRET` | Optional: a Google OAuth web client, for Google sign-in alongside links. With quickstart, put both lines in `~/.config/factory/local.env` (mode 600) yourself, so the secret never passes through an agent's chat |

## Releases, health and Slack (factory.config)

The factory ships and watches releases with your own deploy, rollback and health check, and posts through your own Slack app. Declare them in `~/.config/factory/factory.config` (JSON, mode 600). Every section is optional; leaving one out turns its feature off (Slack set up through `FRONTDESK_SLACK_*` settings keeps working without a `slack` section). The file runs commands, so it must be writable only by you. Secrets never go in the file: a `_file` field names a file only you can read, in a directory only you can change (as `~/.config/factory` is); `config secret` makes one.

```json
{
  "release": {
    "repo": "acme/shop",
    "branch": "main",
    "deploy":   {"command": "./scripts/deploy.sh \"$SHA\""},
    "rollback": {"command": "./scripts/deploy.sh \"$PREVIOUS_SHA\""}
  },
  "health": {"url": "https://shop.example.com/healthz", "watch_minutes": 30},
  "slack": {"token_file": "~/.config/factory/slack-token", "channels": {"releases": "C0123456789", "incidents": "C0123456789"}}
}
```

| Field | What it does |
|---|---|
| `release.repo`, `release.branch` | The GitHub repository (`owner/name`) and the branch releases come from. Required. |
| `release.deploy.command` | Run with `sh -c` to deploy; `SHA` is the revision. Exit 0 means deployed. |
| `release.deploy.workflow`, `release.deploy.inputs` | Instead of a command: a GitHub Actions workflow file in `release.repo` (for example `deploy.yml`, with `workflow_dispatch`), run on `release.branch` with these inputs; an input whose whole value is `$SHA` or `$PREVIOUS_SHA` gets that revision. Deployed means the run it started succeeded. Needs a recent `gh` (one that prints the run it started) signed in with access to the repo. The same works for `release.rollback.workflow` and `release.rollback.inputs`. |
| `release.rollback.command` | Optional. Undoes a release: `SHA` is the bad revision, `PREVIOUS_SHA` the last healthy one. Without it, a regression goes to a person. |
| `release.auto_rollback` | Optional, default `true` when there is a rollback command: a confirmed regression rolls back to the last healthy release without waiting for a person. `false` leaves it to a person on a card, as is always the case for the first release, which has no healthy release before it. |
| `health.url` | Probed every 30 seconds while a release is watched; non-2xx or a timeout counts as a failure. |
| `health.datadog` | Instead of a URL: your Datadog `site` (such as `datadoghq.com` or `us5.datadoghq.com`), `api_key_file` and `app_key_file` (files only you can read), and metric queries for `requests` and `errors` (counts) and optionally `latency_p95_ms`. A window with no request data stops the watch for a person; `release check` tries the requests and errors queries over the last week, and warns if the errors query found nothing there; the latency query is first checked in a live window. For APM traces: `sum:trace.http.request.hits{service:shop,env:prod}.as_count()`, `sum:trace.http.request.errors{service:shop,env:prod}.as_count()` and `p95:trace.http.request{service:shop,env:prod} * 1000` (APM reports seconds; the factory reads milliseconds). |
| `health.watch_minutes` | How long each release is watched: 30 by default, at least 15. |
| `slack.token_file`, `slack.channels` | Your Slack app's bot token file and the channel ids for release results and incidents (skill `slack`). |

### Set it up step by step

Ask the person which of the three they want, then, for each, what it needs. Releases need a health section too: `release check` and `release deploy` refuse to run without one. Write each section in one call, since every call must leave the file valid; running a step again changes nothing.

```sh
qs=~/software-factory/quickstart.sh
$qs config set release.repo=acme/shop release.branch=main 'release.deploy.command=./scripts/deploy.sh "$SHA"' 'release.rollback.command=./scripts/deploy.sh "$PREVIOUS_SHA"'
$qs config set health.url=https://shop.example.com/healthz          # or health.datadog.site=... and the rest of that row
$qs config secret slack-bot                                           # the person pastes the bot token and presses Enter
$qs config set slack.token_file=$HOME/.config/factory/secrets/slack-bot slack.channels.releases=C0123456789
$qs config check                                                      # an ok or FIX line for each connection
```

`key=value` sets text and `key:=value` sets JSON, such as `release.auto_rollback:=false` or `health.watch_minutes:=20`; `config unset <key>` removes a field or a section. A token or key goes only on stdin to `config secret`: the person runs it on the VM and pastes it (on a terminal it is hidden and ends at Enter; piped, it ends at end of input), so it never lands in an argument, shell history, a chat or the file. The config and secret files must be plain files, not links. `config check` tries the hooks' workflows with `gh`, probes health, signs in to Slack afresh and checks that the bot is in each channel; fix each FIX line and run it again until it says All set.

Agents release with `frontdesk-service release deploy <sha>` after a person approves the card (skills `release` and `release-watch`). `FACTORY_CONFIG` overrides the file's path.

## Front desk agent

Front desk is the agent people talk to; it starts a worker for each task. Workers run on this machine with bypass permissions, so use a VM that holds nothing else and only the access the tasks need (`SECURITY.md`). Workers need `claude` on `PATH` and signed in, `bun` on `PATH` (it runs the channel that brings web-app messages to Front desk; `./setup.sh` installs it in `~/.local/bin` if it's missing), this checkout at `~/software-factory`, the live copy of the rules at `~/factory-live` (it can be the same checkout), and `frontdesk-service` on `PATH`. Managed settings must allow the channel: the commands below create `/etc/claude-code/managed-settings.json`, and if that file already exists they leave it alone, so first add `channelsEnabled` and the `frontdesk` entry of `allowedChannelPlugins` to it yourself:

```sh
ln -sfn ~/software-factory ~/factory-live
mkdir -p ~/.local/bin && ln -sfn ~/software-factory/dist/frontdesk-service ~/.local/bin/frontdesk-service
export PATH="$HOME/.local/bin:$PATH"   # add this line to your shell profile too
mkdir -p .claude && ln -sfn ../skills .claude/skills
claude plugin marketplace add "$PWD/jobs/frontdesk-channel" && claude plugin install frontdesk@factory-local
echo '{"channelsEnabled":true,"allowedChannelPlugins":[{"marketplace":"factory-local","plugin":"frontdesk"}]}' | sudo sh -c 'f=/etc/claude-code/managed-settings.json; mkdir -p /etc/claude-code; if [ -e "$f" ]; then echo "$f exists: add the two keys to it" >&2; else cat > "$f"; fi'
claude --bg --channels plugin:frontdesk@factory-local -n "Front desk" "Run Front desk: follow skills/front-desk/SKILL.md and config/AGENTS.md."
```

Restart `frontdesk-service serve` from a shell where `~/.local/bin` is on `PATH`, after the links exist, so it and its workers find everything. Talk to Front desk in the web app or with `claude agents`; web-app messages reach the session through the channel, and cards work both ways. The [agent guide](../SKILL.md) lists the commands agents use.
