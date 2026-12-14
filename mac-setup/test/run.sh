#!/bin/bash
set -euo pipefail
umask 077
repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)
temp=$(mktemp -d /tmp/mac-setup.XXXXXX)
cleanup() {
    "$repo/test/stubs/launchctl" bootout "gui/$(id -u)/com.example.test.connection" || true
    rm -rf "$temp"
}
trap cleanup EXIT
export HOME=$temp/home STUB_STATE=$temp/state
export MAC_SETUP_CONF=$temp/mac-setup.conf
STUB_SHASUM_REAL=$(command -v shasum)
export STUB_SHASUM_REAL
PATH="$repo/test/stubs:$PATH"
export PATH
setup=$repo/setup.sh
mkdir -p "$HOME" "$STUB_STATE/ssh" "$temp/artifacts"
command -v jq >/dev/null || { printf '%s\n' 'The Linux test requires jq.' >&2; exit 1; }

fail() { printf 'FAIL test: %s\n' "$*" >&2; exit 1; }
assert() { grep -Eq "$1" <<<"$2" || fail "expected $1 in: $2"; }

# shellcheck disable=SC2016
assert '^    --socket "\$HOME/\.local/state/execonnect-run/ctl/control\.sock"' "$("$setup" help)"

cat > "$MAC_SETUP_CONF" <<'CONF'
LABEL_PREFIX=com.example.test
AGENT_HOME="~/agent & state"
AGENT_FROM=example-agent
AGENT_INSTRUCTIONS=$HOME/instructions.txt
AGENT_TOKEN_ITEM=test-agent-token
BROKER_URL=https://broker.example.com
XCODE_VERSION=16.4
CONF
cp "$MAC_SETUP_CONF" "$temp/initial.conf"

rc=0
output=$("$setup" check) || rc=$?
[[ $rc == 1 ]] || fail "blank check exited $rc"
assert '^PERSON 1 login:' "$output"
assert '^FAIL 3 ssh:' "$output"
assert '^FAIL 4 tools:' "$output"
assert '^SKIP 10 file-drop:' "$output"
[[ $(wc -l <<<"$output") == 12 ]] || fail "expected 12 blank check lines"
[[ ! -e $STUB_STATE/ssh/00-key-only.conf && ! -e $HOME/.local ]] || fail "check touched configuration"
output=$("$setup" run) || rc=$?
assert '^PERSON 1 login:' "$output"
assert '^0 changed$' "$output"
printf '%s\n' 'PASS blank Mac reports PERSON/FAIL and run stops at login'

printf '%s\n' 'invalid-key=value' >> "$MAC_SETUP_CONF"
if output=$("$setup" check 1); then fail 'invalid key accepted'; fi
assert '^FAIL config:' "$output"
cp "$temp/initial.conf" "$MAC_SETUP_CONF"
printf '%s\n' 'UNRECOGNIZED_KEY=value' >> "$MAC_SETUP_CONF"
if output=$("$setup" check 1); then fail 'unknown key accepted'; fi
assert '^FAIL config:' "$output"
cp "$temp/initial.conf" "$MAC_SETUP_CONF"
# Use a value consumed by the grant check, so sourcing or eval would execute it.
# shellcheck disable=SC2016
printf 'MAC_TOOLS_CHECK="$(touch %s)"\nMAC_TOOLS_APP=Example Tools.app\n' "$temp/evaluated" >> "$MAC_SETUP_CONF"
if output=$("$setup" check 2); then fail 'nonexistent helper passed'; fi
assert '^PERSON 2 grants: .*Accessibility and Screen Recording.*Example Tools.app only' "$output"
[[ ! -e $temp/evaluated ]] || fail 'config executed a shell substitution'
printf '%s\n' 'PASS config rejects malformed and unknown keys and preserves literal shell syntax'

