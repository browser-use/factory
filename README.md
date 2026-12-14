# factory

factory is a team of Claude Code and Codex agents that builds, reviews and ships your code while you answer cards in a web app. People file tasks with an agent called Front desk; workers build on their own VMs, get an independent review and open the pull request; anything that needs a person waits as a card.

<!-- demo video -->
[![Factory demo: a production spike is fixed with no one at a keyboard, and a person approves the release with one tap](docs/demo.webp)](docs/demo.mp4)

## Quick Start

Paste this into Claude Code or Codex on a Linux machine:

```text
Set up factory: clone https://github.com/browser-use/factory into ~/software-factory, install Go 1.27.4 or later and Node.js 24 with npm if they're missing, and run ./setup.sh. Ask me for my Google OAuth client ID, my admin email, and the HTTPS address that forwards to the web app (a reverse proxy with a certificate), and ask me to save the client secret in ~/.config/factory/google-client-secret myself, without pasting it here. Then start the Gate, Front desk and the web app as background services with my values, following "Real sign-in" in skills/factory/references/install.md, and tell me the Google redirect URI to register. Check that the web app answers 200 and that its Google sign-in sends me to accounts.google.com with my client ID, create a test task and card, and show me the card list.
```

Full steps: [install guide](skills/factory/references/install.md).

## How it works

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/architecture-dark.svg">
  <img alt="People use the web app; the gate signs them in; Front desk hands briefs to Claude Code and Codex on agent VMs, which open, review and merge pull requests on GitHub" src="docs/architecture-light.svg" width="100%">
</picture>

## How it compares

| | factory | Devin | Codex cloud | Claude Code background agents |
|---|---|---|---|---|
| Works with | Claude Code and Codex | Devin's own agent | Codex | Claude Code |
| Where agents run | Your own Linux VMs | Devin's cloud machines; dedicated VPC or your infrastructure on Enterprise | A cloud VM per task | Your machine (`claude --bg`), or Anthropic's cloud with `--cloud` |
| How people approve | Cards in a web app, signed in with Google and a passkey | Devin web app, Slack buttons for some requests, GitHub reviews | Review the diff, then open a pull request | Answer permission prompts in agent view |
| Learns skills nightly | Yes, once workers run: a nightly task can turn session notes into skill edits, proposed as a pull request for review | Daily memory consolidation ("Dreaming") | Opt-in local memories; AGENTS.md you write | Auto memory per project; CLAUDE.md you write |
| Open source | Yes, MIT | No | CLI yes (Apache-2.0), cloud service no | No |

Compared on 14 Dec 2026 against each product's public docs.

## Work with agents

Bug to merged pull request:

> The cards page shows yesterday's cards after a refresh. Find out why, fix it, get it reviewed and merge it once CI passes.

Release with an approval card:

> Release main to production with our deploy workflow. Post me a card with what's in it and wait for my approval.

What's waiting on you:

> What's waiting on me?

Front desk turns each ask into a task with a brief and starts a worker; the worker posts a card when it needs your call ([agent guide](skills/factory/SKILL.md)).

---

[Docs](https://browser-use.github.io/factory) · [Agent guide](skills/factory/SKILL.md) · [Install guide](skills/factory/references/install.md) · [Releases](https://github.com/browser-use/factory/releases) · [MIT License](LICENSE)
