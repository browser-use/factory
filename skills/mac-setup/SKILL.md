---
name: mac-setup
description: Turn a fresh Mac mini into an unattended agent Mac (Codex, the agent broker connection and ui-harness) with one rerunnable script. Read before setting up or repairing a factory Mac.
model: inherit
connectors: []
---

# Mac setup

`mac-setup/setup.sh` and one config file (`mac-setup/mac-setup.conf.example`, copied to `~/.config/factory-mac/mac-setup.conf` or named by `MAC_SETUP_CONF`) make a Mac mini a factory Mac. Run it as the Mac account that will run the agents.

- `check [step]` makes no lasting change (its Keychain and broker probes clean up after themselves) and prints PASS, FAIL, PERSON or SKIP per step.
- `run [step]` fixes what it can (some steps only check, and a full run stops at the first failure it can't fix) and is safe to rerun; a finished Mac prints `0 changed`. A run waits for launchd to unload jobs it replaces.
- `secret-set <item>` stores one line read from stdin in the login Keychain. `handback` prints the agent token's sha256 (of the trimmed token), never the token; enrolling it on the broker is a separate step. `reboot-test` restarts the Mac for the restart check.

## Order for a new Mac
1. A person, about 15 minutes, in the provider's screen sharing or web desktop: first login, automatic login on (FileVault off), and the privacy grants (Accessibility, Screen Recording, Full Disk Access if needed) to the Mac tools app only: the exact app at `MAC_TOOLS_APP` (bundle id `local.ui-harness.mac-tools`). Remove or ignore any older Mac tools app, such as `local.codex.mac-tools`; granting that one instead is a silent no-op. Before granting, build the app with a stable signing identity (`CODE_SIGN_IDENTITY`, or a signing keychain the build script finds already set up; without either it signs ad hoc), and check `codesign -dv` shows no ad hoc signature: an ad hoc build pins each grant to its CDHash, so a rebuild that changes the binary drops the grants. On macOS 27 (build 26A425) the Accessibility row is named "Device Control and Data Access"; it sits with Screen & System Audio Recording at the top of Privacy & Security (scroll up past Analytics and Security), and the sidebar's Accessibility pane is unrelated.
2. Before the script: Xcode installed and initialized, a non-empty `~/.ssh/authorized_keys`, and `sudo -v` if sudo needs a password.
3. Copy the config and the pinned files. If `BROKER_HEADER_ITEM` is set, store that token with `secret-set` first; then `setup.sh run 1` to `run 5`.
4. `setup.sh handback` and enrol that sha256 on the broker.
5. If the rules file also supplies the agent instructions, `setup.sh run 12` first; then `setup.sh run`.
6. `setup.sh run` again must say `0 changed`.
7. `setup.sh reboot-test`, then, untouched, `setup.sh check` over SSH after the restart (`sudo -v` first if sudo needs a password).

## The twelve steps
1. login: automatic login, FileVault off and a GUI session.
2. grants: runs the configured `MAC_TOOLS_CHECK` for the Mac tools helper's privacy grants (a person grants them); with it unset, the step is SKIP and the grants are unchecked.
3. ssh: a key-only sshd drop-in.
4. tools: Xcode, and SHA-256-pinned tools; replacing Codex, its code-mode host or the broker client marks the jobs for a restart in step 7.
5. secrets: the agent token is created if missing, and Keychain reads work in the GUI session.
6. broker: bearer authentication to the broker (enrol the `handback` sha256 first).
7. jobs: the Codex app-server and agent LaunchAgents; a restart with the same config uses `launchctl kickstart -k`.
8. guard: the optional Codex PreToolUse hook, installed and trusted.
9. ui-harness: the optional ui-harness MCP tools.
10. file-drop: the optional file drop and its exe.dev External Connection; the first run takes the one-time enrolment token on stdin, then publish the loopback endpoint and attach it to the VM in exe.dev as `setup.sh help` shows.
11. build-image: checks that the configured Tart image exists; with `BUILD_IMAGE=1`, build it first with `build-image.sh`.
12. rules: a locally supplied, approved rules file.

## Rules it enforces
- Keychain items are made and read only inside the GUI session: a write takes its value on stdin or through a private FIFO into a one-shot LaunchAgent, never in arguments or output. The agent and app-server get their secrets in their process environment, and execonnect keeps its key in its private state folder.
- The config is parsed, never sourced. Downloads are pinned by sha256.
- `AGENT_HOME` and `FILE_DROP_DIR` must be dedicated directories (the script refuses `/` and `$HOME` themselves). A plain-HTTP broker URL is allowed only on loopback.
- It never touches the firewall.
- SSH goes key-only only when an authorized key is present and there are no `Match` blocks or `Include`s it can't follow.
- Put the build home (`BUILD_TART_HOME`, default `~/.tart`) on its own APFS volume, never a folder under `/Volumes`, which is cleared at boot; the script doesn't check this.

## On a real rented Mac
- sudo with a password: the sudo timestamp is per tty, so `sudo -v` in a separate SSH call doesn't carry. Run `sudo -v` and then the setup in one `ssh -tt` session (the setup's own sudo calls never prompt), and refresh it if the timestamp runs out.
- An exe.dev API key: store only the `token` field of `generate-api-key --json`; the readable output spans several lines and `secret-set` rejects newlines. Prove the Keychain store first (store, read and delete a dummy item through the GUI path), so a failed `secret-set` is unlikely; if storing or reading the new key still fails, revoke that key at once.
- The GUI login keychain can stay locked after its password is set, even when an SSH unlock works: restart with automatic login on, then check from a GUI LaunchAgent. A login keychain can also show unlocked yet fail every add with OSStatus -25293, when its password differs from the account password the provider set; test with `security -i` from a GUI LaunchAgent, `unlock-keychain -p <password> <path>` on stdin. Fix: move the old keychain aside (kept, off the search list), make a new login keychain with the account password, and restart once; undo by moving it back.
- Proving the grants: a one-shot Aqua LaunchAgent that pipes an MCP initialize and a `tools/call` of `computer_permissions` into `ui-harness mcp` with `BH_COMPUTER_USE_COMMAND` set (not `codex exec`, which has no sign-in there). Checking that a plain SSH session and a plain GUI LaunchAgent hold no grants: an `AXIsProcessTrusted()` / `CGPreflightScreenCaptureAccess()` probe from each, all false (this covers only those processes). TCC.db isn't readable without Full Disk Access; when a grant doesn't stick, `log show --predicate 'subsystem == "com.apple.TCC"'` gives authValue 0 denied, 1 no entry, 2 allowed.
- The grants stay a person step (about 2 minutes, native input). Remote routes failed: a remote-desktop tool whose first frame can show a temporary password, Screen Sharing (refused until the automatic-login session, and then unable to capture without its own Screen Recording grant), and the admin unlock sheet, whose secure input blocks injected keys and pastes.
- If Screen Sharing is turned on for anything, first add a pf anchor that passes lo0 and blocks ports 5900–5902 everywhere else, make the block `quick` for IPv4 and IPv6, attach the anchor to the active ruleset, enable pf, confirm in `pfctl -s rules` that the anchor comes before any rule that could pass those ports, and test a connection from another LAN machine: Screen Sharing listens on the LAN, so a closed public port proves nothing.