cp "$temp/initial.conf" "$MAC_SETUP_CONF"
touch "$STUB_STATE/gui" "$STUB_STATE/xcode" "$STUB_STATE/slow-bootout"
printf '%s\n' example-build > "$STUB_STATE/tart-images"
printf '%s\n' 'Example instructions.' > "$temp/instructions"
mkdir -p "$HOME/.ssh"
printf '%s\n' 'ssh-ed25519 example-key' > "$HOME/.ssh/authorized_keys"
printf '#!/bin/bash\nprintf "ok\\n"\n' > "$temp/grant check"
chmod +x "$temp/grant check"
cat >> "$MAC_SETUP_CONF" <<CONF
MAC_TOOLS_CHECK=$temp/grant check
MAC_TOOLS_APP=Example Tools.app
MAC_TOOLS_FDA=1
BROKER_HEADER_NAME=X-Proxy-Authorization
BROKER_HEADER_PREFIX="Bearer "
BROKER_HEADER_ITEM=proxy-item
GUARD=1
UI_HARNESS=1
UI_HARNESS_VERSION=1.2.3
TART=1
FILE_DROP=1
FILE_DROP_DIR=~/drop
FILE_DROP_PORT=8080
FILE_DROP_PREFIXES=builds,recordings
BUILD_IMAGE=1
BUILD_IMAGE_NAME=example-build
RULES_FILE=~/instructions.txt
RULES_SRC=$temp/instructions
CONF
add_pin() {
    local prefix=$1 source=$2 hash
    hash=$("$STUB_SHASUM_REAL" -a 256 < "$source")
    printf '%s_SRC=%s\n%s_SHA256=%s\n' "$prefix" "$source" "$prefix" "${hash%% *}" >> "$MAC_SETUP_CONF"
}
for pair in 'CODEX codex' 'CODE_MODE_HOST codex-code-mode-host' 'CROSSTALK crosstalk' \
            'UI_HARNESS ui-harness' 'FILE_DROP file-drop' 'EXECONNECT execonnect'; do
    read -r prefix name <<<"$pair"
    cp "$repo/test/stubs/command-stub" "$temp/artifacts/$name"
    add_pin "$prefix" "$temp/artifacts/$name"
done
mkdir -p "$temp/artifacts/tart.app/Contents/MacOS"
cp "$repo/test/stubs/command-stub" "$temp/artifacts/tart.app/Contents/MacOS/tart"
chmod +x "$temp/artifacts/tart.app/Contents/MacOS/tart"
tar -czf "$temp/artifacts/tart.tar.gz" -C "$temp/artifacts" tart.app
add_pin TART "$temp/artifacts/tart.tar.gz"
hash=$("$STUB_SHASUM_REAL" -a 256 < "$temp/instructions")
printf 'RULES_SHA256=%s\n' "${hash%% *}" >> "$MAC_SETUP_CONF"

test_secret='fixture-do-not-log-this-secret'
printf '  %s  \n' "$test_secret" | "$setup" secret-set proxy-item
[[ $(cat "$STUB_STATE/keychain.proxy-item") == "$test_secret" ]] || fail 'secret was not trimmed and stored'
if printf 'first\nsecond\n' | "$setup" secret-set proxy-item 2>/dev/null; then fail 'multiline secret accepted'; fi
if printf 'with"quote\n' | "$setup" secret-set proxy-item 2>/dev/null; then fail 'quote accepted'; fi
if printf 'with\\backslash\n' | "$setup" secret-set proxy-item 2>/dev/null; then fail 'backslash accepted'; fi
touch "$STUB_STATE/require-proxy"
printf '  %s  \n' 'fixture-agent-token' | "$setup" secret-set test-agent-token
hash=$(printf '%s' 'fixture-agent-token' | "$STUB_SHASUM_REAL" -a 256)
[[ $("$setup" handback) == "agent-token-sha256 ${hash%% *}" ]] || fail 'unexpected handback output'
rm "$STUB_STATE/keychain.test-agent-token"
printf '%s\n' 'PASS secret-set uses GUI worker and handback prints only the trimmed token digest'

