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
printf 'MAC_TOOLS_CHECK="$(touch %s)"\nMAC_TOOLS_APP=~/Example Tools.app\n' "$temp/evaluated" >> "$MAC_SETUP_CONF"
if output=$("$setup" check 2); then fail 'nonexistent helper passed'; fi
assert '^PERSON 2 grants: .*Accessibility and Screen Recording.*Example Tools.app only' "$output"
[[ ! -e $temp/evaluated ]] || fail 'config executed a shell substitution'
printf '%s\n' 'PASS config rejects malformed and unknown keys and preserves literal shell syntax'

# shellcheck disable=SC2088
for bad_value in 'Example Tools.app' '~/Example Tools' '/Example Tools.app/'; do
    cp "$temp/initial.conf" "$MAC_SETUP_CONF"
    printf 'MAC_TOOLS_APP=%s\n' "$bad_value" >> "$MAC_SETUP_CONF"
    if output=$("$setup" check 2); then fail "accepted MAC_TOOLS_APP=$bad_value"; fi
    assert '^FAIL config: MAC_TOOLS_APP must be empty or an absolute path ending in \.app' "$output"
done
printf '%s\n' 'PASS config validates the Mac tools app path'

for bad_value in '"leading' 'trailing"' '"'; do
    cp "$temp/initial.conf" "$MAC_SETUP_CONF"
    printf 'RULES_FILE=%s\n' "$bad_value" >> "$MAC_SETUP_CONF"
    if output=$("$setup" check 1); then fail "accepted unmatched quotes in $bad_value"; fi
    assert '^FAIL config: .*matching double quotes around RULES_FILE' "$output"
done
printf '%s\n' 'PASS config requires paired double quotes'
for bad_value in 'AGENT_HOME=/' 'AGENT_HOME=~/' 'FILE_DROP_DIR=//'; do
    grep -v "^${bad_value%%=*}=" "$temp/initial.conf" > "$MAC_SETUP_CONF"
    printf '%s\n' "$bad_value" >> "$MAC_SETUP_CONF"
    if output=$("$setup" check 1); then fail "accepted shared directory $bad_value"; fi
    assert '^FAIL config: .*must be a dedicated directory' "$output"
done
cp "$temp/initial.conf" "$MAC_SETUP_CONF"
printf '%s\n' 'PASS config rejects / and the home directory as private directories'

for url in http://localhost http://LOCALHOST:8080/base http://127.0.0.1:8080 http://::1 'http://[::1]:8080/base' https://broker.example.com; do
    printf 'BROKER_URL=%s\n' "$url" > "$MAC_SETUP_CONF"
    output=$("$setup" check 1) || [[ $? == 1 ]]
    assert '^PERSON 1 login:' "$output"
done
for url in http://broker.example.com http://127.0.0.2 http://localhost.example.com http://127.0.0.1.example.com 'http://[::2]:8080' 'http://[::1]example.com'; do
    printf 'BROKER_URL=%s\n' "$url" > "$MAC_SETUP_CONF"
    if output=$("$setup" check 1); then fail "accepted HTTP broker URL $url"; fi
    assert '^FAIL config: BROKER_URL requires HTTPS' "$output"
done
printf '%s\n' 'PASS config allows HTTP brokers only on loopback'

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
MAC_TOOLS_APP=~/ui-harness/desktop/macos/UI Harness Mac Tools.app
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

touch "$STUB_STATE/ssh/upper"
output=$("$setup" run 3) || fail "capitalized sshd -T names failed run: $output"
assert '^PASS 3 ssh:' "$output"
output=$("$setup" check 3) || fail "capitalized sshd -T names failed check: $output"
assert '^PASS 3 ssh:' "$output"
touch "$STUB_STATE/ssh/upper-value"
if output=$("$setup" check 3); then fail "capitalized value NO passed check: $output"; fi
rm "$STUB_STATE/ssh/upper-value"
rm "$STUB_STATE/ssh/upper" "$STUB_STATE/ssh/00-key-only.conf"
printf '%s\n' 'PASS SSH check accepts sshd -T names in either case'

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

