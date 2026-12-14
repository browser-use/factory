---
name: mac-setup
description: Turn a fresh Mac mini into an unattended agent Mac (Codex, the agent broker connection and ui-harness) with one rerunnable script. Read before setting up or repairing a factory Mac.
model: inherit
connectors: []
---

# Mac setup

`mac-setup/setup.sh` and one config file (`mac-setup/mac-setup.conf.example`, copied to `~/.config/factory-mac/mac-setup.conf` or named by `MAC_SETUP_CONF`) make a Mac mini a factory Mac. Run it as the Mac account that will run the agents.

- `check [step]` changes nothing and prints PASS, FAIL, PERSON or SKIP per step.
- `run [step]` fixes what fails and is safe to rerun; a finished Mac prints `0 changed`. A full run takes about 70 seconds on a clean Mac, since it waits for launchd to unload jobs.
- `secret-set <item>` stores one line read from stdin in the login Keychain. `handback` prints the agent token's sha256, never the token. `reboot-test` restarts the Mac for the restart check.

## Order for a new Mac
1. A person, about 15 minutes, in the provider's screen sharing or web desktop: first login, automatic login on (FileVault off), and the privacy grants (Accessibility, Screen Recording, Full Disk Access if needed) to the Mac tools app only.
2. Copy the config and the pinned files, then `setup.sh run 1` to `run 5`.
3. `setup.sh handback` and enrol that sha256 on the broker; store any proxy token with `secret-set`.
4. If the rules file also supplies the agent instructions, `setup.sh run 12` first; then `setup.sh run`.
5. `setup.sh run` again must say `0 changed`.
6. `setup.sh reboot-test`, then, untouched, `setup.sh check` over SSH after the restart.

## The twelve steps
1. login: automatic login, FileVault off and a GUI session.
2. grants: the Mac tools helper's privacy grants (a person grants them).
3. ssh: a key-only sshd drop-in.
4. tools: Xcode, and SHA-256-pinned tools; replacing a pinned tool restarts the jobs.
5. secrets: the agent token is created if missing, and Keychain reads work in the GUI session.
6. broker: bearer authentication to the broker; `handback` enrols the agent.
7. jobs: the Codex app-server and agent LaunchAgents; a restart with the same config uses `launchctl kickstart -k`.
8. guard: the optional Codex PreToolUse hook, installed and trusted.
9. ui-harness: the optional ui-harness MCP tools.
10. file-drop: the optional file drop and its exe.dev External Connection.
11. build-image: a Tart build image (see `build-image.sh`).
12. rules: a locally supplied, approved rules file.

## Rules it enforces
- Secrets pass only on stdin or a private FIFO into a one-shot LaunchAgent in the GUI session: never in arguments, files or output.
- Keychain items are made and read only inside the GUI session.
- The config is parsed, never sourced. Downloads are pinned by sha256.
- `AGENT_HOME` and `FILE_DROP_DIR` are dedicated directories, never `/` or `$HOME`. A plain-HTTP broker URL is allowed only on loopback.
- It never touches the firewall.
- SSH goes key-only only when an authorized key is present and there are no `Match` blocks or `Include`s it can't follow.
- The build home lives on its own APFS volume, never a folder under `/Volumes`, which is cleared at boot.

## Troubleshooting
| Symptom | Cause | What the script checks |
|---|---|---|
| Keychain locked after a restart, jobs exit 51 | Automatic login off, or the login keychain password differs from the account password | Step 1 |
| An "allow access?" prompt with nobody there | Keychain items made over SSH | Step 5 makes and reads them in the GUI session |
| Codex answers nothing | `codex-code-mode-host` missing or mismatched | Step 4 installs both by sha256 |
| Codex has no broker tools | The app-server started without the MCP config | Step 7's app-server wrapper passes it |
| Old secret names in wrappers | Names hard-coded | Names come only from the config |
| Token hash rejected | Hash of an untrimmed token | `handback` hashes the trimmed token |
| Connection client key or socket permissions | A shared parent directory | A private 0700 parent, checked every run |
| Mac tools can't see the screen | Grants missing | A person grants them (step 2) |
| The provider's web desktop breaks | Firewall changes | The script never touches the firewall |
| Every build job fails after a restart | Build home was a plain folder under `/Volumes` | An APFS volume |
| The guard hook is silently untrusted | Trust not recorded | Step 8 checks `trustStatus` |

## Before trusting a change
Prove a change to the setup in a clean macOS VM first: `check`, then `run`, a rerun that says `0 changed`, then a restart and `check`.