touch "$STUB_STATE/ssh/override"
if output=$("$setup" run 3); then fail 'ineffective sshd change accepted'; fi
assert '^FAIL 3 ssh:' "$output"
[[ ! -e $STUB_STATE/ssh/00-key-only.conf ]] || fail 'sshd change was not rolled back'
rm "$STUB_STATE/ssh/override"
printf '%s\n' 'PASS ineffective sshd configuration is rolled back'

for auth in password keyboard; do
    touch "$STUB_STATE/ssh/match-$auth"
    printf '%s\n' 'PasswordAuthentication no' 'KbdInteractiveAuthentication no' > "$STUB_STATE/ssh/00-key-only.conf"
    if output=$("$setup" check 3); then fail "sshd Match $auth override passed check"; fi
    assert '^FAIL 3 ssh:' "$output"
    rm "$STUB_STATE/ssh/00-key-only.conf"
    if output=$("$setup" run 3); then fail "sshd Match $auth override passed run"; fi
    assert '^FAIL 3 ssh:' "$output"
    [[ ! -e $STUB_STATE/ssh/00-key-only.conf ]] || fail 'sshd Match override did not trigger rollback'
    rm "$STUB_STATE/ssh/match-$auth"
done
printf '%s\n' 'PASS SSH check and rollback cover login-user Match overrides for both authentication methods'

ssh_match_detail="FAIL 3 ssh: sshd has Match blocks; key-only can't be proven for every connection: remove them or set SSH_KEY_ONLY=0 and check by hand"
printf '%s\n' 'Include ssh-extra/*.conf' > "$STUB_STATE/sshd_config"
mkdir -p "$STUB_STATE/ssh-extra"
touch "$STUB_STATE/ssh/vendor.conf" "$STUB_STATE/ssh-extra/extra.conf"
printf '%s\n' 'PasswordAuthentication no' 'KbdInteractiveAuthentication no' > "$STUB_STATE/ssh/00-key-only.conf"
for ssh_file in "$STUB_STATE/sshd_config" "$STUB_STATE/ssh/vendor.conf" "$STUB_STATE/ssh-extra/extra.conf"; do
    original=$(cat "$ssh_file")
    printf '%s\n' $'\t mAtCh Address 192.0.2.0/24' '    PasswordAuthentication yes' >> "$ssh_file"
    if output=$("$setup" check 3); then fail "sshd Match Address passed check for $ssh_file"; fi
    [[ $output == "$ssh_match_detail" ]] || fail "unexpected SSH diagnostic: $output"
    printf '%s\n' "$original" '# Match Address 192.0.2.0/24' > "$ssh_file"
done
output=$("$setup" check 3) || fail "$output"
assert '^PASS 3 ssh:' "$output"
original=$(cat "$STUB_STATE/sshd_config")
printf '%s\n' "$original" 'Include "ssh-extra/quoted dir/*.conf"' > "$STUB_STATE/sshd_config"
if output=$("$setup" check 3); then fail 'sshd quoted Include passed check'; fi
assert 'quoted or escaped path' "$output"
printf '%s\n' "$original" > "$STUB_STATE/sshd_config"
rm "$STUB_STATE/ssh/00-key-only.conf"
printf '%s\n' 'PASS SSH check rejects Match Address in main, drop-in, and included configs fails closed on quoted Includes, and accepts commented directives'

image_builder=$repo/build-image.sh
printf -v digest '%064d' 0
base=ghcr.io/cirruslabs/macos-test-base@sha256:$digest
for source_vm in mj-job mac-build-other example-build example-build-new example-build-prev; do
    if output=$("$image_builder" "$base" "$source_vm"); then fail "accepted reserved source VM $source_vm"; fi
    assert '^STOP: the Xcode source must be separate from job VMs and build images$' "$output"