mv "$STUB_STATE/ssh" "$STUB_STATE/ssh.saved"
output=$("$setup" run 3) || fail "$output"
assert '^PASS 3 ssh:' "$output"
[[ $(stat -c '%a' "$STUB_STATE/ssh") == 755 ]] || fail 'new SSH drop-in directory was not mode 0755'
grep -Fxq 'sudo -n mkdir -p -m 755 /etc/ssh/sshd_config.d' "$STUB_STATE/argv" || fail 'SSH directory was not created via sudo'
rm -r "$STUB_STATE/ssh"
mv "$STUB_STATE/ssh.saved" "$STUB_STATE/ssh"
printf '%s\n' 'PASS SSH creates a missing drop-in directory via sudo'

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

mkdir "$temp/image-bin"
cat > "$temp/image-bin/tart" <<'TART'
#!/bin/bash
printf '%s\n' "$*" >> "$STUB_STATE/image-argv"
case $1 in
    list)
        if [[ ${2:-} != --quiet ]]; then
            printf '%s\n' 'local xcode-source running'
        elif [[ -f $STUB_STATE/image-cloned ]]; then
            printf '%s\n' example-build
            exit 1
        elif [[ $IMAGE_FAILURE == initial-list ]]; then
            exit 1
        fi
        ;;
    clone) touch "$STUB_STATE/image-cloned" ;;
    run)
        trap 'exit 0' TERM
        printf '%s\n' "$$" > "$STUB_STATE/image-pid"
        while :; do sleep 0.1; done
        ;;
    stop) kill -TERM "$(cat "$STUB_STATE/image-pid")" ;;
    exec)
        if [[ ${5:-} == *'/usr/bin/xcodebuild -version'* && $IMAGE_FAILURE == guest-version ]]; then
            cmd=${5//test -d \/Applications\/Xcode.app/true}
            cmd=${cmd//\/usr\/bin\/xcodebuild/xcodebuild}
            /bin/bash -c 'xcodebuild() { printf "%s\n" "partial version"; return 1; }; '"$cmd"
        fi
        ;;
esac
TART
chmod +x "$temp/image-bin/tart"
for failure in initial-list guest-version swap-list; do
    : > "$STUB_STATE/image-argv"
    rm -f "$STUB_STATE/image-cloned"
    if output=$(IMAGE_FAILURE=$failure PATH="$temp/image-bin:$PATH" "$image_builder" "$base" xcode-source); then
        fail "image build accepted $failure"
    fi
    image_argv=$(cat "$STUB_STATE/image-argv")
    case $failure in
        initial-list) [[ $image_argv != *'clone '* ]] || fail 'cloned after a listing failure' ;;
        guest-version) [[ $output != *'== 3 prepare'* && $output == *'partial version'* ]] || fail 'continued after guest xcodebuild failed' ;;
        swap-list) [[ $output == *'== 4 swap'* && $image_argv != *'rename '* ]] || fail 'swapped after a listing failure' ;;
    esac
done
printf '%s\n' 'PASS image builder stops on failed Tart listings and failed guest pipelines'
assert 'Run inside the new image VM by build-image[.]sh' "$(head -n 2 "$repo/clear-xattrs.sh")"
printf '%s\n' 'PASS clear-xattrs names build-image.sh'

# Step 7 needs its instructions file before step 12. Use separate files to
# exercise the rules installation during the full run.
printf '%s\n' 'Bootstrap instructions.' > "$HOME/instructions.txt"
mac_tools_app=$HOME/ui-harness/desktop/macos/UI\ Harness\ Mac\ Tools.app
mkdir -p "$mac_tools_app"
touch "$mac_tools_app/.signed"
codex_config=$HOME/.codex/config.toml
ui_table='[mcp_servers.ui_harness]'
ui_env_table='[mcp_servers.ui_harness.env]'
ui_app_setting="BH_COMPUTER_USE_COMMAND = \"$mac_tools_app\""
output=$(printf '%s\n' ect_test-only | "$setup" run) || fail "$output"
printf '%s\n' "$output"
assert '^PASS 12 rules:' "$output"
assert '^8 changed$' "$output"
[[ $(grep -Fxc "$ui_table" "$codex_config") == 1 &&
   $(grep -Fxc "$ui_env_table" "$codex_config") == 1 &&
   $(grep -Fxc "$ui_app_setting" "$codex_config") == 1 ]] || fail 'fresh run did not write the ui-harness env once'
