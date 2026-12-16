# factory

factory is a team of Claude Code and Codex agents that builds, reviews and ships your code while you answer cards in a web app. People file tasks with an agent called Front desk; workers build on their own VMs, get an independent review and open the pull request; anything that needs a person waits as a card.

<!-- demo video -->
[![Factory demo: a production spike is fixed with no one at a keyboard, and a person approves the release with one tap](docs/demo.webp)](docs/demo.mp4)

## Quick Start

factory runs on an [exe.dev](https://exe.dev) VM and needs four accounts, about $215 a month:

| Account | Plan | Price | For |
|---|---|---|---|
| [exe.dev](https://exe.dev) | Personal | $15/mo plus usage; 7-day trial | The VM, and its HTTPS address |
| [ChatGPT](https://chatgpt.com/pricing) | Pro, $100 tier | $100/mo | Codex: reviews and computer use |
| [Claude](https://claude.com/pricing) | Max | $100/mo | Claude Code with Opus: the workers |
| [GitHub](https://github.com) | Free | $0 | Your code and pull requests |

Paste this into the Codex app on your Mac or PC:

```text
Set up factory (https://github.com/browser-use/factory) for me on an exe.dev VM. Use my browser for accounts and sign-ins, a Terminal window on this computer for anything that asks me to type or paste, and your own shell for the rest; report each step in one line.

1. Accounts. For each of these, use my account and plan if I already have one; otherwise open its signup in my browser, fill in what you can, and stop at the payment page so I pay myself. Never type a password or card number for me. exe.dev Personal ($15/month), ChatGPT Pro (the $100/month tier), Claude Max ($100/month), GitHub (free).
2. VM. If `ssh exe.dev ls` fails, run `ssh exe.dev` in the Terminal window and follow its prompts to register this computer's SSH key (https://exe.dev/docs/api.md). If `ssh exe.dev ls --json` already lists my Factory VM, use it; otherwise create one with `ssh exe.dev new --name=factory --json` (another name if that one is taken). Use its `ssh_dest` for every command below.
3. Install. On the VM: `{ git -C ~/software-factory pull --ff-only || git clone https://github.com/browser-use/factory ~/software-factory; } && ~/software-factory/quickstart.sh install`.
4. Sign-ins. On the VM run `~/software-factory/quickstart.sh check`. Run each FIX line's command on the VM; run a sign-in in the Terminal window over `ssh -t <ssh_dest>`, open the link it prints in my browser, finish it with the matching account above, and paste back any code it asks for. Repeat until it says All set.
5. Start. On the VM run `~/software-factory/quickstart.sh start <my email>` (an address with no `+`), then run the `ssh exe.dev share port` line it prints, here on this computer. Open the sign-in link it printed in my browser and let me add my passkey.
6. Front desk. On the VM run `~/software-factory/quickstart.sh agent`, then show me the Factory in my browser.
```

Every step can be run again. Doing it by hand: [install guide](skills/factory/references/install.md).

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
| How people approve | Cards in a web app, signed in with a passkey | Devin web app, Slack buttons for some requests, GitHub reviews | Review the diff, then open a pull request | Answer permission prompts in agent view |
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

[Docs](https://docs.factory.browser-use.com) · [Agent guide](skills/factory/SKILL.md) · [Install guide](skills/factory/references/install.md) · [Releases](https://github.com/browser-use/factory/releases) · [MIT License](LICENSE)