done
cp "$MAC_SETUP_CONF" "$temp/default-prefix.conf"
printf '%s\n' 'JOB_VM_PREFIX=custom-job-' >> "$MAC_SETUP_CONF"
if output=$("$image_builder" "$base" custom-job-source); then fail 'accepted configured job VM prefix'; fi
assert '^STOP: the Xcode source must be separate from job VMs and build images$' "$output"
cp "$temp/default-prefix.conf" "$MAC_SETUP_CONF"
printf '%s\n' 'PASS image builder rejects default and configured job prefixes and build image names'

# Step 7 needs its instructions file before step 12. Use separate files to
# exercise the rules installation during the full run.
printf '%s\n' 'Bootstrap instructions.' > "$HOME/instructions.txt"
output=$(printf '%s\n' ect_test-only | "$setup" run) || fail "$output"
printf '%s\n' "$output"
assert '^PASS 12 rules:' "$output"
assert '^8 changed$' "$output"
output=$("$setup" run </dev/null) || fail "$output"
assert '^0 changed$' "$output"
printf '%s\n' 'PASS second run reports 0 changed without reading an enrolment token'

ln -s "$repo/test/stubs/launchctl" "$HOME/.local/bin/launchctl"
for wrapper in agent-codex codex-app-server; do
    if output=$(STUB_GUI_JOB=0 "$HOME/.local/bin/$wrapper" 2>&1); then fail "$wrapper ran outside Aqua"; fi
    assert '^agent-env: requires the logged-in macOS GUI session \(Aqua\) to read the login Keychain\.$' "$output"
    [[ $(tail -n 1 "$STUB_STATE/argv") == 'launchctl managername' ]] || fail "$wrapper did not check its session"
done
printf '%s\n' 'PASS both wrappers reject a non-Aqua session before reading Keychain'

launchctl bootout "gui/$(id -u)/com.example.test.connection"
while launchctl print "gui/$(id -u)/com.example.test.connection" >/dev/null 2>&1; do :; done
launchctl bootstrap "gui/$(id -u)" "$HOME/Library/LaunchAgents/com.example.test.connection.plist"
for ((i=0; i<30; i++)); do
    if output=$("$setup" check 10); then break; fi
    sleep 0.1
done
assert '^PASS 10 file-drop:' "$output"
runtime=$HOME/.local/state/execonnect-run
[[ -S $runtime/ctl/control.sock && $(stat -c '%a' "$runtime/ctl") == 770 ]] || fail 'missing nested socket or execonnect chmod'
[[ -O $runtime && $(stat -c '%a' "$runtime") == 700 ]] || fail 'private parent changed on restart'
chmod 750 "$runtime"
if output=$("$setup" check 10); then fail 'insecure runtime directory accepted'; fi
assert '^FAIL 10 file-drop: .*execonnect-run directories must be mode 0700' "$output"
chmod 700 "$runtime"
chmod 644 "$HOME/.local/state/execonnect/state.json"
if output=$("$setup" check 10); then fail 'insecure connection state accepted'; fi
assert '^FAIL 10 file-drop: .*mode 0600' "$output"
chmod 600 "$HOME/.local/state/execonnect/state.json"
printf '%s\n' 'PASS connection starts and restarts under a private socket parent and check rejects loose runtime and state permissions'

"$setup" reboot-test --yes >/dev/null
[[ -f $STUB_STATE/shutdown && -s $HOME/.config/factory-mac/pre-reboot.txt ]] || fail 'reboot summary or shutdown missing'
output=$("$setup" check 6)
assert '^PASS 6 broker:' "$output"
output=$("$setup" check 9)
assert '^PASS 9 ui-harness:' "$output"
mv "$STUB_STATE/tart-images" "$STUB_STATE/tart-images.old"
if output=$("$setup" check 11 2>/dev/null); then fail 'missing Tart image accepted'; fi
assert '^--- pre-reboot' "$output"
assert '^\+FAIL 11 build-image:' "$output"
if grep -Fq -e "$test_secret" -e fixture-agent-token -e ect_test-only "$STUB_STATE/argv"; then
    fail 'secret reached a process argument'
fi
printf '%s\n' 'PASS reboot diff and secret-free argv'