cp "$codex_config" "$temp/fresh-codex.toml"
printf '%s\n' 'PASS fresh run writes the signed Mac tools app env once'
output=$("$setup" run </dev/null) || fail "$output"
assert '^0 changed$' "$output"
cmp -s "$temp/fresh-codex.toml" "$codex_config" || fail 'second run modified the MCP config'
printf '%s\n' 'PASS second run reports 0 changed without reading an enrolment token'

marker=$HOME/.config/factory-mac/tools-restart-pending
domain=gui/$(id -u)/com.example.test
for name in codex-code-mode-host codex crosstalk; do
    # Repair a binary without changing the configured pins or rendered plists.
    printf '\n# local modification\n' >> "$HOME/.local/bin/$name"
    output=$("$setup" run 4) || fail "$output"
    assert '^PASS 4 tools:' "$output"
    [[ -f $marker ]] || fail "missing restart marker after replacing $name"
    if output=$("$setup" check 7); then fail "step 7 accepted pending restart after replacing $name"; fi
    assert '^FAIL 7 jobs: Installed agent tools changed' "$output"
    lines=$(wc -l < "$STUB_STATE/argv")
    output=$("$setup" run 7) || fail "$output"
    assert '^PASS 7 jobs:' "$output"
    restarts=$(tail -n "+$((lines + 1))" "$STUB_STATE/argv")
    for job in app-server agent; do
        grep -Fxq "launchctl kickstart -k $domain.$job" <<<"$restarts" || fail "$job was not restarted"
    done
    [[ $restarts != *'launchctl bootout'* && ! -e $marker ]] || fail 'tool restart unloaded a job or left its marker'
done
printf '%s\n' 'PASS replacing an agent tool kickstarts both jobs and clears the marker'

cp "$MAC_SETUP_CONF" "$temp/unpinned-jq.conf"
printf 'JQ_SHA256=\n' >> "$MAC_SETUP_CONF"
if output=$("$setup" check 4); then fail 'PATH jq satisfied an explicitly empty pin'; fi
assert '^FAIL 4 tools: jq is missing or does not match JQ_SHA256' "$output"
cp "$temp/unpinned-jq.conf" "$MAC_SETUP_CONF"
add_pin JQ "$(command -v jq)"
if output=$("$setup" check 4); then fail 'PATH jq satisfied a configured pin'; fi
assert '^FAIL 4 tools: jq is missing or does not match JQ_SHA256' "$output"
output=$("$setup" run 4) || fail "$output"
assert '^PASS 4 tools:' "$output"
[[ ! -e $marker && -x $HOME/.local/bin/jq ]] || fail 'jq install was missing or marked agent tools for restart'
cp "$temp/unpinned-jq.conf" "$MAC_SETUP_CONF"
printf '%s\n' 'PASS jq uses PATH only when its pin is unset'

tart_app=$HOME/Applications/tart.app
tart_record=$HOME/.config/factory-mac/tart.pin
printf '\n# previous Tart\n' >> "$tart_app/Contents/MacOS/tart"
cp "$tart_app/Contents/MacOS/tart" "$temp/previous-tart"
mv "$tart_record" "$temp/tart.pin"
mkdir "$tart_record"
if output=$("$setup" run 4); then fail 'Tart install passed with an unwritable record destination'; fi
assert '^FAIL 4 tools: tart.app' "$output"
cmp -s "$temp/previous-tart" "$tart_app/Contents/MacOS/tart" || fail 'Tart install did not restore the previous app'
rmdir "$tart_record"
mv "$temp/tart.pin" "$tart_record"
output=$("$setup" run 4) || fail "$output"
assert '^PASS 4 tools:' "$output"
printf '%s\n' 'PASS Tart restores the previous app when writing its pin fails'

