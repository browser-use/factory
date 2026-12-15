#!/bin/bash
# shellcheck shell=bash
# The entry point initializes these settings and prints detail.
# shellcheck disable=SC2034,SC2154

check_login() {
    detail="In the Mac's screen-sharing or web desktop, log in once. In System Settings › Users & Groups › Automatically log in as, select $login_user (FileVault must be Off in Privacy & Security › FileVault). Keep the login Keychain password the same as the account password."
    local auto vault
    auto=$(defaults read /Library/Preferences/com.apple.loginwindow autoLoginUser 2>/dev/null) &&
        [[ $auto == "$login_user" ]] &&
        vault=$(fdesetup status 2>/dev/null) &&
        [[ $vault == 'FileVault is Off.' || $vault == 'FileVault is Off' ]] &&
        gui_available || return 2
    detail="Automatic login for $login_user, FileVault off, GUI session available."
}

check_grants() {
    [[ -n ${MAC_TOOLS_CHECK:-} ]] || { detail='MAC_TOOLS_CHECK is unset.'; return 3; }
    local panes='Accessibility and Screen Recording' output app_name
    [[ $MAC_TOOLS_FDA == 0 ]] || panes='Accessibility, Screen Recording, and Full Disk Access'
    [[ -n ${MAC_TOOLS_APP:-} ]] || { detail='Set MAC_TOOLS_APP to the app that needs privacy grants.'; return 1; }
    app_name=${MAC_TOOLS_APP##*/}
    detail="In the Mac's screen-sharing or web desktop, open System Settings › Privacy & Security › $panes and enable $app_name only."
    # A configured command name or an executable path. Its contents are never evaluated as shell code.
    output=$("$MAC_TOOLS_CHECK" 2>/dev/null) && [[ $output == ok ]] || return 2
    detail="$app_name reports ok."
}

ssh_policy() { printf '%s\n' 'PasswordAuthentication no' 'KbdInteractiveAuthentication no'; }

ssh_no_password() {
    local effective
    effective=$(sudo -n sshd -T "$@" 2>/dev/null) &&
        grep -qx '[Pp]assword[Aa]uthentication no' <<<"$effective" &&
        grep -qx '[Kk]bd[Ii]nteractive[Aa]uthentication no' <<<"$effective"
}

ssh_effective() {
    ssh_no_password && ssh_no_password -C "user=$login_user,host=localhost,addr=127.0.0.1"
}

ssh_check_config() {
    local result=0
    sudo -n /bin/bash -s -- "$ssh_config" "${ssh_dropin%/*}" <<'SCAN' || result=$?
shopt -s nullglob nocasematch
scan() {
    local file=$1 depth=$2 line pattern include IFS=''
    local -a patterns
    [[ -f $file ]] || return 0
    while IFS= read -r line || [[ -n $line ]]; do
        [[ $line =~ ^[[:space:]]*Match([[:space:]=]|$) ]] && exit 10
        line=${line%%#*}
        if (( depth < 16 )) && [[ $line =~ ^[[:space:]]*Include[[:space:]=]+(.*)$ ]]; then
            line=${BASH_REMATCH[1]}
            # Follow simple paths and globs; a quoted or escaped path can't be followed here, so fail closed.
            case $line in *[\"\'\\]*) exit 12 ;; esac
            IFS=$' \t\r' read -r -a patterns <<< "$line"
            for pattern in "${patterns[@]}"; do
                [[ $pattern == /* ]] || pattern=${ssh_dir}/$pattern
                # Expand the Include glob without splitting the resulting paths.
                for include in $pattern; do
                    scan "$include" "$((depth + 1))"
                done
            done
        fi
    done < "$file" || exit 11
}
ssh_dir=${1%/*}
shopt -s dotglob
files=("$1" "$2"/*)
shopt -u dotglob
for file in "${files[@]}"; do
    scan "$file" 0
done
SCAN
    case $result in
        0) return 0 ;;
        10) detail="sshd has Match blocks; key-only can't be proven for every connection: remove them or set SSH_KEY_ONLY=0 and check by hand" ;;
        12) detail="sshd has an Include with a quoted or escaped path this check can't follow: make it a plain path or set SSH_KEY_ONLY=0 and check by hand" ;;
        *) detail='Cannot read sshd configuration. Run sudo -v, then setup.sh check 3.' ;;
    esac
    return 1
}

check_ssh() {
    local chip ram disk os installed desired
    chip=$(sysctl -n machdep.cpu.brand_string 2>/dev/null) || chip=unknown
    ram=$(sysctl -n hw.memsize 2>/dev/null) || ram=0
    if [[ $ram =~ ^[0-9]+$ ]] && (( ram > 0 )); then ram="$((ram / 1024 / 1024)) MiB RAM"; else ram='RAM unknown'; fi
    disk=$(df -h "$HOME" 2>/dev/null | awk 'NR == 2 { print $4 }') || disk=unknown
    os=$(sw_vers -productVersion 2>/dev/null) || os=unknown
    local hardware="$chip, $ram, ${disk:-unknown} free, macOS $os"
    if [[ $SSH_KEY_ONLY == 0 ]]; then detail="SSH_KEY_ONLY=0. $hardware."; return 3; fi
    ssh_check_config || return 1
    detail="Refusing to change SSH without a nonempty $HOME/.ssh/authorized_keys. $hardware."
    [[ -s $HOME/.ssh/authorized_keys ]] || return 1
    detail="SSH key-only policy is missing or ineffective. Run sudo -v, then setup.sh run 3. Check Include order, vendor settings, and Match blocks for $login_user. $hardware."
    installed=$(sudo -n cat "$ssh_dropin" 2>/dev/null) && desired=$(ssh_policy) &&
        [[ $installed == "$desired" ]] && ssh_effective || return 1
    detail="Password and keyboard-interactive authentication disabled. $hardware."
}

apply_ssh() (
    local backup staging previous=0
    [[ -s $HOME/.ssh/authorized_keys ]] || return 1
    ssh_check_config || return 1
    sudo -n sshd -T > /dev/null || return 1
    sudo -n mkdir -p -m 755 "${ssh_dropin%/*}" || return 1
    backup=$(mktemp "${TMPDIR:-/tmp}/factory-mac-sshd.XXXXXX") || return 1
    staging=''
    # Invoked by the EXIT trap.
    # shellcheck disable=SC2317
    cleanup_ssh() {
        rm -f "$backup"
        if [[ -n $staging ]]; then sudo -n rm -f "$staging"; fi
    }
    trap cleanup_ssh EXIT
    if sudo -n test -e "$ssh_dropin"; then
        # The backup is deliberately written by the current user.
        # shellcheck disable=SC2024
        sudo -n cat "$ssh_dropin" > "$backup" || return 1
        previous=1
    fi
    staging=$(sudo -n mktemp "${ssh_dropin%/*}/.factory-key-only.XXXXXX") || return 1
    ssh_policy | sudo -n tee "$staging" > /dev/null &&
        sudo -n chmod 644 "$staging" &&
        sudo -n mv -f "$staging" "$ssh_dropin" || return 1
    # sshd reads its config for new connections. Validate Include order and roll back on failure.
    if ! sudo -n sshd -t || ! ssh_effective; then
        if [[ $previous == 1 ]]; then
            sudo -n install -m 644 "$backup" "$staging" && sudo -n mv -f "$staging" "$ssh_dropin"
        else
            sudo -n rm -f "$ssh_dropin"
        fi || printf 'Restore the previous sshd drop-in at %s.\n' "$ssh_dropin" >&2
        return 1
    fi
)

check_xcode() {
    local version
    detail='Install Xcode from the App Store or Apple Developer, then run sudo xcodebuild -license accept and xcodebuild -runFirstLaunch.'
    [[ -z ${XCODE_VERSION:-} ]] || detail="Require Xcode $XCODE_VERSION. $detail"
    xcode-select -p >/dev/null 2>&1 && version=$(xcodebuild -version 2>/dev/null) &&
        [[ ${version%%$'\n'*} == 'Xcode '* ]] &&
        [[ -z ${XCODE_VERSION:-} || ${version%%$'\n'*} == "Xcode $XCODE_VERSION" ]]
}

tool_matches() {
    local name=$1 prefix=$2 key=${2}_SHA256
    if [[ $prefix == JQ && ! ${JQ_SHA256+x} ]] && command -v jq >/dev/null; then return 0; fi
    [[ -x $BIN_DIR/$name ]] && matches_pin "$BIN_DIR/$name" "${!key:-}"
}

stage_tool() {
    local name=$1 prefix=$2 stage=$3 src=${2}_SRC pin=${2}_SHA256
    fetch_pinned "${!src:-}" "${!pin:-}" "$stage/$name"
}

tart_pin() {
    local sum
    valid_pin "${TART_SHA256:-}" || return 1
    [[ -x $1/Contents/MacOS/tart ]] || return 1
    sum=$(sha256 "$1/Contents/MacOS/tart") || return 1
    printf '%s %s\n' "$TART_SHA256" "$sum"
}

tool_specs() {
    printf '%s\n' 'codex CODEX' 'codex-code-mode-host CODE_MODE_HOST' 'crosstalk CROSSTALK' 'jq JQ'
    if [[ $UI_HARNESS == 1 ]]; then printf '%s\n' 'ui-harness UI_HARNESS'; fi
    return 0
}

check_tools() {
    local name prefix current
    check_xcode || return 1
    while read -r name prefix; do
        detail="$name is missing or does not match ${prefix}_SHA256. Set ${prefix}_SRC and ${prefix}_SHA256 for the desired release."
        tool_matches "$name" "$prefix" || return 1
    done < <(tool_specs)
    if [[ $TART == 1 ]]; then
        detail='tart.app is missing or does not match its install record. Set TART_SRC and TART_SHA256 for the pinned .tar.gz.'
        current=$(tart_pin "$tart_app") && [[ -f $config_dir/tart.pin ]] &&
            [[ $(cat "$config_dir/tart.pin") == "$current" ]] || return 1
    fi
    detail='Xcode and pinned tools are ready, including codex-code-mode-host.'
}

install_tart() (
    local stage record installed=0 done=0
    stage=$(mktemp -d "$HOME/Applications/.factory-tart.XXXXXX") || return 1
    # Keep the backup if restoring it fails.
    # shellcheck disable=SC2317
    cleanup_tart() {
        if [[ $done == 0 ]]; then
            if [[ $installed == 1 ]]; then
                mv "$tart_app" "$stage/failed.app" || return 1
            fi
            if [[ -e $stage/previous.app || -L $stage/previous.app ]]; then
                mv "$stage/previous.app" "$tart_app" || return 1
            fi
        fi
        rm -rf "$stage"
    }
    trap cleanup_tart EXIT
    fetch_pinned "${TART_SRC:-}" "${TART_SHA256:-}" "$stage/tart.tar.gz" &&
        tar -xzf "$stage/tart.tar.gz" -C "$stage" tart.app &&
        record=$(tart_pin "$stage/tart.app") || return 1
    if [[ -e $tart_app || -L $tart_app ]]; then mv "$tart_app" "$stage/previous.app" || return 1; fi
    mv "$stage/tart.app" "$tart_app" || return 1
    installed=1
    printf '%s\n' "$record" > "$stage/tart.pin" &&
        atomic_copy "$stage/tart.pin" "$config_dir/tart.pin" 600 || return 1
    done=1
)

apply_tools() (
    local stage name prefix pair=0 current
    check_xcode || return 1
    stage=$(mktemp -d "${TMPDIR:-/tmp}/factory-mac-tools.XXXXXX") || return 1
    trap 'rm -rf "$stage"' EXIT
    if ! { tool_matches codex CODEX && tool_matches codex-code-mode-host CODE_MODE_HOST; }; then pair=1; fi
    while read -r name prefix; do
        if [[ $pair == 1 && ( $prefix == CODEX || $prefix == CODE_MODE_HOST ) ]] ||
            ! tool_matches "$name" "$prefix"; then
            # Verify every needed artifact before replacing any binary.
            stage_tool "$name" "$prefix" "$stage" || return 1
        fi
    done < <(tool_specs)
    if [[ $TART == 1 ]] && ! {
        current=$(tart_pin "$tart_app") && [[ -f $config_dir/tart.pin ]] &&
            [[ $(cat "$config_dir/tart.pin") == "$current" ]];
    }; then
        mkdir -p "$HOME/Applications" "$config_dir" && install_tart || return 1
    fi
    mkdir -p "$BIN_DIR" || return 1
    for name in codex-code-mode-host codex crosstalk jq ui-harness; do
        if [[ -f $stage/$name && -d $BIN_DIR/$name ]]; then
            printf 'Cannot replace directory %s with a binary.\n' "$BIN_DIR/$name" >&2
            return 1
        fi
    done
    # Install the host first so a new Codex never starts before its companion is available.
    for name in codex-code-mode-host codex crosstalk jq ui-harness; do
        [[ -f $stage/$name ]] || continue
        case $name in
            codex-code-mode-host|codex|crosstalk)
                # Record the pending restart before replacing a binary so a partial install is covered.
                mkdir -p "$config_dir" &&
                    atomic_copy /dev/null "$tools_restart_marker" 600 || return 1
                ;;
        esac
        atomic_copy "$stage/$name" "$BIN_DIR/$name" 755 || return 1
    done
)

check_secrets() {
    missing_token=0
    detail='Log in to the Mac desktop and complete step 1 before accessing the login Keychain.'
    gui_available || return 1
    detail='Set AGENT_TOKEN_ITEM to a valid Keychain item name.'
    valid_keychain_string "${AGENT_TOKEN_ITEM:-}" || return 1
    local item
    for item in "${BROKER_HEADER_ITEM:-}" "$AGENT_TOKEN_ITEM"; do
        [[ -n $item ]] || continue
        if ! gui_keychain read 10 "$item"; then
            if [[ $item == "$AGENT_TOKEN_ITEM" ]] && gui_keychain missing 2 "$item"; then
                missing_token=1
                detail="Keychain item $item is missing. Run setup.sh run 5 to create it in the GUI session."
            else
                detail="Cannot read Keychain item $item without a prompt. Unlock the login Keychain. If the item was made outside the GUI session or prompts for access, delete it in Keychain Access and remake it with setup.sh secret-set \"$item\"."
            fi
            return 1
        fi
    done
    detail='Configured Keychain items read without prompting in the GUI session.'
}

apply_secrets() {
    local secret_value
    [[ $missing_token == 1 ]] || return 1
    secret_value=$(openssl rand -hex 32) && store_value "$AGENT_TOKEN_ITEM"
}

check_broker() {
    detail='Set BROKER_URL and AGENT_TOKEN_ITEM and complete steps 1 and 5.'
    [[ -n ${BROKER_URL:-} ]] && valid_keychain_string "${AGENT_TOKEN_ITEM:-}" && gui_available || return 1
    detail='Broker did not return HTTP 200. Give the operator the output of setup.sh handback to enrol the agent.'
    gui_keychain broker 16 "$AGENT_TOKEN_ITEM" "${BROKER_URL%/}$BROKER_CHECK_PATH" \
        "${BROKER_HEADER_NAME:-}" "${BROKER_HEADER_PREFIX:-}" "${BROKER_HEADER_ITEM:-}" || return 1
    detail='Broker returned HTTP 200 for the agent token.'
}
