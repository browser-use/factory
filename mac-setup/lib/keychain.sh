#!/bin/bash
# shellcheck shell=bash
# Values shared with the setup entry point.
# shellcheck disable=SC2154

valid_keychain_string() {
    [[ -n $1 && $1 != *\"* && $1 != *\\* && ! $1 =~ [[:cntrl:]] ]]
}

gui_keychain() (
    local operation=$1 limit=$2 item=$3
    shift 3
    local scratch label arg deadline writer='' loaded=0 result
    local keychain=$HOME/Library/Keychains/login.keychain-db
    gui_available || return 1
    scratch=$(mktemp -d "${TMPDIR:-/tmp}/factory-mac-keychain.XXXXXX") || return 1
    label=$LABEL_PREFIX.keychain.${scratch##*.}
    # Invoked by the EXIT trap.
    # shellcheck disable=SC2317
    cleanup_keychain() {
        if [[ -n $writer ]]; then kill "$writer" 2>/dev/null || true; fi
        if [[ $loaded == 1 ]]; then launchctl bootout "$gui_domain/$label" >/dev/null 2>&1 || true; fi
        rm -rf "$scratch"
    }
    trap cleanup_keychain EXIT
    trap 'exit 1' HUP INT TERM
    chmod 700 "$scratch" || return 1
    if [[ $operation == set ]]; then mkfifo -m 600 "$scratch/input" || return 1; fi
    {
        printf '%s\n' '<?xml version="1.0" encoding="UTF-8"?>' '<plist version="1.0"><dict>'
        printf '<key>Label</key><string>%s</string>\n' "$label"
        printf '%s\n' '<key>RunAtLoad</key><true/>' '<key>ProgramArguments</key><array>'
        for arg in /bin/bash "$setup_dir/lib/gui-worker" "$scratch" "$operation" "$security_bin" "$keychain" "$item" "$@"; do
            printf '<string>'
            xml_string "$arg"
            printf '</string>\n'
        done
        printf '%s\n' '</array><key>StandardOutPath</key><string>/dev/null</string>'
        printf '%s\n' '<key>StandardErrorPath</key><string>/dev/null</string></dict></plist>'
    } > "$scratch/job.plist" || return 1
    plutil -lint "$scratch/job.plist" >/dev/null || return 1
    launchctl bootstrap "$gui_domain" "$scratch/job.plist" >/dev/null 2>&1 || return 1
    loaded=1
    deadline=$((SECONDS + limit))
    if [[ $operation == set ]]; then
        # printf is a shell builtin. The value never becomes a process argument.
        {
            sum=$(printf '%s' "$secret_value" | shasum -a 256) &&
                printf '%s\nadd-generic-password -U -s "%s" -a "%s" -w "%s" "%s"\n' \
                    "${sum%% *}" "$item" "$login_user" "$secret_value" "$keychain"
        } > "$scratch/input" &
        writer=$!
    fi
    while [[ ! -f $scratch/result && $SECONDS -lt $deadline ]]; do sleep 0.1; done
    [[ -f $scratch/result ]] && IFS= read -r result < "$scratch/result" || return 1
    case $operation in
        digest) [[ $result =~ ^[a-f0-9]{64}$ ]] && printf '%s\n' "$result" ;;
        *) [[ $result == ok ]] ;;
    esac
)

store_value() {
    valid_keychain_string "$1" && valid_keychain_string "$login_user" &&
        valid_keychain_string "$HOME/Library/Keychains/login.keychain-db" &&
        valid_keychain_string "$secret_value" && gui_keychain set 15 "$1"
}