## Troubleshooting
| Symptom | Cause | What the script checks |
|---|---|---|
| Keychain locked after a restart, jobs exit 51 | Automatic login off (step 1 checks), or the login keychain password differs from the account password (fix by hand) | Step 1 checks automatic login only, not the keychain password |
| An "allow access?" prompt with nobody there | Keychain items made over SSH | Step 5 makes new items in the GUI session; delete an existing one and recreate it with `secret-set` |
| Codex answers nothing | `codex-code-mode-host` missing or mismatched | Step 4 installs both by sha256 |
| Codex has no broker tools | The app-server started without the MCP config | Step 7's app-server wrapper passes it |
| Old secret names in wrappers | Names hard-coded | Names come only from the config |
| Token hash rejected | Hash of an untrimmed token | `handback` hashes the trimmed token |
| Connection client key or socket permissions | A shared parent directory | A private 0700 parent, checked every run |
| Mac tools can't see the screen | Grants missing | A person grants them (step 2) |
| The provider's web desktop breaks | Firewall changes | The script never touches the firewall |
| Every build job fails after a restart | Build home was a plain folder under `/Volumes` | Not checked: use an APFS volume |
| The guard hook is silently untrusted | Trust not recorded | Step 8 checks `trustStatus` |

## Before trusting a change
Prove a change to the setup in a clean macOS VM first: `check`, then `run`, a rerun that says `0 changed`, then a restart and `check`.
