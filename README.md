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

Before you start, on your own computer:

1. Chrome, with **Allow remote debugging** ticked at `chrome://inspect/#remote-debugging`. On a Linux machine with no display, such as a VM, run Chrome headless instead (below).
2. A terminal agent you are already signed in to: [Claude Code](https://claude.com/claude-code) or [Codex CLI](https://github.com/openai/codex).
3. [UI Harness](https://github.com/browser-use/ui-harness), so that agent can use your Chrome. On macOS or Linux:

   ```sh
   mkdir -p ~/.local/bin && curl -fsSL -o ~/.local/bin/ui-harness "https://github.com/browser-use/ui-harness/releases/download/v0.1.1/ui-harness-$(uname -s | tr '[:upper:]' '[:lower:]')-$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')" && chmod +x ~/.local/bin/ui-harness
   claude mcp add --scope user ui_harness -- ~/.local/bin/ui-harness mcp   # or: codex mcp add ui_harness -- ~/.local/bin/ui-harness mcp
   ```

   On Windows, follow its [install guide](https://github.com/browser-use/ui-harness/blob/main/skills/ui-harness/references/install.md).

### On a Linux machine with no display

If your terminal agent runs on a VM or server with no screen, the `chrome://inspect` toggle isn't there to tick. Start Chrome headless instead and point UI Harness at it; this replaces the `mcp add` line above:

```sh
command -v google-chrome || { curl -fsSLO https://dl.google.com/linux/direct/google-chrome-stable_current_amd64.deb && sudo apt-get install -y ./google-chrome-stable_current_amd64.deb; }   # Debian or Ubuntu on x86-64
sudo loginctl enable-linger "$(id -un)"   # keeps Chrome running after you log out
systemd-run --user --unit=factory-chrome google-chrome --headless=new --no-sandbox --remote-debugging-address=127.0.0.1 --remote-debugging-port=9222 --user-data-dir="$HOME/.factory-chrome" about:blank
claude mcp add --scope user ui_harness -e BU_CDP_URL=http://127.0.0.1:9222 -- ~/.local/bin/ui-harness mcp   # or: codex mcp add ui_harness --env BU_CDP_URL=http://127.0.0.1:9222 -- ~/.local/bin/ui-harness mcp
```

`systemctl --user stop factory-chrome` stops it. This Chrome asks for no **Allow**. You can't see this Chrome, so add this line to the end of the prompt below:

```text
My Chrome is headless and I can't see it. Wherever a step says to open a page in my Chrome for me to sign up, sign in, pay, add a passkey or see the Factory, give me the link instead, and I open it in a front tab of my own browser. On those pages I do what the step asks myself: I enter the code you give me, change the setting, or pass you the code the page shows.
```

Then start a new `claude` or `codex` session, paste this, and click **Allow** each time Chrome asks (it asks again whenever the agent reconnects):

```text
Set up factory (https://github.com/browser-use/factory) for me on an exe.dev VM. Use the ui_harness browser tools in my Chrome for every web page and your own shell for commands; report each step in one line. Never type a password, card number or 2FA code for me: passkeys, Touch ID and payment are mine to do.

1. Accounts. For each of these, use my account and plan if I already have one; otherwise open its signup in my Chrome, fill in what you can, and stop at the payment page so I pay myself: exe.dev Personal ($15/month), ChatGPT Pro (the $100/month tier), Claude Max ($100/month), GitHub (free).
2. VM. If `ssh exe.dev ls` fails, sign me up as the First-time signup section of https://raw.githubusercontent.com/boldsoftware/exe.dev/main/skill/SKILL.md says, without a terminal: make an SSH key with `ssh-keygen -t ed25519` if I have none, ask me for my email, run `printf '%s\n' '<my email>' | ssh exe.dev`, and ask me to click the link in the email exe.dev sends. Then run `ssh exe.dev billing activate --json` and give me its `url` (it works once, for 15 minutes) to open myself, choose Personal and pay. If `ssh exe.dev ls --json` already lists my Factory VM, use it; otherwise create one with `ssh exe.dev new --name=factory --json` (another name if that one is taken). Use its `ssh_dest` for every command below.
3. Install. On the VM: `{ [ -d ~/software-factory ] || git clone -q https://github.com/browser-use/factory ~/software-factory; } && git -C ~/software-factory fetch -q --tags origin && git -C ~/software-factory checkout -q refs/tags/v0.1.0 && ~/software-factory/quickstart.sh install`.
4. Sign-ins. On the VM run `~/software-factory/quickstart.sh check` and run each FIX line's command there, in order. Each `signin` prints a link: open it in my Chrome and let me sign in with the matching account above. For Codex and GitHub, enter the code it printed on that page. For Claude, the page shows a code once I have signed in: pass it on the VM's stdin, never as an argument: `printf '%s\n' '<code>' | ssh <ssh_dest> '~/software-factory/quickstart.sh signin claude --code'`. If ChatGPT says device code sign-in is off, turn it on in its Security settings. There are three: Claude, Codex and GitHub (`signin gh`, which workers need to open pull requests); do every one. Repeat until check says All set.
5. Start. On the VM run `~/software-factory/quickstart.sh start <my email>` (an address with no `+`), then run the `ssh exe.dev share port` line it prints, here on this computer. Open the sign-in link it printed in a new tab in my Chrome and bring that tab to the front (passkeys only work in the front tab), then let me add my passkey and press **Continue with passkey**: a saved passkey alone doesn't sign me in.
6. Front desk. On the VM run `~/software-factory/quickstart.sh agent`, then show me the Factory in my Chrome.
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