agent_home="$HOME/agent & state"
for directory in "$agent_home" "$agent_home/logs" "$agent_home/work" "$agent_home/run"; do
    chmod 755 "$directory"
    if output=$("$setup" check 7); then fail "step 7 accepted loose permissions on $directory"; fi
    assert '^FAIL 7 jobs: .*mode 0700' "$output"
    output=$("$setup" run 7) || fail "$output"
    [[ $(stat -c '%a' "$directory") == 700 ]] || fail "step 7 did not repair $directory"
    mv "$directory" "$directory.saved"
    ln -s "$directory.saved" "$directory"
    if output=$("$setup" run 7); then fail "step 7 accepted a symlink at $directory"; fi
    assert '^FAIL 7 jobs: .*cannot be symlinks' "$output"
    rm "$directory"
    mv "$directory.saved" "$directory"
done
printf '%s\n' 'PASS step 7 repairs loose permissions and rejects symlinked agent directories'

cp "$codex_config" "$temp/codex.conf"
for entry in 'mcp_servers.ui_harness.command = "custom"' 'mcp_servers = { ui_harness = { command = "custom" } }' \
    '[mcp_servers."ui_harness"]' $'[mcp_servers.ui_harness]\ncommand = "custom"\nargs = ["mcp"]'; do
    printf '%s\n' "$entry" > "$codex_config"
    if output=$("$setup" run 9); then fail "step 9 accepted $entry"; fi
    assert '^FAIL 9 ui-harness: Fix the existing ui_harness entry' "$output"
    [[ $(cat "$codex_config") == "$entry" ]] || fail 'step 9 modified the existing entry'
done
sed 's|/ui-harness"$|/ui-harness" # keep this comment|' "$temp/codex.conf" > "$codex_config"
output=$("$setup" run 9) || fail "$output"
assert '^PASS 9 ui-harness:' "$output"
assert '^0 changed$' "$output"
printf '%s\n' 'PASS ui-harness preserves conflicting entries and accepts an inline command comment'

mv "$mac_tools_app" "$temp/app-missing"
if output=$("$setup" check 9); then fail 'step 9 accepted a missing Mac tools app'; fi
assert '^FAIL 9 ui-harness: Build or install the Mac tools app' "$output"
mv "$temp/app-missing" "$mac_tools_app"
mv "$mac_tools_app/.signed" "$temp/app-signature"
if output=$("$setup" check 9); then fail 'step 9 accepted a failed codesign verification'; fi
assert '^FAIL 9 ui-harness: .*codesign --verify --strict' "$output"
mv "$temp/app-signature" "$mac_tools_app/.signed"
printf '%s\n' 'PASS step 9 requires the Mac tools app to exist and pass strict codesign verification'

ui_command="command = \"$HOME/.local/bin/ui-harness\""
ui_args='args = ["mcp"]'
inline_env="env = { OTHER = \"a, b # c }\", $ui_app_setting } # keep this comment"
printf '%s\n' "$ui_table" "$ui_command" "$ui_args" "$inline_env" > "$temp/inline.toml"
cp "$temp/inline.toml" "$codex_config"
output=$("$setup" run 9) || fail "$output"
assert '^PASS 9 ui-harness:' "$output"
assert '^0 changed$' "$output"
cmp -s "$temp/inline.toml" "$codex_config" || fail 'step 9 changed the matching inline env'
printf '%s\n' 'PASS step 9 accepts a matching inline env with another variable and a comment'

for env_form in "env.$ui_app_setting" $'[mcp_servers.ui_harness.\"env\"]\n'"$ui_app_setting" \
    "$ui_env_table"$'\n''BH_COMPUTER_USE_COMMAND = "/wrong.app"' \
    "env = { OTHER = \"value\" }" "$inline_env"$'\n'"$ui_env_table"$'\n'"$ui_app_setting"; do
    printf '%s\n' "$ui_table" "$ui_command" "$ui_args" "$env_form" > "$temp/foreign.toml"
    cp "$temp/foreign.toml" "$codex_config"
    if output=$("$setup" run 9); then fail "step 9 accepted conflicting env: $env_form"; fi
    assert '^FAIL 9 ui-harness: Fix the existing ui_harness entry.*BH_COMPUTER_USE_COMMAND' "$output"
    assert '^0 changed$' "$output"
    cmp -s "$temp/foreign.toml" "$codex_config" || fail 'step 9 modified the conflicting env'
