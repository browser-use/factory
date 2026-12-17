---
title: Front desk and plugins
description: One Go service with a small core for tasks, cards, approvals and sessions, and optional plugins for everything outside.
---

The binary is `frontdesk-service`. Its core keeps tasks, cards and the approvals ledger in one SQLite file and reads chat history from the Front desk sessions' transcripts; plugins connect it to GitHub, Slack, the agent broker, VMs, alerts, usage and your own release hooks. Leave an integration unconfigured and its plugin stays off.

![The gate signs requests and agents use the CLI; both reach the Front desk core, which keeps tasks, cards, the ledger and sessions; optional plugins connect it to GitHub, Slack, the agent broker, VMs, alerts and usage (six of the seven plugins; release is not drawn).](./diagrams/front-desk.svg)

## The core

- **State:** SQLite at `~/.local/state/front-desk/tasks.db`.
- **People** reach it only through the gate. The gate signs every request it forwards, and Front desk checks that signature against the gate's pinned public key (`FRONTDESK_GATE_PUBLIC_KEY_FILE`); it refuses requests without one.
- **Agents** use its CLI. With no arguments it lists every command; the common ones are in the [agent guide](https://github.com/browser-use/factory/blob/main/skills/factory/SKILL.md).

```sh
cd jobs/frontdesk-service
go build -p 2 ./... && go test -p 2 ./...
go run ./cmd/frontdesk-service serve
```

## The plugins

| Plugin | What it does | Turn it on with |
| --- | --- | --- |
| `github` | Reads pull requests, checks and deploys; takes webhooks | `FRONTDESK_GITHUB_ORG` and `GH_TOKEN` |
| `slack` | Posts as a bot and reads the conversations you pick | `slack.token_file` in `factory.config`, naming an owner-only file with your Slack app's bot token, or `FRONTDESK_SLACK_*` |
| `crosstalk` | Talks to the [agent broker](./broker) | `FRONTDESK_CROSSTALK_URL` and a token file |
| `exevms` | Lists task VMs, watches their load, cleans up finished ones | `FRONTDESK_VM_*` |
| `alerts` | Raises alerts and closes each only when its check passes | Nothing: built in |
| `usage` | Records LLM tokens and estimated spend | Nothing: built in |
| `release` | Runs your deploy and rollback hooks (a command or a GitHub Actions workflow) and watches health (a URL or Datadog) after each release | `release` (`repo`, `branch`, `deploy`) and `health` in `factory.config`; set step by step with `quickstart.sh config set` and checked with `quickstart.sh config check` ([install guide](https://github.com/browser-use/factory/blob/main/skills/factory/references/install.md#set-it-up-step-by-step)) |

Every setting is in the [service README](https://github.com/browser-use/factory/blob/main/jobs/frontdesk-service/README.md).

## Add one

A plugin is compiled into the binary. It declares its name, version, HTTP routes, run loops and CLI commands ([`factory.Plugin`](https://github.com/browser-use/factory/blob/main/jobs/frontdesk-service/factory/factory.go)), and gets records that only it can read and write. It is registered in [`plugins_core.go`](https://github.com/browser-use/factory/blob/main/jobs/frontdesk-service/plugins_core.go); the seven built-in plugins in [`plugins/`](https://github.com/browser-use/factory/tree/main/jobs/frontdesk-service/plugins) are the examples.
