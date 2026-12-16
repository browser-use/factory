# Install factory

Clone the repository into `~/software-factory` (workers expect it there) and run these from its root. `./setup.sh` does the build step below in one go.

## What runs

- `jobs/frontdesk-service`: the core service. Everything outside the core is a plugin with a declared name, routes, ticks and commands (`factory.Plugin`). v1 ships these: `alerts`, `crosstalk` (agent-to-agent messages), `exevms` (VM inventory and cleanup), `github`, `slack` and `usage` (token and spend reports). Add your own under `jobs/frontdesk-service/plugins/` and wire it up in a `<name>_wiring.go` file next to the others (see `usage_wiring.go`).
- `factory-gate`: sign-in (Google, then a passkey) and approvals; signs requests to Front desk. Runs locally with `-listen` or as an AWS Lambda with DynamoDB.
- `factory-ui`: the web app (TanStack Start, React).
- `config/AGENTS.md` and `skills/`: the rules and skills the agents follow.

## Local smoke test

Start all three services on one Linux machine with Go 1.27.4 or later, Node.js 24, npm, `curl`, and `jq`. No AWS, Vercel, GitHub, Slack, or agent VM is needed for this smoke test.

Build:

```sh
mkdir -p dist
(cd jobs/frontdesk-service && go build -o ../../dist/frontdesk-service ./cmd/frontdesk-service)
(cd factory-gate && go build -o ../dist/factory-gate .)
(cd factory-ui && npm ci && npm run build)
```

Run the Gate first, in its own terminal. The example Google values let it start and redirect to Google; they do not let you sign in. For real sign-in, replace them with your OAuth client credentials and register `https://factory.example.com/api/gate/callback/google` (using your own HTTPS origin).

Configure the same admin identity in both services: put the full email address in `GATE_ADMINS`, its local part in `FRONTDESK_ADMIN_LOGIN`, and its exact email domain (without `@`) in `FRONTDESK_STAFF_DOMAIN`. For example, `alice@example.com` requires `alice` and `example.com` in Front desk. An admin whose email domain differs from the staff domain can pass Gate sign-in but will not be recognized by Front desk.

```sh
GATE_ADMINS=alice@example.com GATE_GOOGLE_CLIENT_ID="${GOOGLE_CLIENT_ID:-example-client}" \
  GATE_LOCAL_GOOGLE_SECRET="${GOOGLE_CLIENT_SECRET:-example-secret}" \
  GATE_RP_BASE_DOMAIN=example.com GATE_ORIGIN=https://factory.example.com \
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

In a third terminal, start the web app:

```sh
HOST=127.0.0.1 PORT="${WEB_PORT:-3000}" \
  FACTORY_GATE_URL="http://127.0.0.1:${GATE_PORT:-8430}" FACTORY_PUBLIC_ORIGIN=https://factory.example.com \
  node factory-ui/.output/server/index.mjs
```

Check the web app and Gate (expect `200` for the page and `302` for both sign-in requests), then create a task and a card:

```sh
curl -fsS -o /dev/null -w 'Web app: %{http_code}\n' "http://127.0.0.1:${WEB_PORT:-3000}/auth/gate"
curl -fsS -o /dev/null -w 'Gate sign-in: %{http_code}\n' "http://127.0.0.1:${GATE_PORT:-8430}/api/gate/signin/google"
curl -fsS -o /dev/null -w 'Proxied sign-in: %{http_code}\n' "http://127.0.0.1:${WEB_PORT:-3000}/api/gate/signin/google"
dist/frontdesk-service task quick-start -title 'Quick-start task' -owner alice
CARD_ROOT="$PWD" dist/frontdesk-service ask --todo --title 'Quick-start card' quick-start 'Check the local installation.'
dist/frontdesk-service cards
```

If a port is taken, set `FRONTDESK_PORT`, `GATE_PORT`, or `WEB_PORT` to a free port before running these commands, using the same values in each terminal. The Gate keeps its passkeys, sessions and signing key in `~/.local/state/factory-gate` (private to your user), so a restart keeps everyone signed up and Front desk's pinned key valid. Keep the Gate and Front desk listeners private, and put only the web app behind HTTPS at `GATE_ORIGIN` for browser sign-in and passkeys.

`dist/frontdesk-service` with no arguments lists its commands. See `jobs/frontdesk-service/README.md` for optional GitHub and other integrations and `factory-ui/README.md` for web settings. To run agents, add separate Linux VMs with the model provider credentials and only the repository access their tasks need.

Before you let agents work: read `SECURITY.md`. Run agents in isolated VMs and never let them act on text from public issues or pull requests.

## Real sign-in

Run the same three commands as the smoke test, with your own values in place of the examples. Add `GATE_APPROVER_EMAIL` and `GATE_APPROVER_LOGIN` to the Gate's environment as well:

| Setting | Value |
|---|---|
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | Your Google OAuth web client, exported before you start the Gate. Keep the secret in a file only you write (`~/.config/factory/google-client-secret`, mode 600) and load it with `GOOGLE_CLIENT_SECRET="$(cat ~/.config/factory/google-client-secret)"`, so it never passes through an agent's chat |
| `GATE_ADMINS` | Your admin email, for example `alice@example.com` |
| `FRONTDESK_ADMIN_LOGIN`, `FRONTDESK_STAFF_DOMAIN` | That email's local part (`alice`) and domain (`example.com`) |
| `GATE_ORIGIN`, `FRONTDESK_PUBLIC_ORIGIN`, `FACTORY_PUBLIC_ORIGIN` | The HTTPS origin people open, for example `https://factory.example.com` |
| `GATE_RP_BASE_DOMAIN` | The origin's host name or a parent domain of it (`factory.example.com`); the origin must be at or below it |
| `GATE_APPROVER_EMAIL`, `GATE_APPROVER_LOGIN` | Your admin email and its local part (a letter or digit first, then letters, digits, `.`, `_` or `-`; no `+`); without them the Gate refuses passkey-card approvals |
| `GATE_PASSKEY_DEADLINE` | Until when people can add their first passkey without an admin, within 10 minutes of signing in from the same address |

Register `<origin>/api/gate/callback/google` as an authorized redirect URI on the Google client. You need a host name with a certificate and a reverse proxy that forwards it to `WEB_PORT` (for example Caddy's `reverse_proxy 127.0.0.1:3000`); keep the Gate and Front desk on `127.0.0.1`.

Check it before you sign in. The web app should answer `200`, and its Google sign-in should redirect to `accounts.google.com` with your client ID:

```sh
curl -fsS -o /dev/null -w 'Web app: %{http_code}\n' "http://127.0.0.1:${WEB_PORT:-3000}/auth/gate"
curl -sS -o /dev/null -w '%{redirect_url}\n' "http://127.0.0.1:${WEB_PORT:-3000}/api/gate/signin/google"
```

Then open `<origin>/auth/gate`, sign in with Google and add a passkey.

Known limit in this version: a Gate started with `-listen` doesn't learn the browser's address, and the first passkey and passkey sessions need it, so browser sign-in only completes when the Gate runs behind the Vercel deployment (`factory-gate/doc.go`). Everything up to the Google redirect works locally.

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