done
printf '%s\n' 'PASS step 9 rejects foreign, mismatched, or duplicate env definitions without appending'

cp "$MAC_SETUP_CONF" "$temp/with-app.conf"
sed 's/^MAC_TOOLS_APP=.*/MAC_TOOLS_APP=/' "$temp/with-app.conf" > "$MAC_SETUP_CONF"
: > "$codex_config"
lines=$(wc -l < "$STUB_STATE/argv")
output=$("$setup" run 9) || fail "$output"
assert '^PASS 9 ui-harness:' "$output"
assert '^1 changed$' "$output"
printf '\n%s\n%s\n%s\n' "$ui_table" "$ui_command" "$ui_args" > "$temp/no-env.toml"
cmp -s "$temp/no-env.toml" "$codex_config" || fail 'empty MAC_TOOLS_APP changed the legacy entry'
output=$("$setup" run 9) || fail "$output"
assert '^0 changed$' "$output"
if tail -n "+$((lines + 1))" "$STUB_STATE/argv" | grep '^codesign '; then fail 'empty MAC_TOOLS_APP invoked codesign'; fi
printf '%s\n' 'PASS empty MAC_TOOLS_APP keeps the legacy MCP entry and skips codesign'

cp "$temp/with-app.conf" "$MAC_SETUP_CONF"
lines=$(wc -l < "$STUB_STATE/argv")
output=$("$setup" run 9) || fail "$output"
assert '^1 changed$' "$output"
printf '\n%s\n%s\n' "$ui_env_table" "$ui_app_setting" >> "$temp/no-env.toml"
cmp -s "$temp/no-env.toml" "$codex_config" || fail 'step 9 did not append only the env table'
restarts=$(tail -n "+$((lines + 1))" "$STUB_STATE/argv")
for job in app-server agent; do
    grep -Fxq "launchctl kickstart -k $domain.$job" <<<"$restarts" || fail "$job was not restarted by step 9"
done
printf '%s\n' 'PASS step 9 adds only the env to the existing setup entry and restarts both jobs'
cp "$temp/codex.conf" "$codex_config"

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

chmod 755 "$HOME/drop"
if output=$("$setup" check 10); then fail 'step 10 accepted loose spool permissions'; fi
assert '^FAIL 10 file-drop: FILE_DROP_DIR must be mode 0700' "$output"
output=$("$setup" run 10 </dev/null) || fail "$output"
[[ $(stat -c '%a' "$HOME/drop") == 700 ]] || fail 'step 10 did not repair spool permissions'
mv "$HOME/drop" "$HOME/drop.saved"
ln -s "$HOME/drop.saved" "$HOME/drop"
if output=$("$setup" run 10 </dev/null); then fail 'step 10 accepted a symlinked spool directory'; fi
assert '^FAIL 10 file-drop: .*cannot be a symlink' "$output"
rm "$HOME/drop"
mv "$HOME/drop.saved" "$HOME/drop"
printf '%s\n' 'PASS step 10 repairs loose spool permissions and rejects symlinks'

rules_source=$temp/instructions
(
    # Capture the parent and destination without writing outside the test directory.
    # shellcheck source=mac-setup/lib/common.sh
    . "$repo/lib/common.sh"
    # shellcheck source=mac-setup/lib/options.sh
    . "$repo/lib/options.sh"
    hash=$(sha256 "$rules_source") || exit 1
    RULES_FILE=/rules RULES_SRC=$rules_source RULES_SHA256=$hash
    mkdir() { [[ $* == '-p /' ]]; }
    atomic_copy() { [[ $2 == /rules && $3 == 600 ]]; }
    apply_rules
) || fail 'step 12 did not use / as the parent of /rules'
printf '%s\n' 'PASS rules installation uses the root directory as the parent of /rules'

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
