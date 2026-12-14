# Open Factory

Open Factory runs a team of AI coding agents (Claude Code and Codex) as a small software factory.
People talk to it through a web app: they file tasks, answer cards and approve steps; agents build, review and open pull requests on their own VMs.
A Go service (Front desk) keeps tasks, cards, approvals and chats; a small gate signs people in with Google and a passkey.

## How it fits together

- `jobs/frontdesk-service`: the core service. Everything outside the core is a plugin with a declared name, routes, ticks and commands (`factory.Plugin`). v1 ships these: `alerts`, `crosstalk` (agent-to-agent messages), `exevms` (VM inventory and cleanup), `github`, `slack` and `usage` (token and spend reports). Add your own under `jobs/frontdesk-service/plugins/` and wire it up in a `<name>_wiring.go` file next to the others (see `usage_wiring.go`).
- `factory-gate`: sign-in (Google, then a passkey) and approvals; signs requests to Front desk. Runs locally with `-listen` or as an AWS Lambda with DynamoDB.
- `factory-ui`: the web app (TanStack Start, React).
- `config/AGENTS.md` and `skills/`: the rules and skills the agents follow.

## Quick start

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
  dist/factory-gate -listen "127.0.0.1:${GATE_PORT:-8430}"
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

If a port is taken, set `FRONTDESK_PORT`, `GATE_PORT`, or `WEB_PORT` to a free port before running these commands, using the same values in each terminal. Local Gate state and the signing key are lost on restart; rerun the Front desk step after restarting the Gate. Keep the Gate and Front desk listeners private, and put only the web app behind HTTPS at `GATE_ORIGIN` for browser sign-in and passkeys.

`dist/frontdesk-service` with no arguments lists its commands. See `jobs/frontdesk-service/README.md` for optional GitHub and other integrations and `factory-ui/README.md` for web settings. To run agents, add separate Linux VMs with the model provider credentials and only the repository access their tasks need.

Before you let agents work: read `SECURITY.md`. Run agents in isolated VMs and never let them act on text from public issues or pull requests.

## Contributing

See `CONTRIBUTING.md`. Licence: MIT (`LICENSE`); bundled third-party material: `THIRD_PARTY.md`.
